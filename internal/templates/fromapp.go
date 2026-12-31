package templates

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// How an env key of the app becomes part of a template (FromApp).
const (
	EnvInput  = "input"  // a param; its default is the current value with IncludeValues
	EnvSecret = "secret" // a secret param: generated at deploy, never a default
	EnvOmit   = "omit"   // left out of the template
)

// FromAppOptions: what FromApp makes of an app.
type FromAppOptions struct {
	Name        string // template name; default: the app's name
	Title       string
	Description string
	// IncludeValues puts the current values of input env keys in as their
	// defaults. Secret keys never carry a value.
	IncludeValues bool
	// Env: per env key EnvInput, EnvSecret or EnvOmit; missing keys follow
	// SecretKey.
	Env map[string]string
}

// Input is one param of a template made from an app, with where it comes
// from, for the preview.
type Input struct {
	Param
	Kind string `json:"kind"`          // env, secret, domain, literal
	Key  string `json:"key,omitempty"` // env key or the app's domain
	// HasValue: the app has a value the default could carry (input env).
	HasValue bool `json:"has_value,omitempty"`
}

// Draft is a template made from an app.
type Draft struct {
	Template *Template `json:"template"`
	YAML     string    `json:"yaml"`
	Inputs   []Input   `json:"inputs"`
	// Notes: what was left out and why.
	Notes []string `json:"notes,omitempty"`
}

// secretRe: env keys whose values are secrets by their name.
var secretRe = regexp.MustCompile(`PASSWORD|PASSWD|PASSPHRASE|SECRET|TOKEN|KEY|PRIVATE|CREDENTIAL|SALT|SIGNING|DSN|(^|_)PASS($|_)|(^|_)AUTH($|_)`)

// SecretKey reports whether an env key looks like it holds a secret.
func SecretKey(k string) bool { return secretRe.MatchString(strings.ToUpper(k)) }

// FromApp turns an app and the databases it links into a template: one app
// "${name}", its databases "${name}-<suffix>", env values replaced by params
// (secret ones generated), domains as required params. dbs holds the
// linked databases (by ID); a link to a database not given is an error.
func FromApp(a *app.App, dbs map[string]*app.Database, o FromAppOptions) (*Draft, error) {
	name := o.Name
	if name == "" {
		name = a.Name
	}
	if err := app.ValidSegment("template", name); err != nil {
		return nil, err
	}
	flat := app.FlatEnv(a.Env, a.ServiceEnv()) // a service's keys as "<service>:<KEY>"
	for k, m := range o.Env {
		if _, ok := flat[k]; !ok {
			return nil, fmt.Errorf("env %s: the app has no such key", k)
		}
		if m != EnvInput && m != EnvSecret && m != EnvOmit {
			return nil, fmt.Errorf("env %s: input, secret or omit", k)
		}
	}
	d := &Draft{}
	used := map[string]bool{"name": true}
	param := func(base string) string {
		base = strings.Trim(paramBadRe.ReplaceAllString(strings.ToLower(base), "_"), "_")
		if base == "" || base[0] >= '0' && base[0] <= '9' {
			base = "p_" + base
		}
		n := base
		for i := 2; used[n]; i++ {
			n = fmt.Sprintf("%s_%d", base, i)
		}
		used[n] = true
		return n
	}

	// The app's body: the fields a template carries.
	body := map[string]any{}
	if a.Builds() { // a follower (source.from_app) carries the image it runs
		src := *a.Source
		src.Token = ""
		body["source"] = src
	} else {
		body["image"] = a.Image
	}
	if len(a.Labels) > 0 {
		l := maps.Clone(a.Labels)
		delete(l, "template")
		delete(l, "template-version")
		if len(l) > 0 {
			body["labels"] = l
		}
	}
	if len(a.Release) > 0 {
		body["release"] = a.Release
	}
	if len(a.Cron) > 0 {
		body["cron"] = a.Cron
	}
	if len(a.EnvGroups) > 0 {
		d.Notes = append(d.Notes, "env groups ("+strings.Join(a.EnvGroups, ", ")+") belong to the project: left out")
	}
	if a.Backup != nil {
		if a.Backup.Kind == app.BackupVolumes {
			body["backup"] = map[string]any{"kind": a.Backup.Kind, "schedule": a.Backup.Schedule, "keep_daily": a.Backup.KeepDaily}
		} else {
			d.Notes = append(d.Notes, "the backup of kind "+a.Backup.Kind+" names a source of this app: left out")
		}
	}

	// Databases: "${name}" plus what follows the app's name, or "-<db>".
	dbName := func(n string) string {
		if rest, ok := strings.CutPrefix(n, a.Name+"-"); ok && rest != "" {
			return "${name}-" + rest
		}
		return "${name}-" + n
	}
	tdbs := map[string]map[string]any{}
	renamed := map[string]string{} // database name -> its name in the template
	var links []any
	for _, l := range a.Databases {
		db := dbs[l.DB]
		if db == nil {
			return nil, fmt.Errorf("database %s of the link is missing", l.DB)
		}
		n := dbName(db.Name)
		tdbs[n], renamed[db.Name] = dbBody(db), n
		m := map[string]any{"addon": n}
		if l.Env != "" && l.Env != app.Kinds[db.Kind].EnvVar {
			m["env"] = l.Env
		}
		if len(l.EnvParts) > 0 {
			m["env_parts"] = l.EnvParts
		}
		if l.Replica {
			m["replica"] = true
		}
		if l.Pooled {
			m["pooled"] = true
		}
		if l.Role != "" {
			m["role"] = l.Role
		}
		if l.Database != "" {
			m["database"] = l.Database
		}
		links = append(links, m)
	}
	if len(links) > 0 {
		body["addons"] = links
	}

	// Strings of the app that look like placeholders stay literal: a
	// param of the same name whose default is the placeholder itself
	// (Expand fills once). ${name} cannot be kept.
	var literal []string
	walk(plain(map[string]any{"a": body, "s": a.Services, "d": tdbs}), func(s string) string {
		for _, m := range placeRe.FindAllStringSubmatch(s, -1) {
			if !slices.Contains(literal, m[1]) {
				literal = append(literal, m[1])
			}
		}
		return s
	})
	slices.Sort(literal)
	for _, n := range literal {
		if n == "name" {
			d.Notes = append(d.Notes, "${name} in the app's settings becomes the instance's name")
			continue
		}
		used[n] = true
		d.Inputs = append(d.Inputs, Input{Param: Param{Name: n, Default: "${" + n + "}",
			Description: "keeps the text ${" + n + "} of the app as is"}, Kind: "literal"})
	}

	// envParam makes the env key k (a service's: "<service>:<KEY>") a
	// param: "" when the options leave it out.
	envParam := func(k string) string {
		mode := o.Env[k]
		_, bare := app.SplitServiceEnvKey(k)
		if mode == "" {
			mode = EnvInput
			if SecretKey(bare) {
				mode = EnvSecret
			}
		}
		if mode == EnvOmit {
			return ""
		}
		p := param(strings.ReplaceAll(k, app.ServiceEnvSep, "_"))
		in := Input{Param: Param{Name: p, Title: k}, Kind: "env", Key: k}
		if mode == EnvSecret {
			in.Kind, in.Secret, in.Description = "secret", true, "generated when empty"
		} else {
			in.HasValue = flat[k] != ""
			if o.IncludeValues {
				in.Default = flat[k]
			}
		}
		d.Inputs = append(d.Inputs, in)
		return "${" + p + "}"
	}

	// Services: domains become params; what names this app's place at the
	// edge or carries secrets is left out.
	var svcs []app.Service
	b, _ := json.Marshal(a.Services)
	json.Unmarshal(b, &svcs)
	domainParam := func(dom, title string) string {
		p := param("domain")
		d.Inputs = append(d.Inputs, Input{Param: Param{Name: p, Title: title,
			Description: "was " + dom, Required: true}, Kind: "domain", Key: dom})
		return "${" + p + "}"
	}
	for i := range svcs {
		sv := &svcs[i]
		for j, dom := range sv.Domains {
			sv.Domains[j] = domainParam(dom, "Domain of "+sv.Name)
		}
		for j, dom := range sv.RedirectFrom {
			sv.RedirectFrom[j] = domainParam(dom, "Redirect to "+sv.Name+" from")
		}
		// Edge ports are unique in the cluster: each deploy takes a free one.
		for _, slot := range sv.EdgePortSlots() {
			if *slot.Port > 0 {
				d.Notes = append(d.Notes, fmt.Sprintf("service %s: %s %d is unique in the cluster: auto", sv.Name, slot.Field(), *slot.Port))
				*slot.Port = app.AutoPort
			}
		}
		if len(sv.BasicAuth) > 0 {
			d.Notes = append(d.Notes, "service "+sv.Name+": basic_auth (password hashes) left out")
			sv.BasicAuth = nil
		}
		sv.Maintenance = nil
		if n := len(sv.Files); n > 0 {
			kept := sv.Files[:0]
			for _, f := range sv.Files {
				f.Hash = ""
				if f.Secret {
					d.Notes = append(d.Notes, "service "+sv.Name+": secret file "+f.Path+" left out")
					continue
				}
				kept = append(kept, f)
			}
			sv.Files = kept
		}
		if len(sv.Env) > 0 { // the service's own env through params too
			env := map[string]string{}
			for _, k := range slices.Sorted(maps.Keys(sv.Env)) {
				if v := envParam(app.ServiceEnvKey(sv.Name, k)); v != "" {
					env[k] = v
				}
			}
			sv.Env = env
			if len(env) == 0 {
				sv.Env = nil
			}
		}
		var deps []app.Dependency
		for _, dep := range sv.DependsOn {
			if dep.App != "" {
				// Another app may not be where the template is used.
				d.Notes = append(d.Notes, "service "+sv.Name+": depends_on "+dep.String()+" (another app) left out")
				continue
			}
			if n, ok := renamed[dep.Database]; ok {
				dep.Database = n
			}
			deps = append(deps, dep)
		}
		sv.DependsOn = deps
	}
	var svcAny []any
	b, _ = json.Marshal(svcs)
	json.Unmarshal(b, &svcAny)
	body["services"] = svcAny

	// Env: every value through a param.
	env := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(a.Env)) {
		if v := envParam(k); v != "" {
			env[k] = v
		}
	}
	if len(env) > 0 {
		body["env"] = env
	}

	t := &Template{Name: name, Title: o.Title, Description: o.Description,
		Apps: map[string]map[string]any{"${name}": body}}
	if t.Title == "" {
		t.Title = name
	}
	if len(tdbs) > 0 {
		t.Databases = tdbs
	}
	for _, in := range d.Inputs {
		t.Params = append(t.Params, in.Param)
	}
	y, err := templateYAML(t)
	if err != nil {
		return nil, err
	}
	// What is stored is what Parse accepts.
	pt, err := Parse(y)
	if err != nil {
		return nil, fmt.Errorf("the template does not parse: %w", err)
	}
	d.Template, d.YAML = pt, string(y)
	return d, nil
}

// plain: v as JSON values (maps, slices, strings), which walk reads.
func plain(v any) any {
	var out any
	b, _ := json.Marshal(v)
	json.Unmarshal(b, &out)
	return out
}

var paramBadRe = regexp.MustCompile(`[^a-z0-9_]+`)

// dbBody: a database's settings, without what names this instance.
func dbBody(db *app.Database) map[string]any {
	c := map[string]any{"kind": db.Kind}
	if db.Version != "" {
		c["version"] = db.Version
	}
	if db.CPU != 0 {
		c["cpu"] = db.CPU
	}
	if db.MemoryMB != 0 {
		c["memory_mb"] = db.MemoryMB
	}
	if db.Backup != nil {
		c["backup"] = db.Backup
	}
	if len(db.Extensions) > 0 {
		c["extensions"] = db.Extensions
	}
	if len(db.PGExtensions) > 0 {
		c["pg_extensions"] = db.PGExtensions
	}
	if db.Replicas > 0 {
		c["replicas"] = db.Replicas
	}
	if db.Pooler != nil {
		c["pooler"] = db.Pooler
	}
	if db.Failover != nil {
		c["failover"] = db.Failover
	}
	if db.Rotate != nil {
		c["rotate"] = db.Rotate
	}
	if db.Insights != nil {
		c["insights"] = db.Insights
	}
	if db.Maintenance != nil {
		c["maintenance"] = db.Maintenance
	}
	if len(db.Masking) > 0 {
		c["masking"] = db.Masking
	}
	if db.Placement != nil {
		c["placement"] = db.Placement
	}
	var out map[string]any
	b, _ := json.Marshal(c)
	json.Unmarshal(b, &out)
	return out
}

// templateYAML writes a template with its fields in reading order.
func templateYAML(t *Template) ([]byte, error) {
	var out []byte
	for _, f := range []struct {
		k string
		v any
		e bool
	}{
		{"name", t.Name, false},
		{"title", t.Title, false},
		{"description", t.Description, t.Description == ""},
		{"params", t.Params, len(t.Params) == 0},
		{"addons", t.Databases, len(t.Databases) == 0},
		{"apps", t.Apps, false},
	} {
		if f.e {
			continue
		}
		js, err := json.Marshal(map[string]any{f.k: f.v})
		if err != nil {
			return nil, err
		}
		y, err := yamlx.FromJSON(js)
		if err != nil {
			return nil, err
		}
		out = append(out, y...)
	}
	return out, nil
}
