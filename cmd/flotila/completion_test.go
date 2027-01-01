package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Every command the CLI dispatches has a completion entry, and every
// entry is a command.
func TestCompletionCoversCommands(t *testing.T) {
	for name := range devCommands {
		if name != "__complete" && commands[name] == nil {
			t.Errorf("command %q has no entry in commands (commands.go)", name)
		}
	}
	for _, name := range cliCommands {
		if commands[name] == nil {
			t.Errorf("command %q has no entry in commands (commands.go)", name)
		}
	}
	for name := range commands {
		if devCommands[name] == nil && !slices.Contains(cliCommands, name) {
			t.Errorf("the table names %q, which is no command", name)
		}
	}
}

// srcFlags is what one function of the package defines: the name of its
// flag set and its flags (true: takes a value).
type srcFlags struct {
	fn     string
	path   []string // the flag set's name, split
	prefix bool     // "env "+sub: path is only the start
	any    bool     // a name that is not a literal: any command
	flags  map[string]bool
}

// parseFlagDefs reads the flag definitions of the package's commands
// from the source: flag.NewFlagSet / newAppFlags names and fs.Bool,
// fs.String… calls.
func parseFlagDefs(t *testing.T) []srcFlags {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	var out []srcFlags
	valueKinds := map[string]bool{"Bool": false, "BoolFunc": false, "String": true, "Int": true, "Int64": true, "Uint": true, "Uint64": true, "Float64": true, "Duration": true, "Func": true, "TextVar": true}
	varKinds := map[string]bool{"BoolVar": false, "StringVar": true, "IntVar": true, "Int64Var": true, "UintVar": true, "Uint64Var": true, "Float64Var": true, "DurationVar": true, "Var": true}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name.Name == "newAppFlags" || fd.Name.Name == "projectFlag" || fd.Name.Name == "jsonFlag" {
				continue
			}
			s := srcFlags{fn: fd.Name.Name, flags: map[string]bool{}}
			named := 0
			setName := func(e ast.Expr) {
				named++
				switch x := e.(type) {
				case *ast.BasicLit:
					v, _ := strconv.Unquote(x.Value)
					s.path = strings.Fields(v)
				case *ast.BinaryExpr:
					if l, ok := x.X.(*ast.BasicLit); ok {
						v, _ := strconv.Unquote(l.Value)
						s.path, s.prefix = strings.Fields(v), true
						return
					}
					s.any = true
				default:
					s.any = true
				}
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					switch fun.Name {
					case "newAppFlags":
						setName(call.Args[0])
						s.flags["a"] = true
						if id, ok := call.Args[1].(*ast.Ident); ok && id.Name == "true" {
							s.flags["s"] = true
						}
					case "projectFlag":
						s.flags["p"] = true
					case "jsonFlag":
						s.flags["json"] = false
					case "addSessionFlags":
						s.flags["reason"], s.flags["minutes"], s.flags["no-wait"] = true, true, false
					}
				case *ast.SelectorExpr:
					if x, ok := fun.X.(*ast.Ident); ok && x.Name == "flag" && fun.Sel.Name == "NewFlagSet" {
						setName(call.Args[0])
						return true
					}
					recv := ""
					switch x := fun.X.(type) {
					case *ast.Ident:
						recv = x.Name
					case *ast.SelectorExpr:
						recv = x.Sel.Name
					}
					if recv != "fs" {
						return true
					}
					arg := -1
					value, ok := valueKinds[fun.Sel.Name]
					if ok {
						arg = 0
					} else if value, ok = varKinds[fun.Sel.Name]; ok {
						arg = 1
					}
					if arg >= 0 && len(call.Args) > arg {
						if lit, ok := call.Args[arg].(*ast.BasicLit); ok {
							name, _ := strconv.Unquote(lit.Value)
							s.flags[name] = value
						}
					}
				}
				return true
			})
			if len(s.flags) == 0 && named == 0 {
				continue
			}
			if named != 1 {
				t.Errorf("%s: %d flag sets; the test expects exactly one per function", s.fn, named)
				continue
			}
			out = append(out, s)
		}
	}
	return out
}

// The completion table's flags are the ones the commands define.
func TestCompletionFlagsMatchSource(t *testing.T) {
	defs := parseFlagDefs(t)
	if len(defs) < 20 {
		t.Fatalf("found only %d flag sets in the source", len(defs))
	}
	var all []*compSpec
	var walk func(m map[string]*compSpec)
	walk = func(m map[string]*compSpec) {
		for _, c := range m {
			all = append(all, c)
			walk(c.subs)
		}
	}
	walk(commands)
	has := func(specs []*compSpec, name string, value bool) bool {
		for _, c := range specs {
			if f, ok := c.flagMap()[name]; ok && f.value == value {
				return true
			}
		}
		return false
	}
	for _, d := range defs {
		var specs []*compSpec
		switch {
		case d.any:
			specs = all
		default:
			c := commands[d.path[0]]
			for _, p := range d.path[1:] {
				if c == nil {
					break
				}
				c = c.subs[p]
			}
			if c == nil {
				t.Errorf("%s: no completion entry for %q", d.fn, strings.Join(d.path, " "))
				continue
			}
			if d.prefix {
				for _, sub := range c.subs {
					specs = append(specs, sub)
				}
			} else {
				specs = []*compSpec{c}
				for name, f := range c.flagMap() {
					if v, ok := d.flags[name]; !ok || v != f.value {
						t.Errorf("completion of %q: flag -%s (value %v) is not what %s defines", strings.Join(d.path, " "), name, f.value, d.fn)
					}
				}
			}
		}
		for name, value := range d.flags {
			if !has(specs, name, value) {
				t.Errorf("%s defines -%s (value %v), missing in the completion entry for %q", d.fn, name, value, strings.Join(d.path, " "))
			}
		}
	}
}

// noJSON: the commands without -json, and why.
var noJSON = map[string]string{
	"login": "asks and stores the token on this machine", "logout": "only this machine's config",
	"link": "only this directory's link", "unlink": "only this directory's link",
	"ci-token": "prints one token", "help": "text for a person", "completion": "prints a shell script",
	"cluster": "shows the install as it runs",
	"open":    "opens a browser, or prints one address", "init": "asks and writes flotila.yaml",
	"exec": "a terminal", "addon exec": "a terminal", "proxy": "a tunnel until it is stopped", "addon connect": "a database client through a tunnel",
	"dev": "runs a local command", "cp": "copies files (- is a tar stream)",
	"api":     "prints the API's answer as it is",
	"upgrade": "replaces this binary (version -json tells what is new)", "self-update": "upgrade by another name",
	"import compose": "writes flotila.yaml", "import docker-run": "writes flotila.yaml", "import heroku": "writes flotila.yaml",
	"import render": "writes flotila.yaml", "import kubernetes": "writes flotila.yaml",
	"templates index": "writes index.json", "templates keygen": "writes a key file",
	"snapshot keygen": "writes a key file", "snapshot encrypt": "a file in, a file out", "snapshot decrypt": "a file in, a file out",
	"snapshot check": "prints one word", "snapshot copy-binary": "copies this binary",
	"ui": "a terminal UI",
}

// Every command that reads or changes something has -json.
func TestEveryCommandHasJSON(t *testing.T) {
	seen := map[string]bool{}
	var walk func(prefix string, m map[string]*compSpec)
	walk = func(prefix string, m map[string]*compSpec) {
		for name, c := range m {
			path := strings.TrimSpace(prefix + " " + name)
			walk(path, c.subs)
			if c.flags == "" && len(c.args) == 0 && len(c.subs) > 0 {
				continue // only its subcommands do something
			}
			_, has := c.flagMap()["json"]
			_, exempt := noJSON[path]
			seen[path] = true
			switch {
			case !has && !exempt:
				t.Errorf("%q has no -json: add jsonFlag, or a reason to noJSON", path)
			case has && exempt:
				t.Errorf("%q has -json, but noJSON names it", path)
			}
		}
	}
	walk("", commands)
	for path := range noJSON {
		if !seen[path] {
			t.Errorf("noJSON names %q, which is no command", path)
		}
	}
}

func fakeFetch(kind string) []string {
	return map[string][]string{
		"app":     {"shop/prod/web", "shop/prod/worker", "blog/prod/ghost"},
		"addon":   {"shop/prod/pg"},
		"project": {"shop", "blog"},
		"env":     {"prod", "staging"},
	}[kind]
}

func TestComplete(t *testing.T) {
	cases := []struct {
		words []string
		want  []string
	}{
		{[]string{"dep"}, []string{"deploy", "deploys"}},
		{[]string{"d"}, []string{"deploy", "deploys", "dev", "doctor", "domains"}},
		{[]string{"__"}, nil},
		{[]string{"deploy", "-"}, []string{"-a", "-at", "-cancel", "-debounce", "-dir", "-image", "-json", "-no-cache", "-note", "-once-healthy", "-ref", "-scheduled", "-wait", "-watch"}},
		{[]string{"deploy", "-a", "shop/"}, []string{"shop/prod/web", "shop/prod/worker"}},
		{[]string{"deploy", "-a", "x", "-dir", ""}, []string{":dirs"}},
		{[]string{"deploy", "-wait", ""}, nil},
		{[]string{"addon", ""}, []string{"backup", "backups", "connect", "create", "delete", "dump", "edit", "exec", "import", "list", "move", "pin", "query", "refresh", "restore", "scale", "schema", "unpin", "upgrade", "users"}},
		{[]string{"addon", "dump", ""}, []string{"shop/prod/pg"}},
		{[]string{"addon", "dump", "-o", ""}, []string{":files"}},
		{[]string{"addon", "dump", "-"}, []string{"-backup", "-database", "-json", "-masked", "-o", "-unmasked"}},
		{[]string{"env", ""}, []string{"create", "delete", "diff", "extend", "history", "import", "keep", "list", "matrix", "rollback", "rotate", "schedule", "set", "stale", "unset"}},
		{[]string{"env", "set", "-a", "shop/prod/web", ""}, nil},
		{[]string{"env", "diff", "-p", "shop", "s"}, []string{"staging"}},
		{[]string{"env", "create", ""}, []string{"blog", "shop"}},
		{[]string{"gitops", ""}, []string{"blog", "shop"}},
		{[]string{"gitops", "shop", ""}, []string{"sync"}},
		{[]string{"proxy", "shop/prod/"}, []string{"shop/prod/pg", "shop/prod/web", "shop/prod/worker"}},
		{[]string{"promote", "prod", "staging", "b"}, []string{"blog/prod/ghost"}},
		{[]string{"promote", "-env", ""}, []string{"keys", "values"}},
		{[]string{"init", "-db", "p"}, []string{"postgres"}},
		{[]string{"completion", ""}, []string{"bash", "fish", "zsh"}},
		{[]string{"open", "-l"}, []string{"-logs"}},
		{[]string{"run", "-a", "x", "--", ""}, nil},
		{[]string{"help", "dep"}, []string{"deploy", "deploys"}},
		{[]string{"help", "envi"}, []string{"environment"}},
		{[]string{"help", "addon", "us"}, []string{"users"}},
		{[]string{"help", "addon", "users", "c"}, []string{"create"}},
		{[]string{"help", "nope", ""}, nil},
		{[]string{"nope", ""}, nil},
		{[]string{"apps", "-p="}, nil},
	}
	for _, c := range cases {
		got := complete(c.words, fakeFetch)
		if !slices.Equal(got, c.want) {
			t.Errorf("complete %q = %q, want %q", c.words, got, c.want)
		}
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	f()
	w.Close()
	return string(<-done)
}

// __complete lists names from the API and caches them for a minute.
func TestCompleteFromAPI(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps":     `[{"id":"shop--prod--web","name":"web","project":"shop","environment":"prod"},{"id":"old","name":"old"}]`,
		"GET /api/projects": `[{"name":"shop","environments":["prod","staging"]}]`,
	})
	out := captureStdout(t, func() { cmdComplete([]string{"logs", "-a", ""}) })
	if out != "old\nshop/prod/web\n" {
		t.Fatalf("apps: %q", out)
	}
	captureStdout(t, func() { cmdComplete([]string{"logs", "-a", "s"}) })
	if n := strings.Count(strings.Join(f.calls, ","), "GET /api/apps"); n != 1 {
		t.Fatalf("apps fetched %d times, want once (cached): %v", n, f.calls)
	}
	if out := captureStdout(t, func() { cmdComplete([]string{"env", "diff", ""}) }); out != "prod\nstaging\n" {
		t.Fatalf("environments: %q", out)
	}
	// An error (here 404) completes nothing and prints nothing.
	if out := captureStdout(t, func() { cmdComplete([]string{"addon", "dump", ""}) }); out != "" {
		t.Fatalf("on error: %q", out)
	}
	// Not logged in: nothing, no request.
	t.Setenv("FLOTILA_URL", "")
	t.Setenv("FLOTILA_CONFIG", filepath.Join(cache, "none.json"))
	n := len(f.calls)
	if out := captureStdout(t, func() { cmdComplete([]string{"apps", "-p", ""}) }); out != "" || len(f.calls) != n {
		t.Fatalf("logged out: %q, %d calls", out, len(f.calls)-n)
	}
}

func TestCompletionScripts(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish"} {
		out := captureStdout(t, func() {
			if err := cmdCompletion([]string{sh}); err != nil {
				t.Error(err)
			}
		})
		if !strings.Contains(out, "__complete") || !strings.Contains(out, ":files") {
			t.Errorf("%s script: %s", sh, out)
		}
	}
	if err := cmdCompletion([]string{"tcsh"}); err == nil {
		t.Error("tcsh: want an error")
	}
}

func TestUIURL(t *testing.T) {
	cases := []struct{ base, id, tab, want string }{
		{"https://admin.example.com/", "", "", "https://admin.example.com/#/"},
		{"https://admin.example.com", "shop--prod--web", "", "https://admin.example.com/#/apps/shop--prod--web"},
		{"https://admin.example.com", "shop--prod--web", "logs", "https://admin.example.com/#/apps/shop--prod--web/logs"},
		{"https://admin.example.com", "a b", "deploys", "https://admin.example.com/#/apps/a%20b/deploys"},
	}
	for _, c := range cases {
		if got := uiURL(c.base, c.id, c.tab); got != c.want {
			t.Errorf("uiURL(%q, %q, %q) = %q, want %q", c.base, c.id, c.tab, got, c.want)
		}
	}
}

func TestOpen(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web": `{"app":{"name":"web","services":[{"name":"web","domains":["*.shop.example.com","shop.example.com"]}]}}`,
		"GET /api/apps/shop--prod--api": `{"app":{"name":"api","services":[{"name":"api"}]}}`,
	})
	base := os.Getenv("FLOTILA_URL")
	var opened []string
	old := openBrowser
	openBrowser = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { openBrowser = old })

	if err := cmdOpen([]string{"shop/prod/web", "-deploys"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdOpen([]string{"-site", "-a", "shop/prod/web"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLOTILA_APP", "shop/prod/web")
	if err := cmdOpen([]string{"-logs"}); err != nil {
		t.Fatal(err)
	}
	want := []string{base + "/#/apps/shop--prod--web/deploys", "https://shop.example.com", base + "/#/apps/shop--prod--web/logs"}
	if !slices.Equal(opened, want) {
		t.Fatalf("opened %q, want %q", opened, want)
	}
	out := captureStdout(t, func() {
		if err := cmdOpen([]string{"-print", "-metrics"}); err != nil {
			t.Error(err)
		}
	})
	if out != base+"/#/apps/shop--prod--web/metrics\n" || len(opened) != 3 {
		t.Fatalf("print: %q (opened %d)", out, len(opened))
	}
	if err := cmdOpen([]string{"-site", "shop/prod/api"}); err == nil || !strings.Contains(err.Error(), "no domain") {
		t.Fatalf("no domain: %v", err)
	}
	if err := cmdOpen([]string{"-logs", "-site"}); err == nil {
		t.Fatal("two targets: want an error")
	}
	t.Setenv("FLOTILA_APP", "")
	if err := cmdOpen([]string{"-logs"}); err == nil {
		t.Fatal("-logs without an app: want an error")
	}
	if out := captureStdout(t, func() { cmdOpen([]string{"-print"}) }); out != base+"/#/\n" {
		t.Fatalf("overview: %q", out)
	}
}

func TestOpenSearchTerm(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/search": `{"results":[
			{"type":"app","id":"shop--prod--web","title":"web","subtitle":"shop / prod","url":"#/apps/shop--prod--web","match":"exact"},
			{"type":"app","id":"blog--prod--web","title":"web","subtitle":"blog / prod","url":"#/apps/blog--prod--web","match":"exact"},
			{"type":"addon","id":"shop--prod--main","title":"main","subtitle":"postgres · shop / prod","url":"#/addons/shop--prod--main","match":"prefix"}]}`,
	})
	base := os.Getenv("FLOTILA_URL")
	openPrint := func(args ...string) (string, error) {
		var err error
		out := captureStdout(t, func() { err = cmdOpen(append(args, "-print")) })
		return out, err
	}
	// Two exact apps: ambiguous, both listed.
	if _, err := openPrint("web"); err == nil || !strings.Contains(err.Error(), "shop/prod/web") || !strings.Contains(err.Error(), "blog/prod/web") {
		t.Fatalf("ambiguous: %v", err)
	}
	if !slices.Contains(f.calls, "GET /api/search") {
		t.Fatalf("calls %v", f.calls)
	}
	// An ID is not searched for.
	n := len(f.calls)
	if out, err := openPrint("shop/prod/web", "-logs"); err != nil || out != base+"/#/apps/shop--prod--web/logs\n" || len(f.calls) != n {
		t.Fatalf("id: %q %v %v", out, err, f.calls[n:])
	}
}

func TestResolveTerm(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/search": `{"results":[
			{"type":"project","id":"shop","title":"shop","url":"#/p/shop/prod","match":"exact"},
			{"type":"app","id":"shop--prod--shopfront","title":"shopfront","url":"#/apps/shop--prod--shopfront","match":"prefix"},
			{"type":"addon","id":"shop--prod--shopdb","title":"shopdb","url":"#/addons/shop--prod--shopdb","match":"prefix"}]}`,
	})
	if h, err := resolveTerm("shop", false); err != nil || h.ID != "shop" {
		t.Fatalf("the exact match: %v %v", h, err)
	}
	if h, err := resolveTerm("shop", true); err != nil || h.ID != "shop--prod--shopfront" {
		t.Fatalf("the only app: %v %v", h, err)
	}
	base := os.Getenv("FLOTILA_URL")
	out := captureStdout(t, func() {
		if err := cmdOpen([]string{"shop", "-print"}); err != nil {
			t.Error(err)
		}
	})
	if out != base+"/#/p/shop/prod\n" {
		t.Fatalf("project page: %q", out)
	}
	out = captureStdout(t, func() {
		if err := cmdOpen([]string{"shop", "-deploys", "-print"}); err != nil {
			t.Error(err)
		}
	})
	if out != base+"/#/apps/shop--prod--shopfront/deploys\n" {
		t.Fatalf("app tab: %q", out)
	}
}
