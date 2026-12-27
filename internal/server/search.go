package server

// Global search (GET /api/search): projects, environments, apps, their
// services and domains, databases, status pages, uptime checks, and for
// admins users and teams, by name; the text of app and database notes
// (notes.go), ranked at most as a word match so names come first. Scoped exactly like the list endpoints
// (identity.sees per record; users and teams only for admins), read with
// stale reads, one pass over the records: no Nomad job or allocation calls.
// The UI's command palette, `flotila open TERM` and MCP `search` use it.

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

const (
	searchMaxQuery     = 100 // characters
	searchDefaultLimit = 20
	searchMaxLimit     = 50
	searchPerType      = 8
)

// Match ranks: higher is better, 0 is no match.
const (
	rankSubstring = 1 + iota
	rankWord
	rankPrefix
	rankExact
)

// searchTypes orders the types at equal rank (what people look for most).
var searchTypes = []string{"app", "database", "project", "environment", "service", "domain", "status_page", "check", "note", "team", "user"}

type searchResult struct {
	Type        string `json:"type"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle,omitempty"`
	URL         string `json:"url"` // the UI's hash route
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	// Match: exact, prefix, word or substring.
	Match string `json:"match"`
	rank  int
}

var matchNames = [...]string{rankSubstring: "substring", rankWord: "word", rankPrefix: "prefix", rankExact: "exact"}

// matchRank ranks how s matches q (q lowercased): the whole of it, its
// start, the start of a word in it (after a character that is not a letter
// or digit: "-", ".", "/", " "), or anywhere.
func matchRank(q, s string) int {
	s = strings.ToLower(s)
	switch {
	case q == "" || s == "":
		return 0
	case s == q:
		return rankExact
	case strings.HasPrefix(s, q):
		return rankPrefix
	}
	best := 0
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], q)
		if j < 0 {
			break
		}
		j += i
		best = rankSubstring
		if r, _ := utf8.DecodeLastRuneInString(s[:j]); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return rankWord
		}
		_, n := utf8.DecodeRuneInString(s[j:])
		i = j + n
	}
	return best
}

// bestRank is the best rank of q over keys.
func bestRank(q string, keys ...string) int {
	r := 0
	for _, k := range keys {
		r = max(r, matchRank(q, k))
	}
	return r
}

// searchSet collects matches per type, capped when finished.
type searchSet map[string][]searchResult

func (ss searchSet) add(rank int, r searchResult) {
	if rank <= 0 {
		return
	}
	r.rank, r.Match = rank, matchNames[rank]
	ss[r.Type] = append(ss[r.Type], r)
}

// results: the best perType of each type, then the best limit overall
// (rank, then the type's order, then the title); truncated when any
// match was left out.
func (ss searchSet) results(perType, limit int) ([]searchResult, bool) {
	byRank := func(a, b searchResult) int {
		return cmp.Or(b.rank-a.rank,
			slices.Index(searchTypes, a.Type)-slices.Index(searchTypes, b.Type),
			cmp.Compare(len(a.Title), len(b.Title)),
			strings.Compare(a.Title, b.Title), strings.Compare(a.ID, b.ID))
	}
	out, truncated := []searchResult{}, false
	for _, l := range ss {
		slices.SortFunc(l, byRank)
		if len(l) > perType {
			l, truncated = l[:perType], true
		}
		out = append(out, l...)
	}
	slices.SortFunc(out, byRank)
	if len(out) > limit {
		out, truncated = out[:limit], true
	}
	return out, truncated
}

// idProject is the project of a "<project>--<env>--<name>" ID without
// reading its record ("", false for old records named just by name).
func idProject(id string) (string, bool) {
	if parts := strings.Split(id, app.Sep); len(parts) == 3 {
		return parts[0], true
	}
	return "", false
}

// readEach reads the records of ids with a few reads at a time, keeping
// the order; records that fail to read are left out (like the lists do).
func readEach[T any](ids []string, get func(string) (T, error)) []T {
	got := make([]T, len(ids))
	ok := make([]bool, len(ids))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if v, err := get(id); err == nil {
				got[i], ok[i] = v, true
			}
		}()
	}
	wg.Wait()
	out := make([]T, 0, len(ids))
	for i := range got {
		if ok[i] {
			out = append(out, got[i])
		}
	}
	return out
}

func searchParams(r *http.Request) (q string, limit int, err error) {
	q = strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return "", 0, errors.New("q: what to search for")
	}
	if utf8.RuneCountInString(q) > searchMaxQuery {
		return "", 0, errors.New("q: at most 100 characters")
	}
	limit = searchDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > searchMaxLimit {
			return "", 0, errors.New("limit: 1 to 50")
		}
	}
	return q, limit, nil
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q, limit, err := searchParams(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	res, truncated, err := s.searchFor(who(r), q, limit)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"query": q, "results": res, "truncated": truncated})
}

// searchFor runs a search as id (q trimmed, 1-100 characters).
func (s *Server) searchFor(id identity, q string, limit int) ([]searchResult, bool, error) {
	ql := strings.ToLower(q)
	// A query with "/" also matches paths: project/environment[/name].
	paths := strings.Contains(ql, "/")
	path := func(parts ...string) string {
		if !paths {
			return ""
		}
		return strings.Join(parts, "/")
	}
	where := func(p, e string) string { return p + " / " + e }
	ss := searchSet{}

	projects, err := s.store.ListProjects()
	if err != nil {
		return nil, false, err
	}
	for _, p := range projects {
		if !id.sees(p.Name) {
			continue
		}
		u := "#/"
		if len(p.Environments) > 0 {
			u = envURL(p.Name, p.Environments[0])
		}
		sub := p.Description
		if sub == "" {
			sub = strconv.Itoa(len(p.Environments)) + " environments"
		}
		ss.add(matchRank(ql, p.Name), searchResult{Type: "project", ID: p.Name, Title: p.Name, Subtitle: sub, URL: u, Project: p.Name})
		for _, e := range p.Environments {
			ss.add(bestRank(ql, e, path(p.Name, e)), searchResult{Type: "environment", ID: p.Name + "/" + e, Title: where(p.Name, e),
				Subtitle: "environment", URL: envURL(p.Name, e), Project: p.Name, Environment: e})
		}
	}

	// Apps and databases: skip records of projects the caller cannot see
	// before reading them (the ID names the project).
	visible := func(ids []string) []string {
		return slices.DeleteFunc(ids, func(x string) bool {
			p, ok := idProject(x)
			return ok && !id.sees(p)
		})
	}
	appIDs, err := s.store.List()
	if err != nil {
		return nil, false, err
	}
	owners := map[string]searchResult{} // note owners the caller sees, by ID
	for _, a := range readEach(visible(appIDs), s.store.GetSpec) {
		if !id.sees(a.Project) {
			continue
		}
		owners[a.ID] = searchResult{Title: a.Name, Subtitle: "app · " + where(a.Project, a.Environment), URL: "#/apps/" + url.PathEscape(a.ID),
			Project: a.Project, Environment: a.Environment}
		u := "#/apps/" + url.PathEscape(a.ID)
		ss.add(bestRank(ql, a.Name, path(a.Project, a.Environment, a.Name)), searchResult{Type: "app", ID: a.ID, Title: a.Name,
			Subtitle: where(a.Project, a.Environment), URL: u, Project: a.Project, Environment: a.Environment})
		seen := map[string]bool{}
		for _, sv := range a.Services {
			if sv.Name != a.Name {
				ss.add(matchRank(ql, sv.Name), searchResult{Type: "service", ID: a.ID + "/" + sv.Name, Title: sv.Name,
					Subtitle: "service of " + a.Name + " · " + where(a.Project, a.Environment), URL: u, Project: a.Project, Environment: a.Environment})
			}
			for _, d := range sv.Domains {
				if seen[d] {
					continue
				}
				seen[d] = true
				ss.add(matchRank(ql, d), searchResult{Type: "domain", ID: d, Title: d,
					Subtitle: a.Name + " · " + where(a.Project, a.Environment), URL: u, Project: a.Project, Environment: a.Environment})
			}
		}
	}

	dbIDs, err := s.store.ListDBs()
	if err != nil {
		return nil, false, err
	}
	for _, d := range readEach(visible(dbIDs), s.store.GetDB) {
		if !id.sees(d.Project) {
			continue
		}
		owners[d.ID] = searchResult{Title: d.Name, Subtitle: "database · " + where(d.Project, d.Environment), URL: "#/addons/" + url.PathEscape(d.ID),
			Project: d.Project, Environment: d.Environment}
		ss.add(bestRank(ql, d.Name, path(d.Project, d.Environment, d.Name)), searchResult{Type: "database", ID: d.ID, Title: d.Name,
			Subtitle: d.Kind + " · " + where(d.Project, d.Environment), URL: "#/addons/" + url.PathEscape(d.ID), Project: d.Project, Environment: d.Environment})
	}

	// Notes of the apps and databases above (one read per note).
	noteIDs, err := s.store.NoteIDs()
	if err != nil {
		return nil, false, err
	}
	noteIDs = slices.DeleteFunc(noteIDs, func(x string) bool { _, ok := owners[x]; return !ok })
	for _, n := range readEach(noteIDs, s.store.GetNoteStale) {
		o := owners[n.ID]
		ss.add(min(matchRank(ql, n.Text), rankWord), searchResult{Type: "note", ID: n.ID, Title: o.Title + " notes",
			Subtitle: noteSnippet(n.Text, ql, 80), URL: o.URL, Project: o.Project, Environment: o.Environment})
	}

	pages, err := s.store.ListStatusPages()
	if err != nil {
		return nil, false, err
	}
	for _, p := range pages {
		if id.sees(p.Project) {
			ss.add(bestRank(ql, p.Name, p.Title, p.Domain), searchResult{Type: "status_page", ID: p.Name, Title: cmp.Or(p.Title, p.Name),
				Subtitle: "status page · " + p.Project, URL: "#/uptime/pages/" + url.PathEscape(p.Name), Project: p.Project})
		}
	}
	checks, err := s.store.ListChecks()
	if err != nil {
		return nil, false, err
	}
	for _, c := range checks {
		if id.sees(c.Project) {
			ss.add(bestRank(ql, c.Name, c.Target), searchResult{Type: "check", ID: c.ID, Title: c.Name,
				Subtitle: c.Type + " check · " + c.Project, URL: "#/uptime/checks/" + url.PathEscape(c.ID), Project: c.Project})
		}
	}

	// Users and teams: what GET /api/users and /api/teams show, admins only.
	if id.Role.Allows(auth.Admin) {
		users, err := s.store.ListUsers()
		if err != nil {
			return nil, false, err
		}
		for _, u := range users {
			ss.add(matchRank(ql, u.Name), searchResult{Type: "user", ID: u.Name, Title: u.Name, Subtitle: string(u.Role), URL: "#/users"})
		}
		teams, err := s.store.ListTeams()
		if err != nil {
			return nil, false, err
		}
		for _, t := range teams {
			ss.add(matchRank(ql, t.Name), searchResult{Type: "team", ID: t.Name, Title: t.Name, Subtitle: cmp.Or(t.Description, "team"), URL: "#/users"})
		}
	}
	res, truncated := ss.results(searchPerType, limit)
	return res, truncated, nil
}

func envURL(p, e string) string { return "#/p/" + url.PathEscape(p) + "/" + url.PathEscape(e) }
