package main

// flotila init: set up an app from a local directory. It detects the stack
// (Dockerfile, package.json, go.mod, requirements.txt, a static site), a
// database the code expects (DATABASE_URL and friends in .env.example, a
// database in a compose file), the git remote; asks for (or takes) the
// project, environment and name; writes flotila.yaml; and creates what is
// missing: the project, the database, the app (a git source when the
// remote is a public https URL flotila can clone, otherwise an app built
// from uploads that gets this directory right away).

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

// stack is what init found in a directory.
type stack struct {
	Kind    string // dockerfile | node | go | python | ruby | php | static | unknown
	Port    int
	Builder string // auto | static
	Static  *app.StaticSite
	DB      string // a database kind the code expects ("" none)
	DBWhy   string // where that came from
}

var exposeRe = regexp.MustCompile(`(?mi)^\s*EXPOSE\s+(\d+)`)

// detectStack looks at dir's files (no network, nothing run).
func detectStack(dir string) stack {
	has := func(n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(dir, n)); return string(b) }
	st := stack{Builder: app.BuilderAuto}
	switch {
	case has("Dockerfile"):
		st.Kind, st.Port = "dockerfile", 8080
		if m := exposeRe.FindStringSubmatch(read("Dockerfile")); m != nil {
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
		json.Unmarshal([]byte(read("package.json")), &pkg)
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
	st.DB, st.DBWhy = detectDB(dir)
	return st
}

var envDBRe = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(DATABASE_URL|POSTGRES_URL|MYSQL_URL|MONGODB_URL|MONGO_URL|REDIS_URL)\s*=\s*["']?([a-z0-9+]*)`)

// detectDB finds a database the code expects: a URL variable in an env
// example file, else a database image in a compose file.
func detectDB(dir string) (kind, why string) {
	for _, f := range []string{".env.example", ".env.sample", ".env.template", ".env.dist"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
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
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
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

// httpsRemote turns a git remote into the https URL flotila clones ("" when
// it cannot: a local path, credentials in the URL).
func httpsRemote(remote string) string {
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

// gitInfo is the directory's origin remote (as https) and current branch.
func gitInfo(dir string) (repo, branch string) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", ""
	}
	repo = httpsRemote(string(out))
	if b, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		branch = strings.TrimSpace(string(b))
	}
	if branch == "HEAD" {
		branch = ""
	}
	return repo, branch
}

var nameCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

// segment makes a flotila name from a directory name.
func segment(s string) string {
	s = strings.Trim(nameCleanRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 30 {
		s = strings.Trim(s[:30], "-")
	}
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "app-" + s
	}
	return strings.Trim(s, "-")
}

// initPlan is what init creates.
type initPlan struct {
	Project, Env, Name, Domain string
	Stack                      stack
	Repo, Ref                  string // "" Repo: built from uploads
	DBName                     string // "" no database
	Generated                  bool   // Domain is under the cluster's apps domain
}

// appBody is the app's PUT body (also its entry in flotila.yaml).
func (p initPlan) appBody() map[string]any {
	src := map[string]any{"builder": p.Stack.Builder}
	if p.Repo != "" {
		src["repo"] = p.Repo
		if p.Ref != "" {
			src["ref"] = p.Ref
		}
	} else {
		src["upload"] = true
	}
	if p.Stack.Static != nil {
		st := map[string]any{}
		if p.Stack.Static.Command != "" {
			st["command"] = p.Stack.Static.Command
		}
		if p.Stack.Static.Dir != "" {
			st["dir"] = p.Stack.Static.Dir
		}
		if p.Stack.Static.SPA {
			st["spa"] = true
		}
		src["static"] = st
	}
	web := map[string]any{"name": "web", "port": p.Stack.Port}
	if p.Domain != "" {
		web["domains"] = []string{p.Domain}
	}
	body := map[string]any{"source": src, "services": []any{web}}
	if p.DBName != "" {
		body["databases"] = []any{map[string]any{"db": app.MakeID(p.Project, p.Env, p.DBName)}}
	}
	return body
}

// projectFile is flotila.yaml for what init sets up.
func (p initPlan) projectFile() ([]byte, error) {
	a := p.appBody()
	if dbs, ok := a["databases"].([]any); ok && len(dbs) > 0 {
		a["databases"] = []any{map[string]any{"db": p.DBName}} // the file names databases within the environment
	}
	envDoc := map[string]any{"apps": map[string]any{p.Name: a}}
	if p.DBName != "" {
		envDoc["databases"] = map[string]any{p.DBName: map[string]any{"kind": p.Stack.DB}}
	}
	doc := map[string]any{"project": p.Project, "environments": map[string]any{p.Env: envDoc}}
	var buf bytes.Buffer
	buf.WriteString("# Written by flotila init. flotila plan shows what applying it would change.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	dir := fs.String("dir", ".", "the app's directory")
	project := fs.String("p", "", "project (created when missing)")
	env := fs.String("e", "", "environment (default production)")
	name := fs.String("n", "", "app name (default the directory's name)")
	domain := fs.String("domain", "", "a domain for the web service (default: a name under the cluster's apps domain, when it has one)")
	port := fs.Int("port", 0, "the port the app listens on (default: detected)")
	db := fs.String("db", "", "database kind to create and link (default: detected; none: no database)")
	upload := fs.Bool("upload", false, "build from this directory's uploads even with a git remote")
	write := fs.String("o", "flotila.yaml", "file to write (empty: none)")
	noCreate := fs.Bool("no-create", false, "only write the file")
	yes := fs.Bool("y", false, "do not ask; defaults and flags")
	if err := fs.Parse(args); err != nil {
		return err
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	st := detectStack(abs)
	if *port > 0 {
		st.Port = *port
	}
	fmt.Printf("Detected: %s (port %d", st.Kind, st.Port)
	if st.DB != "" {
		fmt.Printf("; a %s database: %s", st.DB, st.DBWhy)
	}
	fmt.Println(")")
	repo, ref := "", ""
	if !*upload {
		repo, ref = gitInfo(abs)
	}

	in := bufio.NewReader(os.Stdin)
	interactive := !*yes && term.IsTerminal(int(os.Stdin.Fd()))
	ask := func(q, def string) string {
		if !interactive {
			return def
		}
		fmt.Printf("%s [%s]: ", q, def)
		l, _ := in.ReadString('\n')
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
		return def
	}
	pick := func(v, q, def string) string {
		if v != "" {
			return v
		}
		return ask(q, def)
	}
	p := initPlan{Stack: st, Repo: repo, Ref: ref}
	p.Name = pick(*name, "App name", segment(filepath.Base(abs)))
	p.Project = pick(*project, "Project", p.Name)
	p.Env = pick(*env, "Environment", "production")
	for _, s := range [][2]string{{"project", p.Project}, {"environment", p.Env}, {"app", p.Name}} {
		if err := app.ValidSegment(s[0], s[1]); err != nil {
			return err
		}
	}
	p.Domain = *domain
	if p.Domain == app.AutoDomain || (p.Domain == "" && !*noCreate) {
		// The cluster's apps domain gives a name at once (empty: none).
		p.Domain = suggestDomain(p.Project, p.Env, p.Name)
	}
	suggested := p.Domain
	if *domain == "" && interactive {
		q := "Domain (empty: none yet)"
		if suggested != "" {
			q = "Domain (the cluster's apps domain gives this one; DNS is ready)"
		}
		p.Domain = ask(q, suggested)
	}
	p.Generated = suggested != "" && p.Domain == suggested
	switch kind := *db; {
	case kind == "none":
		p.Stack.DB = ""
	case kind != "":
		if _, ok := app.Kinds[kind]; !ok {
			return fmt.Errorf("-db: no database kind %q", kind)
		}
		p.Stack.DB = kind
	case st.DB != "" && interactive:
		if a := strings.ToLower(ask("Create a "+st.DB+" database and link it? (y/n)", "y")); a != "y" && a != "yes" {
			p.Stack.DB = ""
		}
	}
	if p.Stack.DB != "" {
		p.DBName = "db"
	}

	if *write != "" {
		b, err := p.projectFile()
		if err != nil {
			return err
		}
		if _, err := os.Stat(*write); err == nil && !*yes {
			if a := strings.ToLower(ask(*write+" exists; overwrite? (y/n)", "n")); a != "y" && a != "yes" {
				return errors.New(*write + " exists (-o another file, or -o '' for none)")
			}
		}
		if err := os.WriteFile(*write, b, 0o644); err != nil {
			return err
		}
		fmt.Println("Wrote", *write)
	}
	if *write != "" {
		if added, err := ensureGitignore(abs); err != nil {
			fmt.Fprintln(os.Stderr, "warning: .gitignore:", err)
		} else if added {
			fmt.Println("Added .flotila/ to .gitignore")
		}
	}
	if *noCreate {
		return nil
	}
	if err := createInit(p, abs); err != nil {
		return err
	}
	// Commands run here default to the new app.
	l := appLink{URL: currentBase(), Project: p.Project, Environment: p.Env, App: p.Name}
	if lp, err := writeLink(abs, l); err != nil {
		fmt.Fprintln(os.Stderr, "warning: link:", err)
	} else {
		fmt.Printf("Linked this directory to %s (%s): commands here need no -a.\n", l, lp)
	}
	return nil
}

// createInit creates what is missing and, for an upload app, uploads dir.
func createInit(p initPlan, dir string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var projects []struct {
		Name         string   `json:"name"`
		Environments []string `json:"environments"`
	}
	if err := c.getJSON("/api/projects", &projects); err != nil {
		return err
	}
	found := false
	for _, pr := range projects {
		if pr.Name == p.Project {
			found = true
			if !slices.Contains(pr.Environments, p.Env) {
				return fmt.Errorf("project %s has no environment %s (add it in the project's settings, or -e one of %s)", p.Project, p.Env, strings.Join(pr.Environments, ", "))
			}
		}
	}
	if !found {
		if err := c.doJSON("PUT", "/api/projects/"+url.PathEscape(p.Project), map[string]any{"environments": []string{p.Env}}, &map[string]any{}); err != nil {
			return fmt.Errorf("creating project %s: %w", p.Project, err)
		}
		fmt.Println("Created project", p.Project, "with environment", p.Env)
	}
	id := app.MakeID(p.Project, p.Env, p.Name)
	if _, code, _ := c.do("GET", appPath(id), nil); code == 200 {
		return fmt.Errorf("app %s exists already: deploy it with flotila deploy -a %s", id, id)
	}
	if p.DBName != "" {
		dbID := app.MakeID(p.Project, p.Env, p.DBName)
		if _, code, _ := c.do("GET", "/api/dbs/"+url.PathEscape(dbID), nil); code != 200 {
			if err := c.doJSON("PUT", "/api/dbs/"+url.PathEscape(dbID), map[string]any{"kind": p.Stack.DB}, &map[string]any{}); err != nil {
				return fmt.Errorf("creating database %s: %w", dbID, err)
			}
			fmt.Printf("Created %s database %s (linked as %s)\n", p.Stack.DB, dbID, app.Kinds[p.Stack.DB].EnvVar)
		}
	}
	var out json.RawMessage
	if err := c.doJSON("PUT", appPath(id), p.appBody(), &out); err != nil {
		return fmt.Errorf("creating app %s: %w", id, err)
	}
	if p.Repo != "" {
		fmt.Printf("Created app %s from %s (%s); %s\n", id, p.Repo, orDefault(p.Ref, "main"), deployedMsg(out))
		fmt.Println("A private repository needs a token or a GitHub/GitLab connection (app settings); later pushes build when its webhook points at the app.")
	} else {
		fmt.Printf("Created app %s, built from uploads\n", id)
		data, n, err := packDir(dir)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Uploading %d files (%.1f MiB)…\n", n, float64(len(data))/(1<<20))
		b, _, err := c.do("POST", appPath(id, "/source"), data)
		if err != nil {
			return err
		}
		fmt.Println(strings.ToUpper(deployedMsg(b)[:1]) + deployedMsg(b)[1:])
		fmt.Printf("Deploy again with: flotila deploy -a %s -dir .\n", id)
	}
	if p.Domain != "" {
		if p.Generated {
			fmt.Printf("URL: https://%s\n", p.Domain)
		} else {
			fmt.Printf("URL: https://%s (point its DNS at the edge)\n", p.Domain)
		}
	} else {
		fmt.Printf("No domain yet: add one with flotila.yaml (flotila apply) or the app's settings. Logs: flotila logs -a %s -f\n", id)
	}
	return nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// suggestDomain asks the API for the app's name under the cluster's apps
// domain ("" when there is none or the API cannot be asked).
func suggestDomain(project, env, name string) string {
	c, err := newClient()
	if err != nil {
		return ""
	}
	var out struct {
		Domain string `json:"domain"`
	}
	q := url.Values{"environment": {env}, "name": {name}}
	if err := c.getJSON("/api/projects/"+url.PathEscape(project)+"/apps-domain?"+q.Encode(), &out); err != nil {
		return ""
	}
	return out.Domain
}
