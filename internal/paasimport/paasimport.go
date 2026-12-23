// Package paasimport converts the config of another PaaS into a
// flotila.yaml for one project environment, best effort, like the
// docker-compose importer (internal/compose): whatever has no flotila
// equivalent is dropped with a warning, and nothing changes until the
// file is planned and applied.
//
//   - Heroku (heroku.go): a Procfile and app.json become one app built
//     from git with Railpack (buildpacks detect the language there), the
//     add-ons heroku-postgresql / heroku-redis databases linked to it.
//   - Render (render.go): a render.yaml Blueprint becomes one app per
//     service, its databases and Key Value instances databases, its env
//     groups env groups.
//
// Generated secrets (app.json's generator: secret, render.yaml's
// generateValue) are generated here, so the file holds them; values the
// platform asks for at setup (required without a value, sync: false)
// become ${NAME} placeholders that flotila plan fills from its
// environment.
package paasimport

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// Options of a conversion. Repo and Branch name the repository when the
// file does not (the CLI fills them from the directory's git remote).
type Options struct {
	Project     string
	Environment string
	Repo        string
	Branch      string
}

// RepoPlaceholder stands for the repository when nothing names it.
const RepoPlaceholder = "${GIT_REPO}"

// YAML renders the document as flotila.yaml; from names the source
// ("Heroku", "a Render Blueprint").
func YAML(f *app.ProjectFile, from string) ([]byte, error) {
	js, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	out, err := yamlx.FromJSON(js)
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("# flotila project %s, converted from %s: read the warnings,\n# then flotila plan / flotila apply.\n", f.Project, from)
	return append([]byte(head), out...), nil
}

// randomSecret makes a generated value: 32 random bytes as hex.
var randomSecret = func() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// conv holds what both converters share: warnings and names.
type conv struct {
	warnings []string
	used     map[string]bool // flotila names of apps and databases
	vars     map[string]bool // ${NAME} placeholders written
}

func newConv() *conv { return &conv{used: map[string]bool{}, vars: map[string]bool{}} }

func (c *conv) warn(subj, f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	if subj != "" {
		msg = subj + ": " + msg
	}
	if !slices.Contains(c.warnings, msg) {
		c.warnings = append(c.warnings, msg)
	}
}

// unique gives src a free flotila name (apps and databases share one
// namespace per environment), warning when it differs.
func (c *conv) unique(src, fallback string) string {
	n := compose.Name(src)
	if n == "" {
		n = fallback
	}
	base := n
	for i := 2; c.used[n]; i++ {
		suf := "-" + strconv.Itoa(i)
		n = strings.TrimRight(base[:min(len(base), 30-len(suf))], "-") + suf
	}
	c.used[n] = true
	if n != src && src != "" {
		c.warn(src, "named %s in flotila", n)
	}
	return n
}

// placeholder is ${key}, which flotila plan fills from its environment.
func (c *conv) placeholder(key string) string {
	c.vars[key] = true
	return "${" + key + "}"
}

// finish adds the placeholder note, like the compose importer.
func (c *conv) finish() {
	if len(c.vars) > 0 {
		names := slices.Sorted(maps.Keys(c.vars))
		c.warnings = append(c.warnings, fmt.Sprintf("placeholders ${%s}: flotila plan/apply fill them from the CLI's environment (an unset one is an error); the UI sends the file as is, so replace them there first", strings.Join(names, "}, ${")))
	}
}

var litRe = regexp.MustCompile(`\$\{([A-Za-z_])`)

// lit keeps a value literal in flotila.yaml: ${NAME} would be a
// placeholder there, $${NAME} is the text ${NAME}.
func lit(s string) string { return litRe.ReplaceAllString(s, "$$$${$1") }

// command turns a shell command line into a command: plain words stay
// words, anything a shell would interpret ($PORT, &&, quotes, globs)
// runs in sh -c, as Heroku and Render run it.
func command(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.ContainsAny(s, "$&|;<>`'\"\\*?~(){}[]#=\n") {
		return []string{"sh", "-c", lit(s)}
	}
	return strings.Fields(s)
}

// httpsRepo normalizes a repository URL to the https form flotila clones
// ("" when it is not one).
func httpsRepo(s string) string {
	s = strings.TrimSpace(s)
	if m := sshRe.FindStringSubmatch(s); m != nil {
		s = "https://" + m[1] + "/" + m[2]
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") == "" {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
}

var sshRe = regexp.MustCompile(`^(?:ssh://)?git@([A-Za-z0-9.-]+)[:/](.+?)(?:\.git)?/?$`)

// source is a git source for repo (or the placeholder) at branch.
func (c *conv) source(repo, branch string, o Options) *app.GitSource {
	r := httpsRepo(repo)
	if repo != "" && r == "" {
		c.warn("", "repository %q is not an https URL flotila can clone", repo)
	}
	if r == "" {
		r = httpsRepo(o.Repo)
	}
	if r == "" {
		r = c.placeholder("GIT_REPO")
		c.warn("", "no repository named: source.repo is ${GIT_REPO} (the https URL of the code)")
	}
	if branch == "" {
		branch = o.Branch
	}
	return &app.GitSource{Repo: r, Ref: branch}
}

// appEntry is the flotila.yaml entry of an app: the fields of its PUT
// body. counts says which services' count was given (others take the
// default).
func appEntry(a *app.App, counts []bool) map[string]any {
	var m map[string]any
	b, _ := json.Marshal(a)
	json.Unmarshal(b, &m)
	for _, k := range []string{"id", "name", "project", "environment"} {
		delete(m, k)
	}
	if a.Source != nil {
		delete(m, "image")
	}
	for i, s := range m["services"].([]any) {
		if i >= len(counts) || !counts[i] {
			delete(s.(map[string]any), "count")
		}
	}
	return m
}

// envKey reports a usable env name.
func (c *conv) envKey(subj, k string) bool {
	if !app.ValidEnvName(k) {
		c.warn(subj, "env %q is not a valid name: dropped", k)
		return false
	}
	return true
}

// str reads a scalar as text.
func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }

func asInt(v any) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(str(v)))
	return n, err == nil
}
