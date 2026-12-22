package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Saved log searches: the log search's filters under a name, a user's own
// (flotila/log-searches/user/<name>) or shared with a project
// (flotila/log-searches/<project>). They hold filters, never LogsQL, and
// each run goes through logFilter with the caller's identity: a saved
// search reads nothing its runner could not search by hand, whoever saved
// it. A shared search is about its project (scope apps), saved and deleted
// by the project's deployers; anyone who sees the project lists it.

var ownerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}$`)

// logSearchQuery is a saved search as the log search's query parameters.
func logSearchQuery(ls *store.LogSearch) url.Values {
	q := url.Values{}
	for k, v := range map[string]string{"scope": ls.Scope, "project": ls.Project, "environment": ls.Environment,
		"app": ls.App, "service": ls.Service, "level": ls.Level, "q": ls.Q, "trace": ls.Trace, "range": ls.Range} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q
}

// validLogSearch normalizes a search and checks it against the identity
// saving it (the filters it could search with).
func validLogSearch(id identity, ls *store.LogSearch) error {
	ls.Name = strings.TrimSpace(ls.Name)
	if ls.Name == "" || len([]rune(ls.Name)) > 60 || strings.IndexFunc(ls.Name, unicode.IsControl) >= 0 {
		return errors.New("name: 1 to 60 characters")
	}
	ls.Q = strings.TrimSpace(ls.Q)
	ls.Trace = strings.ToLower(ls.Trace)
	if ls.Scope == "apps" {
		ls.Scope = ""
	}
	if ls.Range != "" {
		if _, ok := logRanges[ls.Range]; !ok {
			return errors.New("range: 15m, 1h, 6h, 24h or 7d")
		}
	}
	if ls.Shared {
		if ls.Project == "" {
			return errors.New("a shared search needs its project")
		}
		if ls.Scope != "" {
			return errors.New("a shared search is about its project's apps (scope apps)")
		}
		if !id.roleIn(ls.Project).Allows(auth.Deployer) || !id.sees(ls.Project) {
			return fmt.Errorf("sharing searches with project %s needs its deployer role", ls.Project)
		}
	} else if !ownerRe.MatchString(id.Name) {
		return errors.New("private searches need a user account")
	}
	if _, err := logFilter(id, logSearchQuery(ls)); err != nil {
		return err
	}
	return nil
}

// logSearchRule makes a log_match alert rule of a saved search.
func logSearchRule(ls *store.LogSearch, name string, window int) (*store.AlertRule, error) {
	if ls.Scope != "" {
		return nil, errors.New("only searches of apps (scope apps) become alert rules")
	}
	if ls.Trace != "" {
		return nil, errors.New("a search of one trace does not become an alert rule")
	}
	if window == 0 {
		window = 300
		if d, ok := logRanges[ls.Range]; ok && d <= 24*time.Hour {
			window = int(d.Seconds())
		}
	}
	return &store.AlertRule{Name: name, Kind: "log_match", Project: ls.Project, Environment: ls.Environment, App: ls.App,
		Log: &store.LogMatch{Text: ls.Q, Level: ls.Level, Service: ls.Service, Window: window}}, nil
}

type logSearchView struct {
	store.LogSearch
	// Query: the LogsQL filter the search runs as for the caller; Error:
	// why it cannot run for them now (a project no longer theirs).
	Query string `json:"query,omitempty"`
	Error string `json:"error,omitempty"`
}

// visibleLogSearches: the caller's own searches and the shared searches
// of the projects they see (project != "": of that project only).
func (s *Server) visibleLogSearches(id identity, project string) ([]logSearchView, error) {
	var all []store.LogSearch
	if ownerRe.MatchString(id.Name) {
		own, err := s.store.LogSearches(store.LogSearchPath("", id.Name))
		if err != nil {
			return nil, err
		}
		all = append(all, own...)
	}
	projects, err := s.store.LogSearchProjects()
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if !id.sees(p) || (project != "" && p != project) {
			continue
		}
		sh, err := s.store.LogSearches(store.LogSearchPath(p, ""))
		if err != nil {
			return nil, err
		}
		all = append(all, sh...)
	}
	out := []logSearchView{}
	for _, ls := range all {
		if project != "" && ls.Project != project {
			continue
		}
		v := logSearchView{LogSearch: ls}
		if f, err := logFilter(id, logSearchQuery(&ls)); err != nil {
			v.Error = err.Error()
		} else {
			v.Query = f
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b logSearchView) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

// listLogSearches: GET /api/logs/searches?project=
func (s *Server) listLogSearches(w http.ResponseWriter, r *http.Request) {
	out, err := s.visibleLogSearches(who(r), r.URL.Query().Get("project"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"searches": out})
}

// saveLogSearch: POST /api/logs/searches {name, shared, filters}. The
// same name in the same place (the caller's own or the project's shared
// ones) replaces that search.
func (s *Server) saveLogSearch(w http.ResponseWriter, r *http.Request) {
	var ls store.LogSearch
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&ls); err != nil {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	if err := validLogSearch(id, &ls); err != nil {
		httpErr(w, 422, err)
		return
	}
	path := store.LogSearchPath("", id.Name)
	if ls.Shared {
		if _, err := s.store.GetProject(ls.Project); err != nil {
			httpErr(w, 422, fmt.Errorf("project %q: %w", ls.Project, err))
			return
		}
		path = store.LogSearchPath(ls.Project, "")
	}
	now := time.Now().UTC()
	ls.By, ls.Created = id.Name, now
	err := s.store.UpdateLogSearches(path, func(cur []store.LogSearch) ([]store.LogSearch, error) {
		if i := slices.IndexFunc(cur, func(x store.LogSearch) bool { return strings.EqualFold(x.Name, ls.Name) }); i >= 0 {
			ls.ID, ls.Owner, ls.Created = cur[i].ID, cur[i].Owner, cur[i].Created
			cur[i] = ls
			return cur, nil
		}
		if len(cur) >= store.LogSearchesMax {
			return nil, fmt.Errorf("at most %d saved searches here", store.LogSearchesMax)
		}
		ls.ID, ls.Owner = randomHex(6), id.Name
		return append(cur, ls), nil
	})
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	f, _ := logFilter(id, logSearchQuery(&ls))
	writeJSON(w, logSearchView{LogSearch: ls, Query: f})
}

// findLogSearch finds a search the caller lists by its ID, with the path
// of its record.
func (s *Server) findLogSearch(id identity, sid string) (*store.LogSearch, string, error) {
	list, err := s.visibleLogSearches(id, "")
	if err != nil {
		return nil, "", err
	}
	for _, v := range list {
		if v.ID == sid {
			ls := v.LogSearch
			if ls.Shared {
				return &ls, store.LogSearchPath(ls.Project, ""), nil
			}
			return &ls, store.LogSearchPath("", id.Name), nil
		}
	}
	return nil, "", store.ErrNotFound
}

// deleteLogSearch: DELETE /api/logs/searches/{id}: the caller's own, or a
// shared one by a deployer of its project or the user who shared it.
func (s *Server) deleteLogSearch(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	ls, path, err := s.findLogSearch(id, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such saved search"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if ls.Shared && ls.Owner != id.Name && !id.roleIn(ls.Project).Allows(auth.Deployer) {
		httpErr(w, 403, fmt.Errorf("removing project %s's shared searches needs its deployer role", ls.Project))
		return
	}
	err = s.store.UpdateLogSearches(path, func(cur []store.LogSearch) ([]store.LogSearch, error) {
		return slices.DeleteFunc(cur, func(x store.LogSearch) bool { return x.ID == ls.ID }), nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// logSearchAlert: POST /api/logs/searches/{id}/alert {name, threshold,
// window_seconds, for_seconds, channels, escalation} (admin): a log_match
// alert rule counting the search's lines. An existing rule of that name
// is not replaced (409).
func (s *Server) logSearchAlert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string   `json:"name"`
		Threshold  float64  `json:"threshold"`
		Window     int      `json:"window_seconds"`
		For        int      `json:"for_seconds"`
		Channels   []string `json:"channels"`
		Escalation string   `json:"escalation"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	ls, _, err := s.findLogSearch(who(r), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such saved search"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	rule, err := logSearchRule(ls, body.Name, body.Window)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	rule.Threshold, rule.For, rule.Channels, rule.Escalation = body.Threshold, body.For, body.Channels, body.Escalation
	if err := s.validRule(rule); err != nil {
		httpErr(w, 422, err)
		return
	}
	if _, err := s.store.GetAlertRule(rule.Name); err == nil {
		httpErr(w, 409, fmt.Errorf("alert rule %q exists", rule.Name))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.PutAlertRule(rule); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, rule)
}
