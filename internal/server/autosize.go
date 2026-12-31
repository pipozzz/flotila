package server

// Self-adjusting sizes (app/autosize.go): a service's auto_size lets
// flotila set its memory and CPU between bounds. A replica holding the
// lease looks every minute at the services that have it: out-of-memory
// kills of the running version and deploys that failed after a change
// from Nomad, and once an hour, when a day passed since the last change,
// the usage from the metrics history. app.NextSize decides; the change is
// an ordinary PATCH of cpu and memory_mb as autosize:<project>, so
// validation, quotas, policies, the audit log and the deploy history apply.
// It does not ask for an approval in a protected environment: the bounds
// were approved with the setting. Freezes, lockdowns and archived projects
// hold it. Without the metrics history only running out of memory acts.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	autoSizeCheckEvery = time.Hour // a service's usage
	autoSizeErrRetry   = time.Hour // after a change that was refused
)

// AutoSizes runs on every replica; the one holding the lease does the work.
func (s *Server) AutoSizes(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("auto-size", func() { s.autoSizeOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) autoSizeOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeAutoSizeLease(replicaID, now, now.Add(3*time.Minute)); err != nil || !ok {
		return
	}
	ids, err := s.store.List()
	if err != nil {
		slog.Warn("auto size: apps", "err", err)
		return
	}
	for _, a := range s.store.GetSpecs(ids) {
		if ctx.Err() != nil {
			return
		}
		if a == nil || a.IsPaused() || a.Restoring != nil || a.VolumeMove.Active() || len(a.Filling) > 0 ||
			!slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.AutoSize != nil }) {
			continue
		}
		if s.lockedFor(a.Project) != "" || s.frozenIn(a.Project, a.Environment, now) != nil {
			continue
		}
		if err := s.autoSizeApp(ctx, a, now); err != nil {
			slog.Warn("auto size", "app", a.ID, "err", err)
		}
	}
}

// autoSizeApp changes at most one service's size: the next one waits for
// the deploy to end.
func (s *Server) autoSizeApp(ctx context.Context, a *app.App, now time.Time) error {
	job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale)
	if isNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	deps, _, err := s.nomad.Jobs().Deployments(a.ID, true, store.Stale)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(deps, func(d *api.Deployment) bool { return deploymentActive(d.Status) }) {
		return nil
	}
	allocs, _, err := s.nomad.Jobs().Allocations(a.ID, false, store.Stale)
	if err != nil {
		return err
	}
	st, err := s.store.GetAutoSize(a.ID)
	if err != nil {
		return err
	}
	dirty := false
	for i := range a.Services {
		sv := &a.Services[i]
		if sv.AutoSize == nil || a.Asleep(sv.Name) {
			continue
		}
		// As rendered: a record may leave the defaults out.
		sv.CPU, sv.MemoryMB = cmp.Or(sv.CPU, app.DefaultCPU), cmp.Or(sv.MemoryMB, app.DefaultMemoryMB)
		m := st.Services[sv.Name]
		if m == nil {
			m = &store.AutoSizeMark{}
		}
		if now.Before(m.Retry) {
			continue
		}
		f := app.AutoSizeFacts{Now: now, Last: m.Last, OOMs: oomsSince(allocs, sv.Name, *job.Version, m.Last, now)}
		if m.Last != nil {
			f.Failed = sizeDeployFailed(deps, m.Last.At)
		}
		if f.OOMs == 0 && !f.Failed && len(sv.Volumes) == 0 && app.AutoSizeDue(m.Last, now) && now.Sub(m.Checked) >= autoSizeCheckEvery {
			f.Usage = s.usageSince(ctx, a, sv.Name, m.Last, now)
			m.Checked, dirty = now, true
			st.Services[sv.Name] = m
		}
		c := sv.NextSize(f)
		if c == nil {
			continue
		}
		// Recorded first: a replica that dies after the deploy leaves what
		// an undo needs. A record of a change not made counts for nothing
		// (its size is not the service's).
		prev := m.Last
		m.Last, m.Error, m.Retry = c, "", time.Time{}
		st.Services[sv.Name] = m
		if err := s.store.PutAutoSize(a.ID, st); err != nil {
			return err
		}
		if err := s.resizeAs(ctx, a, sv.Name, c); err != nil {
			m.Last, m.Error, m.Retry = prev, clipReason(fmt.Sprintf("%s: %v", sizeWords(c), err)), now.Add(autoSizeErrRetry)
			slog.Warn("auto size", "app", a.ID, "service", sv.Name, "err", err)
			return s.store.PutAutoSize(a.ID, st)
		}
		slog.Info("auto size", "app", a.ID, "service", sv.Name, "kind", c.Kind, "cpu", c.CPU, "memory_mb", c.MemoryMB)
		s.emit(store.Event{Time: now, Type: "app_resized", Project: a.Project, Name: a.ID,
			Detail: fmt.Sprintf("service %s: %s: %s", sv.Name, sizeWords(c), c.Reason), User: autoSizeIdentity(a.Project).Name})
		return nil
	}
	if dirty {
		return s.store.PutAutoSize(a.ID, st)
	}
	return nil
}

func deploymentActive(status string) bool {
	return !slices.Contains([]string{"successful", "failed", "cancelled"}, status)
}

// oomsSince counts out-of-memory kills of the service's app task in the
// last hour, of the job version that runs and after the last change (an
// instance of the old size may be killed while the new one starts).
func oomsSince(allocs []*api.AllocationListStub, svc string, version uint64, last *app.SizeChange, now time.Time) int {
	n := 0
	for _, al := range allocs {
		if al.TaskGroup != svc || al.JobVersion != version || al.TaskStates["app"] == nil {
			continue
		}
		for _, ev := range al.TaskStates["app"].Events {
			at := time.Unix(0, ev.Time)
			if ev.Type == api.TaskTerminated && (ev.Details["oom_killed"] == "true" || strings.Contains(ev.DisplayMessage, "OOM")) &&
				now.Sub(at) <= time.Hour && (last == nil || at.After(last.At)) {
				n++
			}
		}
	}
	return n
}

// sizeDeployFailed: the first deployment after at (the change's own; a
// failed one is followed by Nomad's revert) failed.
func sizeDeployFailed(deps []*api.Deployment, at time.Time) bool {
	var first *api.Deployment
	for _, d := range deps {
		if d.CreateTime >= at.UnixNano() && (first == nil || d.JobVersion < first.JobVersion) {
			first = d
		}
	}
	return first != nil && first.Status == "failed"
}

// usageSince is the service's use since its last change, between a day
// and a week back; nil without metrics.
func (s *Server) usageSince(ctx context.Context, a *app.App, svc string, last *app.SizeChange, now time.Time) *app.SizeUsage {
	prom, err := s.prometheus()
	if err != nil {
		return nil
	}
	rng := 7 * 24 * time.Hour
	if last != nil {
		rng = min(rng, max(now.Sub(last.At).Truncate(time.Hour), 24*time.Hour))
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sizes, err := s.appSizes(ctx, prom, a, rng)
	if err != nil {
		slog.Warn("auto size: usage", "app", a.ID, "err", err)
		return nil
	}
	for _, z := range sizes {
		if z.Service == svc {
			return &app.SizeUsage{CPUP95: z.CPU.Busy, CPUMax: z.CPU.Peak, MemP95: z.Memory.Busy, MemPeak: z.Memory.Peak, Throttled: z.Throttled, Hours: z.Hours}
		}
	}
	return nil
}

func autoSizeIdentity(project string) identity {
	ps := []string{project}
	// Admin of the project: the bounds are the permission (see above).
	return identity{Name: "autosize:" + project, Role: auth.Admin, Via: "autosize", Projects: ps, base: auth.Admin, baseIn: ps}
}

// resizeAs sends PATCH /api/apps/{id} with the new size.
func (s *Server) resizeAs(ctx context.Context, a *app.App, svc string, c *app.SizeChange) error {
	body, _ := json.Marshal(map[string]any{"services": map[string]any{svc: map[string]any{"cpu": c.CPU, "memory_mb": c.MemoryMB}}})
	code, out := s.asHook(ctx, autoSizeIdentity(a.Project), http.MethodPatch, "/api/apps/"+url.PathEscape(a.ID), a.ID, body,
		s.need(auth.Deployer, s.gate("app.patch", s.patchApp)))
	var v struct {
		Error string `json:"error"`
	}
	json.Unmarshal(out, &v)
	if code == http.StatusAccepted {
		return fmt.Errorf("held for an approval")
	}
	return errOf(code, v.Error)
}

// sizeWords: "memory 256 to 384 MB, CPU 500 to 250 MHz".
func sizeWords(c *app.SizeChange) string {
	var out []string
	if c.MemoryMB != c.FromMemoryMB {
		out = append(out, fmt.Sprintf("memory %d to %d MB", c.FromMemoryMB, c.MemoryMB))
	}
	if c.CPU != c.FromCPU {
		out = append(out, fmt.Sprintf("CPU %d to %d MHz", c.FromCPU, c.CPU))
	}
	return strings.Join(out, ", ")
}
