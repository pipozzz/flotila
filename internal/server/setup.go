package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// First-run setup: the steps a new cluster's admin is guided through (the
// UI's Setup page and the Overview's checklist). Whether a step is done is
// read from the cluster every time, so work done elsewhere (the CLI, the
// System or Components page) counts; flotila/setup only keeps what an
// admin skipped and whether the checklist was dismissed.
//
// Before anyone has an account the login screen asks GET /api/login/hint,
// which answers one boolean (no_users) and nothing else.

// setupSteps in the order the Setup page shows them.
var setupSteps = []struct{ ID, Title string }{
	{"admin", "Admin account"},
	{"backups", "Backup repository"},
	{"notifications", "Notification channel"},
	{"registry", "Build registry"},
	{"apps_domain", "Apps domain"},
	{"project", "First project"},
}

func setupStepKnown(id string) bool {
	return slices.ContainsFunc(setupSteps, func(s struct{ ID, Title string }) bool { return s.ID == id })
}

type setupStepView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// State: done (the cluster has it), skipped (an admin chose to go on
	// without it) or todo.
	State   string           `json:"state"`
	Detail  string           `json:"detail,omitempty"`
	Skipped *store.SetupMark `json:"skipped,omitempty"`
}

type setupView struct {
	Steps []setupStepView `json:"steps"`
	Done  int             `json:"done"` // done or skipped
	Total int             `json:"total"`
	// Complete: every step done or skipped.
	Complete  bool             `json:"complete"`
	Dismissed *store.SetupMark `json:"dismissed,omitempty"`
	// NoUsers: nobody has an account yet (only the install token signs in).
	NoUsers bool `json:"no_users"`
}

// setupFacts reads whether each step is done, with a short detail. A fact
// that cannot be read leaves the step not done, with the reason.
func (s *Server) setupFacts(id identity) (map[string]bool, map[string]string, bool) {
	done, detail := map[string]bool{}, map[string]string{}
	noUsers := false
	if users, err := s.store.ListUsers(); err != nil {
		detail["admin"] = "could not check: " + err.Error()
	} else {
		noUsers = len(users) == 0
		var admins []string
		for _, u := range users {
			if u.Role == auth.Admin && !u.Disabled {
				admins = append(admins, u.Name)
			}
		}
		done["admin"] = len(admins) > 0
		switch len(admins) {
		case 0:
			detail["admin"] = "no admin account yet"
		case 1:
			detail["admin"] = "admin " + admins[0]
		default:
			detail["admin"] = fmt.Sprintf("%d admins", len(admins))
		}
	}
	if cfg, err := s.repoConfig(render.RepoPrimary); err != nil {
		detail["backups"] = "could not check: " + err.Error()
	} else if cfg.repository != "" {
		done["backups"], detail["backups"] = true, redactRepo(cfg.repository)
	} else {
		detail["backups"] = "no repository: scheduled backups fail"
	}
	if chs, err := s.store.ListChannels(); err != nil {
		detail["notifications"] = "could not check: " + err.Error()
	} else if len(chs) > 0 {
		names := make([]string, 0, len(chs))
		for _, c := range chs {
			names = append(names, c.Name)
		}
		slices.Sort(names)
		done["notifications"], detail["notifications"] = true, strings.Join(names, ", ")
	} else {
		detail["notifications"] = "no channel: failures and alerts reach nobody"
	}
	if reg := s.buildOpts().Registry; reg != "" {
		host, _, _ := strings.Cut(reg, "/")
		done["registry"], detail["registry"] = true, host
	} else {
		detail["registry"] = "none: apps run images only (no git or local builds)"
	}
	if d, err := s.store.GetAppsDomain(); err != nil {
		detail["apps_domain"] = "could not check: " + err.Error()
	} else if d.Domain != "" {
		done["apps_domain"], detail["apps_domain"] = true, "*."+d.Domain
	} else {
		detail["apps_domain"] = "none: every web app needs its own domain and DNS record"
	}
	if ps, err := s.store.ListProjects(); err != nil {
		detail["project"] = "could not check: " + err.Error()
	} else {
		n := 0
		for _, p := range ps {
			if id.sees(p.Name) {
				n++
			}
		}
		done["project"] = n > 0
		detail["project"] = map[bool]string{true: fmt.Sprintf("%d %s", n, cond(n == 1, "project", "projects")), false: "no project yet"}[n > 0]
	}
	return done, detail, noUsers
}

func (s *Server) setupView(id identity, st *store.Setup) setupView {
	done, detail, noUsers := s.setupFacts(id)
	v := setupView{Steps: []setupStepView{}, Total: len(setupSteps), Dismissed: st.Dismissed, NoUsers: noUsers}
	for _, step := range setupSteps {
		sv := setupStepView{ID: step.ID, Title: step.Title, State: "todo", Detail: detail[step.ID]}
		switch m, skipped := st.Skipped[step.ID]; {
		case done[step.ID]:
			sv.State = "done"
		case skipped:
			sv.State, sv.Skipped = "skipped", &m
		}
		if sv.State != "todo" {
			v.Done++
		}
		v.Steps = append(v.Steps, sv)
	}
	v.Complete = v.Done == v.Total
	return v
}

// GET /api/setup (admin): the steps with their state.
func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.store.GetSetup()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.setupView(who(r), st))
}

// PATCH /api/setup (admin) {"steps": {"<id>": "skipped"|"todo"}, "dismissed": bool}:
// skip a step or take the skip back; hide or show the Overview's checklist.
func (s *Server) patchSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Steps     map[string]string `json:"steps"`
		Dismissed *bool             `json:"dismissed"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpErr(w, 400, fmt.Errorf("body: %v", err))
		return
	}
	if len(body.Steps) == 0 && body.Dismissed == nil {
		httpErr(w, 422, errors.New(`nothing to change: {"steps": {"backups": "skipped"}} or {"dismissed": true}`))
		return
	}
	for id, state := range body.Steps {
		if !setupStepKnown(id) {
			httpErr(w, 422, fmt.Errorf("steps: %q is not a step (admin, backups, notifications, registry, project)", id))
			return
		}
		if state != "skipped" && state != "todo" {
			httpErr(w, 422, fmt.Errorf("steps.%s: %q is not skipped or todo", id, state))
			return
		}
	}
	mark := store.SetupMark{At: time.Now().UTC(), By: who(r).Name}
	st, err := s.store.UpdateSetup(func(st *store.Setup) error {
		for id, state := range body.Steps {
			if state == "todo" {
				delete(st.Skipped, id)
				continue
			}
			if _, ok := st.Skipped[id]; !ok {
				if st.Skipped == nil {
					st.Skipped = map[string]store.SetupMark{}
				}
				st.Skipped[id] = mark
			}
		}
		if body.Dismissed != nil {
			if !*body.Dismissed {
				st.Dismissed = nil
			} else if st.Dismissed == nil {
				st.Dismissed = &mark
			}
		}
		if len(st.Skipped) == 0 {
			st.Skipped = nil
		}
		return nil
	})
	if errors.Is(err, store.ErrConflict) {
		httpErr(w, 409, errors.New("the setup record kept changing; try again"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.setupView(who(r), st))
}

// POST /api/setup/admin (admin) {"username", "password"}: the first admin
// account, created only if the name is free (409 otherwise: an existing
// account's password is never replaced here). Usually called with the
// install token; the UI then signs in with the new password.
func (s *Server) createSetupAdmin(w http.ResponseWriter, r *http.Request) {
	// An admin limited to some projects never makes an admin of all.
	if !who(r).everywhere() {
		httpErr(w, 403, errors.New("only an admin of every project creates admin accounts"))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpErr(w, 400, fmt.Errorf("body: %v", err))
		return
	}
	if err := auth.ValidUsername(body.Username); err != nil {
		httpErr(w, 422, err)
		return
	}
	if body.Username == "root" || body.Username == "dev" {
		httpErr(w, 422, fmt.Errorf("username %q is reserved", body.Username))
		return
	}
	if err := auth.ValidPassword(body.Password); err != nil {
		httpErr(w, 422, err)
		return
	}
	u := &auth.User{Name: body.Username, Role: auth.Admin, Hash: auth.HashPassword(body.Password), Created: time.Now().UTC()}
	if err := s.store.CreateUser(u); err != nil {
		if errors.As(err, new(api.ErrCASConflict)) {
			httpErr(w, 409, fmt.Errorf("user %s exists: sign in as %s, or pick another name", u.Name, u.Name))
			return
		}
		httpErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]string{"name": u.Name, "role": string(u.Role)})
}

// GET /api/login/hint (no sign-in): whether nobody has an account yet, so
// the login screen opens on the install token. Only that boolean leaves
// the server; an error answers false (the usual password form).
func (s *Server) loginHint(w http.ResponseWriter, _ *http.Request) {
	has, err := s.store.HasUsers()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]bool{"no_users": err == nil && !has})
}
