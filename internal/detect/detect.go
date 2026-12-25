// Package detect works out how to run an app from its files: the stack
// (a Dockerfile, package.json, go.mod, requirements.txt, a static site),
// the port it likely listens on, and a database the code expects
// (DATABASE_URL and friends in an env example file, a database image in a
// compose file). flotila init reads a local directory; the control plane
// reads a repository through its forge's API (the deploy button, GET
// /api/detect). Detection only reads the files in Candidates: nothing
// from the repository is ever run.
package detect

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// Stack is what detection found.
type Stack struct {
	Kind    string          `json:"kind"` // dockerfile | node | go | python | ruby | php | static | unknown
	Port    int             `json:"port"`
	Builder string          `json:"builder"` // auto | static
	Static  *app.StaticSite `json:"static,omitempty"`
	DB      string          `json:"db,omitempty"`     // a database kind the code expects ("" none)
	DBWhy   string          `json:"db_why,omitempty"` // where that came from
}

// MaxFile is the largest file detection reads; larger ones count as
// missing (no real package.json or compose file comes near it).
const MaxFile = 1 << 20

var (
	stackFiles = []string{"Dockerfile", "package.json", "go.mod", "requirements.txt", "pyproject.toml", "Gemfile", "composer.json", "index.html"}
	envFiles   = []string{".env.example", ".env.sample", ".env.template", ".env.dist"}
	compose    = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}
)

// Candidates are every file name detection may read, in one directory.
var Candidates = append(append(append([]string{}, stackFiles...), envFiles...), compose...)

// Reader returns a file of the directory by name (ok false: missing).
type Reader func(name string) (data []byte, ok bool)

// Map is a Reader over files already read.
func Map(files map[string][]byte) Reader {
	return func(n string) ([]byte, bool) { b, ok := files[n]; return b, ok }
}

// Dir is a Reader over a local directory.
func Dir(dir string) Reader {
	return func(n string) ([]byte, bool) {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxFile {
			return nil, false
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		return b, err == nil
	}
}

var exposeRe = regexp.MustCompile(`(?mi)^\s*EXPOSE\s+(\d+)`)

// Detect works out the stack from the files read gives.
func Detect(read Reader) Stack {
	has := func(n string) bool { _, ok := read(n); return ok }
	str := func(n string) string { b, _ := read(n); return string(b) }
	st := Stack{Builder: app.BuilderAuto}
	switch {
	case has("Dockerfile"):
		st.Kind, st.Port = "dockerfile", 8080
		if m := exposeRe.FindStringSubmatch(str("Dockerfile")); m != nil {
			if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p < 65536 {
				st.Port = p
			}
		}
	case has("package.json"):
		st.Kind, st.Port = "node", 3000
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
			Deps    map[string]string `json:"dependencies"`
			DevDeps map[string]string `json:"devDependencies"`
		}
		json.Unmarshal([]byte(str("package.json")), &pkg)
		_, start := pkg.Scripts["start"]
		_, build := pkg.Scripts["build"]
		_, vite := pkg.DevDeps["vite"]
		if _, ok := pkg.Deps["vite"]; ok {
			vite = true
		}
		// A front end that only builds files: serve them.
		if build && !start && vite {
			st.Kind, st.Port, st.Builder = "static", 8080, app.BuilderStatic
			st.Static = &app.StaticSite{Command: "npm ci && npm run build", Dir: "dist", SPA: true}
		}
	case has("go.mod"):
		st.Kind, st.Port = "go", 8080
	case has("requirements.txt") || has("pyproject.toml"):
		st.Kind, st.Port = "python", 8000
	case has("Gemfile"):
		st.Kind, st.Port = "ruby", 3000
	case has("composer.json"):
		st.Kind, st.Port = "php", 8080
	case has("index.html"):
		st.Kind, st.Port, st.Builder = "static", 8080, app.BuilderStatic
		st.Static = &app.StaticSite{}
	default:
		st.Kind, st.Port = "unknown", 8080
	}
	st.DB, st.DBWhy = DB(read)
	return st
}

var envDBRe = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(DATABASE_URL|POSTGRES_URL|MYSQL_URL|MONGODB_URL|MONGO_URL|REDIS_URL)\s*=\s*["']?([a-z0-9+]*)`)

// DB finds a database the code expects: a URL variable in an env example
// file, else a database image in a compose file.
func DB(read Reader) (kind, why string) {
	for _, f := range envFiles {
		b, ok := read(f)
		if !ok {
			continue
		}
		for _, m := range envDBRe.FindAllStringSubmatch(string(b), -1) {
			name, scheme := m[1], m[2]
			switch {
			case strings.HasPrefix(scheme, "postgres") || name == "POSTGRES_URL":
				return "postgres", name + " in " + f
			case strings.HasPrefix(scheme, "mysql") || name == "MYSQL_URL":
				return "mysql", name + " in " + f
			case strings.HasPrefix(scheme, "mongodb") || strings.HasPrefix(name, "MONGO"):
				return "mongodb", name + " in " + f
			case strings.HasPrefix(scheme, "redis") || name == "REDIS_URL":
				return "redis", name + " in " + f
			case name == "DATABASE_URL":
				return "postgres", name + " in " + f
			}
		}
	}
	for _, f := range compose {
		b, ok := read(f)
		if !ok {
			continue
		}
		var doc struct {
			Services map[string]struct {
				Image string `json:"image"`
			} `json:"services"`
		}
		if j, err := yamlx.ToJSON(b); err != nil || json.Unmarshal(j, &doc) != nil {
			continue
		}
		for _, kind := range []string{"postgres", "mysql", "mariadb", "mongo", "redis", "valkey"} {
			for name, sv := range doc.Services {
				img := sv.Image[strings.LastIndex(sv.Image, "/")+1:]
				if strings.HasPrefix(img, kind) {
					if kind == "mongo" {
						kind = "mongodb"
					}
					return kind, "service " + name + " (" + sv.Image + ") in " + f
				}
			}
		}
	}
	return "", ""
}

var (
	sshRemoteRe = regexp.MustCompile(`^(?:ssh://)?git@([A-Za-z0-9.-]+)[:/](.+?)(?:\.git)?/?$`)
	httpsRepoRe = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:\d+)?/[A-Za-z0-9._~/-]+$`)
)

// HTTPSRemote turns a git remote into the https URL flotila clones ("" when
// it cannot: a local path, credentials in the URL).
func HTTPSRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	if m := sshRemoteRe.FindStringSubmatch(remote); m != nil {
		remote = "https://" + m[1] + "/" + m[2]
	}
	if u, err := url.Parse(remote); err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	remote = strings.TrimSuffix(strings.TrimSuffix(remote, "/"), ".git")
	if !httpsRepoRe.MatchString(remote) {
		return ""
	}
	return remote
}

var nameCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

// Segment makes a flotila name (project, environment, app) from a
// directory or repository name.
func Segment(s string) string {
	s = strings.Trim(nameCleanRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 30 {
		s = strings.Trim(s[:30], "-")
	}
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "app-" + s
	}
	return strings.Trim(s, "-")
}

// ConfigFiles are the names of a flotila.yaml next to the code.
var ConfigFiles = []string{"flotila.yaml", "flotila.yml"}

// Kinds of a flotila.yaml found in a repository.
const (
	// ConfigProject: a project file (flotila export, flotila init):
	// planned and applied as it is.
	ConfigProject = "project"
	// ConfigApp: an app's repository config (services, cron, release,
	// env; source.config_path), applied with each build.
	ConfigApp = "app"
)

// ConfigKind tells a project file from an app's repository config (""
// neither: not a mapping, or other fields).
func ConfigKind(raw []byte) string {
	js, err := yamlx.ToJSON(raw)
	if err != nil {
		return ""
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(js, &top) != nil || len(top) == 0 {
		return ""
	}
	if _, ok := top["environments"]; ok {
		return ConfigProject
	}
	if _, ok := top["project"]; ok {
		return ConfigProject
	}
	for k := range top {
		switch k {
		case "services", "cron", "release", "env":
		default:
			return ""
		}
	}
	return ConfigApp
}
