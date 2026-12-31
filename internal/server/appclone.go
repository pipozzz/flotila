package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Cloning one app into another environment or project: its spec
// (services, resources, health, cron jobs, config files, labels, release
// command, git source) becomes a new app created through the normal PUT
// as the caller, behind the same gate, so validation, domain claims,
// quotas, policies, signatures, approvals and freezes apply as for any
// new app. Domains are left out unless the body gives new ones. Env
// values and secret config files come along only for the source
// project's admin: a deployer gets the keys with empty values, like
// promote's "keys". Links follow databases by name: a link to db "main"
// becomes a link to the target environment's "main" when it exists and
// is dropped otherwise (the answer lists both).

// cloneBody is POST /api/apps/{name}/clone.
type cloneBody struct {
	// Project and Environment of the clone (default: the source's).
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	// Name of the clone (default: the source's; then project or
	// environment must differ).
	Name string `json:"name,omitempty"`
	// Domains per service name; services not named start without any.
	Domains map[string][]string `json:"domains,omitempty"`
	// EnvValues: copy env values and secret files (default: when the
	// caller is the source project's admin; true otherwise is refused).
	EnvValues *bool `json:"env_values,omitempty"`
	// SuspendCron: the clone's cron entries start suspended.
	SuspendCron bool `json:"suspend_cron,omitempty"`
}

// cloneLink is what became of one database link.
type cloneLink struct {
	From   string `json:"from"`         // the source's database ID
	To     string `json:"to,omitempty"` // the clone's (linked)
	Env    string `json:"env,omitempty"`
	Status string `json:"status"` // linked | dropped
}

// cloneReport is the answer's description of what was copied.
type cloneReport struct {
	Links     []cloneLink `json:"links"`
	EnvKeys   []string    `json:"env_keys"`
	EnvValues bool        `json:"env_values"`
	// Dropped: what the clone does not have ("backup", "env group x",
	// "service web: cors", "service web: file /etc/secret (secret)").
	Dropped []string `json:"dropped"`
}

// cloneSpec is the new app for the body: pure, with the lookups passed
// in (dbIn: a database ID exists; groupIn: an env group of that name
// reaches the target environment).
func cloneSpec(src *app.App, b cloneBody, values bool, dbIn func(id string) bool, groupIn func(name string) bool) (*app.App, cloneReport, error) {
	rep := cloneReport{Links: []cloneLink{}, EnvKeys: []string{}, Dropped: []string{}, EnvValues: values}
	c := *src
	c.ID = app.MakeID(b.Project, b.Environment, b.Name)
	c.Project, c.Environment, c.Name = b.Project, b.Environment, b.Name
	// Platform state of the source, not configuration.
	c.Build, c.Released, c.RepoConfig, c.Signature = "", "", nil, nil
	c.Sleeping, c.Woken, c.Slept, c.Scheduled = nil, nil, nil, nil
	c.Restoring, c.Restarted, c.Filling, c.VolumeMove = nil, "", nil, nil
	c.Paused, c.PausedCounts, c.Resumed = nil, nil, nil
	c.Resolved, c.FilesResolved = nil, nil
	if c.Backup != nil {
		c.Backup = nil // its repository and schedule are the source's; set one up for the clone
		rep.Dropped = append(rep.Dropped, "backup")
	}

	c.Env = map[string]string{}
	for k, v := range src.Env {
		if !values {
			v = ""
		}
		c.Env[k] = v
		rep.EnvKeys = append(rep.EnvKeys, k)
	}
	slices.Sort(rep.EnvKeys)
	c.EnvGroups = nil
	for _, g := range src.EnvGroups {
		if groupIn(g) {
			c.EnvGroups = append(c.EnvGroups, g)
		} else {
			rep.Dropped = append(rep.Dropped, "env group "+g)
		}
	}

	c.Cron = slices.Clone(src.Cron)
	if b.SuspendCron {
		for i := range c.Cron {
			c.Cron[i].Suspended = true
		}
	}
	c.Labels = maps.Clone(src.Labels)

	for n := range b.Domains {
		sv := src.Service(n)
		switch {
		case sv == nil:
			return nil, rep, fmt.Errorf("domains: no service %q", n)
		case sv.Port == 0 || sv.Layer4():
			return nil, rep, fmt.Errorf("domains: service %s is not a web service", n)
		}
	}
	c.Services = slices.Clone(src.Services)
	for i := range c.Services {
		sv := &c.Services[i]
		sv.Domains = slices.Clone(b.Domains[sv.Name])
		if len(sv.Domains) == 0 {
			sv.Domains = nil
			for _, d := range sv.DropDomainSettings() {
				rep.Dropped = append(rep.Dropped, "service "+sv.Name+": "+d)
			}
		}
		// The service's own env like the app's: keys always, values
		// only for the source project's admin.
		if len(sv.Env) > 0 {
			env := map[string]string{}
			for k, v := range sv.Env {
				if !values {
					v = ""
				}
				env[k] = v
				rep.EnvKeys = append(rep.EnvKeys, app.ServiceEnvKey(sv.Name, k))
			}
			sv.Env = env
		}
		if !values {
			for _, p := range sv.SecretFiles() {
				rep.Dropped = append(rep.Dropped, "service "+sv.Name+": file "+p+" (secret)")
			}
			sv.DropSecretFiles()
		}
	}

	slices.Sort(rep.EnvKeys)
	c.Databases = nil
	for _, l := range src.Databases {
		to := app.MakeID(b.Project, b.Environment, app.DBName(l.DB))
		if !dbIn(to) {
			rep.Links = append(rep.Links, cloneLink{From: l.DB, Env: l.Env, Status: "dropped"})
			continue
		}
		nl := l
		nl.DB, nl.Name, nl.Kind = to, "", ""
		nl.EnvParts = maps.Clone(l.EnvParts)
		c.Databases = append(c.Databases, nl)
		rep.Links = append(rep.Links, cloneLink{From: l.DB, To: to, Env: l.Env, Status: "linked"})
	}
	c.DropUnlinkedDependencies()
	if src.Source != nil {
		s := *src.Source
		c.Source = &s
	}
	return &c, rep, nil
}

// cloneApp: POST /api/apps/{name}/clone[?override_freeze=true]. The
// route needs deployer in the source's project; the target's is checked
// here (and again by putApp).
func (s *Server) cloneApp(w http.ResponseWriter, r *http.Request) {
	var b cloneBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	src, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	b.Project = cmp.Or(b.Project, src.Project)
	b.Environment = cmp.Or(b.Environment, src.Environment)
	b.Name = cmp.Or(b.Name, src.Name)
	if b.Project == "" || b.Environment == "" {
		httpErr(w, 422, errors.New("project and environment of the clone are required (the source is not in a project)"))
		return
	}
	for _, v := range [][2]string{{"project", b.Project}, {"environment", b.Environment}, {"app", b.Name}} {
		if err := app.ValidSegment(v[0], v[1]); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	id := who(r)
	if !id.sees(b.Project) {
		httpErr(w, 403, fmt.Errorf("you cannot create apps in project %s (needs deployer)", b.Project))
		return
	}
	p, ok := s.loadProject(w, b.Project)
	if !ok {
		return
	}
	if !slices.Contains(p.Environments, b.Environment) {
		httpErr(w, 422, fmt.Errorf("project %s has no environment %q", b.Project, b.Environment))
		return
	}
	newID := app.MakeID(b.Project, b.Environment, b.Name)
	if newID == src.ID {
		httpErr(w, 422, errors.New("the clone needs another name, environment or project"))
		return
	}
	if _, err := s.store.Get(newID); err == nil {
		httpErr(w, 409, fmt.Errorf("app %s exists", newID))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	admin := src.Project != "" && id.roleIn(src.Project).Allows(auth.Admin) || src.Project == "" && id.global().Allows(auth.Admin)
	values := admin
	if b.EnvValues != nil {
		if *b.EnvValues && !admin {
			httpErr(w, 403, errors.New("env values and secret files are copied only for the source project's admins; leave env_values out to get the keys"))
			return
		}
		values = *b.EnvValues
	}
	dbIn := func(id string) bool { _, err := s.store.GetDB(id); return err == nil }
	groupIn := func(name string) bool {
		for _, env := range []string{b.Environment, ""} {
			if _, err := s.store.GetEnvGroup(b.Project, env, name); err == nil {
				return true
			}
		}
		return false
	}
	c, rep, err := cloneSpec(src, b, values, dbIn, groupIn)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	// Waits for apps the target environment does not have are dropped.
	rep.Dropped = append(rep.Dropped, c.DropDependencies(func(d app.Dependency) bool {
		if d.App == "" {
			return false
		}
		t, err := s.store.GetSpec(app.MakeID(b.Project, b.Environment, d.App))
		return err != nil || dependTarget(t, d.Service) == nil
	})...)
	var tcpUsed map[int]string
	for i := range c.Services {
		for _, slot := range c.Services[i].EdgePortSlots() {
			p := slot.Port
			if *p == 0 {
				continue
			}
			if tcpUsed == nil {
				if tcpUsed, err = s.tcpPorts(""); err != nil {
					httpErr(w, 502, err)
					return
				}
			}
			n, err := freeTCPPort(tcpUsed, newID)
			if err != nil {
				httpErr(w, 409, err)
				return
			}
			*p = app.EdgePortNum(n)
		}
	}
	if c.Builds() && c.Source.GitHub == "" && c.Source.Git == "" {
		// A plain repository's token (connection sources get theirs per build).
		c.Source.Token, _ = s.store.GitToken(render.SystemNamespace, render.BuildJobID(src.ID))
	}

	body, err := json.Marshal(c)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	q := url.Values{}
	if r.URL.Query().Get("override_freeze") == "true" { // admins, through a deploy freeze (audited)
		q.Set("override_freeze", "true")
	}
	target := "/api/apps/" + newID
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), http.MethodPut, target, bytes.NewReader(body))
	req.SetPathValue("name", newID)
	rec := httptest.NewRecorder()
	var held *store.Approval
	s.gated("app.put", s.putApp, &held)(rec, req)
	if rec.Code >= 300 && rec.Code != http.StatusAccepted {
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(rec.Body.String())
		if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
			msg = e.Error
		}
		httpErr(w, rec.Code, errors.New(msg))
		return
	}
	resp := map[string]any{"app": newID, "source": src.ID, "status": "created",
		"links": rep.Links, "env_keys": rep.EnvKeys, "env_values": rep.EnvValues, "dropped": rep.Dropped}
	if held != nil {
		resp["status"], resp["approval"] = "pending approval", held.ID
	} else {
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		for _, k := range []string{"build_id", "eval_id", "warnings", "waiting"} {
			if v, ok := out[k]; ok {
				resp[k] = v
			}
		}
	}
	slog.Info("app cloned", "from", src.ID, "to", newID, "status", resp["status"], "env_values", values, "by", id.Name)
	if held != nil {
		w.WriteHeader(http.StatusAccepted)
	}
	writeJSON(w, resp)
}
