package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// recServer is a fake server with one project; plan and apply answers are
// set per test.
type recServer struct {
	export     string // GET /api/projects/shop/export
	planCode   int
	plan       string
	apply      func(n int) (int, string) // n: the nth apply
	applied    []map[string]any
	planned    []map[string]any
	applyQuery string
	match      string
	put        map[string]any
	deleted    []string
	onPlan     func()
}

const testExport = `{"project":"shop","description":"Shop","dashboards":{"d":{}},"env_groups":{"mail":{"env":{"X":null}}},
 "previews":{"from":"production"},
 "environments":{"production":{
  "addons":{"db":{"kind":"postgres","version":"17","cpu":500,"memory_mb":512,"pg_extensions":["citext"]}},
  "apps":{"web":{"image":"web:1","env":{"SECRET":null,"token":null},"notes":"Runbook","addons":[{"addon":"db"}],
          "services":[{"name":"web","port":80,"count":2,"command":["echo","${HOME} $${X}"]}]},
          "other":{"image":"other:1","env":{},"services":[{"name":"web"}]}}}}}`

func newRecServer(t *testing.T) *recServer {
	s := &recServer{export: testExport, planCode: 200,
		plan:  `{"plan_id":"p1","etag":"\"e1\"","changes":[{"kind":"app","id":"shop--production--web","action":"update","fields":["image"]}],"notes":["app shop--production--other is not in the file (kept; --prune deletes it)"]}`,
		apply: func(int) (int, string) { return 200, "" }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		switch r.Method + " " + r.URL.Path {
		case "GET /api/projects/shop/export":
			if s.export == "" {
				w.WriteHeader(404)
				io.WriteString(w, `{"error":"not found"}`)
				return
			}
			io.WriteString(w, s.export)
		case "POST /api/plan":
			s.planned = append(s.planned, body)
			if s.onPlan != nil {
				s.onPlan()
			}
			w.WriteHeader(s.planCode)
			io.WriteString(w, s.plan)
		case "POST /api/apply":
			s.applied = append(s.applied, body)
			s.applyQuery, s.match = r.URL.RawQuery, r.Header.Get("If-Match")
			code, out := s.apply(len(s.applied))
			if out == "" {
				out = strings.ReplaceAll(s.plan, `"action"`, `"done":true,"action"`)
			}
			w.WriteHeader(code)
			io.WriteString(w, out)
		case "GET /api/projects/shop":
			io.WriteString(w, `{"name":"shop","environments":["production","pr-1"],"etag":"\"ep\""}`)
		case "PUT /api/projects/shop":
			s.put, s.match = body, r.Header.Get("If-Match")
			io.WriteString(w, `{}`)
		case "GET /api/system":
			io.WriteString(w, `{"delete_impact":true}`)
		case "GET /api/size-presets":
			io.WriteString(w, `{"presets":[{"name":"s","cpu":250,"memory_mb":256}]}`)
		case "DELETE /api/apps/shop--production--web":
			if r.URL.Query().Get("dry_run") == "true" {
				io.WriteString(w, `{"kind":"app","id":"shop--production--web","trash":{"days":7,"until":"2030-01-02T00:00:00Z"},"addons":["shop--production--main"]}`)
				return
			}
			s.deleted = append(s.deleted, r.URL.Path)
			w.WriteHeader(204)
		case "DELETE /api/addons/shop--production--main":
			s.deleted = append(s.deleted, r.URL.Path)
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	t.Setenv("FLOTILA_APP", "")
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("VISUAL", "")
	old := stdinTTY
	stdinTTY = func() bool { return true }
	t.Cleanup(func() { stdinTTY = old })
	return s
}

// setEditor makes $EDITOR a script; it runs with the file as $1 and the
// number of the run as $n, and keeps what each run saw in seen.N.
func setEditor(t *testing.T, script string) string {
	dir := t.TempDir()
	p := filepath.Join(dir, "ed.sh")
	if err := os.WriteFile(p, []byte(`n=$(( $(cat `+dir+`/n 2>/dev/null || echo 0) + 1 )); echo $n > `+dir+`/n
cp "$1" `+dir+`/seen.$n; ls -l "$1" > `+dir+`/mode
`+script+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", "sh "+p)
	return dir
}

func tempFiles(t *testing.T) []string {
	l, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "flotila-*"))
	return l
}

func seen(t *testing.T, dir, n string) string {
	b, err := os.ReadFile(filepath.Join(dir, "seen."+n))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func setStdin(t *testing.T, s string) {
	p := filepath.Join(t.TempDir(), "in")
	os.WriteFile(p, []byte(s), 0o600)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

// An edited app: the file sent names only that app, with everything else
// of it as it was (env values as null), and is removed after the save.
func TestEditApp(t *testing.T) {
	s := newRecServer(t)
	dir := setEditor(t, `sed -i 's/web:1/web:2/' "$1"`)
	setStdin(t, "yes\n")
	out := captureStdout(t, func() {
		if err := cmdApps([]string{"edit", "shop/production/web"}); err != nil {
			t.Error(err)
		}
	})
	if len(s.applied) != 1 || s.applyQuery != "plan=p1" || s.match != `"e1"` {
		t.Fatalf("applied %v, query %q, If-Match %q", s.applied, s.applyQuery, s.match)
	}
	var want map[string]any
	json.Unmarshal([]byte(testExport), &want)
	delete(want, "dashboards")
	delete(want, "env_groups")
	prod := subMap(want, "environments", "production")
	delete(prod, "addons")
	delete(subMap(prod, "apps"), "other")
	subMap(prod, "apps", "web")["image"] = "web:2"
	if !reflect.DeepEqual(s.applied[0], want) {
		t.Fatalf("sent %v\nwant %v", s.applied[0], want)
	}
	if strings.Contains(out, "other") || !strings.Contains(out, "(image)") {
		t.Errorf("output %q", out)
	}
	if l := tempFiles(t); len(l) != 0 {
		t.Errorf("left behind: %v", l)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "mode")); !strings.HasPrefix(string(b), "-rw-------") {
		t.Errorf("mode %s", b)
	}
}

func TestEditUnchanged(t *testing.T) {
	s := newRecServer(t)
	for _, script := range []string{"true", `echo "# a comment" >> "$1"`} {
		setEditor(t, script)
		if out := captureStdout(t, func() {
			if err := cmdApps([]string{"edit", "shop/production/web"}); err != nil {
				t.Error(err)
			}
		}); out != "No changes.\n" {
			t.Errorf("output %q", out)
		}
	}
	if len(s.planned)+len(s.applied) != 0 || len(tempFiles(t)) != 0 {
		t.Fatalf("planned %v, applied %v, files %v", s.planned, s.applied, tempFiles(t))
	}
}

// A refused file opens again with the error on top and the edits in it.
func TestEditReopens(t *testing.T) {
	s := newRecServer(t)
	s.apply = func(n int) (int, string) {
		if n == 1 {
			return 422, `{"changes":[{"kind":"app","id":"shop--production--web","action":"update","error":"image: bad\nreally"}]}`
		}
		return 200, ""
	}
	dir := setEditor(t, `case $n in 1) sed -i 's/web:1/web:2/' "$1";; 2) sed -i 's/web:2/web:3/' "$1";; esac`)
	captureStdout(t, func() {
		if err := cmdApps([]string{"edit", "-yes", "shop/production/web"}); err != nil {
			t.Error(err)
		}
	})
	second := seen(t, dir, "2")
	if !strings.HasPrefix(second, "#! Not saved: app shop/production/web: image: bad\n#! really\n# app") || !strings.Contains(second, "web:2") {
		t.Fatalf("second file:\n%s", second)
	}
	if len(s.applied) != 2 || subMap(s.applied[1], "environments", "production", "apps", "web")["image"] != "web:3" {
		t.Fatalf("applied %v", s.applied)
	}
}

// Closed as it was after an error, answered no, or broken YAML nobody
// corrects: nothing saved, the file stays and is named.
func TestEditKeepsFile(t *testing.T) {
	for name, c := range map[string]struct {
		script, stdin string
		planCode      int
		tty           bool
	}{
		"refused":  {`[ $n = 1 ] && sed -i 's/web:1/web:2/' "$1" || true`, "yes\n", 422, true},
		"no":       {`sed -i 's/web:1/web:2/' "$1"`, "no\n", 200, true},
		"bad yaml": {`echo "web:2: [" >> "$1"`, "", 200, false},
		"editor":   {`sed -i 's/web:1/web:2/' "$1"; exit 3`, "", 200, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newRecServer(t)
			s.planCode = c.planCode
			stdinTTY = func() bool { return c.tty }
			setEditor(t, c.script)
			setStdin(t, c.stdin)
			var err error
			captureStdout(t, func() { err = cmdApps([]string{"edit", "shop/production/web"}) })
			l := tempFiles(t)
			if err == nil || len(l) != 1 || !strings.Contains(err.Error(), l[0]) || len(s.applied) != 0 {
				t.Fatalf("err %v, files %v, applied %v", err, l, s.applied)
			}
			if b, _ := os.ReadFile(l[0]); !strings.Contains(string(b), "web:2") {
				t.Fatalf("the edit is lost:\n%s", b)
			}
		})
	}
}

// Changed on the server while the editor was open: never overwritten
// without showing it.
func TestEditConflict(t *testing.T) {
	s := newRecServer(t)
	changed := strings.Replace(testExport, `"count":2`, `"count":5`, 1)
	s.onPlan = func() { s.export = changed }
	dir := setEditor(t, `case $n in 1) sed -i 's/web:1/web:2/' "$1";; 2) sed -i 's/count: 2/count: 5/' "$1";; esac`)
	captureStdout(t, func() {
		if err := cmdApps([]string{"edit", "-yes", "shop/production/web"}); err != nil {
			t.Error(err)
		}
	})
	if sec := seen(t, dir, "2"); !strings.Contains(sec, "#!   services[0].count: 2 → 5\n") || !strings.Contains(sec, "web:2") {
		t.Fatalf("second file:\n%s", sec)
	}
	if len(s.applied) != 1 {
		t.Fatalf("applied %v", s.applied)
	}

	// With -yes the same file is not saved over it.
	s = newRecServer(t)
	s.onPlan = func() { s.export = changed }
	setEditor(t, `sed -i 's/web:1/web:2/' "$1"`)
	var err error
	captureStdout(t, func() { err = cmdApps([]string{"edit", "-yes", "shop/production/web"}) })
	if err == nil || len(s.applied) != 0 {
		t.Fatalf("err %v, applied %v", err, s.applied)
	}
}

// A plan that touches anything else is refused.
func TestEditOnlyTheRecord(t *testing.T) {
	s := newRecServer(t)
	stdinTTY = func() bool { return false }
	for _, ch := range []string{
		`{"kind":"project","id":"shop","action":"update"}`,
		`{"kind":"app","id":"shop--production--other","action":"update"}`,
		`{"kind":"app","id":"shop--production--web","action":"delete"}`,
	} {
		s.plan = `{"plan_id":"p1","changes":[` + ch + `]}`
		setEditor(t, `sed -i 's/web:1/web:2/' "$1"`)
		var err error
		captureStdout(t, func() { err = cmdApps([]string{"edit", "-yes", "shop/production/web"}) })
		if err == nil || len(s.applied) != 0 {
			t.Fatalf("%s: err %v, applied %v", ch, err, s.applied)
		}
	}
}

// A field taken out is cleared where the server would keep a missing one.
func TestEditRemovedFields(t *testing.T) {
	s := newRecServer(t)
	s.plan = `{"plan_id":"p1","changes":[{"kind":"addon","id":"shop--production--db","action":"update"}]}`
	setEditor(t, `grep -v citext "$1" | grep -v pg_extensions > "$1.x"; cat "$1.x" > "$1"; rm "$1.x"`)
	captureStdout(t, func() {
		if err := cmdDB([]string{"edit", "-yes", "shop/production/db"}); err != nil {
			t.Error(err)
		}
	})
	if v, ok := subMap(s.applied[0], "environments", "production", "addons", "db")["pg_extensions"].([]any); !ok || len(v) != 0 {
		t.Fatalf("applied %v", s.applied)
	}
}

// A project is saved with a PUT that keeps its preview environments.
func TestEditProject(t *testing.T) {
	s := newRecServer(t)
	s.export = `{"project":"shop","description":"Shop","protected":[{"environment":"production"}],"logs":{"mask_secrets":false},"environments":{"production":{"apps":{"web":{}}}}}`
	s.plan = `{"plan_id":"p1","changes":[{"kind":"project","id":"shop","action":"update","etag":"\"ep\""}]}`
	dir := setEditor(t, `printf 'environments: {production: {}, staging: {}}\n' > "$1"`)
	captureStdout(t, func() {
		if err := cmdProjects([]string{"edit", "-yes", "shop"}); err != nil {
			t.Error(err)
		}
	})
	if f := seen(t, dir, "1"); strings.Contains(f, "web") || strings.Contains(f, "project: shop") {
		t.Errorf("file:\n%s", f)
	}
	want := map[string]any{"protected": []any{}, "logs": map[string]any{"mask_secrets": true}, "environments": []any{"production", "pr-1", "staging"}}
	if !reflect.DeepEqual(s.put, want) || s.match != `"ep"` {
		t.Fatalf("PUT %v (If-Match %q), want %v", s.put, s.match, want)
	}
	// Removing an environment is refused.
	stdinTTY = func() bool { return false }
	setEditor(t, `printf 'environments: {staging: {}}\n' > "$1"`)
	if err := cmdProjects([]string{"edit", "-yes", "shop"}); err == nil || !strings.Contains(err.Error(), "flotila env delete shop production") {
		t.Fatalf("removed environment: %v", err)
	}
}

func TestCreate(t *testing.T) {
	s := newRecServer(t)
	s.plan = `{"plan_id":"p1","changes":[{"kind":"app","id":"shop--production--api","action":"create"}]}`
	run := func(args ...string) (err error) {
		captureStdout(t, func() {
			err = map[string]func([]string) error{"apps": cmdApps, "addon": cmdDB, "projects": cmdProjects}[args[0]](args[1:])
		})
		return err
	}
	if err := run("apps", "create", "shop/production/api", "-image", "api:1", "-port", "8080", "-domain", "auto", "-size", "s"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"image": "api:1", "services": []any{map[string]any{"name": "web", "port": 8080.0, "domains": []any{"auto"}, "cpu": 250.0, "memory_mb": 256.0}}}
	if got := subMap(s.applied[0], "environments", "production", "apps", "api"); !reflect.DeepEqual(got, want) {
		t.Fatalf("applied %v", got)
	}

	// From a file, ${NAME} from the environment.
	t.Setenv("KEY", "k")
	f := filepath.Join(t.TempDir(), "api.yaml")
	os.WriteFile(f, []byte("image: api:1\nenv: {KEY: '${KEY}'}\nservices: [{name: web}]\n"), 0o600)
	if err := run("apps", "create", "shop/production/api", "-f", f); err != nil {
		t.Fatal(err)
	}
	if got := subMap(s.applied[1], "environments", "production", "apps", "api", "env"); got["KEY"] != "k" {
		t.Fatalf("env %v", got)
	}

	// An add-on linked to an app that has DATABASE_URL already.
	s.plan = `{"plan_id":"p1","changes":[{"kind":"addon","id":"shop--production--db-2","action":"create"},{"kind":"app","id":"shop--production--web","action":"update","fields":["addons"]}]}`
	if err := run("addon", "create", "shop/production/db-2", "-kind", "postgres", "-link", "web"); err != nil {
		t.Fatal(err)
	}
	web := subMap(s.applied[2], "environments", "production", "apps", "web")
	// Backed up by default, unless -backup off or a kind without backups.
	backup := func(i int, name string) any {
		return subMap(s.applied[i], "environments", "production", "addons", name)["backup"]
	}
	if want := map[string]any{"schedule": "0 3 * * *", "keep_daily": 14.0}; !reflect.DeepEqual(backup(2, "db-2"), want) {
		t.Fatalf("backup %v", backup(2, "db-2"))
	}
	linked := s.plan
	s.plan = `{"plan_id":"p1","changes":[{"kind":"addon","id":"shop--production--db-2","action":"create"}]}`
	for i, a := range [][]string{{"-kind", "postgres", "-backup", "off"}, {"-kind", "nats"}} {
		if err := run(append([]string{"addon", "create", "shop/production/db-2"}, a...)...); err != nil || backup(3+i, "db-2") != nil {
			t.Fatalf("%v: %v", a, err)
		}
	}
	if err := run("addon", "create", "shop/production/db-2", "-kind", "nats", "-backup", "0 1 * * *"); err == nil {
		t.Fatal("-backup of a kind without backups")
	}
	s.plan = linked
	links := []any{map[string]any{"addon": "db"}, map[string]any{"addon": "db-2", "env": "DB_2_DATABASE_URL"}}
	if !reflect.DeepEqual(web["addons"], links) || web["notes"] != "Runbook" || len(web["env"].(map[string]any)) != 2 {
		t.Fatalf("linked app %v", web)
	}
	s.plan = strings.Replace(s.plan, `["addons"]`, `["addons","image"]`, 1)
	if err := run("addon", "create", "shop/production/db-2", "-kind", "postgres", "-link", "web"); err == nil {
		t.Fatal("a link that changes more of the app")
	}

	for _, args := range [][]string{
		{"apps", "create", "shop/production/web", "-image", "x"},          // exists
		{"apps", "create", "shop/nowhere/web", "-image", "x"},             // no such environment
		{"apps", "create", "shop/production/new"},                         // no image
		{"apps", "create", "shop/production/new", "-f", f, "-port", "80"}, // both
		{"addon", "create", "shop/production/new", "-kind", "redis", "-link", "nope"},
		{"projects", "create", "shop"},
	} {
		if err := run(args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	if len(s.applied) != 5 {
		t.Fatalf("applied %d", len(s.applied))
	}

	s.export = ""
	s.plan = `{"plan_id":"p1","changes":[{"kind":"project","id":"shop","action":"create"}]}`
	if err := run("projects", "create", "shop", "-e", "production,staging"); err != nil {
		t.Fatal(err)
	}
	if got := s.applied[5]; !reflect.DeepEqual(got, map[string]any{"project": "shop", "environments": map[string]any{"production": map[string]any{}, "staging": map[string]any{}}}) {
		t.Fatalf("project %v", got)
	}
}

func TestRecordDelete(t *testing.T) {
	s := newRecServer(t)
	run := func(stdin string, args ...string) (out string, err error) {
		setStdin(t, stdin)
		out = captureStdout(t, func() { err = cmdApps(append([]string{"delete"}, args...)) })
		return out, err
	}
	for _, in := range []string{"", "yes\n", "web\n"} {
		if _, err := run(in, "shop/production/web"); err == nil || len(s.deleted) != 0 {
			t.Fatalf("%q: err %v, deleted %v", in, err, s.deleted)
		}
	}
	if _, err := run(""); err == nil {
		t.Fatal("without a name")
	}
	out, err := run("shop/production/web\n", "shop/production/web")
	if err != nil || len(s.deleted) != 1 || !strings.Contains(out, "flotila trash restore shop/production/web") {
		t.Fatalf("err %v, deleted %v, output %q", err, s.deleted, out)
	}
	if _, err := run("", "shop/production/web", "-yes"); err != nil || len(s.deleted) != 2 {
		t.Fatalf("-yes: %v, deleted %v", err, s.deleted)
	}
	// Its add-ons only when asked, after the app.
	if _, err := run("", "shop/production/web", "-yes", "-addons"); err != nil || len(s.deleted) != 4 || s.deleted[3] != "/api/addons/shop--production--main" {
		t.Fatalf("-addons: %v, deleted %v", err, s.deleted)
	}
}

func TestListJSON(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/apps":   `[{"id":"a--p--x","project":"a"},{"id":"b--p--x","project":"b"}]`,
		"GET /api/addons": `[{"id":"a--p--db","project":"a","kind":"redis","version":"7","status":"running","backup":true}]`,
	})
	if out := captureStdout(t, func() { cmdApps([]string{"list", "-p", "b", "-json"}) }); out != `[{"id":"b--p--x","project":"b"}]`+"\n" {
		t.Errorf("apps %q", out)
	}
	if out := captureStdout(t, func() { cmdDB([]string{"list"}) }); !strings.Contains(out, "a/p/db") || !strings.Contains(out, "redis") {
		t.Errorf("add-ons %q", out)
	}
}

func TestAddonScale(t *testing.T) {
	s := newRecServer(t)
	s.export = strings.Replace(testExport, `"apps":{"web"`, `"x":{},"apps":{"web"`, 1)
	s.export = strings.Replace(s.export, `"addons":{`, `"addons":{"cache":{"kind":"valkey","memory_mb":256,"redis":{"maxmemory":"200mb","maxmemory_policy":"allkeys-lru"}},`, 1)
	s.plan = `{"plan_id":"p1","changes":[{"kind":"addon","id":"shop--production--cache","action":"update","fields":["redis"]}]}`
	run := func(args string) (string, error) {
		var err error
		out := captureStdout(t, func() { err = cmdDB(strings.Fields("scale shop/production/" + args)) })
		return out, err
	}
	if out, err := run("cache"); err != nil || !strings.Contains(out, "256 MB") || !strings.Contains(out, "200mb, then allkeys-lru") || len(s.planned) != 0 {
		t.Errorf("show: %s %v", out, err)
	}
	sent := func() map[string]any {
		return subMap(s.applied[len(s.applied)-1], "environments", "production", "addons", "cache")
	}
	if _, err := run("cache -memory 512 -max-memory 400mb -yes"); err != nil {
		t.Fatal(err)
	}
	if e := sent(); fmt.Sprint(e["memory_mb"]) != "512" || fmt.Sprint(e["redis"]) != "map[maxmemory:400mb maxmemory_policy:allkeys-lru]" {
		t.Errorf("sent %v", e)
	}
	if _, err := run("cache -size s -max-memory auto -yes"); err != nil {
		t.Fatal(err)
	}
	if e := sent(); fmt.Sprint(e["cpu"], e["memory_mb"]) != "250 256" || fmt.Sprint(e["redis"]) != "map[maxmemory_policy:allkeys-lru]" {
		t.Errorf("sent %v", e)
	}
	n := len(s.planned)
	if _, err := run("db -max-memory 1gb -yes"); err == nil || len(s.planned) != n {
		t.Errorf("postgres took a redis limit: %v", err)
	}
}
