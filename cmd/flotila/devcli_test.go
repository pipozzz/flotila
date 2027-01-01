package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI records requests and answers from a table keyed "METHOD path".
type fakeAPI struct {
	mu    sync.Mutex
	calls []string
	body  map[string]string
	match map[string]string // If-Match per call
}

func newFakeAPI(t *testing.T, answers map[string]string) (*fakeAPI, *httptest.Server) {
	f := &fakeAPI{body: map[string]string{}, match: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"unauthorized"}`)
			return
		}
		key := r.Method + " " + r.URL.Path
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, key)
		f.body[key] = string(b)
		f.match[key] = r.Header.Get("If-Match")
		f.mu.Unlock()
		a, ok := answers[key]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"not found"}`)
			return
		}
		io.WriteString(w, a)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	t.Setenv("FLOTILA_APP", "")
	return f, srv
}

func TestEnvSetUnset(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{"PATCH /api/apps/shop--prod--web": `{"app":"shop--prod--web","eval_id":"e1"}`,
		"GET /api/apps/shop--prod--web": `{"app":{},"etag":"\"e1\""}`})
	if err := cmdEnv([]string{"set", "-a", "shop/prod/web", "A=1", "B=x=y"}); err != nil {
		t.Fatal(err)
	}
	if f.match["PATCH /api/apps/shop--prod--web"] != `"e1"` {
		t.Fatalf("If-Match %q", f.match["PATCH /api/apps/shop--prod--web"])
	}
	var got map[string]map[string]any
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &got)
	if got["env"]["A"] != "1" || got["env"]["B"] != "x=y" {
		t.Fatalf("set body %v", got)
	}
	// Flags after the positional arguments work too.
	if err := cmdEnv([]string{"unset", "A", "-a", "shop--prod--web"}); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &got)
	if v, ok := got["env"]["A"]; !ok || v != nil {
		t.Fatalf("unset body %v", got)
	}
	if err := cmdEnv([]string{"set", "-a", "shop/prod/web", "NOEQUALS"}); err == nil {
		t.Fatal("KEY without =")
	}
}

func TestEnvGroup(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"PATCH /api/projects/shop/env-groups/mail": `{"group":{"apps":["shop--prod--web"]},"rollout":"r1"}`,
		"GET /api/projects/shop/env-groups/mail":   `{"env_keys":["B","A"]}`,
	})
	t.Setenv("FLOTILA_APP", "shop/prod/web") // -g wins over the default app
	if err := cmdEnv([]string{"set", "-g", "shop/mail", "A=1"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdEnv([]string{"unset", "B", "-g", "shop/prod/mail"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdEnv([]string{"-g", "shop/mail"}); err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]any
	json.Unmarshal([]byte(f.body["PATCH /api/projects/shop/env-groups/mail"]), &got)
	if v, ok := got["env"]["B"]; !ok || v != nil {
		t.Fatalf("unset body %v", got)
	}
	if strings.Join(f.calls, ",") != "PATCH /api/projects/shop/env-groups/mail,PATCH /api/projects/shop/env-groups/mail,GET /api/projects/shop/env-groups/mail" {
		t.Fatalf("calls %v", f.calls)
	}
	for _, bad := range []string{"shop", "shop//mail", "a/b/c/d"} {
		if _, err := groupPath(bad); err == nil {
			t.Fatalf("group %q: no error", bad)
		}
	}
	if p, _ := groupPath("shop/prod/mail"); p != "/api/projects/shop/env-groups/mail?environment=prod" {
		t.Fatalf("path %s", p)
	}
}

func TestRollbackPicksPreviousBuild(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps/a--b--c": `{"app":{"image":"reg/a:3","source":{"repo":"https://g/a"}}}`,
		"GET /api/apps/a--b--c/builds": `[{"id":"4","status":"failed","image":""},{"id":"3","status":"succeeded","image":"reg/a:3"},
			{"id":"2","status":"failed"},{"id":"1","status":"succeeded","image":"reg/a:1"}]`,
		"POST /api/apps/a--b--c/builds/1/deploy": `{"eval_id":"e"}`,
	})
	if err := cmdRollback([]string{"-a", "a/b/c"}); err != nil {
		t.Fatal(err)
	}
	if last := f.calls[len(f.calls)-1]; last != "POST /api/apps/a--b--c/builds/1/deploy" {
		t.Fatalf("calls %v", f.calls)
	}
}

// An app that runs an image goes back to the newest earlier deploy with
// another image; one that follows another app's builds does not.
func TestRollbackImageApp(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps/a--b--c": `{"app":{"image":"reg/a:3"}}`,
		"GET /api/apps/a--b--c/deploys": `[{"seq":9,"image":"reg/a:4"},{"seq":8,"image":"reg/a:3","current":true},{"seq":7,"image":"reg/a:3"},
			{"seq":6,"image":"reg/a:2"},{"seq":5,"image":"reg/a:1"}]`,
		"PATCH /api/apps/a--b--c":         `{"eval_id":"e"}`,
		"GET /api/apps/a--b--one":         `{"app":{"image":"reg/a:1"}}`,
		"GET /api/apps/a--b--one/deploys": `[{"seq":2,"image":"reg/a:1","current":true},{"seq":1,"image":"reg/a:1"}]`,
		"GET /api/apps/a--b--new":         `{"app":{"image":"reg/a:1"}}`,
		"GET /api/apps/a--b--new/deploys": `[]`,
		"GET /api/apps/a--b--fol":         `{"app":{"image":"reg/a:3","source":{"from_app":"a--b--git"}}}`,
	})
	out := captureStdout(t, func() {
		if err := cmdRollback([]string{"-a", "a/b/c"}); err != nil {
			t.Fatal(err)
		}
	})
	if f.body["PATCH /api/apps/a--b--c"] != `{"image":"reg/a:2"}` || !strings.HasPrefix(out, "Rolling a/b/c back to reg/a:2 (deploy #6): ") {
		t.Fatalf("%q, %v", out, f.body)
	}
	for args, want := range map[string]string{
		"a/b/one": "no earlier deploy", "a/b/new": "no earlier deploy", "a/b/fol": "builds of a/b/git", "a/b/c b1": "has no builds",
	} {
		n := len(f.calls)
		err := cmdRollback(append([]string{"-a"}, strings.Fields(args)...))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", args, err)
		}
		for _, c := range f.calls[n:] {
			if !strings.HasPrefix(c, "GET ") {
				t.Errorf("%s: %s", args, c)
			}
		}
	}
}

func TestDeployImageAndGit(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps/p--e--img":        `{"app":{"image":"x:1"}}`,
		"PATCH /api/apps/p--e--img":      `{"eval_id":"e"}`,
		"GET /api/apps/p--e--git":        `{"app":{"image":"r/x:1","source":{"repo":"https://g/x"}}}`,
		"POST /api/apps/p--e--git/build": `{"app":"p--e--git","build_id":"7"}`,
	})
	if err := cmdDeploy([]string{"-a", "p/e/img", "-image", "x:2"}); err != nil {
		t.Fatal(err)
	}
	if f.body["PATCH /api/apps/p--e--img"] != `{"image":"x:2"}` {
		t.Fatalf("patch %s", f.body["PATCH /api/apps/p--e--img"])
	}
	if err := cmdDeploy([]string{"-a", "p/e/git", "-image", "x:2"}); err == nil {
		t.Fatal("an image for a git app")
	}
	if err := cmdDeploy([]string{"-a", "p/e/git", "-ref", "v2"}); err != nil {
		t.Fatal(err)
	}
	if f.body["POST /api/apps/p--e--git/build"] != `{"ref":"v2"}` {
		t.Fatalf("build %s", f.body["POST /api/apps/p--e--git/build"])
	}
}

func TestLoginStoresConfig(t *testing.T) {
	_, srv := newFakeAPI(t, map[string]string{"GET /api/me": `{"name":"ann","role":"deployer"}`})
	t.Setenv("FLOTILA_URL", "")
	t.Setenv("FLOTILA_TOKEN", "")
	cfg := filepath.Join(t.TempDir(), "c", "config.json")
	t.Setenv("FLOTILA_CONFIG", cfg)
	r, w, _ := os.Pipe()
	io.WriteString(w, "tok\n")
	w.Close()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	if err := cmdLogin([]string{srv.URL + "/"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(cfg)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config %v %v", st, err)
	}
	c, err := newClient()
	if err != nil || c.base != srv.URL || c.token != "tok" {
		t.Fatalf("client from config: %+v %v", c, err)
	}
	// The environment wins over the stored config.
	t.Setenv("FLOTILA_URL", "https://other.example")
	if c, _ := newClient(); c.base != "https://other.example" || c.token != "" {
		t.Fatalf("env override %+v", c)
	}
}

func TestAppID(t *testing.T) {
	for in, want := range map[string]string{"shop/prod/web": "shop--prod--web", "shop--prod--web": "shop--prod--web", "legacy": "legacy"} {
		a := newAppFlags("x", false)
		*a.app = in
		if got, err := a.appID(); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	a := newAppFlags("x", false)
	*a.app = ""
	if _, err := a.appID(); err == nil || !strings.Contains(err.Error(), "-a") {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/apps/shop--prod--web/runs":         `{"id":"ab12cd34","job":"shop--prod--web--run-ab12cd34","status":"pending"}`,
		"GET /api/apps/shop--prod--web/runs/ab12cd34": `{"id":"ab12cd34","job":"shop--prod--web--run-ab12cd34","status":"failed","exit_code":3,"alloc":"0123456789"}`,
		"GET /api/apps/shop--prod--web/logs":          "migrated\n",
	})
	err := cmdRun([]string{"-a", "shop/prod/web", "-timeout", "10m", "--", "bin/rake", "db:migrate"})
	if code, ok := err.(exitCode); !ok || code != 3 {
		t.Fatalf("exit: %v", err)
	}
	var got map[string]any
	json.Unmarshal([]byte(f.body["POST /api/apps/shop--prod--web/runs"]), &got)
	if fmt.Sprint(got["command"]) != "[bin/rake db:migrate]" || got["interactive"] != false || got["timeout_seconds"] != float64(600) {
		t.Fatalf("run body %v", got)
	}
	if !slices.Contains(f.calls, "GET /api/apps/shop--prod--web/logs") {
		t.Fatalf("no logs read: %v", f.calls)
	}
	if c := runCommand([]string{"echo $HOME | wc -c"}); len(c) != 3 || c[0] != "/bin/sh" {
		t.Fatalf("shell line: %v", c)
	}
	if c := runCommand([]string{"rails", "console"}); len(c) != 2 {
		t.Fatalf("args: %v", c)
	}
	if err := cmdRun([]string{"-a", "shop/prod/web"}); err == nil {
		t.Fatal("no command: no error")
	}
}

func TestMaintenance(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web":   `{"app":{"services":[{"name":"web","domains":["shop.example.com"]},{"name":"worker"},{"name":"admin","domains":["a.example.com"],"maintenance":{"enabled":true}}]}}`,
		"PATCH /api/apps/shop--prod--web": `{"eval_id":"e"}`,
	})
	if err := cmdMaintenance([]string{"-a", "shop/prod/web", "on", "-m", "Back soon", "-allow", "10.0.0.0/8, 192.168.1.7"}); err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]map[string]map[string]any
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &got)
	m := got["services"]["web"]["maintenance"]
	if m["enabled"] != true || m["message"] != "Back soon" || fmt.Sprint(m["allow_ips"]) != "[10.0.0.0/8 192.168.1.7]" ||
		got["services"]["admin"] == nil || got["services"]["worker"] != nil {
		t.Fatalf("patch %v", got)
	}
	if err := cmdMaintenance([]string{"-a", "shop/prod/web", "-s", "admin", "off"}); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &got)
	if len(got["services"]) != 1 || fmt.Sprint(got["services"]["admin"]["maintenance"]) != "map[enabled:false]" {
		t.Fatalf("off %v", got)
	}
	if err := cmdMaintenance([]string{"-a", "shop/prod/web", "-s", "nope", "on"}); err == nil {
		t.Fatal("unknown service: no error")
	}
	if err := cmdMaintenance([]string{"-a", "shop/prod/web", "maybe"}); err == nil {
		t.Fatal("bad argument: no error")
	}
}

func TestDBUpgrade(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/addons/shop--prod--main/upgrade":    `{"addon":"shop--prod--main-8-4"}`,
		"GET /api/addons/shop--prod--main-8-4/upgrade": `{"upgrade":{"status":"switched","switched":["shop--prod--web"],"tables":[{"name":"t","source":3,"target":3}]}}`,
	})
	if err := cmdDB([]string{"upgrade", "shop/prod/main", "8.4", "-switch"}); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal([]byte(f.body["POST /api/addons/shop--prod--main/upgrade"]), &got)
	if got["name"] != "main-8-4" || got["version"] != "8.4" || got["switch"] != true {
		t.Fatalf("body %v", got)
	}
	if err := cmdDB([]string{"upgrade", "shop/prod/main"}); err == nil {
		t.Fatal("no version: no error")
	}
}

func TestDBDump(t *testing.T) {
	dumpPoll = time.Millisecond
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/addons/shop--prod--main/dumps":             `{"id":"dump-1","status":"running","masked":true}`,
		"GET /api/addons/shop--prod--main/dumps":              `{"dumps":[{"id":"dump-1","status":"ready","size":7},{"id":"dump-0","status":"expired"}]}`,
		"POST /api/addons/shop--prod--main/dumps/dump-1/link": `{"url":"/dl/dump/tok","file":"shop-prod-main.sql.gz"}`,
		"GET /dl/dump/tok":                                    `PGDMP..`,
	})
	out := filepath.Join(t.TempDir(), "main.sql.gz")
	if err := cmdDB([]string{"dump", "shop/prod/main", "-backup", "latest", "-o", out}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "PGDMP.." {
		t.Fatalf("file %q", b)
	}
	if got := f.body["POST /api/addons/shop--prod--main/dumps"]; !strings.Contains(got, `"snapshot":"latest"`) || strings.Contains(got, "masked") {
		t.Fatalf("body %s", got)
	}
	if err := cmdDB([]string{"dump", "shop/prod/main", "-o", out}); err == nil {
		t.Fatal("an existing file: no error")
	}
	out = filepath.Join(t.TempDir(), "unmasked.sql.gz")
	if err := cmdDB([]string{"dump", "shop/prod/main", "-unmasked", "-o", out}); err != nil {
		t.Fatal(err)
	}
	if got := f.body["POST /api/addons/shop--prod--main/dumps"]; !strings.Contains(got, `"masked":false`) {
		t.Fatalf("body %s", got)
	}
	if err := cmdDB([]string{"dump", "shop/prod/main", "-masked", "-unmasked"}); err == nil {
		t.Fatal("both flags: no error")
	}
}

func TestWaitDeploymentExplains(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web/release":    `{}`,
		"GET /api/apps/shop--prod--web/deployment": `{"version":4,"deployment":{"version":4,"status":"failed","description":"Failed due to unhealthy allocations"}}`,
		"GET /api/apps/shop--prod--web/explain":    `{"kind":"crash","reason":"service web exited with code 1","hint":"read the logs","logs":["Error: DATABASE_URL is not set"]}`,
	})
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	err = c.waitDeployment("shop--prod--web", 3)
	if err == nil || !strings.Contains(err.Error(), "why: service web exited with code 1") || !strings.Contains(err.Error(), "    Error: DATABASE_URL is not set") {
		t.Fatalf("got %v", err)
	}
}

// The old version running again is not the deploy's success.
func TestWaitDeploymentReverted(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web/release": `{}`,
		"GET /api/apps/shop--prod--web/deployment": `{"version":5,"deployment":{"version":5,"status":"successful"},
			"reverted":{"version":4,"description":"the new instances are not healthy; version 3 runs again"}}`,
		"GET /api/apps/shop--prod--web/explain":      `{"kind":"image_pull","reason":"the image cannot be pulled"}`,
		"GET /api/apps/shop--prod--web/verification": `{}`,
	})
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	err = c.waitDeployment("shop--prod--web", 3)
	if err == nil || !strings.Contains(err.Error(), "version 4 failed: the new instances are not healthy; version 3 runs again") || !strings.Contains(err.Error(), "cannot be pulled") {
		t.Fatalf("got %v", err)
	}
	if err := c.waitDeployment("shop--prod--web", 4); err != nil { // an older failure
		t.Fatal(err)
	}
}

// While a rollout still tries, why it fails is told once.
func TestPollDeploymentTrouble(t *testing.T) {
	newFakeAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web/release":    `{}`,
		"GET /api/apps/shop--prod--web/deployment": `{"version":4,"deployment":{"version":4,"status":"running"}}`,
		"GET /api/apps/shop--prod--web/canary":     `{}`,
		"GET /api/apps/shop--prod--web/explain":    `{"kind":"image","reason":"the image cannot be pulled"}`,
	})
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.ctx = ctx
	looks, told := 0, []string{}
	_, err = c.pollDeployment("shop--prod--web", 3, func() {
		if looks++; looks == 2 {
			cancel()
		}
	}, func(why string) { told = append(told, why) })
	if err == nil || len(told) != 1 || !strings.Contains(told[0], "the image cannot be pulled") {
		t.Fatalf("told %q, %v", told, err)
	}
}

func TestAppsClone(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{"POST /api/apps/shop--prod--web/clone": `{"app":"shop--staging--web2","status":"created","env_keys":["A"],"env_values":false,"links":[{"from":"shop--prod--pg","status":"dropped"}],"dropped":["backup"]}`})
	out := captureStdout(t, func() {
		if err := cmdApps([]string{"clone", "shop/prod/web", "shop/staging/web2", "-domain", "web=a.example.com", "-domain", "web=b.example.com", "-no-values", "-suspend-cron"}); err != nil {
			t.Fatal(err)
		}
	})
	var got map[string]any
	json.Unmarshal([]byte(f.body["POST /api/apps/shop--prod--web/clone"]), &got)
	if got["project"] != "shop" || got["environment"] != "staging" || got["name"] != "web2" || got["env_values"] != false || got["suspend_cron"] != true ||
		fmt.Sprint(got["domains"]) != "map[web:[a.example.com b.example.com]]" {
		t.Fatalf("body %v", got)
	}
	if !strings.Contains(out, "created shop/staging/web2") || !strings.Contains(out, "shop/prod/pg dropped") || !strings.Contains(out, "env keys without values") || !strings.Contains(out, "not copied: backup") {
		t.Fatalf("output %q", out)
	}
	// Without a name the source's is kept (the server's default).
	if err := cmdApps([]string{"clone", "-a", "shop/prod/web", "shop/staging"}); err != nil {
		t.Fatal(err)
	}
	got = nil
	json.Unmarshal([]byte(f.body["POST /api/apps/shop--prod--web/clone"]), &got)
	if _, ok := got["name"]; ok {
		t.Fatalf("body %v", got)
	}
	for _, bad := range [][]string{{"clone", "shop/prod/web"}, {"clone", "shop/prod/web", "shop"}, {"clone", "shop/prod/web", "a/b", "-values", "-no-values"}, {"clone", "x", "a/b", "-domain", "nodomain"}} {
		if err := cmdApps(bad); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestAppsPause(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"POST /api/apps/shop--prod--web/pause":  `{"app":"shop--prod--web","paused":{"at":"2026-12-21T10:00:00Z","cron":["nightly"]},"paused_counts":{"web":2,"worker":1}}`,
		"POST /api/apps/shop--prod--web/resume": `{"app":"shop--prod--web","counts":{"web":2,"worker":1}}`,
	})
	out := captureStdout(t, func() {
		if err := cmdApps([]string{"pause", "shop/prod/web", "-suspend-cron"}); err != nil {
			t.Fatal(err)
		}
		if err := cmdApps([]string{"resume", "-a", "shop/prod/web"}); err != nil {
			t.Fatal(err)
		}
	})
	if f.body["POST /api/apps/shop--prod--web/pause"] == "" || !strings.Contains(f.body["POST /api/apps/shop--prod--web/pause"], `"suspend_cron":true`) {
		t.Fatalf("body %q", f.body["POST /api/apps/shop--prod--web/pause"])
	}
	if !strings.Contains(out, "paused shop/prod/web (counts kept: web=2 worker=1)") || !strings.Contains(out, "cron suspended: nightly") ||
		!strings.Contains(out, "resumed shop/prod/web (web=2 worker=1)") {
		t.Fatalf("output %q", out)
	}
	if err := cmdApps([]string{"resume", "-suspend-cron", "shop/prod/web"}); err == nil {
		t.Fatal("resume -suspend-cron accepted")
	}
	if err := cmdApps([]string{"pause", "a/b/c", "d/e/f"}); err == nil {
		t.Fatal("two apps accepted")
	}
}

func TestAppsBulk(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/apps": `[{"id":"shop--prod--web","project":"shop","environment":"prod"},{"id":"shop--prod--api","project":"shop","environment":"prod"},{"id":"shop--dev--web","project":"shop","environment":"dev"}]`,
		"POST /api/apps/bulk": `{"action":"scale","results":[{"id":"shop--prod--web","status":"done","code":200},{"id":"shop--prod--api","status":"pending approval","code":202,"approval":"ap1"},{"id":"blog--prod--x","status":"skipped","code":200,"error":"no service of these names"}],
			"summary":{"done":1,"pending approval":1,"skipped":1,"failed":0}}`,
	})
	out := captureStdout(t, func() {
		if err := cmdApps([]string{"bulk", "-action", "scale", "-count", "web=3", "-env", "shop/prod", "blog/prod/x"}); err != exitCode(exitApproval) {
			t.Fatal(err)
		}
	})
	var body map[string]any
	json.Unmarshal([]byte(f.body["POST /api/apps/bulk"]), &body)
	if fmt.Sprint(body["ids"]) != "[blog--prod--x shop--prod--web shop--prod--api]" || body["action"] != "scale" || fmt.Sprint(body["counts"]) != "map[web:3]" {
		t.Fatalf("body %v", body)
	}
	if !strings.Contains(out, "shop/prod/api") || !strings.Contains(out, "approval ap1") || !strings.Contains(out, "1 done, 1 pending approval, 1 skipped, 0 failed") {
		t.Fatalf("output %q", out)
	}
	if err := cmdApps([]string{"bulk", "-action", "env-unset", "-unset", "A", "shop/prod/web"}); err != exitCode(exitApproval) {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(f.body["POST /api/apps/bulk"]), &body)
	if body["action"] != "env_unset" || fmt.Sprint(body["keys"]) != "[A]" {
		t.Fatalf("body %v", body)
	}
	if err := cmdApps([]string{"bulk", "shop/prod/web"}); err == nil {
		t.Fatal("no action accepted")
	}
	if err := cmdApps([]string{"bulk", "-action", "redeploy"}); err == nil {
		t.Fatal("no apps accepted")
	}
}

func TestAuthorizeBreakGlass(t *testing.T) {
	h := http.Header{}
	authorize(h, "")
	if len(h) != 0 {
		t.Fatalf("no token: %v", h)
	}
	t.Setenv("FLOTILA_BREAK_GLASS", " SSO is down ")
	authorize(h, "tok")
	if h.Get("Authorization") != "Bearer tok" || h.Get("X-Flotila-Break-Glass") != "SSO is down" {
		t.Fatalf("headers: %v", h)
	}
}
