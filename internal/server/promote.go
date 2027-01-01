package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Comparing environments and promoting apps between them. Apps and
// databases are matched by name. The comparison flattens each record
// like the deploy diff (deploys.go) with env values hashed, so it says
// which env keys differ, never what they hold. A promotion is a PATCH of
// the target app as the caller, through the same gate as any PATCH, so
// approvals, freezes, policies and signatures apply to it.

// compareVolatile: record fields that are state, not configuration, or
// that only make sense in one environment (the image is compared apart).
var compareVolatile = []string{"image", "signature", "sleeping", "woken", "slept", "scheduled", "filling", "volume_move", "repo_config", "restarted", "paused", "paused_counts", "resumed"}

// dbCompareVolatile: database fields set by the platform.
var dbCompareVolatile = []string{"id", "name", "project", "environment", "origin", "upgrade", "primary", "failovers", "member_port"}

// envChange is one setting that differs between two environments. Kind:
// only_from (the target lacks it), only_to (only the target has it) or
// different. Env keys never carry values.
type envChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// appSide is an app as one environment has it.
type appSide struct {
	ID     string `json:"id"`
	Image  string `json:"image,omitempty"`
	Commit string `json:"commit,omitempty"` // git apps: the commit the image was built from
	Ref    string `json:"ref,omitempty"`    // git apps: the branch or tag it builds
}

type appCompare struct {
	Name   string `json:"name"`
	Status string `json:"status"` // same | different | only_from | only_to
	// Image: same or different (both sides); git apps built from the same
	// commit run the same code, so their images count as the same.
	Image   string      `json:"image,omitempty"`
	From    *appSide    `json:"from,omitempty"`
	To      *appSide    `json:"to,omitempty"`
	Changes []envChange `json:"changes,omitempty"`
}

type dbSide struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version string `json:"version,omitempty"`
}

type dbCompare struct {
	Name    string      `json:"name"`
	Status  string      `json:"status"`
	From    *dbSide     `json:"from,omitempty"`
	To      *dbSide     `json:"to,omitempty"`
	Changes []envChange `json:"changes,omitempty"`
}

// envCompare is GET /api/projects/{project}/compare.
type envCompare struct {
	Project   string         `json:"project"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Apps      []appCompare   `json:"apps"`
	Databases []dbCompare    `json:"addons"`
	Summary   map[string]int `json:"summary"` // apps by status
}

// compareSpec flattens an app for the comparison: env values hashed (and
// never returned), linked databases by name, platform state left out.
func compareSpec(a *app.App) map[string]string {
	var m map[string]any
	json.Unmarshal(deploySpec(a), &m)
	for _, k := range compareVolatile {
		delete(m, k)
	}
	if b, ok := m["backup"].(map[string]any); ok {
		delete(b, "source") // a DSN: compared by hash, like env
		if src := backupSource(a); src != "" {
			b["source_hash"] = src
		}
	}
	if links, ok := m["addons"].([]any); ok {
		for _, l := range links {
			if lm, ok := l.(map[string]any); ok {
				if id, ok := lm["addon"].(string); ok {
					_, _, lm["addon"] = splitID(id)
				}
			}
		}
	}
	out := map[string]string{}
	flatten("", m, out)
	return out
}

func backupSource(a *app.App) string {
	if a.Backup == nil || a.Backup.Source == "" {
		return ""
	}
	return valueHash(a.Backup.Source)
}

func dbCompareSpec(d *app.Database) map[string]string {
	b, _ := json.Marshal(d)
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range dbCompareVolatile {
		delete(m, k)
	}
	out := map[string]string{}
	flatten("", m, out)
	return out
}

// itemOf is the list item a flattened path belongs to: services[web]
// for services[web].cpu ("" for a top-level setting).
func itemOf(path string) string {
	if i := strings.Index(path, "]"); i > 0 && strings.Contains(path[:i], "[") {
		return path[:i+1]
	}
	return ""
}

// envChanges lists what differs between two flattened records. A list
// item (a service, a cron entry, a link) only one side has is one change.
func envChanges(from, to map[string]string) []envChange {
	items := func(f map[string]string) map[string]bool {
		out := map[string]bool{}
		for k := range f {
			if it := itemOf(k); it != "" {
				out[it] = true
			}
		}
		return out
	}
	fi, ti := items(from), items(to)
	keys := map[string]bool{}
	for k := range from {
		keys[k] = true
	}
	for k := range to {
		keys[k] = true
	}
	out := []envChange{}
	seen := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if it := itemOf(k); it != "" && fi[it] != ti[it] {
			if !seen[it] {
				seen[it] = true
				kind := "only_from"
				if ti[it] {
					kind = "only_to"
				}
				out = append(out, envChange{Path: it, Kind: kind})
			}
			continue
		}
		f, inF := from[k]
		t, inT := to[k]
		c := envChange{Path: k}
		switch {
		case !inT:
			c.Kind, c.From = "only_from", clip(f)
		case !inF:
			c.Kind, c.To = "only_to", clip(t)
		case f != t:
			c.Kind, c.From, c.To = "different", clip(f), clip(t)
		default:
			continue
		}
		if strings.HasPrefix(k, "env.") || strings.Contains(k, "].env.") || strings.HasPrefix(k, "backup.source") { // values stay secret
			c.From, c.To = "", ""
		}
		out = append(out, c)
	}
	return out
}

// sameImage: the same image, or git apps' images built from one commit.
func sameImage(from, to *app.App, fromCommit, toCommit string) bool {
	if from.Image == to.Image {
		return true
	}
	return fromCommit != "" && fromCommit == toCommit
}

// compareEnvs compares two environments' apps and databases by name.
// commit gives a git app's image's commit ("" when unknown).
func compareEnvs(fromApps, toApps []*app.App, fromDBs, toDBs []*app.Database, commit func(*app.App) string) ([]appCompare, []dbCompare) {
	side := func(a *app.App) *appSide {
		s := &appSide{ID: a.ID, Image: a.Image}
		if a.Source != nil {
			s.Commit, s.Ref = commit(a), a.Source.Ref
		}
		return s
	}
	byName := func(list []*app.App) map[string]*app.App {
		m := map[string]*app.App{}
		for _, a := range list {
			m[a.Name] = a
		}
		return m
	}
	fa, ta := byName(fromApps), byName(toApps)
	names := slices.Sorted(maps.Keys(fa))
	for n := range ta {
		if fa[n] == nil {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	apps := []appCompare{}
	for _, n := range names {
		f, t := fa[n], ta[n]
		c := appCompare{Name: n}
		switch {
		case t == nil:
			c.Status, c.From = "only_from", side(f)
		case f == nil:
			c.Status, c.To = "only_to", side(t)
		default:
			c.From, c.To = side(f), side(t)
			c.Image = "different"
			if sameImage(f, t, c.From.Commit, c.To.Commit) {
				c.Image = "same"
			}
			c.Changes = envChanges(compareSpec(f), compareSpec(t))
			c.Status = "same"
			if c.Image != "same" || len(c.Changes) > 0 {
				c.Status = "different"
			}
		}
		apps = append(apps, c)
	}
	fd, td := map[string]*app.Database{}, map[string]*app.Database{}
	for _, d := range fromDBs {
		fd[d.Name] = d
	}
	for _, d := range toDBs {
		td[d.Name] = d
	}
	dnames := slices.Sorted(maps.Keys(fd))
	for n := range td {
		if fd[n] == nil {
			dnames = append(dnames, n)
		}
	}
	slices.Sort(dnames)
	dside := func(d *app.Database) *dbSide { return &dbSide{ID: d.ID, Kind: d.Kind, Version: d.Version} }
	dbs := []dbCompare{}
	for _, n := range dnames {
		f, t := fd[n], td[n]
		c := dbCompare{Name: n}
		switch {
		case t == nil:
			c.Status, c.From = "only_from", dside(f)
		case f == nil:
			c.Status, c.To = "only_to", dside(t)
		default:
			c.From, c.To = dside(f), dside(t)
			c.Changes = envChanges(dbCompareSpec(f), dbCompareSpec(t))
			c.Status = "same"
			if len(c.Changes) > 0 {
				c.Status = "different"
			}
		}
		dbs = append(dbs, c)
	}
	return apps, dbs
}

// envContents loads the apps and databases of one environment.
func (s *Server) envContents(project, env string) ([]*app.App, []*app.Database, error) {
	var apps []*app.App
	var dbs []*app.Database
	ids, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project && a.Environment == env {
			apps = append(apps, a)
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if d, err := s.store.GetDB(id); err == nil && d.Project == project && d.Environment == env {
			dbs = append(dbs, d)
		}
	}
	return apps, dbs, nil
}

// twoEnvs checks from and to: two different environments of p.
func twoEnvs(p *app.Project, from, to string) error {
	if from == "" || to == "" {
		return errors.New("from and to: two environments of the project")
	}
	if from == to {
		return errors.New("from and to are the same environment")
	}
	for _, e := range []string{from, to} {
		if !slices.Contains(p.Environments, e) {
			return fmt.Errorf("project %s has no environment %q", p.Name, e)
		}
	}
	return nil
}

func (s *Server) commitOf(a *app.App) string {
	if a.Source == nil || a.Image == "" {
		return ""
	}
	return s.store.ImageCommit(a.ID, a.Image)
}

// autoNames puts "auto" in place of what every environment has its own of:
// the generated names under the apps domain ad and the edge ports, so two
// environments that differ only in them compare as the same.
func autoNames(a *app.App, ad string) {
	for i := range a.Services {
		sv := &a.Services[i]
		label := app.AppsDomainLabel(a.Project, a.Environment, a.Name, sv.Name)
		for j, d := range sv.Domains {
			if ad != "" && (d == label+"."+ad || d == app.AppsDomainAlt(label, a.ID, sv.Name)+"."+ad) {
				sv.Domains[j] = app.AutoDomain
			}
		}
		for _, sl := range sv.EdgePortSlots() {
			if sl.Port.Set() {
				*sl.Port = app.AutoPort
			}
		}
	}
}

// compareEnvironments: GET /api/projects/{project}/compare?from=&to=
func (s *Server) compareEnvironments(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if err := twoEnvs(p, from, to); err != nil {
		httpErr(w, 422, err)
		return
	}
	fa, fd, err := s.envContents(p.Name, from)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ta, td, err := s.envContents(p.Name, to)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ad := s.appsDomain()
	for _, a := range slices.Concat(fa, ta) {
		autoNames(a, ad)
	}
	apps, dbs := compareEnvs(fa, ta, fd, td, s.commitOf)
	sum := map[string]int{"same": 0, "different": 0, "only_from": 0, "only_to": 0}
	for _, a := range apps {
		sum[a.Status]++
	}
	writeJSON(w, envCompare{Project: p.Name, From: from, To: to, Apps: apps, Databases: dbs, Summary: sum})
}

// promoteBody is POST /api/projects/{project}/promote.
type promoteBody struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Apps by name; none: every app both environments have.
	Apps []string `json:"apps,omitempty"`
	// Image (default true): the source's image. Resources: each service
	// both sides have gets the source's cpu and memory_mb.
	Image     *bool `json:"image,omitempty"`
	Resources bool  `json:"resources,omitempty"`
	// Env: "" (none), "keys" (keys the target lacks, with empty values) or
	// "values" (those keys with the source's values).
	Env    string `json:"env,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// promoteResult is what happened to one app.
type promoteResult struct {
	App    string `json:"app"`
	ID     string `json:"id,omitempty"`
	Status string `json:"status"` // promoted | pending approval | unchanged | skipped | failed | planned (dry run)
	// What the promotion changes (env keys only, never values).
	Image    *imageChange `json:"image,omitempty"`
	Services []string     `json:"services,omitempty"` // resources copied
	EnvKeys  []string     `json:"env_keys,omitempty"` // keys added
	Approval string       `json:"approval,omitempty"`
	Error    string       `json:"error,omitempty"`
}

type imageChange struct {
	From       string `json:"from"`
	To         string `json:"to"`
	FromCommit string `json:"from_commit,omitempty"` // the target's current one
	ToCommit   string `json:"to_commit,omitempty"`
}

// promotePatch is the PATCH that brings dst what the body asks for from
// src, and what it changes (for the answer).
func promotePatch(src, dst *app.App, b promoteBody, srcCommit, dstCommit string) (map[string]any, promoteResult) {
	res := promoteResult{App: dst.Name, ID: dst.ID}
	patch := map[string]any{}
	if (b.Image == nil || *b.Image) && src.Image != "" && !sameImage(src, dst, srcCommit, dstCommit) {
		patch["image"] = src.Image
		res.Image = &imageChange{From: dst.Image, To: src.Image, FromCommit: dstCommit, ToCommit: srcCommit}
	}
	if b.Resources {
		svcs := map[string]any{}
		for _, ds := range dst.Services {
			ss := src.Service(ds.Name)
			if ss == nil || ds.AutoSize != nil || (ss.CPU == ds.CPU && ss.MemoryMB == ds.MemoryMB && ss.MemoryMaxMB == ds.MemoryMaxMB) {
				continue
			}
			svcs[ds.Name] = map[string]any{"cpu": ss.CPU, "memory_mb": ss.MemoryMB, "memory_max_mb": ss.MemoryMaxMB}
			res.Services = append(res.Services, ds.Name)
		}
		if len(svcs) > 0 {
			patch["services"] = svcs
			slices.Sort(res.Services)
		}
	}
	if b.Env == "keys" || b.Env == "values" {
		env := map[string]any{}
		linked := map[string]bool{} // the target's database links set these
		for _, l := range dst.Databases {
			linked[l.Env] = true
			for _, n := range l.EnvParts {
				linked[n] = true
			}
		}
		for k, v := range src.Env {
			if _, ok := dst.Env[k]; ok || linked[k] {
				continue
			}
			if b.Env == "keys" {
				v = ""
			}
			env[k] = v
			res.EnvKeys = append(res.EnvKeys, k)
		}
		if len(env) > 0 {
			patch["env"] = env
		}
		// A service's own env: keys of services both sides have, as
		// "<service>:<KEY>" in the answer.
		for _, ds := range dst.Services {
			ss := src.Service(ds.Name)
			if ss == nil {
				continue
			}
			senv := map[string]any{}
			for k, v := range ss.Env {
				if _, ok := ds.Env[k]; ok || linked[k] {
					continue
				}
				if b.Env == "keys" {
					v = ""
				}
				senv[k] = v
				res.EnvKeys = append(res.EnvKeys, app.ServiceEnvKey(ds.Name, k))
			}
			if len(senv) == 0 {
				continue
			}
			svcs, _ := patch["services"].(map[string]any)
			if svcs == nil {
				svcs = map[string]any{}
				patch["services"] = svcs
			}
			sp, _ := svcs[ds.Name].(map[string]any)
			if sp == nil {
				sp = map[string]any{}
				svcs[ds.Name] = sp
			}
			sp["env"] = senv
		}
		slices.Sort(res.EnvKeys)
	}
	return patch, res
}

// promoteApps: POST /api/projects/{project}/promote[?override_freeze=true].
// Each app is a PATCH of the target as the caller (gated: a protected
// environment holds it as an approval, a freeze refuses it).
func (s *Server) promoteApps(w http.ResponseWriter, r *http.Request) {
	var b promoteBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	if err := twoEnvs(p, b.From, b.To); err != nil {
		httpErr(w, 422, err)
		return
	}
	if b.Env != "" && b.Env != "keys" && b.Env != "values" {
		httpErr(w, 422, errors.New(`env: "keys" or "values"`))
		return
	}
	fa, _, err := s.envContents(p.Name, b.From)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	ta, _, err := s.envContents(p.Name, b.To)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	src, dst := map[string]*app.App{}, map[string]*app.App{}
	for _, a := range fa {
		src[a.Name] = a
	}
	for _, a := range ta {
		dst[a.Name] = a
	}
	names := b.Apps
	if len(names) == 0 {
		names = slices.Sorted(maps.Keys(src))
	}
	for _, n := range names {
		if src[n] == nil {
			httpErr(w, 422, fmt.Errorf("no app %q in %s", n, b.From))
			return
		}
	}
	q := url.Values{}
	if r.URL.Query().Get("override_freeze") == "true" { // admins, through a deploy freeze (audited)
		q.Set("override_freeze", "true")
	}
	out := []promoteResult{}
	for _, n := range names {
		sa, da := src[n], dst[n]
		if da == nil {
			out = append(out, promoteResult{App: n, Status: "skipped", Error: fmt.Sprintf("no app %s in %s (copy the environment, or create it)", n, b.To)})
			continue
		}
		sc, dc := s.commitOf(sa), s.commitOf(da)
		patch, res := promotePatch(sa, da, b, sc, dc)
		switch {
		case len(patch) == 0:
			res.Status = "unchanged"
		case b.DryRun:
			res.Status = "planned"
		default:
			qq := url.Values{}
			maps.Copy(qq, q)
			if _, ok := patch["image"]; ok {
				qq.Set("promote_from", sa.ID) // a git app takes the image (putApp)
				if sc != "" && da.Source != nil {
					s.store.NoteImageCommit(da.ID, sa.Image, sc, time.Now().UTC())
				}
			}
			var held *store.Approval
			e := s.internal(r, http.MethodPatch, s.gated("app.patch", s.patchApp, &held), "/api/apps/", da.ID, qq.Encode(), patch)
			switch {
			case e != "":
				res.Status, res.Error = "failed", e
			case held != nil:
				res.Status, res.Approval = "pending approval", held.ID
			default:
				res.Status = "promoted"
			}
			slog.Info("promote", "project", p.Name, "from", sa.ID, "to", da.ID, "status", res.Status, "by", who(r).Name)
		}
		out = append(out, res)
	}
	writeJSON(w, map[string]any{"project": p.Name, "from": b.From, "to": b.To, "dry_run": b.DryRun, "results": out})
}

// imageRepo is an image without its tag or digest.
func imageRepo(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	return image
}

// promotedImage: a git app's image is the platform's (its builds), except
// in a promotion (?promote_from=<app ID>): then it may take an image of
// the source app's repository, from an app of the same project. ok=false
// keeps the stored image.
func (s *Server) promotedImage(r *http.Request, a, old *app.App) (bool, error) {
	from := r.URL.Query().Get("promote_from")
	if from == "" || a.Image == "" || a.Image == old.Image {
		return false, nil
	}
	src, err := s.store.Get(from)
	if err != nil {
		return false, fmt.Errorf("promote_from %s: %w", from, err)
	}
	if src.Project != old.Project || src.ID == old.ID {
		return false, fmt.Errorf("promote_from %s: an app of project %s in another environment", from, old.Project)
	}
	if src.Image == "" || imageRepo(src.Image) != imageRepo(a.Image) {
		return false, fmt.Errorf("promote_from %s: the image %s is not one of that app's", from, a.Image)
	}
	return true, nil
}
