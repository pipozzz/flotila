package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jsonAPI answers from a table keyed "METHOD path", a DELETE with 204 and
// everything else with {}. "202 " in front of an answer sets that status.
func jsonAPI(t *testing.T, answers map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := answers[r.Method+" "+r.URL.Path]
		switch {
		case !ok && r.Method == "DELETE":
			w.WriteHeader(204)
			return
		case !ok:
			a = "{}"
		}
		if rest, held := strings.CutPrefix(a, "202 "); held {
			w.WriteHeader(202)
			a = rest
		}
		io.WriteString(w, a)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "tok")
	t.Setenv("FLOTILA_APP", "")
	t.Setenv("FLOTILA_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("FLOTILA_NO_ANNOUNCEMENTS", "1")
	t.Setenv("FLOTILA_NO_UPDATE_CHECK", "1")
}

// runArgs runs a command line like main does.
func runArgs(t *testing.T, args ...string) (stdout string, code int) {
	t.Helper()
	stdout = captureStdout(t, func() { code = runCLI(append([]string{"flotila"}, args...)) })
	return stdout, code
}

// oneDoc fails unless s is exactly one JSON document.
func oneDoc(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	var v, more any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("no JSON document (%v): %q", err, s)
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		t.Fatalf("more than one JSON document: %q", s)
	}
	return v
}

const (
	webApp  = `{"app":{"name":"web","image":"nginx:1","services":[{"name":"web","domains":["a.example.com"]}]},"env_keys":["A"],"service_env_keys":{"web":["B"]},"etag":"\"e\""}`
	created = `{"plan_id":"p","etag":"\"e\"","changes":[{"kind":"app","id":"shop--prod--new","action":"create","done":true}]}`
)

// With -json, stdout is one JSON document whatever the command does.
func TestJSONIsOneDocument(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "flotila.yaml")
	os.WriteFile(file, []byte("project: shop\n"), 0o600)
	envFile := filepath.Join(dir, ".env")
	os.WriteFile(envFile, []byte("A=1\n"), 0o600)
	dp, rp, ip := dumpPoll, refreshPoll, importPoll
	dumpPoll, refreshPoll, importPoll = 0, 0, 0
	t.Cleanup(func() {
		dumpPoll, refreshPoll, importPoll = dp, rp, ip
	})
	jsonAPI(t, map[string]string{
		"GET /api/me":                                  `{"name":"ann","role":"admin"}`,
		"GET /api/apps":                                `[{"id":"shop--prod--web","project":"shop","environment":"prod","name":"web"}]`,
		"GET /api/apps/shop--prod--web":                webApp,
		"PATCH /api/apps/shop--prod--web":              `{"eval_id":"e1","warnings":["w"]}`,
		"GET /api/apps/shop--prod--web/status":         `[{"id":"a1","service":"web","status":"running"},{"id":"a2","service":"api","status":"running"}]`,
		"GET /api/apps/shop--prod--web/cron":           `[]`,
		"GET /api/apps/shop--prod--web/hooks":          `[]`,
		"POST /api/apps/shop--prod--web/hooks":         `{"token":"t","url":"/hooks/deploy/t"}`,
		"GET /api/apps/shop--prod--web/scheduled":      `[]`,
		"GET /api/apps/shop--prod--web/undo":           `{"available":true,"etag":"e"}`,
		"GET /api/apps/shop--prod--web/builds":         `[{"id":"b2","status":"succeeded","image":"nginx:1"},{"id":"b1","status":"succeeded","image":"nginx:0"}]`,
		"GET /api/apps/shop--prod--web/deploys":        `[{"seq":2,"image":"nginx:1","current":true},{"seq":1,"image":"nginx:0"}]`,
		"GET /api/apps/shop--prod--web/deployment":     `{"version":3,"deployment":{"version":3,"status":"successful"}}`,
		"POST /api/apps/shop--prod--web/runs":          `{"id":"r1","status":"succeeded","exit_code":0,"job":"j"}`,
		"GET /api/apps/shop--prod--web/runs/r1":        `{"id":"r1","status":"succeeded","exit_code":0}`,
		"GET /api/apps/shop--prod--web/logs":           "not JSON\n",
		"POST /api/apps/bulk":                          `{"results":[],"summary":{"done":0}}`,
		"GET /api/apps/shop--prod--web/env/history":    `[]`,
		"GET /api/approvals":                           `[]`,
		"GET /api/access":                              `{"requests":[{"id":"1","state":"pending"},{"id":"2","state":"expired"}]}`,
		"GET /api/rollouts":                            `[{"id":"r","status":"running","targets":[{"id":"shop--prod--web","status":"healthy"}]}]`,
		"GET /api/rollouts/r":                          `{"id":"r"}`,
		"POST /api/rollouts/r/pause":                   `{"id":"r"}`,
		"GET /api/watches":                             `[{"name":"w"}]`,
		"POST /api/watches/w/check":                    `{"name":"w"}`,
		"GET /api/users":                               `[{"name":"bob","role":"viewer"}]`,
		"PUT /api/users/bob":                           `{"name":"bob"}`,
		"GET /api/teams":                               `[{"name":"devs","members":["bob"],"bindings":[]}]`,
		"GET /api/checks":                              `[{"id":"shop--home","project":"shop","status":"up"}]`,
		"GET /api/checks/shop--home":                   `{"id":"shop--home","type":"http"}`,
		"POST /api/checks/shop--home/run":              `{"ok":false,"error":"x"}`,
		"GET /api/alerts":                              `{"rules":[{"name":"memory_high"}],"firing":[],"pending":[],"silences":[]}`,
		"POST /api/alerts/silences":                    `{"id":"s1"}`,
		"GET /api/invites":                             `[]`,
		"POST /api/invites":                            `{"url":"https://x/invite/t","invite":{"id":"i"}}`,
		"GET /api/me/tokens":                           `[]`,
		"GET /api/tokens/unused":                       `[]`,
		"POST /api/me/tokens":                          `{"token":"fl_t","id":"1"}`,
		"GET /api/cluster":                             `{"nodes":[{"id":"n1","name":"node","status":"ready"}]}`,
		"POST /api/cluster/join":                       `{"command":"curl"}`,
		"GET /api/cluster/clouds/hz":                   `{"location":"nbg1","types":[{"name":"cpx22","prices":{"nbg1":5}}]}`,
		"POST /api/cluster/nodes":                      `{"name":"flotila-node-1a2b3c"}`,
		"GET /api/shared-storage":                      `{"configured":true}`,
		"POST /api/shared-storage/servers":             `{"name":"storage-3","command":"curl"}`,
		"GET /api/cluster/maintenance":                 `[]`,
		"GET /api/backups/repository":                  `{"configured":true,"repository":"s3:https://h/b"}`,
		"PUT /api/backups/repository":                  `{"configured":true}`,
		"POST /api/backups/repository/test":            `{"test":{"status":"running"}}`,
		"GET /api/backups/copy":                        `{"configured":false}`,
		"GET /api/addons":                              `[{"id":"shop--prod--pg"}]`,
		"GET /api/projects":                            `[]`,
		"POST /api/plan":                               created,
		"POST /api/apply":                              created,
		"GET /api/projects/shop/export":                `{"project":"shop","environments":{"prod":{"apps":{}}}}`,
		"POST /api/addons/shop--prod--pg/upgrade":      `{"addon":"shop--prod--pg-17"}`,
		"GET /api/addons/shop--prod--pg-17/upgrade":    `{"upgrade":{"status":"ready"}}`,
		"POST /api/addons/shop--prod--pg/refresh":      `{"running":{"id":"r"}}`,
		"GET /api/addons/shop--prod--pg/refresh":       `{"runs":[{"id":"r","status":"succeeded"}]}`,
		"POST /api/addons/shop--prod--pg/import":       `{"running":{"id":"i"}}`,
		"GET /api/addons/shop--prod--pg/import":        `{"supported":true,"runs":[{"id":"i","status":"succeeded","tables":[{"name":"t"}]}]}`,
		"POST /api/addons/shop--prod--pg/restore":      `{"restore_id":"x","tables":[{"table":"t","as":"t2"}]}`,
		"GET /api/addons/shop--prod--pg/restore":       `{"id":"x","status":"succeeded","logs":"flotila: table t"}`,
		"GET /api/addons/shop--prod--pg/backups":       `[{"id":"s1","time":"2026-12-27T03:00:00Z","size":2048,"pinned":true,"pin":{"note":"kept"}}]`,
		"POST /api/addons/shop--prod--pg/dumps":        `{"id":"d","status":"ready"}`,
		"POST /api/addons/shop--prod--pg/dumps/d/link": `{"url":"/dl/dump/x","file":"pg.dump"}`,
		"GET /api/projects/shop/env-schedules":         `{"schedules":[]}`,
		"POST /api/import/dotenv":                      `{"keys":[{"key":"A","line":1,"status":"changed"}]}`,
	})
	const web = "shop/prod/web"
	const pg = "shop/prod/pg"
	for _, line := range []string{
		"whoami", "apps", "apps -p shop", "apps create shop/prod/new -image nginx", "apps create shop/prod/new -repo https://github.com/a/b -path web", "apps delete " + web + " -yes",
		"apps clone " + web + " shop/dev", "apps pause " + web, "apps resume " + web, "apps scale " + web + " -count 2",
		"apps scale " + web + " -list", "apps bulk -action redeploy " + web, "apps template-update " + web + " -apply", "apps deploy-key " + web,
		"status -a " + web, "status -a " + web + " -s web",
		"env -a " + web, "env -a " + web + " -s web", "env set -a " + web + " A=1", "env set -a " + web + " -dry-run A=1", "env unset -a " + web + " A",
		"env history -a " + web, "env rollback -a " + web + " 3", "env rotate -a " + web + " A", "env rotate -a " + web + " -dry-run A",
		"env rotate -schedule -p shop", "env set -g shop/common A=1", "env import -a " + web + " " + envFile, "env import -a " + web + " -dry-run " + envFile,
		"env matrix copy -p shop -from prod web A", "env matrix -p shop web", "env stale -p shop",
		"env create shop qa -from prod -ttl 8h", "env extend shop qa -ttl 4h", "env keep shop qa", "env delete shop qa -yes",
		"env schedule shop", "env schedule shop qa", "env schedule shop qa -delete",
		"deploy -a " + web + " -image nginx:2", "deploy -a " + web + " -at 2h", "deploy -a " + web + " -scheduled", "deploy -a " + web + " -cancel x",
		"promote -p shop prod qa", "rollback -a " + web, "release -a " + web, "release -a " + web + " retry",
		"run -a " + web + " -- true", "run -a " + web + " -d -- true",
		"canary -a " + web, "canary -a " + web + " promote", "canary -a " + web + " weight 10",
		"maintenance -a " + web, "maintenance -a " + web + " on",
		"approvals", "approvals approve ap1", "access", "access request -p shop -reason x", "access approve 1", "access review -p shop", "access review -p shop -attest",
		"gitops shop", "gitops shop sync", "hooks -a " + web, "hooks -a " + web + " create ci -secret", "hooks -a " + web + " delete ci",
		"rollouts", "rollouts r", "rollouts pause r", "watches", "watches check w", "watches check w -dry-run", "watches delete w -yes",
		"users", "users role bob deployer", "users disable bob", "users delete bob -yes",
		"teams", "teams add new bob", "teams remove devs bob", "teams role devs shop viewer", "teams delete devs -yes",
		"checks", "checks -p shop", "checks run shop/home", "checks pause shop/home", "checks delete shop/home -yes",
		"alerts rules", "alerts silence memory_high -for 2d", "alerts unsilence s1",
		"invites", "invites create viewer", "invites revoke i", "nodes", "nodes list", "nodes maintenance", "nodes maintenance add node -duration 2h", "nodes maintenance end m", "nodes maintenance cancel m",
		"storage", "storage status", "storage add 10.0.0.3", "storage primary storage-2", "storage remove storage-2 -yes", "storage update -yes", "storage backup", "storage copy",
		"backups", "backups list", "backups set -region eu", "backups test",
		"nodes meta node", "nodes meta node a=b", "nodes add", "nodes add -cloud hz", "nodes add -cloud hz -type cpx22", "nodes remove node -yes", "nodes drain node", "nodes resume node",
		"tokens", "tokens create ci", "tokens allow 1", "tokens revoke 1", "tokens unused", "tokens usage", "tokens usage 1", "tokens narrow 1 -scope read",
		"export shop", "plan -f " + file, "apply -yes -f " + file, "seal -print-key",
		"addon list", "addon delete " + pg + " -yes", "addon upgrade " + pg + " 17", "addon upgrade " + pg + " 17 -nowait",
		"addon backup " + pg, "addon backups " + pg, "addon pin " + pg + " s1", "addon unpin " + pg + " s1",
		"addon refresh " + pg, "addon refresh " + pg + " -nowait", "addon refresh " + pg + " -status",
		"addon import " + pg + " postgres://x", "addon import " + pg + " -status", "addon import " + pg + " -cancel",
		"addon restore " + pg + " s1 -table t", "addon restore " + pg + " s1 -table t -nowait", "addon restore " + pg + " s1 -list", "addon restore " + pg + " s1 -all -yes",
		"addon dump " + pg + " -o " + filepath.Join(dir, "x.dump"),
		"addon users " + pg, "addon users create " + pg + " bob", "addon users delete " + pg + " bob", "addon query " + pg + " -list",
		"projects", "projects create blog -e prod", "projects delete blog -yes", "projects archive blog -yes", "projects unarchive blog", "projects status blog",
		"trash shop", "trash restore " + web, "trash purge " + web, "templates save " + web,
		"undo -a " + web, "undo -a " + web + " -dry-run", "cron -a " + web, "cron -a " + web + " runs x", "cron -a " + web + " run x",
		"comment -a " + web + " -deploy 3", "comment -a " + web + " -deploy 3 hi", "comment -a " + web + " -deploy 3 -delete 1",
		"errors resolve 0123456789abcdef -a " + web, "share revoke s", "share trace t -p shop", "incidents ack i", "lockdown status", "lockdown off",
		"security -a " + web, "security -a " + web + " -fix", "deploys -a " + web, "domains", "alerts", "incidents", "costs -p shop", "metrics -a " + web,
		"events", "activity " + web, "top", "pipeline -p shop", "builds -a " + web, "builds findings -a " + web, "image inspect nginx",
	} {
		t.Run(line, func(t *testing.T) {
			switch {
			case strings.HasPrefix(line, "projects create"):
				t.Skip("needs a plan of its own (records_test.go)")
			}
			args := strings.Fields(line)
			cut := len(args) // -json goes before a "--"
			for i, a := range args {
				if a == "--" {
					cut = i
				}
			}
			args = append(append(append([]string{}, args[:cut]...), "-json"), args[cut:]...)
			out, code := runArgs(t, args...)
			if code != 0 {
				t.Fatalf("exit %d, stdout %q", code, out)
			}
			oneDoc(t, out)
		})
	}
}

func TestLogsJSONLines(t *testing.T) {
	jsonAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web/status": `[{"id":"a1","service":"web","status":"running"},{"id":"a2","service":"web","status":"running"}]`,
		"GET /api/apps/shop--prod--web/logs":   "one\ntwo \"q\"\n",
	})
	out, code := runArgs(t, "logs", "-a", "shop/prod/web", "-json", "-f")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 4 {
		t.Fatalf("exit %d: %q", code, out)
	}
	seen := map[string]int{}
	for _, l := range lines {
		m := oneDoc(t, l).(map[string]any)
		if m["service"] != "web" {
			t.Errorf("line %q", l)
		}
		seen[m["instance"].(string)+" "+m["line"].(string)]++
	}
	if len(seen) != 4 || seen[`a2 two "q"`] != 1 {
		t.Fatalf("%v", seen)
	}
	if out, _ := runArgs(t, "logs", "-a", "shop/prod/web", "-json", "-run", "r1"); !strings.HasPrefix(out, `{"run":"r1","line":"one"}`+"\n") {
		t.Fatalf("run: %q", out)
	}
}

func TestExitCodes(t *testing.T) {
	const held = `202 {"approval":{"id":"ap1"},"message":"production is protected"}`
	file := filepath.Join(t.TempDir(), "f.yaml")
	os.WriteFile(file, []byte("project: shop\n"), 0o600)
	const web = "shop/prod/web"
	jsonAPI(t, map[string]string{
		"GET /api/apps/shop--prod--web":         webApp,
		"PATCH /api/apps/shop--prod--web":       held,
		"GET /api/apps/shop--prod--web/deploys": `[{"seq":2,"image":"nginx:1","current":true},{"seq":1,"image":"nginx:0"}]`,
		"POST /api/apps/shop--prod--web/clone":  `{"app":"shop--dev--web","status":"pending approval","approval":"ap1"}`,
		"DELETE /api/users/bob/tokens/1":        `202 {"admin_approval":{"id":"aa-1"},"status":"pending admin approval","message":"another admin approves it"}`,
		"POST /api/apps/shop--prod--web/pause":  `202 {"status":"started"}`, // in the background, not held
		"POST /api/apps/shop--prod--web/resume": "",
		"POST /api/apps/bulk":                   `{"results":[],"summary":{"done":1,"pending approval":1}}`,
		"POST /api/projects/shop/promote":       `{"results":[{"app":"a","status":"pending approval"},{"app":"b","status":"failed","error":"x"}]}`,
		"POST /api/projects/blog/promote":       `{"results":[{"app":"a","status":"pending approval"}]}`,
		"POST /api/plan":                        `{"plan_id":"p","changes":[{"kind":"app","id":"shop--prod--web","action":"update"}]}`,
		"POST /api/apply":                       `{"changes":[{"kind":"app","id":"shop--prod--web","action":"update","approval":"ap1"}]}`,
		"GET /api/health/checks":                `{"status":"fail","checks":[]}`,
		"GET /api/apps/shop--prod--api":         `not JSON`,
	})
	for _, c := range []struct {
		line string
		code int
		doc  bool // stdout holds a document (with -json)
	}{
		{"status -a " + web + " -json -nope", exitUsage, false},
		{"nope", exitUsage, false},
		{"apps clone", exitUsage, false},
		{"approvals approve", exitUsage, false},
		{"export", exitUsage, false},
		{"import", exitUsage, false},
		{"snapshot", exitUsage, false},
		{"env set -a " + web, exitUsage, false},
		{"apps bulk -action scale -count x " + web, exitUsage, false},
		{"status -h", 0, false},
		{"help", 0, false},
		{"doctor -json", 2, true},
		{"env -a shop/prod/api -json", exitFailed, false},
		{"env set -a " + web + " A=1", exitApproval, false},
		{"api PATCH /api/apps/shop--prod--web -d {}", exitApproval, true},
		{"api POST /api/apps/shop--prod--web/pause -d {}", 0, true},
		{"env set -a " + web + " A=1 -json", exitApproval, true},
		{"deploy -a " + web + " -image x -json", exitApproval, true},
		{"rollback -a " + web + " -json", exitApproval, true},
		{"rollback -a " + web, exitApproval, false},
		{"tokens revoke 1 -u bob -json", exitApproval, true},
		{"apps pause " + web + " -json", 0, true},
		{"apps clone " + web + " shop/dev -json", exitApproval, true},
		{"apps bulk -action redeploy " + web + " -json", exitApproval, true},
		{"promote -p blog a b -json", exitApproval, true},
		{"promote -p shop a b -json", exitFailed, true}, // a failure wins; the results are printed
		{"apply -yes -json -f " + file, exitApproval, true},
		{"apply -yes -f " + file, exitApproval, false},
	} {
		out, code := runArgs(t, strings.Fields(c.line)...)
		if code != c.code {
			t.Errorf("%s: exit %d, want %d", c.line, code, c.code)
		}
		if c.doc {
			oneDoc(t, out)
		} else if strings.Contains(c.line, "-json") && out != "" {
			t.Errorf("%s: stdout %q, want nothing", c.line, out)
		}
	}
}

func TestExitStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{{nil, 0}, {flag.ErrHelp, 0}, {errors.New("x"), 1}, {exitCode(42), 42}, {watchFatal{approvalError{msg: "m"}}, 3}, {usagef("u"), 2}} {
		if got := exitStatus(c.err); got != c.want {
			t.Errorf("%v: %d, want %d", c.err, got, c.want)
		}
	}
}

// The server is started with flags only; a word is a command.
func TestIsCLI(t *testing.T) {
	for line, want := range map[string]bool{"flotila": false, "flotila -addr :8080": false, "flotila apps": true, "flotila aps": true} {
		if got := isCLI(strings.Fields(line)); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
}
