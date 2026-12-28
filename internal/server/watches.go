package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/store"
)

// Image watches: every_minutes, list the tags of the images of the selected
// apps and, by policy, report the newest allowed tag or start a rollout to
// it. A rollout a watch started that failed is not retried for that tag.

func (s *Server) registryClient() *registry.Client {
	c := &registry.Client{Auth: s.registryAuth, Current: s.currentImage}
	if o := s.buildOpts(); o.Insecure && o.Registry != "" {
		host, _, _ := strings.Cut(o.Registry, "/")
		c.Insecure = []string{host}
	}
	return c
}

func (s *Server) listWatches(w http.ResponseWriter, r *http.Request) {
	ws, err := s.store.ListWatches()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.Watch{}
	for _, wt := range ws {
		if seesWatch(who(r), wt) {
			out = append(out, watchView(wt))
		}
	}
	writeJSON(w, out)
}

func seesWatch(id identity, wt *store.Watch) bool {
	if id.everywhere() {
		return true
	}
	return wt.Selector.Project != "" && id.sees(wt.Selector.Project)
}

func watchView(wt *store.Watch) *store.Watch {
	v := *wt
	v.Owner, v.LeaseUntil = "", time.Time{}
	return &v
}

func (s *Server) loadWatch(w http.ResponseWriter, r *http.Request) *store.Watch {
	wt, err := s.store.GetWatch(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !seesWatch(who(r), wt)) {
		httpErr(w, 404, store.ErrNotFound)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	return wt
}

func (s *Server) getWatch(w http.ResponseWriter, r *http.Request) {
	if wt := s.loadWatch(w, r); wt != nil {
		writeJSON(w, watchView(wt))
	}
}

// putWatch creates or changes a watch; its results are kept.
func (s *Server) putWatch(w http.ResponseWriter, r *http.Request) {
	var b store.Watch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := r.PathValue("name")
	if err := app.ValidSegment("watch", name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if len(b.Selector.Labels) == 0 {
		httpErr(w, 422, errors.New("selector.labels: at least one label"))
		return
	}
	if err := app.ValidLabels(b.Selector.Labels); err != nil {
		httpErr(w, 422, err)
		return
	}
	id := who(r)
	if !id.everywhere() && (b.Selector.Project == "" || !id.sees(b.Selector.Project)) {
		httpErr(w, 422, errors.New("selector.project: one of your projects"))
		return
	}
	if b.Policy == "" {
		b.Policy = registry.Minor
	}
	if b.Action == "" {
		b.Action = "notify"
	}
	if b.Every == 0 {
		b.Every = 360
	}
	switch {
	case !slices.Contains([]string{registry.Patch, registry.Minor, registry.Major}, b.Policy):
		httpErr(w, 422, errors.New("policy: patch, minor or major"))
		return
	case b.Action != "notify" && b.Action != "rollout":
		httpErr(w, 422, errors.New("action: notify or rollout"))
		return
	case b.Every < 15 || b.Every > 7*24*60:
		httpErr(w, 422, errors.New("every_minutes: 15 to 10080"))
		return
	}
	b.Selector.Apps = nil
	for range 5 {
		old, err := s.store.GetWatch(name)
		switch {
		case err == nil:
			if !seesWatch(id, old) {
				httpErr(w, 404, store.ErrNotFound)
				return
			}
			b.Index, b.LastCheck, b.LastError, b.Apps = old.Index, old.LastCheck, old.LastError, old.Apps
		case errors.Is(err, store.ErrNotFound):
			b.Index = 0
		default:
			httpErr(w, 500, err)
			return
		}
		b.Name, b.CreatedBy, b.Projects = name, id.Name, id.projectsAllowing(auth.Deployer)
		if err := s.store.PutWatch(&b); err == nil {
			writeJSON(w, watchView(&b))
			return
		}
	}
	httpErr(w, 409, errors.New("watch keeps changing; try again"))
}

func (s *Server) deleteWatch(w http.ResponseWriter, r *http.Request) {
	if wt := s.loadWatch(w, r); wt != nil {
		if err := s.store.DeleteWatch(wt.Name); err != nil {
			httpErr(w, 500, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// checkWatch: POST /api/watches/{name}/check[?dry_run=true][&retry=true]
// checks now. A dry run reports what the watch would do and changes
// nothing; retry tries tags again whose rollout failed or was aborted.
func (s *Server) checkWatch(w http.ResponseWriter, r *http.Request) {
	wt := s.loadWatch(w, r)
	if wt == nil {
		return
	}
	dry := r.URL.Query().Get("dry_run") == "true"
	if id := who(r); !dry && !id.Role.Allows(auth.Deployer) && (wt.Selector.Project == "" || !id.roleIn(wt.Selector.Project).Allows(auth.Deployer)) {
		httpErr(w, 403, errors.New("checking with action needs the deployer role (dry_run=true does not)"))
		return
	}
	s.runWatch(r.Context(), wt, !dry, r.URL.Query().Get("retry") == "true")
	if !dry {
		wt.Owner, wt.LeaseUntil = "", time.Time{}
		if err := s.store.PutWatch(wt); err != nil {
			slog.Info("watch: result not stored (changed meanwhile)", "watch", wt.Name, "err", err)
		}
	}
	writeJSON(w, watchView(wt))
}

// Watches runs on every replica; a lease in the record lets one replica
// at a time check a watch.
func (s *Server) Watches(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("watches", func() { s.watchesOnce(ctx) })
		}
	}
}

func (s *Server) watchesOnce(ctx context.Context) {
	if s.writable() != nil {
		return
	}
	ws, err := s.store.ListWatches()
	if err != nil {
		slog.Warn("watches: list", "err", err)
		return
	}
	now := time.Now().UTC()
	for _, wt := range ws {
		due := wt.LastCheck.Add(time.Duration(wt.Every) * time.Minute)
		if now.Before(due) || (wt.Owner != replicaID && now.Before(wt.LeaseUntil)) {
			continue
		}
		wt.Owner, wt.LeaseUntil = replicaID, now.Add(5*time.Minute)
		if err := s.store.PutWatch(wt); err != nil {
			continue // another replica took it
		}
		s.runWatch(ctx, wt, true, false)
		wt.LeaseUntil = time.Time{}
		if err := s.store.PutWatch(wt); err != nil {
			slog.Info("watch: result not stored (changed meanwhile)", "watch", wt.Name, "err", err)
		}
	}
}

// runWatch checks the watch's apps and, if act, starts rollouts. It fills
// wt.Apps, LastCheck and LastError.
func (s *Server) runWatch(ctx context.Context, wt *store.Watch, act, retry bool) {
	id := worker("watch:"+wt.Name+" ("+wt.CreatedBy+")", "watch", wt.Projects)
	prev := map[string]store.WatchApp{}
	for _, a := range wt.Apps {
		if retry && a.Status == "failed" {
			a.Rollout = ""
		}
		prev[a.ID] = a
	}
	now := time.Now().UTC()
	wt.LastCheck, wt.LastError, wt.Apps = now, "", nil

	ids, err := s.store.List()
	if err != nil {
		wt.LastError = err.Error()
		return
	}
	busy, _ := s.appsInRollouts()
	tagsOf := map[string][]string{}
	tagErr := map[string]error{}
	rc := s.registryClient()
	groups := map[string][]string{} // new image → app IDs to roll
	var errs []string
	for _, aid := range ids {
		a, err := s.store.Get(aid)
		if err != nil || !a.Matches(wt.Selector.Labels) || !id.sees(a.Project) ||
			(wt.Selector.Project != "" && a.Project != wt.Selector.Project) ||
			(wt.Selector.Environment != "" && a.Environment != wt.Selector.Environment) {
			continue
		}
		res := store.WatchApp{ID: a.ID, Image: a.Image, Status: "current"}
		ref := registry.Parse(a.Image)
		switch {
		case a.Source != nil:
			res.Status, res.Detail = "skipped", "built from git"
		case ref.Tag == "":
			res.Status, res.Detail = "skipped", "no tag (latest or digest): pin a version to watch it"
		}
		if res.Status == "skipped" {
			wt.Apps = append(wt.Apps, res)
			continue
		}
		if _, ok := tagsOf[ref.Name]; !ok && tagErr[ref.Name] == nil {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			tags, err := rc.Tags(cctx, a.Image)
			cancel()
			if err != nil {
				tagErr[ref.Name] = err
				errs = append(errs, err.Error())
			} else {
				tagsOf[ref.Name] = tags
			}
		}
		if err := tagErr[ref.Name]; err != nil {
			res.Status, res.Detail = "skipped", err.Error()
			wt.Apps = append(wt.Apps, res)
			continue
		}
		if _, ok := registry.ParseVersion(ref.Tag); !ok {
			res.Status, res.Detail = "skipped", "tag "+ref.Tag+" is not a version"
			wt.Apps = append(wt.Apps, res)
			continue
		}
		newest := registry.Newest(ref.Tag, tagsOf[ref.Name], wt.Policy)
		if newest == "" {
			wt.Apps = append(wt.Apps, res)
			continue
		}
		res.Newest, res.Status, res.Found = newest, "update", now
		p := prev[a.ID]
		if p.Newest == newest && !p.Found.IsZero() {
			res.Found = p.Found
		}
		target := ref.Name + ":" + newest
		if p.Newest == newest && p.Rollout != "" {
			// The rollout to this tag: still running, or failed (not retried).
			res.Rollout = p.Rollout
			if ro, err := s.store.GetRollout(p.Rollout); err == nil {
				switch {
				case !ro.Done():
					res.Status, res.Detail = "rollout", "rollout "+ro.ID+" is "+ro.Status
				case ro.Status == "failed" || ro.Status == "aborted":
					res.Status, res.Detail = "failed", "rollout "+ro.ID+" "+ro.Status+"; not retried for "+newest+" (check with retry=true to try again)"
				}
			}
		}
		if res.Status == "update" && wt.Action == "rollout" {
			if rid, ok := busy[a.ID]; ok {
				res.Detail = "waits: in rollout " + rid
			} else if msg := s.lockedFor(a.Project); msg != "" {
				res.Detail = "rollout " + msg
			} else if act {
				groups[target] = append(groups[target], a.ID)
			} else {
				res.Detail = "would roll out"
			}
		}
		wt.Apps = append(wt.Apps, res)
	}

	targets := make([]string, 0, len(groups))
	for t := range groups {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	for _, image := range targets {
		appIDs := groups[image]
		ro, _, _, err := s.newRollout(id, rolloutBody{
			Selector:  store.Selector{Labels: wt.Selector.Labels, Project: wt.Selector.Project, Environment: wt.Selector.Environment, Apps: appIDs},
			Patch:     map[string]any{"image": image},
			BatchSize: wt.Rollout.BatchSize, FirstBatch: wt.Rollout.FirstBatch, Wait: wt.Rollout.Wait, Backup: wt.Rollout.Backup,
		})
		for i := range wt.Apps {
			if !slices.Contains(appIDs, wt.Apps[i].ID) {
				continue
			}
			if err != nil {
				wt.Apps[i].Detail = "rollout not started: " + err.Error()
			} else {
				wt.Apps[i].Status, wt.Apps[i].Rollout, wt.Apps[i].Detail = "rollout", ro.ID, "rollout "+ro.ID+" started"
			}
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("rollout to %s: %v", image, err))
		} else {
			slog.Info("watch started rollout", "watch", wt.Name, "rollout", ro.ID, "image", image, "apps", len(appIDs))
		}
	}
	wt.LastError = strings.Join(errs, "; ")
}
