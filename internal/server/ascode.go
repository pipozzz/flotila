package server

// Show as code (#789): the record a form describes (or a saved app,
// database or project) as a flotila.yaml fragment, CLI commands, a curl
// request against the API and a Terraform resource, so a form clicked
// through once can be scripted.
//
//	POST /api/as-code {"kind": "app", "id": "shop--production--web"}           a saved app
//	POST /api/as-code {"kind": "app", "id": "shop--production--web", "spec": {…}} the form's body (nothing is read)
//
// Kinds: app, database, project, env_group, alert_rule, check. Nothing is
// stored. Secret values are never printed: env values become ${NAME}
// (flotila.yaml, read from the CLI's environment), "<set me>" (curl) or a
// sensitive Terraform variable; a saved record's are null in the file
// (keep the current value) as the export writes them. Passwords become
// "<set me>", secret file contents, secret header values and secret
// bodies are left out (a PUT without them keeps the stored ones).

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// asCodePlaceholder stands for a secret value in curl bodies and CLI
// commands.
const asCodePlaceholder = "<set me>"

type asCodeRequest struct {
	Kind string `json:"kind"`
	// ID: app/database <project>--<env>--<name>, project name, env group
	// <project>/<name> or <project>/<env>/<name>, alert rule name, check
	// <project>--<name>. Without spec the saved record (app, database,
	// project) is read.
	ID   string          `json:"id,omitempty"`
	Spec json.RawMessage `json:"spec,omitempty"`
}

type asCodeResult struct {
	Kind      string   `json:"kind"`
	YAML      string   `json:"yaml,omitempty"`
	CLI       string   `json:"cli,omitempty"`
	Curl      string   `json:"curl,omitempty"`
	Terraform string   `json:"terraform,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	// Secrets: the env keys whose values were left out.
	Secrets []string `json:"secrets,omitempty"`
	// CLIOnly: the file has ${NAME} placeholders or $${ escapes, which the
	// CLI and the plan page fill in and GitOps does not.
	CLIOnly bool `json:"cli_only,omitempty"`
}

type asCodeErr struct{ msg string }

func (e asCodeErr) Error() string { return e.msg }

func badAsCode(format string, a ...any) error { return asCodeErr{fmt.Sprintf(format, a...)} }

// showAsCode: POST /api/as-code
func (s *Server) showAsCode(w http.ResponseWriter, r *http.Request) {
	var req asCodeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	saved := len(req.Spec) == 0 || string(req.Spec) == "null"
	var (
		res *asCodeResult
		err error
	)
	switch req.Kind {
	case "app":
		res, err = s.appAsCode(r, req, saved)
	case "addon":
		res, err = s.dbAsCode(r, req, saved)
	case "project":
		res, err = s.projectAsCode(r, req, saved)
	case "env_group":
		res, err = s.groupAsCode(r, req, saved)
	case "alert_rule":
		res, err = s.alertRuleAsCode(r, req, saved)
	case "check":
		res, err = s.checkAsCode(r, req, saved)
	default:
		err = badAsCode("kind: app, addon, project, env_group, alert_rule or check")
	}
	var bad asCodeErr
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpErr(w, 404, store.ErrNotFound)
	case errors.As(err, &bad):
		httpErr(w, 422, err)
	case err != nil:
		httpErr(w, 500, err)
	default:
		res.Kind = req.Kind
		sort.Strings(res.Secrets)
		res.Secrets = slices.Compact(res.Secrets)
		writeJSON(w, res)
	}
}

// specInto decodes a form's body.
func specInto(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return badAsCode("spec: %v", err)
	}
	return nil
}

// projectFields: the project's own settings for a file fragment, so that
// applying it changes nothing else of the project (the file is the whole
// truth for what it names). Only for a project the caller sees.
func (s *Server) projectFields(r *http.Request, project string) map[string]any {
	if p, err := s.store.GetProject(project); err == nil && who(r).sees(project) {
		return projectDoc(p)
	}
	return map[string]any{"project": project}
}

// ---- apps

func (s *Server) appAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	a := &app.App{}
	if saved {
		got, err := s.store.Get(req.ID)
		if err != nil {
			return nil, err
		}
		if !who(r).sees(got.Project) {
			return nil, store.ErrNotFound
		}
		a = got
	} else {
		if err := specInto(req.Spec, a); err != nil {
			return nil, err
		}
		if p, e, n := splitID(req.ID); p != "" {
			a.Project, a.Environment, a.Name = p, e, n
		}
	}
	if a.Project == "" || a.Environment == "" || a.Name == "" {
		return nil, badAsCode("id: <project>--<environment>--<name>")
	}
	id := app.MakeID(a.Project, a.Environment, a.Name)
	// A form leaves out the env (the app's, a service's) it keeps: the
	// saved keys then stay null in the file (keep) and out of the API body.
	keepEnv := map[string]bool{} // "": the app's env, else a service's
	if !saved {
		var raw struct {
			Env      json.RawMessage `json:"env"`
			Services []struct {
				Name string          `json:"name"`
				Env  json.RawMessage `json:"env"`
			} `json:"services"`
		}
		json.Unmarshal(req.Spec, &raw)
		if old, err := s.store.Get(id); err == nil && who(r).sees(old.Project) {
			if raw.Env == nil && len(old.Env) > 0 {
				a.Env, keepEnv[""] = keysOnly(old.Env), true
			}
			for i, sv := range raw.Services {
				if os := old.Service(sv.Name); sv.Env == nil && os != nil && len(os.Env) > 0 && i < len(a.Services) {
					a.Services[i].Env, keepEnv[sv.Name] = keysOnly(os.Env), true
				}
			}
		}
	}
	keep := func(v envVar) bool { return saved || keepEnv[v.service] }
	entry := plainMap(canonApp(a, ""))
	res := &asCodeResult{}
	// Env values become placeholders below; a variable may be named token.
	envs := map[string]any{"": entry["env"]}
	delete(entry, "env")
	for i, sv := range entry["services"].([]any) {
		if sm, ok := sv.(map[string]any); ok {
			envs[fmt.Sprint(i)] = sm["env"]
			delete(sm, "env")
		}
	}
	scrubSecrets(entry)
	if envs[""] != nil {
		entry["env"] = envs[""]
	}
	for i, sv := range entry["services"].([]any) {
		if e := envs[fmt.Sprint(i)]; e != nil {
			sv.(map[string]any)["env"] = e
		}
	}
	vars := envVars(entry)
	for _, v := range vars {
		res.Secrets = append(res.Secrets, v.label)
	}
	hasBackupSource := false
	if b, ok := entry["backup"].(map[string]any); ok {
		if src, _ := b["source"].(string); src != "" {
			hasBackupSource = true
		} else {
			delete(b, "source")
		}
	}
	// Basic auth: a stored hash stands for the password (the API keeps it);
	// a typed password is a secret like an env value.
	var pwVars []string
	pwShell := map[string]string{}
	for _, sv := range entry["services"].([]any) {
		sm, _ := sv.(map[string]any)
		users, _ := sm["basic_auth"].([]any)
		for _, u := range users {
			um, _ := u.(map[string]any)
			if _, ok := um["password_hash"]; ok {
				delete(um, "password")
			} else if _, ok := um["password"]; ok {
				n := shellName(fmt.Sprint(sm["name"]), "password", fmt.Sprint(um["user"]))
				pwShell[fmt.Sprint(sm["name"])+"\x00"+fmt.Sprint(um["user"])] = n
				pwVars = append(pwVars, n)
			}
		}
	}

	// flotila.yaml: env values null (saved or kept: keep) or ${NAME}.
	file := cloneJSON(entry).(map[string]any)
	setEnv(file, vars, func(v envVar) any {
		if keep(v) {
			return nil
		}
		return "${" + v.shell + "}"
	})
	if b, ok := file["backup"].(map[string]any); ok && hasBackupSource {
		if saved {
			b["source"] = nil
		} else {
			b["source"] = "${BACKUP_SOURCE}"
		}
	}
	for _, sv := range file["services"].([]any) {
		sm, _ := sv.(map[string]any)
		users, _ := sm["basic_auth"].([]any)
		for _, u := range users {
			um, _ := u.(map[string]any)
			if n, ok := pwShell[fmt.Sprint(sm["name"])+"\x00"+fmt.Sprint(um["user"])]; ok {
				um["password"] = "${" + n + "}"
			}
		}
	}
	doc := s.projectFields(r, a.Project)
	doc["environments"] = map[string]any{a.Environment: map[string]any{"apps": map[string]any{a.Name: file}}}
	var err error
	if res.YAML, res.CLIOnly, err = fileYAML(doc); err != nil {
		return nil, err
	}

	// The API's shape: databases by ID, the address in the body.
	api := cloneJSON(entry).(map[string]any)
	if links, ok := api["addons"].([]any); ok {
		for _, l := range links {
			if m, ok := l.(map[string]any); ok {
				n, _ := m["addon"].(string)
				m["addon"] = app.MakeID(a.Project, a.Environment, n)
			}
		}
	}
	api["project"], api["environment"], api["name"] = a.Project, a.Environment, a.Name

	// curl: a PUT without env (the app's or a service's) or backup source
	// keeps the stored ones, so saved and kept ones are left out.
	body := cloneJSON(api).(map[string]any)
	setEnv(body, vars, func(envVar) any { return asCodePlaceholder })
	if saved || keepEnv[""] {
		delete(body, "env")
	}
	for _, sv := range body["services"].([]any) {
		if sm, _ := sv.(map[string]any); saved || keepEnv[fmt.Sprint(sm["name"])] {
			delete(sm, "env")
		}
	}
	if b, ok := body["backup"].(map[string]any); ok && hasBackupSource {
		if saved {
			delete(b, "source")
		} else {
			b["source"] = asCodePlaceholder
		}
	}
	res.Curl = curlPut("/api/apps/"+url.PathEscape(id), body)
	if saved || len(keepEnv) > 0 {
		res.Notes = append(res.Notes, "curl: env values (and a backup source) are left out of the request, so the saved ones stay.")
	}

	var fromEnv, kept []envVar
	for _, v := range vars {
		if keep(v) {
			kept = append(kept, v)
		} else {
			fromEnv = append(fromEnv, v)
		}
	}
	extra := pwVars
	if hasBackupSource && !saved {
		extra = append(extra, "BACKUP_SOURCE")
	}
	res.CLI = fileCLI(saved, a.Project, fromEnv, extra)
	if len(kept) > 0 {
		res.CLI += "\n# Saved env values are never shown (null in the file keeps them); change one with:\n"
		for _, v := range kept {
			if v.service == "" {
				res.CLI += fmt.Sprintf("flotila env set -a %s %s=%s\n", shq(a.Project+"/"+a.Environment+"/"+a.Name), shq(v.key), shq(asCodePlaceholder))
			} else {
				res.CLI += fmt.Sprintf("flotila env set -a %s -s %s %s=%s\n", shq(a.Project+"/"+a.Environment+"/"+a.Name), shq(v.service), shq(v.key), shq(asCodePlaceholder))
			}
		}
	}

	// Terraform: every env key a sensitive variable (the provider sends
	// the whole map).
	tf := cloneJSON(api).(map[string]any)
	delete(tf, "release")
	delete(tf, "cron")
	var tfVars []string
	setEnv(tf, vars, func(v envVar) any {
		name := tfVarName(v.shell)
		tfVars = append(tfVars, name)
		return hclRaw("var." + name)
	})
	if b, ok := tf["backup"].(map[string]any); ok && hasBackupSource {
		b["source"] = hclRaw("var.backup_source")
		tfVars = append(tfVars, "backup_source")
	}
	for _, sv := range tf["services"].([]any) {
		sm, _ := sv.(map[string]any)
		users, _ := sm["basic_auth"].([]any)
		for _, u := range users {
			um, _ := u.(map[string]any)
			if n, ok := pwShell[fmt.Sprint(sm["name"])+"\x00"+fmt.Sprint(um["user"])]; ok {
				um["password"] = hclRaw("var." + tfVarName(n))
				tfVars = append(tfVars, tfVarName(n))
			}
		}
	}
	res.Terraform = tfResource("flotila_app", a.Name, tf, []string{"project", "environment", "name", "image", "source", "labels", "env", "env_groups", "secret_keys", "not_secret_keys", "addons", "backup", "services"}, tfVars)

	res.Notes = append(res.Notes, appNotes(entry)...)
	return res, nil
}

// tfVarName: a Terraform variable name for an environment variable's.
func tfVarName(shell string) string {
	n := strings.ToLower(shell)
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		n = "v_" + n
	}
	return n
}

func appNotes(entry map[string]any) []string {
	var out []string
	if _, ok := entry["release"]; ok {
		out = append(out, "Terraform: the release command is not in flotila_app; set it in the app's settings or flotila.yaml.")
	}
	if _, ok := entry["cron"]; ok {
		out = append(out, "Terraform: cron entries are not in flotila_app; set them in the app's settings or flotila.yaml.")
	}
	return out
}

// ---- databases

func (s *Server) dbAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	d := &app.Database{}
	if saved {
		got, err := s.store.GetDB(req.ID)
		if err != nil {
			return nil, err
		}
		if !who(r).sees(got.Project) {
			return nil, store.ErrNotFound
		}
		d = got
	} else {
		if err := specInto(req.Spec, d); err != nil {
			return nil, err
		}
		if p, e, n := splitID(req.ID); p != "" {
			d.Project, d.Environment, d.Name = p, e, n
		}
	}
	if d.Project == "" || d.Environment == "" || d.Name == "" {
		return nil, badAsCode("id: <project>--<environment>--<name>")
	}
	if d.Kind == "" {
		return nil, badAsCode("kind: which database")
	}
	id := app.MakeID(d.Project, d.Environment, d.Name)
	entry := plainMap(canonDB(d))
	// The form's settings the export leaves out (putDB keeps them when
	// omitted, but a new database takes them).
	if d.Insights != nil {
		entry["insights"] = d.Insights
	}
	if len(d.Masking) > 0 {
		entry["masking"] = plainList(d.Masking)
	}
	if d.Placement != nil {
		entry["placement"] = plainMap(d.Placement)
	}
	scrubSecrets(entry)
	// Zero values the form did not set are the defaults.
	for _, k := range []string{"version", "cpu", "memory_mb"} {
		if isZero(entry[k]) {
			delete(entry, k)
		}
	}
	res := &asCodeResult{}
	doc := s.projectFields(r, d.Project)
	doc["environments"] = map[string]any{d.Environment: map[string]any{"addons": map[string]any{d.Name: entry}}}
	var err error
	if res.YAML, res.CLIOnly, err = fileYAML(doc); err != nil {
		return nil, err
	}
	body := cloneJSON(entry).(map[string]any)
	body["project"], body["environment"], body["name"] = d.Project, d.Environment, d.Name
	res.Curl = curlPut("/api/addons/"+url.PathEscape(id), body)
	res.CLI = fileCLI(saved, d.Project, nil, nil)
	tf := cloneJSON(body).(map[string]any)
	if p, ok := tf["params"].(map[string]any); ok { // a map of strings in the provider
		for k, v := range p {
			if _, ok := v.(string); !ok {
				p[k] = fmt.Sprint(v)
			}
		}
	}
	res.Terraform = tfResource("flotila_addon", d.Name, tf, []string{"project", "environment", "name", "kind", "version", "cpu", "memory_mb"}, nil)
	res.Notes = append(res.Notes, "The database's password is generated by flotila and never part of its description (flotila addon connect, or a link's DATABASE_URL).")
	return res, nil
}

// ---- projects

func (s *Server) projectAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	p := &app.Project{}
	if saved {
		got, err := s.store.GetProject(req.ID)
		if err != nil {
			return nil, err
		}
		if !who(r).sees(got.Name) {
			return nil, store.ErrNotFound
		}
		p = got
	} else {
		if err := specInto(req.Spec, p); err != nil {
			return nil, err
		}
		if req.ID != "" {
			p.Name = req.ID
		}
	}
	if p.Name == "" {
		return nil, badAsCode("id: the project's name")
	}
	if len(p.Environments) == 0 {
		p.Environments = []string{"production"}
	}
	fields := plainMap(projectDoc(p))
	scrubSecrets(fields)
	envs := map[string]any{}
	for _, e := range p.Environments {
		if !isPreview(e) {
			envs[e] = map[string]any{}
		}
	}
	res := &asCodeResult{}
	doc := cloneJSON(fields).(map[string]any)
	doc["environments"] = envs
	var err error
	if res.YAML, res.CLIOnly, err = fileYAML(doc); err != nil {
		return nil, err
	}
	body := cloneJSON(fields).(map[string]any)
	delete(body, "project")
	body["description"] = p.Description
	body["environments"] = slices.Clone(p.Environments) // a PUT removes the ones it leaves out
	res.Curl = curlPut("/api/projects/"+url.PathEscape(p.Name), body)
	res.CLI = fileCLI(saved, p.Name, nil, nil)
	tf := cloneJSON(body).(map[string]any)
	tf["name"] = p.Name
	if logs, ok := tf["logs"].(map[string]any); ok {
		if ex, ok := logs["exclude"]; ok {
			tf["log_exclusions"] = ex
		}
		delete(tf, "logs")
	}
	if tf["description"] == "" {
		delete(tf, "description")
	}
	res.Terraform = tfResource("flotila_project", p.Name, tf, []string{"name", "description", "environments"}, nil)
	res.Notes = append(res.Notes, "flotila apply adds environments and never removes one; apps, databases and env groups the file leaves out are kept unless you pass -prune.")
	return res, nil
}

// ---- env groups

func (s *Server) groupAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	if saved {
		return nil, badAsCode("env_group: give the form's spec")
	}
	var spec struct {
		Description string             `json:"description"`
		Env         map[string]*string `json:"env"`
	}
	if err := specInto(req.Spec, &spec); err != nil {
		return nil, err
	}
	// A null value keeps the stored one (a form that leaves the values).
	g := app.EnvGroup{Description: spec.Description, Env: map[string]string{}}
	kept := map[string]bool{}
	for k, v := range spec.Env {
		if v == nil {
			kept[k] = true
			g.Env[k] = ""
		} else {
			g.Env[k] = *v
		}
	}
	parts := strings.Split(req.ID, "/")
	switch len(parts) {
	case 2:
		g.Project, g.Environment, g.Name = parts[0], "", parts[1]
	case 3:
		g.Project, g.Environment, g.Name = parts[0], parts[1], parts[2]
	}
	if g.Project == "" || g.Name == "" {
		return nil, badAsCode("id: <project>/<name> or <project>/<environment>/<name>")
	}
	for k := range g.Env {
		if !app.ValidEnvName(k) {
			return nil, badAsCode("env: %q is not a variable name", k)
		}
	}
	res := &asCodeResult{}
	env := map[string]any{}
	keys := slices.Sorted(maps.Keys(g.Env))
	vars := make([]envVar, 0, len(keys))
	for _, k := range keys {
		v := envVar{key: k, shell: k, label: k}
		if isRefValue(g.Env[k]) {
			env[k] = g.Env[k]
			continue
		}
		res.Secrets = append(res.Secrets, k)
		if kept[k] {
			env[k] = nil
			continue
		}
		vars = append(vars, v)
		env[k] = "${" + k + "}"
	}
	file := map[string]any{}
	if g.Description != "" {
		file["description"] = g.Description
	}
	if len(env) > 0 {
		file["env"] = env
	}
	doc := s.projectFields(r, g.Project)
	if g.Environment == "" {
		doc["env_groups"] = map[string]any{g.Name: file}
		doc["environments"] = s.envsField(g.Project)
	} else {
		doc["environments"] = map[string]any{g.Environment: map[string]any{"env_groups": map[string]any{g.Name: file}}}
	}
	var err error
	if res.YAML, res.CLIOnly, err = fileYAML(doc); err != nil {
		return nil, err
	}
	body := map[string]any{"description": g.Description}
	benv := map[string]any{}
	for k, v := range env {
		if s, _ := v.(string); isRefValue(s) {
			benv[k] = s
		} else {
			benv[k] = asCodePlaceholder
		}
	}
	if len(kept) == 0 {
		body["env"] = benv // left out: the stored values stay
	}
	path := "/api/projects/" + url.PathEscape(g.Project) + "/env-groups/" + url.PathEscape(g.Name)
	if g.Environment != "" {
		path += "?environment=" + url.QueryEscape(g.Environment)
	}
	res.Curl = curlPut(path, body)
	res.CLI = fileCLI(false, g.Project, vars, nil)
	if len(env) > len(kept) {
		ref := g.Project + "/" + g.Name
		if g.Environment != "" {
			ref = g.Project + "/" + g.Environment + "/" + g.Name
		}
		res.CLI += "\n# Or without a file (creates the group; the description is set in the UI or the file):\nflotila env set -g " + shq(ref)
		for _, k := range slices.Sorted(maps.Keys(env)) {
			if kept[k] {
				continue
			}
			v := asCodePlaceholder
			if s, _ := env[k].(string); isRefValue(s) {
				v = s
			}
			res.CLI += " " + k + "=" + shq(v)
		}
		res.CLI += "\n"
	}
	tf := map[string]any{"project": g.Project, "name": g.Name}
	if g.Environment != "" {
		tf["environment"] = g.Environment
	}
	if g.Description != "" {
		tf["description"] = g.Description
	}
	var tfVars []string
	tenv := map[string]any{}
	for k, v := range env {
		if s, _ := v.(string); isRefValue(s) {
			tenv[k] = s
			continue
		}
		name := tfVarName(k)
		tfVars = append(tfVars, name)
		tenv[k] = hclRaw("var." + name)
	}
	if len(tenv) > 0 {
		tf["env"] = tenv
	}
	tfName := g.Name
	if g.Environment != "" {
		tfName = g.Name + "_" + g.Environment
	}
	res.Terraform = tfResource("flotila_env_group", tfName, tf, []string{"project", "environment", "name", "description", "env"}, tfVars)
	return res, nil
}

func keysOnly(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k := range m {
		out[k] = ""
	}
	return out
}

// envsField is the file's environments for what belongs to the whole
// project: they are named (a file has at least one) and stay as they are.
func (s *Server) envsField(project string) map[string]any {
	out := map[string]any{}
	if p, err := s.store.GetProject(project); err == nil {
		for _, e := range p.Environments {
			if !isPreview(e) {
				out[e] = map[string]any{}
			}
		}
	}
	if len(out) == 0 {
		out["production"] = map[string]any{}
	}
	return out
}

// namedYAML is a file with one entry of a project's named list.
func (s *Server) namedYAML(r *http.Request, res *asCodeResult, project, list, name string, entry map[string]any) (err error) {
	doc := s.projectFields(r, project)
	doc["environments"] = s.envsField(project)
	doc[list] = map[string]any{name: entry}
	res.YAML, res.CLIOnly, err = fileYAML(doc)
	res.CLI = fileCLI(false, project, nil, nil)
	return err
}

// ---- alert rules and uptime checks: the file and the API

func (s *Server) alertRuleAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	if saved {
		return nil, badAsCode("alert_rule: give the form's spec")
	}
	var rule store.AlertRule
	if err := specInto(req.Spec, &rule); err != nil {
		return nil, err
	}
	if req.ID != "" {
		rule.Name = req.ID
	}
	if rule.Name == "" {
		return nil, badAsCode("id: the rule's name")
	}
	body := plainMap(rule)
	scrubSecrets(body)
	res := &asCodeResult{Curl: curlPut("/api/alerts/rules/"+url.PathEscape(rule.Name), body)}
	if !fileRule(&rule, rule.Project) || rule.Project == "" {
		res.Notes = []string{"flotila.yaml holds a project's own rules; the built-in ones and rules for every project are set here or with the API."}
		return res, nil
	}
	entry := maps.Clone(body)
	delete(entry, "name")
	delete(entry, "project")
	return res, s.namedYAML(r, res, rule.Project, "alerts", rule.Name, entry)
}

func (s *Server) checkAsCode(r *http.Request, req asCodeRequest, saved bool) (*asCodeResult, error) {
	if saved {
		return nil, badAsCode("check: give the form's spec")
	}
	var c store.Check
	if err := specInto(req.Spec, &c); err != nil {
		return nil, err
	}
	if p, n, ok := strings.Cut(req.ID, app.Sep); ok {
		c.Project, c.Name = p, n
	}
	if c.Project == "" || c.Name == "" {
		return nil, badAsCode("id: <project>--<name>")
	}
	body := plainMap(c)
	for _, k := range []string{"id", "token", "created_by", "created"} {
		delete(body, k)
	}
	delete(body, "project")
	delete(body, "name")
	scrubSecrets(body)
	entry := maps.Clone(body)
	body["project"], body["name"] = c.Project, c.Name
	res := &asCodeResult{Curl: curlPut("/api/checks/"+url.PathEscape(c.Project+app.Sep+c.Name), body)}
	if err := s.namedYAML(r, res, c.Project, "checks", c.Name, entry); err != nil {
		return nil, err
	}
	if c.Type == "heartbeat" {
		res.Notes = append(res.Notes, "The response's ping_path is the heartbeat's secret URL.")
	}
	return res, nil
}

// ---- secrets

// envVar is one env value left out: where it is and the names it gets.
type envVar struct {
	service string // "" = the app's own env
	key     string
	shell   string // the environment variable flotila.yaml reads it from
	label   string // as shown: KEY, <service>:KEY
}

var refValueRe = regexp.MustCompile(`^\$\{\{[^{}]+\}\}$`)

// isRefValue: a value that is only a reference (${{db.URL}},
// ${{secret:store:path#key}}) names a secret without being one.
func isRefValue(v string) bool { return refValueRe.MatchString(v) }

var shellUnsafe = regexp.MustCompile(`[^A-Za-z0-9_]+`)

func shellName(parts ...string) string {
	return strings.Trim(strings.ToUpper(shellUnsafe.ReplaceAllString(strings.Join(parts, "_"), "_")), "_")
}

// envVars lists the env values of an app's file entry that are not
// references: the app's and each service's (a sidecar's env is stored in
// the record and exported as it is).
func envVars(entry map[string]any) []envVar {
	var out []envVar
	add := func(env any, service, label string, shellParts ...string) {
		m, ok := env.(map[string]any)
		if !ok {
			return
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if s, ok := m[k].(string); ok && isRefValue(s) {
				continue
			}
			l := k
			if label != "" {
				l = label + ":" + k
			}
			out = append(out, envVar{service: service, key: k, label: l, shell: shellName(append(shellParts, k)...)})
		}
	}
	add(entry["env"], "", "")
	svcs, _ := entry["services"].([]any)
	for _, sv := range svcs {
		sm, _ := sv.(map[string]any)
		name, _ := sm["name"].(string)
		add(sm["env"], name, name, name)
	}
	// Distinct names: an app key A_B and service a's key B would meet.
	used := map[string]int{}
	for i := range out {
		base := out[i].shell
		up := strings.ToUpper(base)
		if used[up]++; used[up] > 1 {
			out[i].shell = fmt.Sprintf("%s_%d", base, used[up])
		}
	}
	return out
}

// setEnv replaces the values envVars found with what to gives them.
func setEnv(entry map[string]any, vars []envVar, to func(envVar) any) {
	envOf := func(v envVar) map[string]any {
		if v.service == "" {
			m, _ := entry["env"].(map[string]any)
			return m
		}
		svcs, _ := entry["services"].([]any)
		for _, sv := range svcs {
			if sm, _ := sv.(map[string]any); sm["name"] == v.service {
				m, _ := sm["env"].(map[string]any)
				return m
			}
		}
		return nil
	}
	for _, v := range vars {
		if m := envOf(v); m != nil {
			m[v.key] = to(v)
		}
	}
}

// scrubSecrets removes what is secret anywhere in a description: git
// tokens, secret file contents, secret header values and secret bodies
// (a PUT without them keeps the stored ones), and turns plain passwords
// (basic auth) into the placeholder.
func scrubSecrets(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "token")
		if p, ok := x["password"].(string); ok && p != "" {
			x["password"] = asCodePlaceholder
		}
		if x["secret"] == true {
			delete(x, "content")
			delete(x, "value")
		}
		if x["body_secret"] == true {
			delete(x, "body")
		}
		// Headers that are always secret (uptime check steps).
		if n, ok := x["name"].(string); ok {
			if _, has := x["value"]; has && sensitiveHeader(n) {
				delete(x, "value")
			}
		}
		for _, e := range x {
			scrubSecrets(e)
		}
	case []any:
		for _, e := range x {
			scrubSecrets(e)
		}
	}
}

// ---- rendering

// plainMap turns a value into JSON's maps and slices.
func plainMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func plainList(v any) []any {
	b, _ := json.Marshal(v)
	var l []any
	json.Unmarshal(b, &l)
	return l
}

func cloneJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = cloneJSON(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = cloneJSON(e)
		}
		return s
	}
	return v
}

func isZero(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case float64:
		return x == 0
	}
	return false
}

// asCodeVarRe is what the CLI's interpolation replaces (cmd/flotila/cli.go).
var asCodeVarRe = regexp.MustCompile(`\$\$\{|\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// fileYAML prints a file. Strings other than the placeholders it made
// (generated: exactly "${NAME}") have a literal ${ written as $${, so the
// CLI keeps them; cliOnly reports placeholders or escapes, which the CLI and
// the plan page fill in (GitOps takes the file as it is).
func fileYAML(doc map[string]any) (out string, cliOnly bool, err error) {
	placeholder := regexp.MustCompile(`^\$\{[A-Z_][A-Z0-9_]*\}$`)
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			if placeholder.MatchString(x) {
				cliOnly = true
				return x
			}
			if asCodeVarRe.MatchString(x) {
				cliOnly = true
				return strings.ReplaceAll(x, "${", "$${")
			}
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	walk(doc)
	js, err := json.Marshal(doc)
	if err != nil {
		return "", false, err
	}
	y, err := yamlx.FromJSON(js)
	if err != nil {
		return "", false, err
	}
	head := "# flotila.yaml: flotila plan / flotila apply (or paste it into a project's file).\n"
	if cliOnly {
		head = "# flotila.yaml for the CLI: flotila plan / flotila apply read ${NAME} from the environment\n# ($${ is a literal ${); the plan page asks for them, GitOps does not read them.\n"
	}
	return head + string(y), cliOnly, nil
}

// fileCLI: the CLI applies flotila.yaml; ${NAME} in it comes from the
// environment.
func fileCLI(saved bool, project string, vars []envVar, extra []string) string {
	var b strings.Builder
	if saved {
		fmt.Fprintf(&b, "# The whole project as a file:\nflotila export %s -o flotila.yaml\n\n", shq(project))
	}
	b.WriteString("# Save the flotila.yaml tab as flotila.yaml, then:\n")
	{
		var names []string
		for _, v := range vars {
			names = append(names, v.shell)
		}
		names = append(names, extra...)
		if len(names) > 0 {
			b.WriteString("# the file reads ${NAME} from the environment:\n")
			for _, n := range names {
				fmt.Fprintf(&b, "export %s=%s\n", n, shq(asCodePlaceholder))
			}
		}
	}
	b.WriteString("flotila plan -f flotila.yaml\nflotila apply -f flotila.yaml\n")
	return b.String()
}

func curlPut(path string, body any) string {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(body)
	js := strings.TrimSuffix(buf.String(), "\n")
	return fmt.Sprintf("curl -fsS -X PUT \"$FLOTILA_URL%s\" \\\n  -H \"Authorization: Bearer $FLOTILA_TOKEN\" \\\n  -H 'Content-Type: application/json' \\\n  --data-binary @- <<'EOF'\n%s\nEOF\n", shellDQ(path), js)
}

// shellDQ escapes text for inside double quotes.
func shellDQ(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")
	return r.Replace(s)
}

var shSafe = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+-]+$`)

// shq quotes a word for a POSIX shell.
func shq(s string) string {
	if shSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// hclRaw is an HCL expression printed as is (var.x).
type hclRaw string

var hclIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

func tfName(s string) string {
	n := shellUnsafe.ReplaceAllString(s, "_")
	if n == "" || (n[0] >= '0' && n[0] <= '9') {
		n = "_" + n
	}
	return n
}

// tfResource prints a resource: the first attributes in order, then the
// rest sorted, with a sensitive variable for each name in vars.
func tfResource(typ, name string, attrs map[string]any, first []string, vars []string) string {
	var b strings.Builder
	slices.Sort(vars)
	for _, v := range slices.Compact(vars) {
		fmt.Fprintf(&b, "variable %q {\n  type      = string\n  sensitive = true\n}\n\n", v)
	}
	fmt.Fprintf(&b, "resource %q %q {\n", typ, tfName(name))
	keys := slices.Sorted(maps.Keys(attrs))
	sort.SliceStable(keys, func(i, j int) bool {
		pi, pj := slices.Index(first, keys[i]), slices.Index(first, keys[j])
		if pi < 0 {
			pi = len(first)
		}
		if pj < 0 {
			pj = len(first)
		}
		return pi < pj
	})
	writeAttrs(&b, attrs, keys, 0)
	b.WriteString("}\n")
	return b.String()
}

func hclKey(k string) string {
	if hclIdent.MatchString(k) {
		return k
	}
	return hclString(k)
}

func hclString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case (c == '$' || c == '%') && i+1 < len(s) && s[i+1] == '{':
			b.WriteByte(c) // $${ and %%{ are a literal ${ and %{
			b.WriteByte(c)
		case c < 0x20:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// writeAttrs prints a block's or object's attributes one per line, the
// equals signs of consecutive one-line values aligned as terraform fmt
// does.
func writeAttrs(b *strings.Builder, m map[string]any, keys []string, depth int) {
	pad := strings.Repeat("  ", depth+1)
	vals := make([]string, len(keys))
	for i, k := range keys {
		var vb strings.Builder
		writeHCL(&vb, m[k], depth+1)
		vals[i] = vb.String()
	}
	for i := 0; i < len(keys); {
		j, width := i, 0
		for j < len(keys) && !strings.Contains(vals[j], "\n") {
			width = max(width, len(hclKey(keys[j])))
			j++
		}
		if j == i { // a multi-line value stands alone
			fmt.Fprintf(b, "%s%s = %s\n", pad, hclKey(keys[i]), vals[i])
			i++
			continue
		}
		for ; i < j; i++ {
			fmt.Fprintf(b, "%s%-*s = %s\n", pad, width, hclKey(keys[i]), vals[i])
		}
	}
}

func writeHCL(b *strings.Builder, v any, depth int) {
	pad := strings.Repeat("  ", depth)
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case hclRaw:
		b.WriteString(string(x))
	case string:
		b.WriteString(hclString(x))
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case float64:
		b.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
	case []string:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = e
		}
		writeHCL(b, s, depth)
	case []any:
		if len(x) == 0 {
			b.WriteString("[]")
			return
		}
		scalar := true
		for _, e := range x {
			switch e.(type) {
			case map[string]any, []any:
				scalar = false
			}
		}
		if scalar {
			b.WriteString("[")
			for i, e := range x {
				if i > 0 {
					b.WriteString(", ")
				}
				writeHCL(b, e, depth)
			}
			b.WriteString("]")
			return
		}
		b.WriteString("[\n")
		for _, e := range x {
			b.WriteString(pad + "  ")
			writeHCL(b, e, depth+1)
			b.WriteString(",\n")
		}
		b.WriteString(pad + "]")
	case map[string]any:
		if len(x) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		writeAttrs(b, x, slices.Sorted(maps.Keys(x)), depth)
		b.WriteString(pad + "}")
	default:
		b.WriteString(hclString(fmt.Sprint(x)))
	}
}
