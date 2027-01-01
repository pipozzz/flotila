package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/store"
)

// Deploy diff: every deploy of an app is recorded (store.Deploy: the
// image, the build's commit, the record with env values hashed), so the
// API can say what changed between two deploys: the settings, value by
// value (env values only as changed), and for git builds the commits in
// between, from the repository's connection.

// deployVolatile are record fields that are not configuration.
var deployVolatile = []string{"id", "name", "project", "environment", "build", "released", "restoring", "volume_move"}

// deploySpec is the app as deployed, env values replaced by hashes.
func deploySpec(a *app.App) json.RawMessage {
	b, _ := json.Marshal(a)
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range deployVolatile {
		delete(m, k)
	}
	if src, ok := m["source"].(map[string]any); ok {
		delete(src, "token")
	}
	if env, ok := m["env"].(map[string]any); ok {
		for k, v := range env {
			env[k] = valueHash(fmt.Sprint(v))
		}
	}
	// Config files by their content's hash: secret ones must not be
	// kept, and the others would fill the record.
	svcs, _ := m["services"].([]any)
	for _, sv := range svcs {
		sm, _ := sv.(map[string]any)
		if env, ok := sm["env"].(map[string]any); ok { // the service's env
			for k, v := range env {
				env[k] = valueHash(fmt.Sprint(v))
			}
		}
		files, _ := sm["files"].([]any)
		for _, f := range files {
			if fm, ok := f.(map[string]any); ok {
				content, _ := fm["content"].(string)
				fm["content_sha256"] = app.ContentHash(content)
				delete(fm, "content")
			}
		}
	}
	out, _ := json.Marshal(m)
	return out
}

// valueHash is how deploy records (and environment comparisons) keep a
// secret value: equal values, equal hashes.
func valueHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

// recordDeploy notes a deploy that registered a new job version.
func (s *Server) recordDeploy(a *app.App) {
	v := s.jobVersion(a.ID)
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		slog.Warn("deploys: list", "app", a.ID, "err", err)
		return
	}
	spec := deploySpec(a)
	if n := len(rs); n > 0 && (rs[n-1].JobVersion == v || (rs[n-1].Image == a.Image && bytes.Equal(rs[n-1].Spec, spec))) {
		return // nothing new deployed
	}
	r := &store.Deploy{Time: time.Now().UTC(), JobVersion: v, Image: a.Image, Build: a.Build, Spec: spec, By: a.DeployBy}
	if a.Source != nil {
		r.Commit = s.store.ImageCommit(a.ID, a.Image)
	}
	if err := s.store.AddDeploy(a.ID, r); err != nil {
		slog.Warn("deploys: record", "app", a.ID, "err", err)
	}
}

// specChange is one setting that differs.
type specChange struct {
	Path string `json:"path"`           // services[web].cpu, env.API_KEY
	Kind string `json:"kind"`           // added | removed | changed
	From string `json:"from,omitempty"` // env values never
	To   string `json:"to,omitempty"`
}

// flatten turns a record into path → value: objects by key, lists of
// named objects by name, other lists as one value.
func flatten(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 && prefix != "" {
			return
		}
		for k, e := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			flatten(p, e, out)
		}
	case []any:
		named := len(x) > 0
		for _, e := range x {
			if m, ok := e.(map[string]any); !ok || itemName(m) == "" {
				named = false
				break
			}
		}
		if named {
			for _, e := range x {
				m := e.(map[string]any)
				flatten(prefix+"["+itemName(m)+"]", m, out)
			}
			return
		}
		if len(x) == 0 {
			return
		}
		b, _ := json.Marshal(x)
		out[prefix] = string(b)
	case nil:
	case string:
		if x != "" {
			out[prefix] = x
		}
	default:
		b, _ := json.Marshal(x)
		if s := string(b); s != "false" && s != "0" {
			out[prefix] = s
		}
	}
}

// itemName names a list item: services, crons and links by name or db,
// config files by path.
func itemName(m map[string]any) string {
	for _, k := range []string{"name", "addon", "db", "path"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func clip(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// specChanges lists what differs between two specs (deploySpec form).
func specChanges(old, new json.RawMessage) []specChange {
	var om, nm map[string]any
	json.Unmarshal(old, &om)
	json.Unmarshal(new, &nm)
	app.UpgradeAppMap(om) // records from before the add-on rename
	app.UpgradeAppMap(nm)
	of, nf := map[string]string{}, map[string]string{}
	flatten("", om, of)
	flatten("", nm, nf)
	keys := map[string]bool{}
	for k := range of {
		keys[k] = true
	}
	for k := range nf {
		keys[k] = true
	}
	out := []specChange{}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		o, inOld := of[k]
		n, inNew := nf[k]
		c := specChange{Path: k}
		switch {
		case !inOld:
			c.Kind, c.To = "added", clip(n)
		case !inNew:
			c.Kind, c.From = "removed", clip(o)
		case o != n:
			c.Kind, c.From, c.To = "changed", clip(o), clip(n)
		default:
			continue
		}
		if strings.HasPrefix(k, "env.") || strings.Contains(k, "].env.") { // values stay secret
			c.From, c.To = "", ""
		}
		out = append(out, c)
	}
	return out
}

// deployView is a deploy as the API shows it.
type deployView struct {
	*store.Deploy
	Current bool         `json:"current"` // the one that runs
	Failed  bool         `json:"failed,omitempty"`
	Changes []specChange `json:"changes"` // against the deploy before (nil: the first)
}

// currentDeploy is the index of the deploy that runs (-1: none) and those of
// the failed ones. Nomad puts the last stable version back as a new version
// when a deploy fails; the failed deployment itself is only known for an hour
// or so, a version's stable mark as long as the version.
func currentDeploy(rs []*store.Deploy, versions []*api.Job, deps []*api.Deployment) (current int, failed []int) {
	current = -1
	var latest uint64
	stable := map[uint64]bool{} // no entry: not known any more
	for _, v := range versions {
		if v.Version != nil {
			stable[*v.Version] = v.Stable != nil && *v.Stable
			latest = max(latest, *v.Version)
		}
	}
	recorded := map[uint64]bool{}
	for i := len(rs) - 1; i >= 0; i-- {
		v := rs[i].JobVersion
		if len(versions) == 0 || v > latest || recorded[v] { // of a job before this one
			break
		}
		recorded[v] = true
		ok, known := stable[v]
		reverted := known && !ok && stable[v+1] && !recorded[v+1]
		if reverted || slices.ContainsFunc(deps, func(d *api.Deployment) bool {
			return d.JobVersion == v && d.Status == api.DeploymentStatusFailed
		}) {
			failed = append(failed, i)
		} else if current < 0 {
			current = i
		}
	}
	return current, failed
}

// listDeploys: GET /api/apps/{name}/deploys, newest first.
func (s *Server) listDeploys(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	versions, _, _, _ := s.nomad.Jobs().Versions(a.ID, false, nil) // newest first
	deps, _, _ := s.nomad.Jobs().Deployments(a.ID, false, nil)
	current, failed := currentDeploy(rs, versions, deps)
	out := []deployView{}
	for i := len(rs) - 1; i >= 0; i-- {
		v := deployView{Deploy: rs[i], Current: i == current, Failed: slices.Contains(failed, i)}
		if i > 0 {
			v.Changes = specChanges(rs[i-1].Spec, rs[i].Spec)
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// reasonNoRepo: an image app has no commits to list.
const reasonNoRepo = "the app is not built from a repository"

// commitRange is the commits between two deploys.
type commitRange struct {
	Available bool                   `json:"available"`
	Reason    string                 `json:"reason,omitempty"` // why not
	Back      bool                   `json:"back,omitempty"`   // the target is older: these commits are undone
	Commits   []github.CompareCommit `json:"commits,omitempty"`
	Total     int                    `json:"total,omitempty"`
	URL       string                 `json:"url,omitempty"`
}

// deployDiff: GET /api/apps/{name}/deploys/diff?from=&to= (sequence
// numbers; to: the latest, from: the one before to).
func (s *Server) deployDiff(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(rs) == 0 {
		httpErr(w, 404, errors.New("no deploys recorded yet"))
		return
	}
	find := func(q string, def int) (*store.Deploy, error) {
		seq := def
		if q != "" {
			n, err := strconv.Atoi(q)
			if err != nil {
				return nil, fmt.Errorf("%q: a deploy number", q)
			}
			seq = n
		}
		for _, x := range rs {
			if x.Seq == seq {
				return x, nil
			}
		}
		return nil, fmt.Errorf("no deploy %d (the last %d are kept)", seq, store.DeploysKeep)
	}
	to, err := find(r.URL.Query().Get("to"), rs[len(rs)-1].Seq)
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	from, err := find(r.URL.Query().Get("from"), to.Seq-1)
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	writeJSON(w, map[string]any{"from": from, "to": to, "changes": specChanges(from.Spec, to.Spec),
		"commits": s.commitsBetween(ctx, a, from.Commit, to.Commit, from.Seq > to.Seq)})
}

// commitsBetween asks the app's repository connection for the commits
// from one deploy's commit to another's (back: to is older).
func (s *Server) commitsBetween(ctx context.Context, a *app.App, from, to string, back bool) commitRange {
	if f := a.FollowsApp(); f != "" { // its source's repository
		if src, err := s.store.Get(f); err == nil {
			a = src
		}
	}
	switch {
	case a.Source == nil || a.Source.Repo == "":
		return commitRange{Reason: reasonNoRepo}
	case from == "" || to == "":
		return commitRange{Reason: "a deploy's commit is not known (built before flotila recorded commits, or uploaded)"}
	case from == to:
		return commitRange{Available: true, Commits: []github.CompareCommit{}}
	}
	base, head := from, to
	if back {
		base, head = to, from
	}
	cmp, err := s.compare(ctx, a, base, head)
	if err != nil {
		return commitRange{Reason: err.Error()}
	}
	return commitRange{Available: true, Back: back, Commits: cmp.Commits, Total: cmp.Total, URL: cmp.URL}
}

// compare calls the repository's GitHub App or git connection.
func (s *Server) compare(ctx context.Context, a *app.App, base, head string) (*github.Comparison, error) {
	if a.Source.GitHub != "" {
		g, err := s.connected(a.Source.GitHub)
		if err != nil {
			return nil, fmt.Errorf("GitHub connection %s: %w", a.Source.GitHub, err)
		}
		owner, repo, ok := github.ParseRepo(a.Source.Repo)
		if !ok {
			return nil, errors.New("not a GitHub repository")
		}
		t, err := ghApp(g).RepoToken(ctx, owner, repo, map[string]string{"contents": "read"})
		if err != nil {
			return nil, err
		}
		return github.Compare(ctx, ghClient(), t.Token, owner, repo, base, head)
	}
	if a.Source.Git == "" {
		return nil, errors.New("the repository has no connection to ask (GitHub App, GitLab or Gitea)")
	}
	g, err := s.gitConn(a.Source.Git)
	if err != nil {
		return nil, fmt.Errorf("git connection %s: %w", a.Source.Git, err)
	}
	f := forgeOf(g)
	full, ok := f.ParseRepo(a.Source.Repo)
	if !ok {
		return nil, errors.New("not a repository of that connection")
	}
	c, err := f.Compare(ctx, full, base, head)
	if err != nil {
		return nil, err
	}
	out := &github.Comparison{Total: c.Total, URL: c.URL, Files: c.Files, FilesPartial: c.FilesPartial}
	for _, x := range c.Commits {
		out.Commits = append(out.Commits, github.CompareCommit(x))
	}
	return out, nil
}

// approvalDiff: GET /api/approvals/{id}/diff, what a waiting change to an
// app would change (a PUT, a PATCH or a pushed build), as a deploy diff
// against the app as it is.
func (s *Server) approvalDiff(w http.ResponseWriter, r *http.Request) {
	ap, _, ok := s.loadApproval(w, r)
	if !ok {
		return
	}
	cur, err := s.store.Get(ap.Target)
	if ap.Kind != "app" && ap.Kind != "build" || err != nil {
		writeJSON(w, map[string]any{"changes": nil, "commits": commitRange{Reason: "only changes to existing apps have a diff"}})
		return
	}
	var next *app.App
	switch {
	case ap.Kind == "build":
		next = cloneApp(cur)
		bid := ap.PathValues["id"]
		bs, err := s.builds(cur.ID)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		for _, b := range bs {
			if b.ID == bid {
				next.Image = b.Image
			}
		}
	case ap.Method == http.MethodPatch:
		var patch map[string]any
		if err := json.Unmarshal([]byte(ap.Body), &patch); err != nil {
			httpErr(w, 422, err)
			return
		}
		b, err := mergedApp(cur, patch)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		next = &app.App{}
		json.Unmarshal(b, next)
	case ap.Method == http.MethodPut:
		// A PUT keeps what it omits, and env keys it does not name.
		base, _ := json.Marshal(cur)
		var m, body map[string]any
		json.Unmarshal(base, &m)
		if err := json.Unmarshal([]byte(ap.Body), &body); err != nil {
			httpErr(w, 422, err)
			return
		}
		for k, v := range body {
			if e, ok := v.(map[string]any); ok && k == "env" {
				old, _ := m["env"].(map[string]any)
				if old == nil {
					old = map[string]any{}
				}
				maps.Copy(old, e)
				v = old
			}
			if svcs, ok := v.([]any); ok && k == "services" {
				keepServiceEnv(m["services"], svcs)
			}
			m[k] = v
		}
		b, _ := json.Marshal(m)
		next = &app.App{}
		json.Unmarshal(b, next)
	default:
		writeJSON(w, map[string]any{"changes": nil, "commits": commitRange{Reason: "deleting an app has no diff"}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	from, to := "", ""
	if cur.Source != nil {
		from, to = s.store.ImageCommit(cur.ID, cur.Image), s.store.ImageCommit(cur.ID, next.Image)
	}
	writeJSON(w, map[string]any{"changes": specChanges(deploySpec(cur), deploySpec(next)),
		"commits": s.commitsBetween(ctx, next, from, to, false)})
}

// keepServiceEnv: a PUT's services without "env" keep the env of the
// stored service of that name (putApp does the same).
func keepServiceEnv(stored any, svcs []any) {
	was := map[string]any{}
	list, _ := stored.([]any)
	for _, x := range list {
		if m, ok := x.(map[string]any); ok && m["env"] != nil {
			was[fmt.Sprint(m["name"])] = m["env"]
		}
	}
	for _, x := range svcs {
		if m, ok := x.(map[string]any); ok {
			if _, has := m["env"]; !has && was[fmt.Sprint(m["name"])] != nil {
				m["env"] = was[fmt.Sprint(m["name"])]
			}
		}
	}
}

func cloneApp(a *app.App) *app.App {
	b, _ := json.Marshal(a)
	var c app.App
	json.Unmarshal(b, &c)
	c.Env = maps.Clone(a.Env)
	return &c
}
