package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Deploy verification (app.Verify). Every deploy of an app with a
// verifying service records what it deployed (store.Verification). When
// the spec changed, beyond instance counts, a verification starts: once
// the deployment of exactly that job version is successful, a replica
// holding the record's lease requests each verifying service's path on
// every instance of that version, round after round, for the window. A
// service failing its rounds fails the deploy; with on_failure rollback
// the app record that the deploy before it deployed is put back and
// deployed (without a new verification), so the config and the running
// version agree again.

const (
	verifyLease   = 30 * time.Second
	verifyWaitMax = 30 * time.Minute // for the deployment to finish
	verifyTimeout = 5 * time.Second  // one request
)

// rollingBack: apps whose rollback deploy is running on this replica; their
// deploy does not start a verification.
var rollingBack sync.Map

// verifyClient does not follow redirects: a 3xx is the answer.
var verifyClient = &http.Client{Timeout: verifyTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

// noteDeploy records a deploy of a: called after its job was registered.
func (s *Server) noteDeploy(a *app.App) {
	if _, ok := rollingBack.Load(a.ID); ok {
		return
	}
	for range 3 {
		err := s.noteDeployOnce(a)
		if err == nil || errors.Is(err, errNoVerify) {
			return
		}
		slog.Info("verify: note deploy (retrying)", "app", a.ID, "err", err)
	}
}

var errNoVerify = errors.New("no verification")

func (s *Server) noteDeployOnce(a *app.App) error {
	rec, err := s.store.GetVerification(a.ID)
	if errors.Is(err, store.ErrNotFound) {
		rec = nil
	} else if err != nil {
		return err
	}
	if !a.Verifies() {
		if rec != nil && !rec.Active() {
			// Keeps no snapshot of an app that stopped verifying: a
			// later verification would roll back to a stale one.
			s.store.DeleteVerification(a.ID)
		}
		if rec != nil && rec.Active() {
			rec.Status, rec.Reason, rec.Finished = "superseded", "verification removed from the app", time.Now().UTC()
			rec.Previous, rec.Deployed = nil, nil
			return s.store.PutVerification(rec)
		}
		return errNoVerify
	}
	version := s.jobVersion(a.ID)
	snap, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if rec == nil {
		rec = &store.Verification{App: a.ID}
	} else if rec.Version == version {
		return nil // nothing new was registered
	}
	prev := rec.Deployed
	rec.Project, rec.Deployed = a.Project, snap
	if prev != nil && sameSpec(prev, snap) {
		// Counts only (scaling, schedules, sleep): a running verification
		// follows the new version.
		if rec.Active() {
			rec.Version = version
		}
		return s.store.PutVerification(rec)
	}
	now := time.Now().UTC()
	rec.Previous, rec.Version, rec.Status, rec.Reason = prev, version, "waiting", ""
	rec.Started, rec.Since, rec.Finished, rec.RolledBackTo = now, time.Time{}, time.Time{}, 0
	rec.Services = nil
	for _, sv := range a.Services {
		if sv.Verify != nil {
			rec.Services = append(rec.Services, store.VerifyService{Name: sv.Name})
		}
	}
	if err := s.store.PutVerification(rec); err != nil {
		return err
	}
	slog.Info("verify: waiting for the deployment", "app", a.ID, "version", version)
	return nil
}

// sameSpec: two app records that differ at most in instance counts and
// state the control plane keeps (schedules, sleep, release).
func sameSpec(x, y json.RawMessage) bool {
	norm := func(raw json.RawMessage) string {
		var a app.App
		if json.Unmarshal(raw, &a) != nil {
			return string(raw)
		}
		for i := range a.Services {
			a.Services[i].Count = 0
		}
		a.Scheduled, a.Sleeping, a.Slept, a.Released, a.FirstVersion, a.Tracing, a.Profiling = nil, nil, nil, "", false, false, ""
		a.Paused, a.PausedCounts, a.Resumed = nil, nil, nil
		b, _ := json.Marshal(a)
		return string(b)
	}
	return norm(x) == norm(y)
}

// Verifications drives the active verifications.
func (s *Server) Verifications(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("verify", func() { s.verifyOnce(ctx) })
		}
	}
}

func (s *Server) verifyOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListVerifications()
	if err != nil {
		slog.Warn("verify: list", "err", err)
		return
	}
	now := time.Now().UTC()
	for _, n := range names {
		rec, err := s.store.GetVerification(n)
		if err != nil || !rec.Active() || (rec.Owner != replicaID && now.Before(rec.LeaseUntil)) {
			continue
		}
		rec.Owner, rec.LeaseUntil = replicaID, now.Add(verifyLease)
		if err := s.store.PutVerification(rec); err != nil {
			continue // another replica took it, or a deploy changed it
		}
		s.stepVerify(ctx, rec)
		rec.LeaseUntil = time.Time{}
		if err := s.store.PutVerification(rec); err != nil {
			slog.Info("verify: state not written (changed meanwhile)", "app", n, "err", err)
		}
	}
}

// stepVerify advances one verification; safe to repeat.
func (s *Server) stepVerify(ctx context.Context, rec *store.Verification) {
	now := time.Now().UTC()
	finish := func(status, reason string) {
		rec.Status, rec.Reason, rec.Finished = status, reason, now
		slog.Info("verify: "+status, "app", rec.App, "version", rec.Version, "reason", reason)
	}
	a, err := s.store.Get(rec.App)
	if errors.Is(err, store.ErrNotFound) {
		finish("superseded", "the app was deleted")
		return
	} else if err != nil {
		return
	}
	deps, _, err := s.nomad.Jobs().Deployments(rec.App, false, nil)
	if err != nil {
		return
	}
	var ours *api.Deployment
	for _, d := range deps {
		if d.JobVersion == rec.Version {
			ours = d
		}
	}
	current := s.jobVersion(rec.App)
	switch {
	case ours != nil && (ours.Status == "failed" || ours.Status == "cancelled"):
		finish("skipped", "the deployment "+ours.Status+": "+ours.StatusDescription)
		return
	case current > rec.Version:
		finish("superseded", fmt.Sprintf("version %d was deployed meanwhile", current))
		return
	}
	if rec.Status == "waiting" {
		switch {
		case ours != nil && ours.Status == "successful":
			rec.Status, rec.Since = "verifying", now
			slog.Info("verify: deployment healthy, checking", "app", rec.App, "version", rec.Version)
		case now.Sub(rec.Started) > verifyWaitMax:
			finish("skipped", "the deployment did not finish in time")
			return
		default:
			return
		}
	}

	window := time.Duration(0)
	for i := range rec.Services {
		vs := &rec.Services[i]
		sv := a.Service(vs.Name)
		if sv == nil || sv.Verify == nil {
			continue
		}
		v := sv.Verify
		window = max(window, v.Window())
		if !vs.At.IsZero() && now.Sub(vs.At) < v.Interval()-time.Second/2 {
			continue
		}
		if now.Sub(rec.Since) > v.Window() && vs.Rounds > 0 {
			continue // this service's window is over
		}
		n, err := s.verifyRound(ctx, a, sv, rec.Version)
		vs.Rounds, vs.At, vs.Instances = vs.Rounds+1, now, n
		if err != nil {
			vs.Failed, vs.FailedAll, vs.LastOK, vs.Last = vs.Failed+1, vs.FailedAll+1, false, err.Error()
		} else {
			vs.Failed, vs.LastOK, vs.Last = 0, true, fmt.Sprintf("%d instances passed", n)
		}
		if vs.Failed >= v.MaxFailures() {
			reason := fmt.Sprintf("service %s failed %d rounds in a row: %s", vs.Name, vs.Failed, vs.Last)
			if !v.RollsBack() {
				finish("failed", reason)
				return
			}
			s.verifyRollback(rec, reason)
			return
		}
	}
	if now.Sub(rec.Since) >= window {
		for _, vs := range rec.Services {
			if vs.Rounds == 0 || !vs.LastOK {
				return // one more round
			}
		}
		finish("passed", fmt.Sprintf("checked for %s", window.Round(time.Second)))
	}
}

// verifyRound checks every running instance of sv in job version
// version: how many were checked, or the first failure.
func (s *Server) verifyRound(ctx context.Context, a *app.App, sv *app.Service, version uint64) (int, error) {
	stubs, _, err := s.nomad.Jobs().Allocations(a.ID, false, nil)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, st := range stubs {
		if st.TaskGroup != sv.Name || st.ClientStatus != "running" || st.JobVersion != version {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(st.ID, nil)
		if err != nil {
			return n, err
		}
		addr := portAddr(al, "http")
		if addr == "" {
			continue
		}
		if err := verifyRequest(ctx, addr, sv); err != nil {
			return n, fmt.Errorf("instance %s: %w", st.ID[:8], err)
		}
		n++
	}
	if n == 0 {
		return 0, errors.New("no running instance of this version")
	}
	return n, nil
}

// verifyRequest requests the check's path from one instance the way the
// edge would: the service's first domain as Host, https as the
// forwarded protocol.
func verifyRequest(ctx context.Context, addr string, sv *app.Service) error {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+sv.Verify.Path, nil)
	if err != nil {
		return err
	}
	if len(sv.Domains) > 0 {
		req.Host = sv.Domains[0]
	}
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("User-Agent", "flotila-verify")
	resp, err := verifyClient.Do(req)
	if err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "Get \"http://"+addr+sv.Verify.Path+"\": "))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return sv.Verify.Accepts(resp.StatusCode, bytes.ToValidUTF8(body, nil))
}

// verifyRollback puts back the app record the previous deploy deployed
// and deploys it.
func (s *Server) verifyRollback(rec *store.Verification, reason string) {
	now := time.Now().UTC()
	rec.Status, rec.Reason, rec.Finished = "failed", reason, now
	if rec.Previous == nil {
		rec.Reason += "; nothing to roll back to (the first verified deploy)"
		return
	}
	var prev app.App
	if err := json.Unmarshal(rec.Previous, &prev); err != nil {
		rec.Reason += "; rollback: " + err.Error()
		return
	}
	cur, err := s.store.Get(rec.App)
	if err != nil {
		rec.Reason += "; rollback: " + err.Error()
		return
	}
	// State the control plane keeps stays as it is now.
	prev.Scheduled, prev.Sleeping, prev.Slept, prev.Released = cur.Scheduled, cur.Sleeping, cur.Slept, cur.Released
	prev.Paused, prev.PausedCounts, prev.Resumed = cur.Paused, cur.PausedCounts, cur.Resumed
	rollingBack.Store(rec.App, true)
	defer rollingBack.Delete(rec.App)
	if err := s.store.Put(&prev); err != nil {
		rec.Reason += "; rollback: " + err.Error()
		return
	}
	if err := s.syncPullAuth(&prev, cur); err != nil {
		slog.Warn("verify: rollback pull auth", "app", rec.App, "err", err)
	}
	if _, err := s.deployApp(&prev); err != nil {
		rec.Reason += "; rollback deploy: " + err.Error()
		return
	}
	if err := s.registerCron(&prev); err != nil {
		slog.Warn("verify: rollback cron", "app", rec.App, "err", err)
	}
	rec.Status, rec.RolledBackTo = "rolled_back", s.jobVersion(rec.App)
	rec.Deployed, rec.Previous = rec.Previous, nil
	slog.Warn("verify: rolled back", "app", rec.App, "from", rec.Version, "to", rec.RolledBackTo, "reason", reason)
}

// verifyView is a verification without the snapshots (they hold env
// values) and the lease.
func verifyView(rec *store.Verification) *store.Verification {
	v := *rec
	v.Previous, v.Deployed, v.Owner, v.LeaseUntil = nil, nil, "", time.Time{}
	return &v
}

// getVerification: GET /api/apps/{name}/verification.
func (s *Server) getVerification(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	rec, err := s.store.GetVerification(a.ID)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no verification: no service of this app has verify, or it was not deployed since"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, verifyView(rec))
}

// verifyEvents are the verifications that finished since from: failures
// as deploy_failed, passes as deploy_verified.
func (s *Server) verifyEvents(from time.Time) []event {
	names, err := s.store.ListVerifications()
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range names {
		rec, err := s.store.GetVerification(n)
		if err != nil || rec.Finished.Before(from) {
			continue
		}
		e := event{Key: fmt.Sprintf("verify/%s/%d", rec.App, rec.Version), Name: rec.App, Project: rec.Project, Time: rec.Finished, version: rec.Version, versioned: true}
		switch rec.Status {
		case "passed":
			e.Event, e.Detail = "deploy_verified", fmt.Sprintf("version %d passed its checks (%s)", rec.Version, rec.Reason)
		case "failed":
			e.Event, e.Detail = "deploy_failed", fmt.Sprintf("version %d failed its checks: %s", rec.Version, rec.Reason)
		case "rolled_back":
			e.Event, e.Detail = "deploy_failed", fmt.Sprintf("version %d failed its checks and was rolled back (version %d): %s", rec.Version, rec.RolledBackTo, rec.Reason)
		default:
			continue
		}
		out = append(out, e)
	}
	return out
}

// verifyState is the verification of an app's job version: an empty
// status when it has none (nothing to wait for).
func (s *Server) verifyState(id string, version uint64) store.Verification {
	rec, err := s.store.GetVerification(id)
	if err != nil || rec.Version != version {
		return store.Verification{}
	}
	return *rec
}
