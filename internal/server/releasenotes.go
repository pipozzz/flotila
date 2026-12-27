package server

// Release notes per deploy: Markdown generated from the commits between
// the previous deploy's build and this one's (the deploy history's
// compare through the repository connection), grouped by conventional
// commit type, plus the settings the deploy changed in plain words (paths
// and env key names only, never values). A deployer may replace the text
// with their own (store/releasenotes.go); an empty text goes back to the
// generated notes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/store"
)

const releaseNoteMax = 8 << 10

// conventional matches "type(scope)!: subject".
var conventional = regexp.MustCompile(`^([a-zA-Z]+)(?:\(([^()]*)\))?(!)?:\s*(.+)$`)

// releaseLine is a commit as a release notes line: its group (Features,
// Fixes, Other) and the text.
func releaseLine(c github.CompareCommit) (group, line string) {
	msg := strings.TrimSpace(c.Message)
	group = "Other"
	if m := conventional.FindStringSubmatch(msg); m != nil {
		switch strings.ToLower(m[1]) {
		case "feat", "feature":
			group = "Features"
		case "fix", "bugfix":
			group = "Fixes"
		}
		if group != "Other" {
			msg = m[4]
			if m[2] != "" {
				msg = "**" + m[2] + ":** " + msg
			}
		}
		if m[3] != "" {
			msg += " (breaking)"
		}
	}
	line = "- " + msg
	if c.Author != "" {
		line += " (" + c.Author + ")"
	}
	return group, line
}

// commitSection is the commits as Markdown, grouped.
func commitSection(cr commitRange) string {
	if !cr.Available {
		if cr.Reason == "" || cr.Reason == reasonNoRepo {
			return ""
		}
		return "Commits: " + cr.Reason + ".\n"
	}
	if len(cr.Commits) == 0 {
		return ""
	}
	groups := map[string][]string{}
	for i := len(cr.Commits) - 1; i >= 0; i-- { // newest first
		g, l := releaseLine(cr.Commits[i])
		groups[g] = append(groups[g], l)
	}
	var b strings.Builder
	if cr.Back {
		b.WriteString("This deploy runs older code: these commits are rolled back.\n\n")
	}
	for _, g := range []string{"Features", "Fixes", "Other"} {
		if len(groups[g]) == 0 {
			continue
		}
		fmt.Fprintf(&b, "### %s\n\n%s\n\n", g, strings.Join(groups[g], "\n"))
	}
	if more := cr.Total - len(cr.Commits); more > 0 {
		fmt.Fprintf(&b, "And %d more commits.\n\n", more)
	}
	if cr.URL != "" {
		fmt.Fprintf(&b, "[All changes](%s)\n\n", cr.URL)
	}
	return b.String()
}

// listItem splits a path at its innermost list item:
// "services[web].cpu" into ("", "services", "web", "cpu"),
// "services[web].files[/a.conf].path" into ("services[web]", "files", "/a.conf", "path").
var listItem = regexp.MustCompile(`^(?:(.*)\.)?([a-z_]+)\[([^\]]+)\](?:\.([^\[\]]+))?$`)

// settingsLines phrases a deploy's setting changes: env keys by name,
// list items (services, links, cron entries, files) added or removed as
// a whole, other settings by path. Never values.
func settingsLines(changes []specChange) []string {
	type item struct {
		parent     string // the item it is in: "services[web]"
		list, name string
		kinds      map[string][]string // kind → settings
		whole      string              // added | removed: the item itself
	}
	env := map[string][]string{} // kind → keys
	top := map[string][]string{} // kind → paths
	items := map[string]*item{}  // "list[name]" → changes
	order := []string{}
	for _, c := range changes {
		if k, ok := strings.CutPrefix(c.Path, "env."); ok {
			env[c.Kind] = append(env[c.Kind], k)
			continue
		}
		m := listItem.FindStringSubmatch(c.Path)
		if m == nil {
			top[c.Kind] = append(top[c.Kind], c.Path)
			continue
		}
		parent, list, name, rest := m[1], m[2], m[3], m[4]
		if k, ok := strings.CutPrefix(rest, "env."); ok { // a service's (or sidecar's) env
			env[c.Kind] = append(env[c.Kind], name+":"+k)
			continue
		}
		key := c.Path[:len(c.Path)-len(rest)]
		it := items[key]
		if it == nil {
			it = &item{parent: parent, list: list, name: name, kinds: map[string][]string{}}
			items[key] = it
			order = append(order, key)
		}
		if (rest == "name" || rest == "addon" || rest == "db" || rest == "path") && c.Kind != "changed" {
			it.whole = c.Kind
		}
		it.kinds[c.Kind] = append(it.kinds[c.Kind], rest)
	}
	var out []string
	kinds := []string{"changed", "added", "removed"}
	if len(top["changed"]) > 0 && slices.Contains(top["changed"], "image") {
		out = append(out, "New image")
		top["changed"] = slices.DeleteFunc(top["changed"], func(p string) bool { return p == "image" })
	}
	for _, k := range kinds {
		if len(top[k]) > 0 {
			out = append(out, fmt.Sprintf("Settings %s: %s", k, codeList(top[k])))
		}
	}
	slices.Sort(order)
	for _, key := range order {
		it := items[key]
		what := itemNoun(it.list) + " `" + it.name + "`"
		if p := listItem.FindStringSubmatch(it.parent); p != nil && p[1] == "" && p[4] == "" {
			what += " of " + strings.ToLower(itemNoun(p[2])) + " `" + p[3] + "`"
		} else if it.parent != "" {
			what += " in `" + it.parent + "`"
		}
		if it.whole != "" {
			out = append(out, what+" "+it.whole)
			continue
		}
		var parts []string
		for _, k := range kinds {
			if len(it.kinds[k]) > 0 {
				parts = append(parts, codeList(it.kinds[k])+" "+k)
			}
		}
		if len(parts) > 0 {
			out = append(out, what+": "+strings.Join(parts, "; "))
		}
	}
	for _, k := range kinds {
		if len(env[k]) == 0 {
			continue
		}
		label := map[string]string{"added": "Env keys added", "removed": "Env keys removed", "changed": "Env values changed"}[k]
		out = append(out, label+": "+codeList(env[k]))
	}
	return out
}

func itemNoun(list string) string {
	switch list {
	case "services":
		return "Service"
	case "addons":
		return "Add-on link"
	case "cron":
		return "Cron entry"
	case "files":
		return "Config file"
	case "sidecars":
		return "Sidecar"
	}
	return strings.TrimSuffix(list, "s")
}

func codeList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = "`" + x + "`"
	}
	return strings.Join(q, ", ")
}

// generateReleaseNotes is a deploy's notes from its commits and changes
// (changes nil: the first deploy recorded).
func generateReleaseNotes(cr commitRange, changes []specChange, first bool) string {
	var b strings.Builder
	if first {
		b.WriteString("The first deploy recorded: nothing to compare with.\n")
		return b.String()
	}
	if c := commitSection(cr); c != "" {
		b.WriteString("## Changes\n\n" + c)
	}
	if lines := settingsLines(changes); len(lines) > 0 {
		b.WriteString("## Settings\n\n- " + strings.Join(lines, "\n- ") + "\n")
	}
	if b.Len() == 0 {
		b.WriteString("Nothing changed: the same code and settings.\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// releaseNotesView is GET .../deploys/{seq}/notes.
type releaseNotesView struct {
	Seq       int       `json:"seq"`
	Text      string    `json:"text"`      // what to show: the own text, else the generated one
	Generated string    `json:"generated"` // always the generated notes
	Custom    bool      `json:"custom"`
	By        string    `json:"by,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
}

// deployAndPrev finds deploy seq of the app and the one recorded before it.
func (s *Server) deployAndPrev(w http.ResponseWriter, r *http.Request) (*app.App, *store.Deploy, *store.Deploy, bool) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return nil, nil, nil, false
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil {
		httpErr(w, 400, errors.New("seq: a deploy number"))
		return nil, nil, nil, false
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return nil, nil, nil, false
	}
	for i, d := range rs {
		if d.Seq == seq {
			var prev *store.Deploy
			if i > 0 {
				prev = rs[i-1]
			}
			return a, d, prev, true
		}
	}
	httpErr(w, 404, fmt.Errorf("no deploy %d (the last %d are kept)", seq, store.DeploysKeep))
	return nil, nil, nil, false
}

// releaseNotesFor builds the view of deploy d of app a.
func (s *Server) releaseNotesFor(ctx context.Context, a *app.App, d, prev *store.Deploy) (*releaseNotesView, error) {
	id := a.ID
	v := &releaseNotesView{Seq: d.Seq}
	if prev == nil {
		v.Generated = generateReleaseNotes(commitRange{}, nil, true)
	} else {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cr := s.commitsBetween(ctx, a, prev.Commit, d.Commit, false)
		if cr.Available && len(cr.Commits) == 0 && prev.Commit != d.Commit {
			// No commits ahead: the deploy may run older code (a rollback).
			if back := s.commitsBetween(ctx, a, prev.Commit, d.Commit, true); back.Available && len(back.Commits) > 0 {
				cr = back
			}
		}
		v.Generated = generateReleaseNotes(cr, specChanges(prev.Spec, d.Spec), false)
	}
	v.Text = v.Generated
	own, err := s.store.GetReleaseNote(id, d.Seq)
	if err != nil {
		return nil, err
	}
	if own != nil {
		v.Text, v.Custom, v.By, v.Updated = own.Text, true, own.By, own.Updated
	}
	return v, nil
}

// getReleaseNotes: GET /api/apps/{name}/deploys/{seq}/notes.
func (s *Server) getReleaseNotes(w http.ResponseWriter, r *http.Request) {
	a, d, prev, ok := s.deployAndPrev(w, r)
	if !ok {
		return
	}
	v, err := s.releaseNotesFor(r.Context(), a, d, prev)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// putReleaseNotes: PUT /api/apps/{name}/deploys/{seq}/notes {"text"}:
// the deploy's own notes (Markdown, 8 KiB); an empty text removes them,
// so the generated notes show again.
func (s *Server) putReleaseNotes(w http.ResponseWriter, r *http.Request) {
	a, d, prev, ok := s.deployAndPrev(w, r)
	if !ok {
		return
	}
	id := a.ID
	var b struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	text, err := validNote(b.Text)
	if err == nil && len(text) > releaseNoteMax {
		err = fmt.Errorf("text: at most %d KiB (%d bytes)", releaseNoteMax>>10, len(text))
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if text == "" {
		err = s.store.DeleteReleaseNote(id, d.Seq)
	} else {
		err = s.store.PutReleaseNote(id, d.Seq, &store.ReleaseNote{Text: text, By: who(r).Name, Updated: time.Now()})
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.releaseNotesFor(r.Context(), a, d, prev)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}
