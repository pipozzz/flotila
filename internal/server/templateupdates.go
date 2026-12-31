package server

// Updates of apps deployed from a template (#796). A template deploy
// records where each app came from (store.TemplateOrigin: the template's
// ref and version, the instance name, the non-secret params and a hash
// of every setting as the template made it). The template expanded again
// with those params (secret params as placeholders, never generated
// again) against the app as it is now gives the update: settings the
// newer version changes, each marked when the user changed it since
// (kept unless asked). Applying sends the chosen ones as one PATCH
// through the normal gate (approvals, freezes), or as a one-app rollout
// with pre-change backups of the linked databases. A loop under a lease
// notes newer versions for template_update_available.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// ---------- settings as paths ----------

// tSeg is one step of a setting's path: a key of an object, or (Item) the
// entry of a list of named objects (services, cron, volumes …).
type tSeg struct {
	Key  string
	Item bool
}

type tPath []tSeg

// String: services[web].env.KEY, labels.template-version.
func (p tPath) String() string {
	var b strings.Builder
	for i, s := range p {
		switch {
		case s.Item:
			b.WriteString("[" + s.Key + "]")
		case i > 0:
			b.WriteString("." + s.Key)
		default:
			b.WriteString(s.Key)
		}
	}
	return b.String()
}

// secretPath: a setting whose value is never shown (env values).
func (p tPath) secretPath() bool {
	for _, s := range p {
		if !s.Item && s.Key == "env" {
			return true
		}
	}
	return false
}

type tLeaf struct {
	Path tPath
	JS   string // the value as JSON
	Val  any
}

// tmplSkipTop: settings of an app the platform owns or that are never
// compared (links name databases by ID in the record, by name in a
// template).
var tmplSkipTop = map[string]bool{
	"id": true, "name": true, "project": true, "environment": true, "build": true, "released": true,
	"restarted": true, "repo_config": true, "signature": true, "sleeping": true, "woken": true,
	"slept": true, "scheduled": true, "restoring": true, "filling": true, "volume_move": true, "paused": true,
	"paused_counts": true, "resumed": true, "addons": true, "env_groups": true,
	"secret_keys": true, "not_secret_keys": true, "env_schema": true,
}

// tmplSkipAny: settings whose stored form differs from the template's
// (config files keep hashes, basic auth passwords bcrypt hashes).
var tmplSkipAny = map[string]bool{"files": true, "basic_auth": true}

// tmplFlatten turns an app (as JSON) into its settings by path. A git
// app's image is the platform's.
func tmplFlatten(doc map[string]any, gitApp bool) map[string]tLeaf {
	out := map[string]tLeaf{}
	for k, v := range doc {
		if tmplSkipTop[k] || tmplSkipAny[k] || (k == "image" && gitApp) {
			continue
		}
		tmplWalk(tPath{{Key: k}}, v, out)
	}
	return out
}

func tmplWalk(p tPath, v any, out map[string]tLeaf) {
	switch x := v.(type) {
	case nil:
		return
	case map[string]any:
		for k, e := range x {
			if tmplSkipAny[k] {
				continue
			}
			tmplWalk(append(slices.Clip(p), tSeg{Key: k}), e, out)
		}
		return
	case []any:
		if len(x) == 0 {
			return
		}
		if names, ok := itemNames(x); ok {
			for i, e := range x {
				tmplWalk(append(slices.Clip(p), tSeg{Key: names[i], Item: true}), e, out)
			}
			return
		}
	}
	b, _ := json.Marshal(v)
	out[p.String()] = tLeaf{Path: p, JS: string(b), Val: v}
}

// itemNames: the names of a list of named objects, ok=false when it is
// not one (or two entries share a name).
func itemNames(list []any) ([]string, bool) {
	names := make([]string, len(list))
	seen := map[string]bool{}
	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, false
		}
		n := itemName(m)
		if n == "" || seen[n] {
			return nil, false
		}
		seen[n], names[i] = true, n
	}
	return names, true
}

func tHash(js string) string {
	h := sha256.Sum256([]byte(js))
	return hex.EncodeToString(h[:8])
}

// tResolve finds the value at a path ("" path: the document).
func tResolve(doc any, p tPath) (any, bool) {
	cur := doc
	for _, s := range p {
		if s.Item {
			list, _ := cur.([]any)
			found := false
			for _, e := range list {
				if m, ok := e.(map[string]any); ok && itemName(m) == s.Key {
					cur, found = m, true
					break
				}
			}
			if !found {
				return nil, false
			}
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[s.Key]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// tSet puts val at the path, adding objects and list entries on the way
// (a new entry is {"name": key}).
func tSet(cont any, p tPath, val any) any {
	if len(p) == 0 {
		return val
	}
	s := p[0]
	if !s.Item {
		m, _ := cont.(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		m[s.Key] = tSet(m[s.Key], p[1:], val)
		return m
	}
	list, _ := cont.([]any)
	for i, e := range list {
		if m, ok := e.(map[string]any); ok && itemName(m) == s.Key {
			list[i] = tSet(m, p[1:], val)
			return list
		}
	}
	return append(list, tSet(map[string]any{"name": s.Key}, p[1:], val))
}

// tDelete removes the value at the path (a key, or a list's entry).
func tDelete(cont any, p tPath) any {
	if len(p) == 0 {
		return cont
	}
	s := p[0]
	if !s.Item {
		m, ok := cont.(map[string]any)
		if !ok {
			return cont
		}
		if len(p) == 1 {
			delete(m, s.Key)
		} else if v, ok := m[s.Key]; ok {
			m[s.Key] = tDelete(v, p[1:])
		}
		return m
	}
	list, _ := cont.([]any)
	for i, e := range list {
		if m, ok := e.(map[string]any); ok && itemName(m) == s.Key {
			if len(p) == 1 {
				return append(list[:i:i], list[i+1:]...)
			}
			list[i] = tDelete(m, p[1:])
			return list
		}
	}
	return list
}

// ---------- the diff ----------

// tmplChange is one setting the template's newer version changes.
type tmplChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // added | removed | changed
	// Item: a whole entry (a new or dropped service, cron entry, volume …).
	Item bool `json:"item,omitempty"`
	// From is the app's value, To the template's; never for env values
	// (Hidden).
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	// UserChanged: the app's value is not what the template made; such a
	// change is kept (not applied) unless asked for.
	UserChanged bool `json:"user_changed,omitempty"`
	// Secret: the new value holds a secret param, which is never
	// generated again: set it by hand.
	Secret bool `json:"secret,omitempty"`
	// Default: applied when no list of changes is given.
	Default bool `json:"default"`

	path  tPath
	inNew bool
	val   any
}

// tmplDiff compares the app (cur) with the template's newer expansion
// (nw), orig being the hashes of the settings as the template made them.
func tmplDiff(orig map[string]string, cur, nw map[string]tLeaf, curDoc, newDoc map[string]any) []tmplChange {
	keys := map[string]bool{}
	for k := range nw {
		keys[k] = true
	}
	for k := range orig {
		keys[k] = true
	}
	var leaves []tmplChange
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		n, inNew := nw[k]
		nh := ""
		if inNew {
			nh = tHash(n.JS)
		}
		oh := orig[k]
		if nh == oh {
			continue // the template did not change it
		}
		c, inCur := cur[k]
		ch := ""
		if inCur {
			ch = tHash(c.JS)
		}
		if ch == nh {
			continue // the app has it already
		}
		ch2 := tmplChange{Path: k, UserChanged: ch != oh, inNew: inNew}
		switch {
		case inNew && inCur:
			ch2.Kind, ch2.path, ch2.val = "changed", n.Path, n.Val
			ch2.From, ch2.To = clip(c.JS), clip(n.JS)
		case inNew:
			ch2.Kind, ch2.path, ch2.val = "added", n.Path, n.Val
			ch2.To = clip(n.JS)
		default:
			ch2.Kind, ch2.path = "removed", c.Path
			ch2.From = clip(c.JS)
		}
		ch2.Secret = inNew && templates.HasSecret(n.JS)
		leaves = append(leaves, ch2)
	}
	// Settings of an entry one side lacks become one change of the entry.
	var out []tmplChange
	items := map[string]int{}
	for _, l := range leaves {
		if i, side := missingItem(l.path, curDoc, newDoc, l.inNew); i >= 0 {
			prefix := l.path[:i+1]
			key := prefix.String()
			if j, ok := items[key]; ok {
				out[j].UserChanged = out[j].UserChanged || l.UserChanged
				out[j].Secret = out[j].Secret || l.Secret
				continue
			}
			it := tmplChange{Path: key, Item: true, UserChanged: l.UserChanged, Secret: l.Secret, path: prefix}
			if side == "added" {
				it.Kind, it.inNew = "added", true
				it.val, _ = tResolve(newDoc, prefix)
				b, _ := json.Marshal(it.val)
				it.Secret = templates.HasSecret(string(b))
				b, _ = json.Marshal(redacted(it.val))
				it.To = clip(string(b))
			} else {
				it.Kind = "removed"
				// Anything of the app's entry the template did not make
				// (a key, a volume, a domain the user added) is the user's.
				for ck, cl := range cur {
					if (strings.HasPrefix(ck, key+".") || strings.HasPrefix(ck, key+"[")) && orig[ck] != tHash(cl.JS) {
						it.UserChanged = true
					}
				}
				v, _ := tResolve(curDoc, prefix)
				b, _ := json.Marshal(redacted(v))
				it.From = clip(string(b))
			}
			items[key] = len(out)
			out = append(out, it)
			continue
		}
		out = append(out, l)
	}
	for i := range out {
		if out[i].path.secretPath() {
			out[i].From, out[i].To, out[i].Hidden = "", "", true
		}
		if out[i].Secret {
			out[i].To = ""
		}
		out[i].Default = !out[i].UserChanged && !out[i].Secret
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// redacted is a whole entry as shown: env (values) and what is stored
// as hashes left out, at any depth.
func redacted(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if k == "env" || tmplSkipAny[k] {
				continue
			}
			out[k] = redacted(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redacted(e)
		}
		return out
	}
	return v
}

// missingItem: the first entry of the path one side lacks: in the app
// for a setting the template adds ("added"), in the template for one it
// drops ("removed"); -1 when both have every entry.
func missingItem(p tPath, curDoc, newDoc map[string]any, inNew bool) (int, string) {
	doc, side := newDoc, "removed"
	if inNew {
		doc, side = curDoc, "added"
	}
	for i, s := range p {
		if !s.Item {
			continue
		}
		if _, ok := tResolve(doc, p[:i+1]); !ok {
			return i, side
		}
	}
	return -1, ""
}

// tmplApply puts the chosen changes into a copy of the app's document.
func tmplApply(curDoc map[string]any, changes []tmplChange) map[string]any {
	var doc any = tCopy(curDoc)
	for _, c := range changes {
		if c.inNew {
			doc = tSet(doc, c.path, tCopy(c.val))
		} else {
			doc = tDelete(doc, c.path)
		}
	}
	m, _ := doc.(map[string]any)
	return m
}

func tCopy[T any](v T) T {
	b, _ := json.Marshal(v)
	var out T
	json.Unmarshal(b, &out)
	return out
}

// mergeDiff is the PATCH (patch.go: merge patch, services and cron by
// name, env per key) that turns a into b.
func mergeDiff(a, b map[string]any, top bool) map[string]any {
	out := map[string]any{}
	for k := range a {
		if _, ok := b[k]; !ok {
			out[k] = nil
		}
	}
	for k, bv := range b {
		av, ok := a[k]
		if ok && reflect.DeepEqual(av, bv) {
			continue
		}
		if top && (k == "services" || k == "cron") {
			out[k] = namedDiff(av, bv)
			continue
		}
		am, aok := av.(map[string]any)
		bm, bok := bv.(map[string]any)
		if ok && aok && bok {
			out[k] = mergeDiff(am, bm, false)
			continue
		}
		out[k] = bv
	}
	return out
}

func namedDiff(a, b any) map[string]any {
	byName := func(v any) map[string]map[string]any {
		out := map[string]map[string]any{}
		list, _ := v.([]any)
		for _, e := range list {
			if m, ok := e.(map[string]any); ok {
				if n, _ := m["name"].(string); n != "" {
					out[n] = m
				}
			}
		}
		return out
	}
	am, bm := byName(a), byName(b)
	out := map[string]any{}
	for n := range am {
		if _, ok := bm[n]; !ok {
			out[n] = nil
		}
	}
	for n, bi := range bm {
		ai, ok := am[n]
		switch {
		case !ok:
			out[n] = bi
		case !reflect.DeepEqual(ai, bi):
			out[n] = mergeDiff(ai, bi, false)
		}
	}
	return out
}

// ---------- the template, expanded again ----------

// tmplExpanded is a template expanded for an app's origin.
type tmplExpanded struct {
	t        *templates.Template
	doc      map[string]any // the app the template makes (as stored)
	flat     map[string]tLeaf
	specHash string
	dbs      map[string]map[string]any
}

// expandFor expands t again for the origin o of the app cur.
func expandFor(t *templates.Template, o *store.TemplateOrigin, cur *app.App) (*tmplExpanded, error) {
	params := map[string]string{}
	for k, v := range o.Params {
		if slices.ContainsFunc(t.Params, func(p templates.Param) bool { return p.Name == k }) {
			params[k] = v
		}
	}
	dbs, apps, err := t.ExpandForUpdate(o.Instance, params)
	if err != nil {
		return nil, err
	}
	entry, ok := apps[o.Key]
	if !ok {
		return nil, fmt.Errorf("the template no longer makes the app %s", o.Key)
	}
	hash := templates.SpecHash(entry, dbs)
	e := maps.Clone(entry)
	delete(e, "addons")
	delete(e, "notes")
	_, a, err := desiredApp(e, cur, cur.ID, cur.Project, cur.Environment, cur.Name, map[string]string{}, map[string]string{})
	if err != nil {
		return nil, err
	}
	doc := map[string]any{}
	b, _ := json.Marshal(a)
	json.Unmarshal(b, &doc)
	return &tmplExpanded{t: t, doc: doc, flat: tmplFlatten(doc, cur.Source != nil || a.Source != nil), specHash: hash, dbs: dbs}, nil
}

func appDoc(a *app.App) map[string]any {
	doc := map[string]any{}
	b, _ := json.Marshal(a)
	json.Unmarshal(b, &doc)
	return doc
}

func flatHashes(flat map[string]tLeaf) map[string]string {
	out := make(map[string]string, len(flat))
	for k, l := range flat {
		out[k] = tHash(l.JS)
	}
	return out
}

// behind: the version the template is at when the app is not (a
// template without versions: "changed" when its expansion differs).
func behind(o *store.TemplateOrigin, x *tmplExpanded) (string, bool) {
	if x.t.Version != "" || o.Version != "" {
		return x.t.Version, x.t.Version != o.Version
	}
	return "changed", x.specHash != o.SpecHash
}

// recordTemplateOrigins keeps where the apps of a template deploy came
// from (those created now; one waiting for an approval is not).
func (s *Server) recordTemplateOrigins(r *http.Request, t *templates.Template, project string, b deployBody, apps map[string]map[string]any) {
	params, secrets := t.RecordParams(b.Params)
	for key := range apps {
		id := app.MakeID(project, b.Environment, key)
		cur, err := s.store.Get(id)
		for i := 0; errors.Is(err, store.ErrNotFound) && i < 5; i++ { // a stale read may lag the create
			time.Sleep(200 * time.Millisecond)
			cur, err = s.store.Get(id)
		}
		if err != nil {
			continue // not created (waits for an approval) or unreadable
		}
		o := &store.TemplateOrigin{App: id, Ref: t.Ref, Template: t.Name, Source: t.Source, Version: t.Version,
			Instance: b.Name, Key: key, Params: params, Secrets: secrets, At: time.Now().UTC(), By: who(r).Name}
		x, err := expandFor(t, o, cur)
		if err != nil {
			slog.Warn("template origin", "app", id, "err", err)
			continue
		}
		o.SpecHash, o.Hashes = x.specHash, flatHashes(x.flat)
		if err := s.store.PutTemplateOrigin(o); err != nil {
			slog.Warn("template origin: write", "app", id, "err", err)
		}
	}
}

// ---------- API ----------

type tmplDBNote struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to"`
	Note string `json:"note"`
}

type tmplUpdateView struct {
	App      string `json:"app"`
	Ref      string `json:"ref"`
	Template string `json:"template"`
	Source   string `json:"source,omitempty"`
	Version  string `json:"version,omitempty"` // the app's
	Latest   string `json:"latest,omitempty"`  // the template's
	Instance string `json:"instance"`
	// Params: the recorded values, only for a deployer of the project
	// with the env scope (they often end up in env); ParamNames always.
	Params     map[string]string `json:"params,omitempty"`
	ParamNames []string          `json:"param_names"`
	Secrets    []string          `json:"secrets,omitempty"`
	// Pending: an update waiting for an approval or a rollout.
	Pending *store.TemplatePending `json:"pending,omitempty"`
	At      time.Time              `json:"deployed_at"`
	By      string                 `json:"deployed_by,omitempty"`
	Updated time.Time              `json:"updated_at,omitzero"`
	// Available: the template has a newer version (or changed); Changes
	// what it would change in the app.
	Available bool         `json:"available"`
	Changes   []tmplChange `json:"changes"`
	Databases []tmplDBNote `json:"addons,omitempty"`
	// Error: why the template cannot be expanded again (gone, a new
	// required param …).
	Error string `json:"error,omitempty"`
}

// templateUpdate computes an app's update: the view, the expansion (nil
// with view.Error) and the app.
func (s *Server) templateUpdate(id string, stale bool) (*tmplUpdateView, *tmplExpanded, *store.TemplateOrigin, *app.App, error) {
	get := s.store.GetTemplateOrigin
	if stale {
		get = s.store.GetTemplateOriginStale
	}
	o, err := get(id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cur, err := s.store.Get(id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	v := &tmplUpdateView{App: id, Ref: o.Ref, Template: o.Template, Source: o.Source, Version: o.Version,
		Instance: o.Instance, Params: o.Params, ParamNames: slices.Sorted(maps.Keys(o.Params)), Secrets: o.Secrets,
		At: o.At, By: o.By, Updated: o.Updated, Changes: []tmplChange{}}
	if v.Pending = o.Pending; v.Pending != nil {
		v.Pending = &store.TemplatePending{Version: o.Pending.Version, Paths: o.Pending.Paths, At: o.Pending.At}
	}
	t, err := s.template(o.Ref)
	if errors.Is(err, store.ErrNotFound) {
		v.Error = "the template " + o.Ref + " is gone"
		return v, nil, o, cur, nil
	} else if err != nil {
		return nil, nil, nil, nil, err
	}
	v.Latest = t.Version
	x, err := expandFor(t, o, cur)
	if err != nil {
		v.Error = err.Error()
		return v, nil, o, cur, nil
	}
	_, v.Available = behind(o, x)
	v.Changes = tmplDiff(o.Hashes, tmplFlatten(appDoc(cur), cur.Source != nil), x.flat, appDoc(cur), x.doc)
	if v.Changes == nil {
		v.Changes = []tmplChange{}
	}
	for _, n := range slices.Sorted(maps.Keys(x.dbs)) {
		want, _ := x.dbs[n]["version"].(string)
		if want == "" {
			continue
		}
		d, err := s.store.GetDB(app.MakeID(cur.Project, cur.Environment, n))
		if err != nil || d.Version == want {
			continue
		}
		v.Databases = append(v.Databases, tmplDBNote{Name: n, From: d.Version, To: want,
			Note: "not changed by the update: use the database's minor version updates or a major upgrade"})
	}
	return v, x, o, cur, nil
}

// getTemplateUpdate: GET /api/apps/{name}/template-update.
func (s *Server) getTemplateUpdate(w http.ResponseWriter, r *http.Request) {
	v, _, _, cur, err := s.templateUpdate(r.PathValue("name"), true)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("the app was not deployed from a template"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if id := who(r); !id.roleIn(cur.Project).Allows(auth.Deployer) || !id.can(scopeEnv) {
		// Param values and what the app's env values are like stay with
		// those who may see env.
		v.Params = nil
		for i := range v.Changes {
			if v.Changes[i].Hidden {
				v.Changes[i].UserChanged, v.Changes[i].Default = false, false
			}
		}
	}
	writeJSON(w, v)
}

type tmplUpdateBody struct {
	// Changes: the paths to apply; nil = the default ones (not changed by
	// the user, no secret).
	Changes []string `json:"changes"`
	// Backup: back up the linked databases (and the app's volumes) first,
	// through a one-app rollout.
	Backup bool `json:"backup"`
	DryRun bool `json:"dry_run"`
}

// postTemplateUpdate: POST /api/apps/{name}/template-update applies the
// chosen changes as one PATCH as the caller (approvals, freezes), or with
// backup as a one-app rollout. Nothing to change moves the record to the
// template's version.
func (s *Server) postTemplateUpdate(w http.ResponseWriter, r *http.Request) {
	var b tmplUpdateBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	id := r.PathValue("name")
	v, x, o, cur, err := s.templateUpdate(id, false)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("the app was not deployed from a template"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if v.Error != "" {
		httpErr(w, 422, errors.New(v.Error))
		return
	}
	var chosen []tmplChange
	if b.Changes == nil {
		for _, c := range v.Changes {
			if c.Default {
				chosen = append(chosen, c)
			}
		}
	} else {
		for _, p := range b.Changes {
			i := slices.IndexFunc(v.Changes, func(c tmplChange) bool { return c.Path == p })
			if i < 0 {
				httpErr(w, 422, fmt.Errorf("changes: %s is not a change of this update", p))
				return
			}
			if v.Changes[i].Secret {
				httpErr(w, 422, fmt.Errorf("changes: %s needs a secret param, which an update never generates; set it by hand", p))
				return
			}
			chosen = append(chosen, v.Changes[i])
		}
	}
	curDoc := appDoc(cur)
	patch := mergeDiff(curDoc, tmplApply(curDoc, chosen), true)
	out := map[string]any{"app": id, "version": x.t.Version, "changes": chosen, "dry_run": b.DryRun}
	if chosen == nil {
		out["changes"] = []tmplChange{}
	}
	if b.DryRun {
		out["status"] = "planned"
		writeJSON(w, out)
		return
	}
	if len(patch) == 0 {
		s.advanceOrigin(o, x, who(r).Name)
		out["status"] = "up to date"
		writeJSON(w, out)
		return
	}
	q := url.Values{}
	if r.URL.Query().Get("override_freeze") == "true" {
		q.Set("override_freeze", "true")
	}
	var code int
	var resp []byte
	var held *store.Approval
	if b.Backup {
		// A rollout applies the patch later through putApp as the
		// platform: the env scope is checked here.
		if touchesEnv(patch) {
			if !who(r).can(scopeEnv) {
				httpErr(w, 403, errors.New("the update changes env: needs a token with the env scope"))
				return
			}
			who(r).used(scopeEnv)
		}
		labels := cur.Labels
		if len(labels) == 0 {
			httpErr(w, 422, errors.New("backup: the update runs as a rollout, which selects apps by label; the app has none"))
			return
		}
		body := map[string]any{"selector": map[string]any{"labels": labels, "project": cur.Project,
			"environment": cur.Environment, "apps": []string{id}}, "patch": patch, "backup": true, "batch_size": 1, "wait_seconds": 0}
		code, resp = s.callAs(r, http.MethodPost, "/api/rollouts", "", q, body, s.gated("rollout", s.createRollout, &held))
	} else {
		code, resp = s.callAs(r, http.MethodPatch, "/api/apps/"+id, id, q, patch, s.gated("app.patch", s.patchApp, &held))
	}
	switch {
	case held != nil:
		out["status"], out["approval"] = "pending approval", held.ID
		s.pendOrigin(o, x, chosen)
		w.WriteHeader(http.StatusAccepted)
	case code >= 300:
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(resp))
		if json.Unmarshal(resp, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		httpErr(w, code, errors.New(msg))
		return
	case b.Backup:
		var ro struct {
			ID string `json:"id"`
		}
		json.Unmarshal(resp, &ro)
		out["status"], out["rollout"] = "rollout", ro.ID
		s.pendOrigin(o, x, chosen)
	default:
		s.advanceOrigin(o, x, who(r).Name)
		out["status"] = "applied"
		var pr map[string]any
		json.Unmarshal(resp, &pr)
		if wv, ok := pr["warnings"]; ok {
			out["warnings"] = wv
		}
	}
	slog.Info("template update", "app", id, "template", o.Ref, "version", x.t.Version, "changes", len(chosen), "status", out["status"], "by", who(r).Name)
	writeJSON(w, out)
}

// callAs runs a handler in-process as the caller.
func (s *Server) callAs(r *http.Request, method, path, name string, q url.Values, body any, h http.HandlerFunc) (int, []byte) {
	b, _ := json.Marshal(body)
	target := path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), method, target, bytes.NewReader(b))
	if name != "" {
		req.SetPathValue("name", name)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// touchesEnv: a patch that changes the app's or a service's env.
func touchesEnv(patch map[string]any) bool {
	if _, ok := patch["env"]; ok {
		return true
	}
	svcs, _ := patch["services"].(map[string]any)
	for _, sp := range svcs {
		if m, ok := sp.(map[string]any); ok {
			if _, ok := m["env"]; ok {
				return true
			}
		}
	}
	return false
}

// advanceOrigin moves an origin to the template's version: the
// template's settings of that version are the new baseline, so changes
// left out count as the user's from now on.
func (s *Server) advanceOrigin(o *store.TemplateOrigin, x *tmplExpanded, by string) {
	s.writeOrigin(o, func(o *store.TemplateOrigin) {
		o.Version, o.SpecHash, o.Hashes = x.t.Version, x.specHash, flatHashes(x.flat)
		o.Updated, o.Available, o.Notified, o.Pending = time.Now().UTC(), "", "", nil
		if by != "" {
			o.By = by
		}
	})
}

// pendOrigin keeps an update that lands later (an approval, a rollout):
// the check makes it the baseline once the app has the chosen changes.
func (s *Server) pendOrigin(o *store.TemplateOrigin, x *tmplExpanded, chosen []tmplChange) {
	paths := make([]string, len(chosen))
	for i, c := range chosen {
		paths[i] = c.Path
	}
	p := &store.TemplatePending{Version: x.t.Version, SpecHash: x.specHash, Hashes: flatHashes(x.flat), Paths: paths, At: time.Now().UTC()}
	s.writeOrigin(o, func(o *store.TemplateOrigin) { o.Pending = p })
}

// writeOrigin changes an origin check-and-set, reading it again after a
// conflict (the check wrote it meanwhile).
func (s *Server) writeOrigin(o *store.TemplateOrigin, change func(*store.TemplateOrigin)) {
	id := o.App
	for i := 0; ; i++ {
		change(o)
		err := s.store.PutTemplateOrigin(o)
		if err == nil {
			return
		}
		if !errors.Is(err, store.ErrChanged) || i == 3 {
			slog.Warn("template origin: write", "app", id, "err", err)
			return
		}
		if o, err = s.store.GetTemplateOrigin(id); err != nil {
			slog.Warn("template origin: write", "app", id, "err", err)
			return
		}
	}
}

type tmplUpdateRow struct {
	App       string    `json:"app"`
	Project   string    `json:"project"`
	Ref       string    `json:"ref"`
	Template  string    `json:"template"`
	Version   string    `json:"version,omitempty"`
	Available string    `json:"available,omitempty"`
	Found     time.Time `json:"found,omitzero"`
}

// listTemplateUpdates: GET /api/template-updates, the apps the caller
// sees that came from a template, with what the update check last found
// (the gallery's "3 apps can update").
func (s *Server) listTemplateUpdates(w http.ResponseWriter, r *http.Request) {
	ids, err := s.store.ListTemplateOrigins()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	appIDs, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []tmplUpdateRow{}
	for _, id := range ids {
		p, _, _ := strings.Cut(id, app.Sep)
		if !who(r).sees(p) || !slices.Contains(appIDs, id) { // in the trash: not listed
			continue
		}
		o, err := s.store.GetTemplateOriginStale(id)
		if err != nil {
			continue
		}
		out = append(out, tmplUpdateRow{App: id, Project: p, Ref: o.Ref, Template: o.Template, Version: o.Version, Available: o.Available, Found: o.Found})
	}
	writeJSON(w, out)
}

// ---------- the check ----------

// TemplateUpdates notes newer template versions for the apps deployed
// from them, under a lease.
func (s *Server) TemplateUpdates(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("template-updates", func() { s.templateUpdatesOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) templateUpdatesOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if ok, err := s.store.TakeTemplateUpdatesLease(replicaID, now, now.Add(20*time.Minute)); err != nil || !ok {
		return
	}
	ids, err := s.store.ListTemplateOrigins()
	if err != nil {
		return
	}
	for _, id := range ids {
		if err := s.checkTemplateUpdate(id, now); err != nil && !errors.Is(err, store.ErrNotFound) {
			slog.Warn("template updates", "app", id, "err", err)
		}
	}
}

// checkTemplateUpdate notes a newer version once (Available, Found,
// Notified for template_update_available). An app that already has every
// setting of the newer version (an update applied after an approval or
// through a rollout) moves to it.
func (s *Server) checkTemplateUpdate(id string, now time.Time) error {
	v, x, o, _, err := s.templateUpdate(id, false)
	if err != nil {
		return err
	}
	if x == nil {
		return nil // the template is gone or cannot be expanded: nothing to offer
	}
	if p := o.Pending; p != nil {
		landed := !slices.ContainsFunc(v.Changes, func(c tmplChange) bool { return slices.Contains(p.Paths, c.Path) })
		switch {
		case landed: // approved, or the rollout deployed it: its version is the baseline
			s.writeOrigin(o, func(o *store.TemplateOrigin) {
				o.Version, o.SpecHash, o.Hashes, o.Updated, o.Pending = p.Version, p.SpecHash, p.Hashes, now, nil
				o.Available, o.Notified = "", ""
			})
			return nil // the next check compares with the new baseline
		case now.Sub(p.At) > 30*24*time.Hour: // rejected or failed long ago
			s.writeOrigin(o, func(o *store.TemplateOrigin) { o.Pending = nil })
			return nil
		}
	}
	ver, ok := behind(o, x)
	switch {
	case !ok:
		if o.Available == "" {
			return nil
		}
		o.Available, o.Notified = "", ""
	case len(v.Changes) == 0:
		s.advanceOrigin(o, x, "")
		return nil
	case o.Available == ver && o.Notified == ver:
		return nil
	default:
		o.Available, o.Found, o.Notified = ver, now, ver
	}
	err = s.store.PutTemplateOrigin(o)
	if errors.Is(err, store.ErrChanged) {
		return nil // written meanwhile (an update): the next check sees it
	}
	return err
}

// templateUpdateEvents: template_update_available, once per version.
func (s *Server) templateUpdateEvents(from time.Time) []event {
	ids, err := s.store.ListTemplateOrigins()
	if err != nil {
		return nil
	}
	var out []event
	for _, id := range ids {
		o, err := s.store.GetTemplateOrigin(id)
		if err != nil || o.Notified == "" || o.Found.Before(from) {
			continue
		}
		p, _, _ := strings.Cut(id, app.Sep)
		detail := fmt.Sprintf("template %s %s is available (the app is at %s)", o.Ref, o.Notified, cmp.Or(o.Version, "no version"))
		if o.Notified == "changed" {
			detail = fmt.Sprintf("template %s changed since the app was deployed", o.Ref)
		}
		out = append(out, event{Key: "tmplupdate/" + id + "/" + o.Notified, Event: "template_update_available", Name: id,
			Project: p, Time: o.Found, Detail: detail})
	}
	return out
}
