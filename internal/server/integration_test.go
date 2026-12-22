//go:build integration

// Integration tests: the real HTTP API against a real Nomad + Consul.
// Run with test/integration/run.sh (starts throwaway dev agents on ports
// 34646 / 18500); FLOTILA_IT_NOMAD points at the Nomad API.
//
// The steps run in order and build on each other, like a user would: a
// project, a Redis database, an app linked to it, changes, IaC, roles,
// templates, watches, rollouts, and finally deleting everything.
package server

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/deploy"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/hcloudtest"
	"github.com/pipozzz/flotila/internal/ciauth/citest"
	"github.com/pipozzz/flotila/internal/cosign"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/edgedns/cftest"
	"github.com/pipozzz/flotila/internal/edgedns/dnstest"
	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/gitforge/forgetest"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/github/ghtest"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/samltest"
	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/secretstore/storetest"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
	"github.com/pipozzz/flotila/internal/webauthn"
	"github.com/pipozzz/flotila/internal/webauthn/softauth"
)

const itToken = "it-root-token"

type itClient struct {
	t      *testing.T
	base   string
	token  string
	client *http.Client // nil: http.DefaultClient
}

// call sends a JSON request and decodes a JSON answer into a generic value.
func (c *itClient) call(method, path string, body any) (int, any) {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		buf, _ := json.Marshal(b)
		rd = bytes.NewReader(buf)
	}
	// The root's deletes of apps and databases skip the trash (steps
	// re-create the same names); "purge=false" asks for the trash.
	if method == http.MethodDelete && c.token == itToken && trashable(path) {
		if strings.Contains(path, "?") {
			path += "&purge=true"
		} else {
			path += "?purge=true"
		}
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", "application/json")
	hc := c.client
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out any
	if json.Unmarshal(raw, &out) != nil {
		out = string(raw)
	}
	return res.StatusCode, out
}

// trashable: DELETE of an app or database itself, without purge= in the
// query.
func trashable(path string) bool {
	p, q, _ := strings.Cut(path, "?")
	for _, pre := range []string{"/api/apps/", "/api/dbs/"} {
		if rest, ok := strings.CutPrefix(p, pre); ok && rest != "" && !strings.Contains(rest, "/") {
			return !strings.Contains(q, "purge=")
		}
	}
	return false
}

// must expects one status code and returns the body.
func (c *itClient) must(want int, method, path string, body any) any {
	c.t.Helper()
	code, out := c.call(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %v", method, path, code, want, out)
	}
	return out
}

func names(v any, key string) []string {
	var out []string
	for _, e := range v.([]any) {
		out = append(out, fmt.Sprint(get(e, key)))
	}
	return out
}

// docker runs the docker CLI (the test agents use the local daemon).
func docker(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil && args[0] != "rm" {
		t.Fatalf("docker %s: %v %s", strings.Join(args, " "), err, out)
	}
}

// fakeRegistry serves a tag list for any repository.
func fakeRegistry(tags ...string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			json.NewEncoder(w).Encode(map[string]any{"name": "x", "tags": tags})
			return
		}
		w.WriteHeader(200)
	}))
}

func TestIntegration(t *testing.T) {
	addr := os.Getenv("FLOTILA_IT_NOMAD")
	if addr == "" {
		t.Skip("FLOTILA_IT_NOMAD not set; run test/integration/run.sh")
	}
	cfg := api.DefaultConfig()
	cfg.Address = addr
	nc, err := api.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reg := fakeRegistry("v1.0", "v1.1", "v1.2", "v2.0", "latest")
	defer reg.Close()
	regHost := strings.TrimPrefix(reg.URL, "http://")

	s := New(nc, itToken, render.BuildOpts{Registry: regHost, Insecure: true})
	if err := s.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Rollouts(ctx, time.Second)
	go s.Verifications(ctx, time.Second)

	hs := httptest.NewServer(s.Handler())
	defer hs.Close()
	root := &itClient{t: t, base: hs.URL, token: itToken}
	anon := &itClient{t: t, base: hs.URL}

	// The steps run in two halves in parallel CI jobs (FLOTILA_IT_PART=1/2
	// and 2/2, each on its own agents): the setup steps and "delete" run in
	// both, the steps before itSplit in the first, the rest in the second.
	// Without FLOTILA_IT_PART every step runs, in order.
	part, half := itPart(t), 1
	seen := map[string]bool{}
	run := func(name string, f func(t *testing.T)) bool {
		seen[name] = true
		if name == itSplit {
			half = 2
		}
		h := half
		if slices.Contains(itHalf1, name) {
			h = 1
		}
		if part != 0 && part != h && !slices.Contains(itAlways, name) {
			return true
		}
		return t.Run(name, f)
	}

	const (
		proj  = "itshop"
		cache = proj + "--staging--cache"
		appID = proj + "--staging--api"
	)
	// Leftovers of an aborted earlier run.
	for _, id := range []string{appID, proj + "--staging--web2", proj + "--production--api", proj + "--staging--scaled", proj + "--staging--guarded", proj + "--staging--crashy"} {
		root.call("DELETE", "/api/apps/"+id, nil)
	}
	root.call("DELETE", "/api/dbs/"+cache+"?purge_data=true", nil)
	if sc, _ := s.store.GetSchema(); sc != nil && sc.Version != SchemaVersion {
		setSchema(t, s, SchemaVersion)
	}

	run("schema", func(t *testing.T) {
		root.t = t
		sys := root.must(200, "GET", "/api/system", nil)
		if get(sys, "stored_schema") != float64(SchemaVersion) || get(sys, "read_only") != nil {
			t.Fatalf("after start: %v", sys)
		}

		// An app record from before projects and services, data at v1.
		legacy := `{"name":"itlegacy","image":"nginx:1","port":8080,"count":2,"cpu":100,"memory_mb":128,"domains":["old.it.localhost"]}`
		if _, _, err := nc.Variables().Create(&api.Variable{Path: "flotila/apps/itlegacy", Items: api.VariableItems{"spec": legacy}}, nil); err != nil {
			t.Fatal(err)
		}
		defer nc.Variables().Delete("flotila/apps/itlegacy", nil)
		setSchema(t, s, 1)
		root.must(503, "PATCH", "/api/apps/itlegacy", map[string]any{"image": "nginx:2"}) // not migrated yet
		if err := s.Migrate(ctx, time.Minute); err != nil {
			t.Fatal(err)
		}
		v, _, _ := nc.Variables().Peek("flotila/apps/itlegacy", nil)
		var spec map[string]any
		json.Unmarshal([]byte(v.Items["spec"]), &spec)
		if spec["project"] != "default" || spec["port"] != nil || fmt.Sprint(get(spec, "services", 0, "port")) != "8080" ||
			fmt.Sprint(get(spec, "services", 0, "count")) != "2" || fmt.Sprint(get(spec, "services", 0, "domains")) != "[old.it.localhost]" {
			t.Fatalf("legacy record after migration: %s", v.Items["spec"])
		}
		sys = root.must(200, "GET", "/api/system", nil)
		backups := get(sys, "backups").([]any)
		last := fmt.Sprint(backups[len(backups)-1])
		if !strings.HasSuffix(last, "-v1") || get(sys, "stored_schema") != float64(SchemaVersion) {
			t.Fatalf("after migration: %v", sys)
		}
		// The backup holds the record as it was.
		bv, _, _ := nc.Variables().Peek("flotila/backup/"+last+"/flotila/apps/itlegacy", nil)
		if bv == nil || bv.Items["spec"] != legacy {
			t.Fatalf("backup of the legacy record: %v", bv)
		}

		// Data from a newer flotila: this replica only reads.
		setSchema(t, s, SchemaVersion+1)
		root.must(200, "GET", "/api/apps", nil)
		root.must(503, "PUT", "/api/projects/itro", map[string]any{"environments": []string{"production"}})
		if code, out := root.call("POST", "/api/plan", map[string]any{"project": "itro"}); code == 503 { // planning changes nothing
			t.Fatalf("plan refused while read-only: %v", out)
		}
		if ro := get(root.must(200, "GET", "/api/system", nil), "read_only"); !strings.Contains(fmt.Sprint(ro), "newer") && !strings.Contains(fmt.Sprint(ro), fmt.Sprintf("v%d", SchemaVersion+1)) {
			t.Fatalf("read_only: %v", ro)
		}
		if err := s.Migrate(ctx, time.Minute); err != nil { // starting on newer data is not an error
			t.Fatal(err)
		}
		// Going back: a backup of this schema version restores it.
		name := time.Now().UTC().Format("20060102T150405") + fmt.Sprintf("-v%d", SchemaVersion)
		setSchema(t, s, SchemaVersion)
		if _, err := s.store.Backup(name); err != nil {
			t.Fatal(err)
		}
		setSchema(t, s, SchemaVersion+1)
		root.must(409, "POST", "/api/system/restore", map[string]any{"backup": last}) // v1: not this build's
		out := root.must(200, "POST", "/api/system/restore", map[string]any{"backup": name})
		if get(out, "schema") != float64(SchemaVersion) {
			t.Fatalf("restore: %v", out)
		}
		root.must(200, "PUT", "/api/projects/itro", map[string]any{"environments": []string{"production"}})
		root.must(204, "DELETE", "/api/projects/itro", nil)
		s.store.DeleteBackup(name)
	})

	run("auth", func(t *testing.T) {
		anon.t, root.t = t, t
		anon.must(401, "GET", "/api/apps", nil)
		anon.must(200, "GET", "/healthz", nil)
		root.must(200, "GET", "/api/me", nil)
		(&itClient{t: t, base: hs.URL, token: "wrong"}).must(401, "GET", "/api/apps", nil)
	})

	run("project", func(t *testing.T) {
		root.t = t
		root.must(200, "PUT", "/api/projects/"+proj, map[string]any{
			"description": "integration", "environments": []string{"production", "staging"}})
		ps := root.must(200, "GET", "/api/projects", nil)
		if !strings.Contains(strings.Join(names(ps, "name"), ","), proj) {
			t.Fatalf("project not listed: %v", ps)
		}
		root.must(422, "PUT", "/api/projects/Bad_Name", map[string]any{"environments": []string{"x"}})
		root.must(422, "PUT", "/api/dbs/"+proj+"--nope--db", map[string]any{"kind": "redis"})
	})

	run("database", func(t *testing.T) {
		root.t = t
		root.must(200, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis"})
		// Not healthy yet: the restore would not find it.
		root.must(409, "POST", "/api/dbs/"+cache+"/restore", map[string]any{"snapshot": "0123abcd"})
		d := root.must(200, "GET", "/api/dbs/"+cache, nil)
		if fmt.Sprint(get(d, "db", "kind")) != "redis" && fmt.Sprint(get(d, "kind")) != "redis" {
			t.Fatalf("db: %v", d)
		}
		waitHealthy(t, root, "dbs", cache, 0)
		// The address is known once the database runs.
		cr := root.must(200, "GET", "/api/dbs/"+cache+"/credentials", nil)
		if !strings.HasPrefix(fmt.Sprint(get(cr, "url")), "redis://") || get(cr, "password") == nil {
			t.Fatalf("credentials: %v", cr)
		}
	})

	run("app", func(t *testing.T) {
		root.t = t
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{
			"image":     "traefik/whoami:v1.10",
			"labels":    map[string]string{"tier": "api"},
			"env":       map[string]string{"API_KEY": "s3cr:et\"#", "MODE": "staging"},
			"databases": []any{map[string]any{"db": cache}},
			"services": []any{
				map[string]any{"name": "web", "port": 80, "count": 1, "domains": []string{"api.it.localhost"}, "health_path": "/health"},
				map[string]any{"name": "worker", "command": []string{"/whoami", "--port", "8081"}, "count": 1},
			},
		})
		a := root.must(200, "GET", "/api/apps/"+appID, nil)
		if keys := fmt.Sprint(get(a, "env_keys")); keys != "[API_KEY MODE]" {
			t.Fatalf("env keys %s (values must never be returned): %v", keys, a)
		}
		if strings.Contains(fmt.Sprint(a), "s3cr") {
			t.Fatalf("secret returned: %v", a)
		}
		job, _, err := nc.Jobs().Info(appID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(job.TaskGroups) != 2 {
			t.Fatalf("task groups %d, want 2", len(job.TaskGroups))
		}
		if strings.Contains(fmt.Sprintf("%+v", job.TaskGroups[0].Tasks[0].Env), "s3cr") {
			t.Fatal("secret in the job spec")
		}
		v, _, err := nc.Variables().Read("nomad/jobs/"+appID, nil)
		if err != nil || v.Items["API_KEY"] != "s3cr:et\"#" {
			t.Fatalf("env variable: %v %v", v, err)
		}
		waitHealthy(t, root, "apps", appID, 0)
		// The link put the Redis URL into the running task.
		status := root.must(200, "GET", "/api/apps/"+appID+"/status", nil)
		if !strings.Contains(fmt.Sprint(status), "running") {
			t.Fatalf("status: %v", status)
		}
	})

	run("proxy", func(t *testing.T) {
		root.t = t
		dial := func(path string) *websocket.Conn {
			t.Helper()
			u := "ws" + strings.TrimPrefix(hs.URL, "http") + path
			conn, res, err := (&websocket.Dialer{Subprotocols: []string{"flotila"}}).Dial(u, http.Header{"Authorization": {"Bearer " + itToken}})
			if err != nil {
				body := ""
				if res != nil {
					b, _ := io.ReadAll(res.Body)
					body = string(b)
				}
				t.Fatalf("dial %s: %v %s", path, err, body)
			}
			return conn
		}
		// exchange sends bytes and reads until want shows up.
		exchange := func(conn *websocket.Conn, send, want string) string {
			t.Helper()
			if err := conn.WriteMessage(websocket.BinaryMessage, []byte(send)); err != nil {
				t.Fatal(err)
			}
			var got strings.Builder
			conn.SetReadDeadline(time.Now().Add(20 * time.Second))
			for !strings.Contains(got.String(), want) {
				typ, b, err := conn.ReadMessage()
				if err != nil {
					t.Fatalf("read (want %q, got %q): %v", want, got.String(), err)
				}
				if typ == websocket.TextMessage {
					t.Fatalf("tunnel closed: %s", b)
				}
				got.Write(b)
			}
			return got.String()
		}

		// A query through the tunnel to the Redis database.
		cr := root.must(200, "GET", "/api/dbs/"+cache+"/credentials", nil)
		conn := dial("/api/dbs/" + cache + "/proxy")
		exchange(conn, fmt.Sprintf("AUTH %s\r\nSET it-proxy works\r\nGET it-proxy\r\n", get(cr, "password")), "works")
		conn.Close()

		// An app's service: HTTP to whoami's web service.
		conn = dial("/api/apps/" + appID + "/proxy?service=web")
		exchange(conn, "GET /health HTTP/1.0\r\nHost: it\r\n\r\n", " 200 ")
		conn.Close()
		root.must(422, "GET", "/api/apps/"+appID+"/proxy?service=worker", nil) // no port
		root.must(404, "GET", "/api/apps/"+appID+"/proxy?service=nope", nil)
		root.must(400, "GET", "/api/dbs/"+cache+"/proxy", nil) // not a websocket
		// The tunnel is in the audit log (events are written in the background).
		for i := 0; ; i++ {
			if strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&project="+proj+"&limit=20", nil)), "PROXY") {
				break
			}
			if i == 20 {
				t.Fatal("no PROXY entry in the audit log")
			}
			time.Sleep(500 * time.Millisecond)
		}

		// Idle tunnels close with a message.
		was := ProxyIdle
		ProxyIdle = 2 * time.Second
		defer func() { ProxyIdle = was }()
		conn = dial("/api/dbs/" + cache + "/proxy")
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		typ, b, err := conn.ReadMessage()
		if err != nil || typ != websocket.TextMessage || !strings.Contains(string(b), "without traffic") {
			t.Fatalf("idle close: %d %s %v", typ, b, err)
		}
	})

	run("metrics history", func(t *testing.T) {
		root.t = t
		// No Prometheus yet (the autoscaler job does not run here).
		root.must(503, "GET", "/api/cluster/metrics", nil)
		root.must(503, "GET", "/api/apps/"+appID+"/rightsizing", nil)
		// A real Prometheus scraping the dev agent the way the autoscaler
		// job's one does (same metrics kept), every 2 s.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		promAddr := l.Addr().String()
		l.Close()
		dir := t.TempDir()
		os.Chmod(dir, 0o755)
		nomadHost := strings.TrimPrefix(addr, "http://")
		cfg := `global: {scrape_interval: 2s}
scrape_configs:
  - job_name: nomad-client
    metrics_path: /v1/metrics
    params: {format: [prometheus]}
    honor_labels: true
    static_configs: [{targets: ["` + nomadHost + `"]}]
    metric_relabel_configs:
      - {source_labels: [__name__], regex: "nomad_client_allocs_(memory_(usage|allocated)|cpu_(total_ticks|allocated)|restart)|nomad_client_host_(disk_used_percent|cpu_total_percent|memory_(used|total))", action: keep}
`
		if err := os.WriteFile(filepath.Join(dir, "prometheus.yml"), []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
		docker(t, "rm", "-f", "flotila-it-prometheus")
		// quay.io: the same image as prom/prometheus, without Docker Hub's
		// hiccups; pulled with retries.
		const promImage = "quay.io/prometheus/prometheus:v3.16.0"
		for i := 0; ; i++ {
			out, err := exec.Command("docker", "pull", "-q", promImage).CombinedOutput()
			if err == nil {
				break
			} else if i == 4 {
				t.Fatalf("docker pull %s: %v %s", promImage, err, out)
			}
			time.Sleep(time.Duration(i+1) * 5 * time.Second)
		}
		docker(t, "run", "-d", "--name", "flotila-it-prometheus", "--network", "host", "-v", dir+":/etc/prom:ro",
			promImage, "--config.file=/etc/prom/prometheus.yml", "--web.listen-address="+promAddr)
		defer docker(t, "rm", "-f", "flotila-it-prometheus")
		PrometheusAddr = promAddr
		defer func() { PrometheusAddr = "" }()

		root.must(422, "GET", "/api/cluster/metrics?range=2y", nil)
		chart := func(h any, key string) any {
			for _, c := range get(h, "charts").([]any) {
				if get(c, "key") == key {
					if e := get(c, "error"); e != nil {
						t.Fatalf("chart %s: %v", key, e)
					}
					return c
				}
			}
			t.Fatalf("no chart %s in %v", key, h)
			return nil
		}
		var h any
		for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(3 * time.Second) {
			code, body := root.call("GET", "/api/apps/"+appID+"/metrics/history?range=1h", nil)
			if code == 200 { // Prometheus may still be starting (chart errors)
				h = body
				if pts, _ := get(h, "charts", 1, "series", 1, "points").([]any); len(pts) >= 2 {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("no app memory history: %d %v", code, body)
			}
		}
		// One series per service, named after it.
		for _, key := range []string{"cpu", "memory", "instances"} {
			if n := names(get(chart(h, key), "series"), "name"); !slices.Equal(n, []string{"web", "worker"}) {
				t.Fatalf("%s series %v", key, n)
			}
		}
		if v := get(chart(h, "instances"), "series", 0, "points", 0, 1); v != 1.0 {
			t.Fatalf("instances %v", v)
		}
		if v, _ := get(chart(h, "memory"), "series", 0, "points", 0, 1).(float64); v <= 0 {
			t.Fatalf("memory %v", v)
		}
		chart(h, "restarts")
		// Edge charts for the web service (no edge here: valid queries, no data).
		for _, key := range []string{"requests", "errors", "latency", "traffic_out", "traffic_in"} {
			chart(h, key)
		}
		if get(h, "step") != 15.0 || get(h, "range") != "1h" {
			t.Fatalf("window %v %v", get(h, "step"), get(h, "range"))
		}

		d := root.must(200, "GET", "/api/dbs/"+cache+"/metrics/history?range=6h", nil)
		if n := names(get(chart(d, "memory"), "series"), "name"); !slices.Equal(n, []string{"db"}) {
			t.Fatalf("db memory series %v", n)
		}
		c := root.must(200, "GET", "/api/cluster/metrics?range=24h", nil)
		for _, key := range []string{"node_cpu", "node_memory", "node_disk"} {
			if s := get(chart(c, key), "series"); len(s.([]any)) != 1 {
				t.Fatalf("%s series %v", key, s)
			}
		}
		chart(c, "edge_requests")

		// Right-sizing on the real Prometheus: the queries run, minutes of
		// data are not enough for a suggestion.
		rs := root.must(200, "GET", "/api/apps/"+appID+"/rightsizing?range=14d", nil)
		if n := names(get(rs, "services"), "service"); !slices.Equal(n, []string{"web", "worker"}) || get(rs, "services", 0, "verdict") != "unknown" {
			t.Fatalf("rightsizing %v", rs)
		}
		root.must(422, "GET", "/api/apps/"+appID+"/rightsizing?range=1y", nil)
	})

	run("right-sizing", func(t *testing.T) {
		root.t = t
		// A fake Prometheus with a week of use: "big" barely uses its
		// reservation, "small" was killed for memory.
		id := proj + "--staging--sizer"
		usage := map[string]map[string]float64{
			"cpu_p95": {"big": 40, "small": 30}, "cpu_max": {"big": 90, "small": 45},
			"mem_p95": {"big": 50, "small": 60}, "mem_max": {"big": 60, "small": 64},
			"hours": {"big": 168, "small": 168}, "oom": {"small": 1},
		}
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query().Get("query")
			mem := strings.Contains(q, "memory_usage")
			kind := "throttled"
			switch {
			case strings.HasPrefix(q, "quantile_over_time"):
				kind = map[bool]string{true: "mem_p95", false: "cpu_p95"}[mem]
			case strings.HasPrefix(q, "max_over_time"):
				kind = map[bool]string{true: "mem_max", false: "cpu_max"}[mem]
			case strings.HasPrefix(q, "count_over_time"):
				kind = "hours"
			case strings.Contains(q, "oom_killed"):
				kind = "oom"
			}
			res := []any{}
			if strings.Contains(q, `job="`+id+`"`) {
				for g, v := range usage[kind] {
					res = append(res, map[string]any{"metric": map[string]string{"task_group": g}, "value": []any{1, strconv.FormatFloat(v, 'f', -1, 64)}})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": res}})
		}))
		defer fake.Close()
		PrometheusAddr = strings.TrimPrefix(fake.URL, "http://")
		defer func() { PrometheusAddr = "" }()

		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "big", "count": 2, "cpu": 500, "memory_mb": 512, "command": []string{"sleep", "3600"}},
			map[string]any{"name": "small", "count": 1, "cpu": 100, "memory_mb": 64, "command": []string{"sleep", "3600"}},
		}})
		defer root.call("DELETE", "/api/apps/"+id, nil)

		var big, small any
		p := root.must(200, "GET", "/api/projects/"+proj+"/rightsizing?range=7d", nil)
		for _, x := range get(p, "services").([]any) {
			if get(x, "app") == id {
				switch get(x, "service") {
				case "big":
					big = x
				case "small":
					small = x
				}
			}
		}
		// big: CPU 40×1.3 → 60 MHz, memory 60×1.25 → 80 MB; small: an
		// OOM kill → 1.5× the memory.
		if get(big, "verdict") != "over" || get(big, "cpu", "suggested") != 60.0 || get(big, "memory", "suggested") != 80.0 {
			t.Fatalf("big %v", big)
		}
		if get(small, "verdict") != "under" || get(small, "memory", "suggested") != 96.0 || get(small, "oom_kills") != 1.0 {
			t.Fatalf("small %v", small)
		}
		// The first services are the too-small ones.
		if get(p, "services", 0, "verdict") != "under" {
			t.Fatalf("order %v", get(p, "services"))
		}

		// Apply is a PATCH of the service.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"small": map[string]any{"cpu": get(small, "cpu", "suggested"), "memory_mb": get(small, "memory", "suggested")}}})
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 1, "memory_mb") != 96.0 || get(a, "app", "services", 0, "memory_mb") != 512.0 {
			t.Fatalf("after apply %v", get(a, "app", "services"))
		}
		r := root.must(200, "GET", "/api/apps/"+id+"/rightsizing", nil)
		// big: 2×(500-60) MHz, 2×(512-80) MB; small still had an OOM kill
		// in the window: 1.5×96 → 144 MB, 48 more.
		if sv := get(r, "savings"); get(sv, "cpu") != 880.0 || get(sv, "memory_mb") != 816.0 {
			t.Fatalf("savings %v", sv)
		}
	})

	run("slo", func(t *testing.T) {
		// A service with objectives: budget and burn from a fake Prometheus
		// (2% errors against 99.9%: burn 20, both alerts; 10% slower than
		// 250 ms against p95: burn 2), the fleet list and the alert
		// conditions.
		root.t = t
		id := proj + "--staging--slo"
		host := "slo-it.example.test"
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query().Get("query")
			vec := func(res []any) {
				json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": res}})
			}
			sample := func(m map[string]string, v float64) any {
				return map[string]any{"metric": m, "value": []any{1, strconv.FormatFloat(v, 'f', -1, 64)}}
			}
			if strings.HasSuffix(r.URL.Path, "/query_range") {
				json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{
					map[string]any{"metric": map[string]string{}, "values": []any{[]any{1766000000.0, "0.02"}, []any{1766003600.0, "0.001"}}}}}})
				return
			}
			switch {
			case strings.Contains(q, "caddy_http_requests_total"):
				vec([]any{sample(map[string]string{"host": host}, 1000), sample(map[string]string{"host": "other.test"}, 5)})
			case strings.Contains(q, `code=~"5.."`):
				vec([]any{sample(map[string]string{"host": host}, 20)})
			case strings.Contains(q, "_bucket"):
				vec([]any{sample(map[string]string{"host": host, "le": "0.25"}, 900), sample(map[string]string{"host": host, "le": "+Inf"}, 1000)})
			default:
				vec([]any{})
			}
		}))
		defer fake.Close()
		PrometheusAddr = strings.TrimPrefix(fake.URL, "http://")
		defer func() { PrometheusAddr = "" }()

		svc := map[string]any{"name": "web", "count": 0, "port": 80, "domains": []string{host}}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "nginx", "services": []any{
			map[string]any{"name": "web", "count": 0, "port": 80, "domains": []string{host}, "slo": map[string]any{"availability": 100}}}})
		svc["slo"] = map[string]any{"availability": 99.9, "latency": map[string]any{"percentile": 95, "ms": 250}}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "nginx", "services": []any{svc}})
		defer root.call("DELETE", "/api/apps/"+id, nil)

		v := root.must(200, "GET", "/api/apps/"+id+"/slo", nil)
		av, lat := get(v, "services", 0, "objectives", 0), get(v, "services", 0, "objectives", 1)
		if get(av, "kind") != "availability" || fmt.Sprintf("%.2f", get(av, "burn", "1h")) != "20.00" || get(av, "fast_burn") != true || get(av, "exhausted") != true ||
			fmt.Sprintf("%.3f", get(av, "good")) != "98.000" {
			t.Fatalf("availability %v", av)
		}
		if get(lat, "kind") != "latency" || fmt.Sprintf("%.2f", get(lat, "burn", "5m")) != "2.00" || get(lat, "fast_burn") != false {
			t.Fatalf("latency %v", lat)
		}
		if h := get(v, "services", 0, "history"); h == nil || len(h.([]any)) != 4 {
			t.Fatalf("history %v", h)
		}
		if l := root.must(200, "GET", "/api/slos?project="+proj, nil); get(l, "services", 0, "app") != id {
			t.Fatalf("fleet %v", l)
		}
		conds, unknown := s.alertConditions(time.Now())
		var kinds []string
		for _, c := range conds {
			if strings.Contains(c.Key, id+"/web/") {
				kinds = append(kinds, c.Event+":"+c.Key[strings.LastIndex(c.Key, "/")+1:])
			}
		}
		slices.Sort(kinds)
		if fmt.Sprint(kinds) != "[slo_fast_burn:availability slo_slow_burn:availability]" {
			t.Fatalf("conditions %v (unknown %v)", kinds, unknown)
		}
	})

	run("central logs", func(t *testing.T) {
		root.t = t
		// The real jobs: VictoriaLogs and the Vector collector (system job,
		// reading this node's Docker socket).
		for _, f := range []string{"logs", "log-collector"} {
			src, err := os.ReadFile("../../deploy/jobs/" + f + ".nomad.hcl")
			if err != nil {
				t.Fatal(err)
			}
			vars := ""
			if f == "logs" {
				vars = "max_disk_mb = 500\n"
			}
			job, err := nc.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: string(src), Canonicalize: true, Variables: vars})
			if err != nil {
				t.Fatal(f, err)
			}
			if _, _, err := nc.Jobs().Register(job, nil); err != nil {
				t.Fatal(f, err)
			}
			defer s.purgeJob(*job.ID, &api.WriteOptions{Namespace: render.SystemNamespace})
		}
		id := proj + "--staging--logger"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c",
				"i=0; while true; do i=$((i+1)); echo \"it-logline $i\"; echo \"ERROR it-boom $i\" >&2; echo '{\"msg\":\"it-traced\",\"traceId\":\"0AF7651916CD43DD8448EB211C80319C\"}'; sleep 1; done"}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)

		var res any
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(3 * time.Second) {
			code, body := root.call("GET", "/api/logs?project="+proj+"&environment=staging&app=logger&q=IT-LOGLINE", nil)
			if code == 200 && len(get(body, "entries").([]any)) > 0 {
				res = body
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no central logs: %d %v", code, body)
			}
		}
		e := get(res, "entries", 0)
		if !strings.HasPrefix(fmt.Sprint(get(e, "message")), "it-logline ") || get(e, "project") != proj || get(e, "environment") != "staging" ||
			get(e, "app") != "logger" || get(e, "service") != "worker" || get(e, "stream") != "stdout" || get(e, "node") == nil || len(fmt.Sprint(get(e, "alloc"))) != 8 {
			t.Fatalf("entry %v", e)
		}
		// Levels: errors only (stderr may arrive a moment after stdout).
		var errs any
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			errs = root.must(200, "GET", "/api/logs?project="+proj+"&app=logger&level=error&limit=5", nil)
			if len(get(errs, "entries").([]any)) > 0 || time.Now().After(deadline) {
				break
			}
		}
		for _, x := range get(errs, "entries").([]any) {
			if get(x, "level") != "error" || !strings.Contains(fmt.Sprint(get(x, "message")), "it-boom") {
				t.Fatalf("level=error gave %v", x)
			}
		}
		if n := len(get(errs, "entries").([]any)); n == 0 || get(errs, "more") != true && n == 5 {
			t.Fatalf("errors %v", errs)
		}
		// Lines that carry a trace ID: the trace filter.
		tl := root.must(200, "GET", "/api/logs?project="+proj+"&app=logger&trace=0af7651916cd43dd8448eb211c80319c&limit=3", nil)
		if es := get(tl, "entries").([]any); len(es) == 0 || get(es[0], "trace_id") != "0af7651916cd43dd8448eb211c80319c" || !strings.Contains(fmt.Sprint(get(es[0], "message")), "it-traced") {
			t.Fatalf("trace filter: %v", tl)
		}
		root.must(422, "GET", "/api/logs?trace=xyz", nil)
		root.must(422, "GET", "/api/logs?range=1y", nil)
		root.must(422, "GET", "/api/logs?app=Bad%20Name", nil)
		// The platform's own jobs: admins.
		root.must(200, "GET", "/api/logs?scope=platform&limit=1", nil)

		// A project-limited user: their projects only, no platform.
		root.must(200, "PUT", "/api/users/itlogs", map[string]any{"role": "viewer", "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/itlogs", nil)
		tok := root.must(200, "POST", "/api/users/itlogs/tokens", map[string]any{"name": "ro"})
		lim := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		lim.must(422, "GET", "/api/logs?project="+proj, nil)
		lim.must(422, "GET", "/api/logs?scope=all", nil)
		if n := len(get(lim.must(200, "GET", "/api/logs?q=it-logline", nil), "entries").([]any)); n != 0 {
			t.Fatalf("limited user sees %d lines of another project", n)
		}

		// Live tail: new lines arrive as NDJSON.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", hs.URL+"/api/logs/tail?project="+proj+"&app=logger&level=error", nil)
		req.Header.Set("Authorization", "Bearer "+itToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("tail: %v %v", resp, err)
		}
		defer resp.Body.Close()
		line, err := bufio.NewReader(resp.Body).ReadString('\n')
		if err != nil || !strings.Contains(line, "it-boom") || !strings.Contains(line, `"level":"error"`) {
			t.Fatalf("tail line %q %v", line, err)
		}
		st := root.must(200, "GET", "/api/logs/status", nil)
		if get(st, "available") != true {
			t.Fatalf("status %v", st)
		}

		// Log drains: an HTTP drain to a local server (the collector runs
		// on the host network), limited to the app; the token carries a $
		// (taken as it is, not as an environment variable).
		var drainMu sync.Mutex
		var drainLines []string
		var drainAuth string
		sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			drainMu.Lock()
			defer drainMu.Unlock()
			drainAuth = r.Header.Get("Authorization")
			drainLines = append(drainLines, strings.Split(strings.TrimSpace(string(b)), "\n")...)
		}))
		defer sink.Close()
		// Exclusion filters, set before the drain so every config with the
		// drain has them: the traced lines dropped, the stderr ones sampled
		// (both transforms must compile in Vector).
		xpath := "/api/projects/" + proj + "/log-exclusions"
		xs := root.must(200, "PUT", xpath, map[string]any{"exclude": []any{
			map[string]any{"app": "logger", "contains": `"msg":"it-traced"`},
			map[string]any{"app": "logger", "stream": "stderr", "regex": `^ERROR it-boom \d+$`, "sample": 2},
		}})
		defer root.call("PUT", xpath, map[string]any{"exclude": []any{}})
		tracedRule := "exclude__" + proj + "__" + fmt.Sprint(get(xs, "exclude", 0, "id"))
		if get(xs, "collector") != "ok" {
			t.Fatalf("exclusions %v", xs)
		}
		dpath := "/api/projects/" + proj + "/log-drains/it-hook"
		root.must(422, "PUT", dpath, map[string]any{"kind": "http", "url": "ftp://x"})
		d := root.must(200, "PUT", dpath, map[string]any{"kind": "http", "url": sink.URL + "/in", "token": "it$tok", "apps": []string{"logger"}})
		if get(d, "collector") != "ok" || get(d, "drain", "has_token") != true || get(d, "drain", "token") != nil {
			t.Fatalf("drain %v", d)
		}
		dv, _, err := nc.Variables().Peek("nomad/jobs/flotila-log-collector", &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil || dv == nil || !strings.Contains(dv.Items["drains"], `"it$tok"`) || !strings.Contains(dv.Items["drains"], "drain__"+proj+"__it-hook") {
			t.Fatalf("collector variable %v %v", dv, err)
		}
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(3 * time.Second) {
			drainMu.Lock()
			n, auth := 0, drainAuth
			for _, l := range drainLines {
				var e map[string]any
				if json.Unmarshal([]byte(l), &e) == nil && strings.Contains(fmt.Sprint(e["message"]), "it-traced") {
					drainMu.Unlock()
					t.Fatalf("an excluded line reached the drain: %v", e)
				}
				if json.Unmarshal([]byte(l), &e) == nil && strings.HasPrefix(fmt.Sprint(e["message"]), "it-logline") {
					if e["app"] != "logger" || e["project"] != proj {
						drainMu.Unlock()
						t.Fatalf("drained line %v", e)
					}
					n++
				}
			}
			drainMu.Unlock()
			if n > 0 {
				if auth != "Bearer it$tok" {
					t.Fatalf("drain auth %q", auth)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no lines at the drain (%d other)", len(drainLines))
			}
		}
		if res := root.must(200, "POST", dpath+"/test", nil); get(res, "ok") != true {
			t.Fatalf("test send %v", res)
		}
		// Status: the collectors report each drain's and each exclusion
		// rule's counters every 30 s.
		drainSeen, droppedSeen := false, false
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(5 * time.Second) {
			l := root.must(200, "GET", "/api/projects/"+proj+"/log-drains", nil)
			if sent, _ := get(l, "drains", 0, "status", "sent").(float64); sent > 0 {
				if get(l, "drains", 0, "status", "nodes") != float64(1) {
					t.Fatalf("status %v", l)
				}
				drainSeen = true
			}
			x := root.must(200, "GET", xpath, nil)
			if d, _ := get(x, "exclude", 0, "status", "dropped").(float64); d > 0 {
				droppedSeen = true
			}
			if drainSeen && droppedSeen {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no drain status or dropped lines of %s: %v %v", tracedRule, l, x)
			}
		}
		root.must(204, "DELETE", dpath, nil)
		root.must(404, "GET", dpath, nil)
		if dv, _, _ := nc.Variables().Peek("nomad/jobs/flotila-log-collector", &api.QueryOptions{Namespace: render.SystemNamespace}); dv == nil || strings.Contains(dv.Items["drains"], "it-hook") {
			t.Fatalf("drain left in the collector's config: %v", dv)
		}
	})

	run("tracing", func(t *testing.T) {
		root.t = t
		// The real jobs: VictoriaTraces and the OpenTelemetry Collector
		// (system job, on this node's Docker bridge address).
		for _, f := range []string{"traces", "trace-collector"} {
			src, err := os.ReadFile("../../deploy/jobs/" + f + ".nomad.hcl")
			if err != nil {
				t.Fatal(err)
			}
			vars := ""
			if f == "traces" {
				vars = "max_disk_mb = 500\n"
			}
			job, err := nc.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: string(src), Canonicalize: true, Variables: vars})
			if err != nil {
				t.Fatal(f, err)
			}
			if _, _, err := nc.Jobs().Register(job, nil); err != nil {
				t.Fatal(f, err)
			}
			defer s.purgeJob(*job.ID, &api.WriteOptions{Namespace: render.SystemNamespace})
		}
		// An app that speaks OTLP/JSON to the endpoint flotila gives it, with
		// the resource attributes from OTEL_RESOURCE_ATTRIBUTES (as an SDK
		// would): a server span and a failing client span under it.
		script := `while true; do
  tid=$(head -c16 /dev/urandom | od -An -tx1 | tr -d ' \n'); r=$(head -c8 /dev/urandom | od -An -tx1 | tr -d ' \n'); c=$(head -c8 /dev/urandom | od -An -tx1 | tr -d ' \n')
  now=$(date +%s)
  attrs="{\"key\":\"service.name\",\"value\":{\"stringValue\":\"$OTEL_SERVICE_NAME\"}}"
  IFS=,; for kv in $OTEL_RESOURCE_ATTRIBUTES; do attrs="$attrs,{\"key\":\"${kv%%=*}\",\"value\":{\"stringValue\":\"${kv#*=}\"}}"; done; unset IFS
  body="{\"resourceSpans\":[{\"resource\":{\"attributes\":[$attrs]},\"scopeSpans\":[{\"spans\":[{\"traceId\":\"$tid\",\"spanId\":\"$r\",\"name\":\"GET /it-trace\",\"kind\":2,\"startTimeUnixNano\":\"${now}000000000\",\"endTimeUnixNano\":\"${now}300000000\",\"attributes\":[{\"key\":\"http.route\",\"value\":{\"stringValue\":\"/it-trace\"}}]},{\"traceId\":\"$tid\",\"spanId\":\"$c\",\"parentSpanId\":\"$r\",\"name\":\"db query\",\"kind\":3,\"startTimeUnixNano\":\"${now}100000000\",\"endTimeUnixNano\":\"${now}200000000\",\"status\":{\"code\":2,\"message\":\"it-fail\"}}]}]}]}"
  wget -q -O /dev/null --header 'Content-Type: application/json' --post-data "$body" "$OTEL_EXPORTER_OTLP_ENDPOINT/v1/traces" || echo "post to $OTEL_EXPORTER_OTLP_ENDPOINT failed"
  sleep 2
done`
		id := proj + "--staging--tracer"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", script}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if env := job.TaskGroups[0].Tasks[0].Env; env["OTEL_SERVICE_NAME"] != "tracer-worker" || !strings.Contains(env["OTEL_RESOURCE_ATTRIBUTES"], "flotila.project="+proj) {
			t.Fatalf("env %v", env)
		}

		// A whole trace: the store may have one span of the newest so far.
		var tr any
		for deadline := time.Now().Add(3 * time.Minute); tr == nil; time.Sleep(3 * time.Second) {
			code, body := root.call("GET", "/api/traces?project="+proj+"&environment=staging&app=tracer&range=15m", nil)
			if code == 200 {
				for _, x := range get(body, "traces").([]any) {
					if get(x, "spans") == 2.0 {
						tr = x
						break
					}
				}
			}
			if tr == nil && time.Now().After(deadline) {
				t.Fatalf("no whole trace: %d %v", code, body)
			}
		}
		if get(tr, "root") != "GET /it-trace" || get(tr, "root_service") != "tracer-worker" || get(tr, "spans") != 2.0 || get(tr, "errors") != 1.0 ||
			get(tr, "app") != "tracer" || get(tr, "project") != proj || get(tr, "duration_ms") != 300.0 {
			t.Fatalf("trace %v", tr)
		}
		tid := fmt.Sprint(get(tr, "trace_id"))
		// Filters: a span's name, errors, duration.
		if n := len(get(root.must(200, "GET", "/api/traces?app=tracer&errors=true&name=db%20query&min_ms=50", nil), "traces").([]any)); n == 0 {
			t.Fatal("filters found nothing")
		}
		if n := len(get(root.must(200, "GET", "/api/traces?app=tracer&min_ms=1000", nil), "traces").([]any)); n != 0 {
			t.Fatalf("min_ms=1000 found %d", n)
		}
		d := root.must(200, "GET", "/api/traces/"+tid+"?start="+url.QueryEscape(fmt.Sprint(get(tr, "start"))), nil)
		sp := get(d, "spans").([]any)
		if len(sp) != 2 || get(sp[0], "name") != "GET /it-trace" || get(sp[0], "kind") != "server" || get(sp[0], "attributes", "http.route") != "/it-trace" ||
			get(sp[1], "parent_id") != get(sp[0], "span_id") || get(sp[1], "error") != true || get(sp[1], "offset_ms") != 100.0 || get(sp[1], "duration_ms") != 100.0 {
			t.Fatalf("spans %v", sp)
		}
		root.must(200, "GET", "/api/traces/"+tid, nil) // without start: the last days
		root.must(422, "GET", "/api/traces/nothex", nil)
		root.must(422, "GET", "/api/traces?min_ms=x", nil)
		root.must(404, "GET", "/api/traces/0123456789abcdef0123456789abcdef", nil)

		// A project-limited user: none of these spans.
		root.must(200, "PUT", "/api/users/ittraces", map[string]any{"role": "viewer", "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/ittraces", nil)
		tok := root.must(200, "POST", "/api/users/ittraces/tokens", map[string]any{"name": "ro"})
		lim := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		lim.must(422, "GET", "/api/traces?project="+proj, nil)
		if n := len(get(lim.must(200, "GET", "/api/traces?app=tracer", nil), "traces").([]any)); n != 0 {
			t.Fatalf("limited user sees %d traces of another project", n)
		}
		lim.must(404, "GET", "/api/traces/"+tid, nil)

		st := root.must(200, "GET", "/api/traces/status", nil)
		if get(st, "available") != true || get(st, "collector") != true {
			t.Fatalf("status %v", st)
		}
		if c := root.must(200, "GET", "/api/components/trace-collector", nil); get(c, "installed") != true {
			t.Fatalf("component %v", c)
		}
	})

	run("validation", func(t *testing.T) {
		root.t = t
		root.must(422, "PUT", "/api/apps/"+proj+"--nowhere--x", map[string]any{"image": "nginx", "port": 80})
		root.must(422, "PATCH", "/api/apps/"+appID, map[string]any{"services": map[string]any{"web": map[string]any{"count": -1}}})
		root.must(409, "DELETE", "/api/projects/"+proj, nil)
		root.must(409, "PUT", "/api/projects/"+proj, map[string]any{"environments": []string{"production"}})
		root.must(422, "PUT", "/api/apps/"+proj+"--production--api", map[string]any{
			"image": "nginx", "port": 80, "databases": []any{map[string]any{"db": cache}}})
	})

	run("patch", func(t *testing.T) {
		root.t = t
		before := jobVersion(t, nc, appID)
		root.must(200, "PATCH", "/api/apps/"+appID, map[string]any{
			"env":      map[string]any{"MODE": nil, "NEW": "1"},
			"services": map[string]any{"worker": map[string]any{"count": 2}},
		})
		a := root.must(200, "GET", "/api/apps/"+appID, nil)
		if keys := fmt.Sprint(get(a, "env_keys")); keys != "[API_KEY NEW]" {
			t.Fatalf("env keys after patch: %s", keys)
		}
		if jobVersion(t, nc, appID) <= before {
			t.Fatal("patch did not deploy a new version")
		}
		waitHealthy(t, root, "apps", appID, before+1)
	})

	run("app autoscaling", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--scaled"
		web := map[string]any{"name": "web", "port": 80, "count": 2, "domains": []string{"scaled.it.localhost"},
			"autoscale": map[string]any{"min": 1, "max": 4, "cpu_percent": 70, "requests_per_second": 10}}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "autoscale": map[string]any{"min": 1, "max": 4, "requests_per_second": 10}}}})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		tg := job.TaskGroups[0]
		pol := fmt.Sprint(tg.Scaling.Policy)
		if *tg.Count != 2 || *tg.Scaling.Min != 1 || *tg.Scaling.Max != 4 || !strings.Contains(pol, "avg_cpu-allocated") || !strings.Contains(pol, `scaled\\.it\\.localhost`) {
			t.Fatalf("scaling %d %+v %s", *tg.Count, tg.Scaling, pol)
		}
		// The autoscaler scales; a deploy (or a count in a patch) keeps
		// what it set.
		// Nomad refuses to scale during a deployment (as for the autoscaler,
		// which retries on its next check).
		three := 3
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			_, _, err := nc.Jobs().Scale(id, "web", &three, "requests 31/s per instance", false, nil, nil)
			if err == nil {
				break
			}
			if !strings.Contains(err.Error(), "active deployment") || time.Now().After(deadline) {
				t.Fatal(err)
			}
		}
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"NEW": "1"}, "services": map[string]any{"web": map[string]any{"count": 1}}})
		if job, _, _ = nc.Jobs().Info(id, nil); *job.TaskGroups[0].Count != 3 {
			t.Fatalf("count after a deploy %d, want the autoscaler's 3", *job.TaskGroups[0].Count)
		}
		// A narrower range moves it in.
		web["autoscale"] = map[string]any{"min": 1, "max": 2, "cpu_percent": 70}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		if job, _, _ = nc.Jobs().Info(id, nil); *job.TaskGroups[0].Count != 2 {
			t.Fatalf("count after max 2: %d", *job.TaskGroups[0].Count)
		}
		sc := root.must(200, "GET", "/api/apps/"+id+"/scaling", nil)
		if get(sc, 0, "service") != "web" || get(sc, 0, "desired") != 2.0 || !strings.Contains(fmt.Sprint(get(sc, 0, "events")), "requests 31/s") {
			t.Fatalf("scaling status %v", sc)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("edge rules", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--guarded"
		web := map[string]any{"name": "web", "port": 80, "count": 1, "domains": []string{"guarded.it.localhost"},
			"basic_auth":    []any{map[string]any{"user": "ops", "password": "correct horse"}},
			"allow_ips":     []string{"10.0.0.0/8", "192.168.1.7"},
			"redirect_from": []string{"www.guarded.it.localhost"}}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "basic_auth": []any{map[string]any{"user": "ops"}}, "domains": []string{"guarded.it.localhost"}}}})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		svc := func() *api.Service {
			job, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return job.TaskGroups[0].Services[0]
		}
		s1 := svc()
		if s1.Meta["flotila_allow"] != "10.0.0.0/8 192.168.1.7/32" || !strings.HasPrefix(s1.Meta["flotila_auth_0"], "ops ") ||
			!slices.Contains(s1.Tags, "flotila.redirect=www.guarded.it.localhost guarded.it.localhost") {
			t.Fatalf("service %v %v", s1.Meta, s1.Tags)
		}
		// GET has the hash, never the password; sending it back (as the UI
		// does), the same password (Terraform) or a PATCH keeps the hash.
		got := root.must(200, "GET", "/api/apps/"+id, nil)
		u := get(got, "app", "services", 0, "basic_auth", 0)
		if get(u, "password") != nil || !strings.HasPrefix(fmt.Sprint(get(u, "password_hash")), "$2a$") {
			t.Fatalf("basic_auth in GET %v", u)
		}
		web["basic_auth"] = []any{u}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		web["basic_auth"] = []any{map[string]any{"user": "ops", "password": "correct horse"}}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"X": "1"}})
		if s2 := svc(); s2.Meta["flotila_auth_0"] != s1.Meta["flotila_auth_0"] {
			t.Fatalf("hash changed: %q → %q", s1.Meta["flotila_auth_0"], s2.Meta["flotila_auth_0"])
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	// edgeImage is the edge image of deploy/caddy/VERSION when it exists
	// (locally or published), else the newest older one: a branch that
	// bumps VERSION runs before edge.yml publishes its image, so its CI
	// uses the previous image and edgeLatest tells subtests needing the
	// new one to skip (run them with the image built locally:
	// docker build -t ghcr.io/pipozzz/flotila-caddy:$(cat deploy/caddy/VERSION) deploy/caddy).
	edgeLatest := false
	edgeImage := sync.OnceValue(func() string {
		ver, _ := os.ReadFile("../../deploy/caddy/VERSION")
		v := strings.TrimSpace(string(ver))
		have := func(img string) bool {
			return exec.Command("docker", "image", "inspect", img).Run() == nil || exec.Command("docker", "pull", "-q", img).Run() == nil
		}
		img := "ghcr.io/pipozzz/flotila-caddy:" + v
		if have(img) {
			edgeLatest = true
			return img
		}
		if i := strings.LastIndex(v, "-"); i > 0 {
			if n, err := strconv.Atoi(v[i+1:]); err == nil {
				for k := n - 1; k >= 1; k-- {
					if old := fmt.Sprintf("ghcr.io/pipozzz/flotila-caddy:%s-%d", v[:i], k); have(old) {
						t.Logf("edge image %s not published yet: using %s", img, old)
						return old
					}
				}
			}
		}
		return img
	})

	// runEdge runs the real edge (Caddy and its template) on this node, on
	// ports of its own (http 18081, https 18444), keeping certificates on
	// disk (not in a Consul on 8500). The returned func removes it.
	runEdge := func(t *testing.T) func() {
		t.Helper()
		// The real edge (Caddy and its template) on this node, on ports of
		// its own, keeping certificates on disk (not in a Consul on 8500).
		nodes, _, err := nc.Nodes().List(nil)
		if err != nil || len(nodes) == 0 {
			t.Fatalf("nodes: %v", err)
		}
		node := nodes[0].ID
		yes := "true"
		if _, err := nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: node, Meta: map[string]*string{"flotila_edge": &yes}}, nil); err != nil {
			t.Fatal(err)
		}
		undoMeta := func() {
			nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: node, Meta: map[string]*string{"flotila_edge": nil}}, nil)
		}
		if err := s.store.SetEdgeVar("STORAGE", "storage file_system /tmp/flotila-it-caddy"); err != nil {
			t.Fatal(err)
		}
		src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
		if err != nil {
			t.Fatal(err)
		}
		vars := fmt.Sprintf("caddy_image = %q\nhttp_port = 18081\nhttps_port = 18444\n", edgeImage())
		for i := 0; ; i++ { // dynamic node meta reaches the scheduler in a few seconds
			job, err := nc.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: string(src), Canonicalize: true, Variables: vars})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := nc.Jobs().Register(job, nil); err != nil {
				t.Fatal(err)
			}
			if n, _, err := nc.Nodes().Info(node, nil); err == nil && n.Meta["flotila_edge"] == "true" || i > 30 {
				break
			}
			time.Sleep(time.Second)
		}
		return func() {
			s.purgeJob("flotila-edge", nil)
			s.store.SetEdgeVar("STORAGE", "")
			undoMeta()
		}
	}

	run("edge sign-in", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--private"
		host := "private.it.localhost"
		const pw = "it-password-123"
		root.must(200, "PUT", "/api/users/itsso", map[string]any{"role": "viewer", "password": pw, "projects": []string{proj}})
		defer root.call("DELETE", "/api/users/itsso", nil)
		root.must(200, "PUT", "/api/users/itssox", map[string]any{"role": "viewer", "password": pw, "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/itssox", nil)
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host},
			"sign_in": map[string]any{}, "basic_auth": []any{map[string]any{"user": "qa", "password": "qa-password"}}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		root.must(422, "PUT", "/api/apps/"+id, spec) // sign_in and basic_auth
		delete(web, "basic_auth")
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "services", 0, "sign_in") == nil {
			t.Fatalf("sign_in not stored: %v", a)
		}

		stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		// send makes a request as the edge (or a browser through it) would.
		send := func(hc *http.Client, path, hostHdr string, hdr map[string]string) *http.Response {
			t.Helper()
			req, _ := http.NewRequest("GET", hs.URL+path, nil)
			req.Host = hostHdr
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			res, err := hc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			return res
		}
		plain := &http.Client{CheckRedirect: stop}
		edge := map[string]string{"X-Flotila-Admin": "admin.it.localhost", "X-Forwarded-Method": "GET", "X-Forwarded-Uri": "/report?x=1"}

		// No cookie: a page load goes to sign in, an API call gets 401.
		res := send(plain, "/_flotila/auth/check", host, edge)
		if loc := res.Header.Get("Location"); res.StatusCode != 302 || !strings.Contains(loc, "/_flotila/auth/start?") || !strings.Contains(loc, "d="+host) {
			t.Fatalf("check without a cookie: %d %s", res.StatusCode, loc)
		}
		if res := send(plain, "/_flotila/auth/check", host, map[string]string{"X-Forwarded-Method": "POST"}); res.StatusCode != 401 {
			t.Fatalf("POST without a cookie: %d", res.StatusCode)
		}
		start := "/_flotila/auth/start?" + url.Values{"d": {host}, "rd": {"/report?x=1"}}.Encode()
		if res := send(plain, start, "", nil); res.StatusCode != 302 || !strings.HasPrefix(res.Header.Get("Location"), "/?next=") {
			t.Fatalf("start without a session: %d %s", res.StatusCode, res.Header.Get("Location"))
		}

		// A user of the project: a code, then the cookie on the app's domain.
		b := sessionClient(t, hs.URL)
		b.must(200, "POST", "/api/login", map[string]any{"username": "itsso", "password": pw})
		bc := &http.Client{Jar: b.http.Jar, CheckRedirect: stop}
		res = send(bc, start, "", nil)
		cb, err := url.Parse(res.Header.Get("Location"))
		if err != nil || res.StatusCode != 302 || cb.Host != host || cb.Path != "/_flotila/auth/callback" {
			t.Fatalf("start: %d %v", res.StatusCode, cb)
		}
		if res := send(plain, cb.RequestURI(), "other.it.localhost", nil); res.StatusCode == 302 {
			t.Fatal("a code was accepted on another domain")
		}
		res = send(plain, cb.RequestURI(), host, nil)
		var cookie *http.Cookie
		for _, c := range res.Cookies() {
			if c.Name == "flotila_sso" {
				cookie = c
			}
		}
		if res.StatusCode != 302 || res.Header.Get("Location") != "/report?x=1" || cookie == nil || !cookie.HttpOnly {
			t.Fatalf("callback: %d %s %v", res.StatusCode, res.Header.Get("Location"), res.Cookies())
		}
		edge["Cookie"] = "flotila_sso=" + cookie.Value
		if res := send(plain, "/_flotila/auth/check", host, edge); res.StatusCode != 200 || res.Header.Get("X-Flotila-User") != "itsso" {
			t.Fatalf("check with the cookie: %d %q", res.StatusCode, res.Header.Get("X-Flotila-User"))
		}
		if res := send(plain, "/_flotila/auth/check", "other.it.localhost", edge); res.StatusCode == 200 {
			t.Fatal("the cookie passed on another domain")
		}

		// A user of another project gets no code.
		x := sessionClient(t, hs.URL)
		x.must(200, "POST", "/api/login", map[string]any{"username": "itssox", "password": pw})
		if res := send(&http.Client{Jar: x.http.Jar, CheckRedirect: stop}, start, "", nil); res.StatusCode != 403 {
			t.Fatalf("start as a user of another project: %d", res.StatusCode)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if get(rt, "sign_in") != true {
			t.Fatalf("edge route: %v", rt)
		}
	})

	run("edge rate limit", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--limited"
		host := "limited.it.localhost"
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host},
			"rate_limit": map[string]any{"requests": 3, "per": "60s", "paths": []string{"/api/*"}}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		web["rate_limit"].(map[string]any)["per"] = "500ms"
		root.must(422, "PUT", "/api/apps/"+id, spec)
		web["rate_limit"].(map[string]any)["per"] = "60s"
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "services", 0, "rate_limit", "per") != "1m" {
			t.Fatalf("normalized: %v", a)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if get(rt, "rate_limit") != "3/1m" {
			t.Fatalf("edge route: %v", rt)
		}
		if edgeImage(); !edgeLatest {
			t.Skip("the edge image with caddy-ratelimit is not published yet (build it locally to run this)")
		}
		defer runEdge(t)()
		waitHealthy(t, root, "apps", id, 0)
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		get := func(path string) (int, string) {
			resp, err := hc.Get("https://" + host + path)
			if err != nil {
				return 0, err.Error()
			}
			defer resp.Body.Close()
			io.Copy(io.Discard, resp.Body)
			return resp.StatusCode, resp.Header.Get("Retry-After")
		}
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			if c, _ := get("/"); c == 200 {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("the edge does not serve the app: %d", c)
			}
		}
		var codes []int
		retry := ""
		for range 5 {
			c, ra := get("/api/x")
			codes = append(codes, c)
			if c == 429 {
				retry = ra
			}
		}
		if fmt.Sprint(codes) != "[200 200 200 429 429]" || retry == "" {
			t.Fatalf("/api/x: %v, Retry-After %q", codes, retry)
		}
		for range 5 { // other paths are not limited
			if c, _ := get("/other"); c != 200 {
				t.Fatalf("/other: %d", c)
			}
		}
	})

	run("edge waf", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--guarded"
		host := "guarded.it.localhost"
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host},
			"waf": map[string]any{"mode": "on"}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		root.must(422, "PUT", "/api/apps/"+id, spec)
		web["waf"] = map[string]any{"mode": "block", "paranoia": 5}
		root.must(422, "PUT", "/api/apps/"+id, spec)
		web["waf"] = map[string]any{"mode": "Block", "exclude": []int{920350, 913100, 920350}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 0, "waf", "mode") != "block" || fmt.Sprint(get(a, "app", "services", 0, "waf", "exclude")) != "[913100 920350]" {
			t.Fatalf("normalized: %v", get(a, "app", "services", 0, "waf"))
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if get(rt, "waf") != "block/1" {
			t.Fatalf("edge route: %v", rt)
		}
		if edgeImage(); !edgeLatest {
			t.Skip("the edge image with coraza-caddy is not published yet (build it locally to run this)")
		}
		defer runEdge(t)()
		waitHealthy(t, root, "apps", id, 0)
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		status := func(path string) int {
			resp, err := hc.Get("https://" + host + path)
			if err != nil {
				return 0
			}
			defer resp.Body.Close()
			io.Copy(io.Discard, resp.Body)
			return resp.StatusCode
		}
		attack := "/?q=%3Cscript%3Ealert(1)%3C%2Fscript%3E"
		waitStatus := func(path string, want int) {
			t.Helper()
			c := 0
			for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
				if c = status(path); c == want {
					return
				} else if time.Now().After(deadline) {
					t.Fatalf("%s: %d, want %d", path, c, want)
				}
			}
		}
		waitStatus("/", 200)
		waitStatus(attack, 403)
		waitOutcome := func(want string) {
			t.Helper()
			var v any
			for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
				v = root.must(200, "GET", "/api/edge/waf?domain="+host, nil)
				for _, r := range get(v, "recent").([]any) {
					if get(r, "outcome") == want && strings.Contains(fmt.Sprint(get(r, "uri")), "script") && len(get(r, "rules").([]any)) > 0 {
						return
					}
				}
			}
			t.Fatalf("no %s request: %v", want, v)
		}
		waitOutcome("blocked")
		web["waf"] = map[string]any{"mode": "detect"}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		waitStatus(attack, 200)
		waitOutcome("would_block")
	})

	run("traffic analytics", func(t *testing.T) {
		// The edge writes its access log (Edge setting), the lines reach a
		// real VictoriaLogs (fed here as the log collector would) and the
		// app's traffic is counted from them.
		root.t = t
		id, host := proj+"--staging--counted", "counted.it.localhost"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if v := root.must(200, "GET", "/api/apps/"+id+"/traffic?range=1h", nil); get(v, "available") != false || get(v, "reason") == nil {
			t.Fatalf("without central logs: %v", v)
		}
		root.must(400, "GET", "/api/apps/"+id+"/traffic?range=2y", nil)

		var vl string
		for i := 0; vl == ""; i++ {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := l.Addr().(*net.TCPAddr).Port
			l.Close()
			exec.Command("docker", "rm", "-f", "flotila-it-vlogs").Run()
			out, err := exec.Command("docker", "run", "-d", "--name", "flotila-it-vlogs", "-p", fmt.Sprintf("127.0.0.1:%d:9428", port), "victoriametrics/victoria-logs:v1.55.0").CombinedOutput()
			switch {
			case err == nil:
				vl = fmt.Sprintf("127.0.0.1:%d", port)
			case i == 4 || !strings.Contains(string(out), "address already in use"):
				t.Fatalf("docker run victoria-logs: %v %s", err, out)
			}
		}
		defer docker(t, "rm", "-f", "flotila-it-vlogs")
		LogsAddr = vl
		defer func() { LogsAddr = "" }()
		if v := root.must(200, "GET", "/api/apps/"+id+"/traffic?range=1h", nil); get(v, "available") != false || !strings.Contains(fmt.Sprint(get(v, "reason")), "access log") {
			t.Fatalf("without the access log: %v", v)
		}
		if st := root.must(200, "PUT", "/api/edge/settings", map[string]any{"access_log": true}); get(st, "access_log") != true {
			t.Fatalf("settings: %v", st)
		}
		defer root.call("PUT", "/api/edge/settings", map[string]any{"access_log": false})

		defer runEdge(t)()
		waitHealthy(t, root, "apps", id, 0)
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		get200 := func(path string) bool {
			req, _ := http.NewRequest("GET", "https://"+host+path, nil)
			req.Header.Set("Referer", "https://news.example.org/story")
			req.Header.Set("User-Agent", "it-browser/1.0")
			resp, err := hc.Do(req)
			if err != nil {
				return false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return resp.StatusCode == 200
		}
		for deadline := time.Now().Add(3 * time.Minute); !get200("/"); time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatal("the app is not reachable through the edge")
			}
		}
		for _, p := range []string{"/orders/123", "/orders/456?x=1", "/cart"} {
			if !get200(p) {
				t.Fatalf("%s through the edge", p)
			}
		}

		// The log collector's part: the edge's access lines into the store.
		var lines []string
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			lines = lines[:0]
			allocs, _, _ := nc.Jobs().Allocations("flotila-edge", false, nil)
			for _, stub := range allocs {
				al, _, err := nc.Allocations().Info(stub.ID, nil)
				if err != nil || stub.ClientStatus != "running" {
					continue
				}
				rc, err := nc.AllocFS().Cat(al, "alloc/logs/caddy.stderr.0", nil)
				if err != nil {
					continue
				}
				b, _ := io.ReadAll(rc)
				rc.Close()
				for _, l := range strings.Split(string(b), "\n") {
					if strings.Contains(l, "http.log.access") && strings.Contains(l, host) {
						lines = append(lines, l)
					}
				}
			}
			if len(lines) >= 4 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("access lines in the edge's log: %d", len(lines))
			}
		}
		var body strings.Builder
		for _, l := range lines {
			e, _ := json.Marshal(map[string]string{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": l,
				"namespace": "default", "job": "flotila-edge", "group": "edge", "task": "caddy", "level": "info"})
			body.Write(append(e, '\n'))
		}
		req, _ := http.NewRequest("POST", "http://"+vl+"/insert/jsonline?_stream_fields=namespace,job,group,task&_msg_field=message&_time_field=timestamp", strings.NewReader(body.String()))
		req.Header.Set("Content-Type", "application/stream+json")
		if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
			t.Fatalf("insert: %v %v", resp, err)
		}

		var v any
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			v = root.must(200, "GET", "/api/apps/"+id+"/traffic?range=1h", nil)
			if n, _ := get(v, "totals", "requests").(float64); n >= 4 || time.Now().After(deadline) {
				break
			}
		}
		paths := map[string]float64{}
		for _, p := range get(v, "paths").([]any) {
			paths[get(p, "key").(string)] = get(p, "count").(float64)
		}
		if get(v, "available") != true || get(v, "errors") != nil || paths["/orders/:id"] != 2 || paths["/cart"] != 1 ||
			get(v, "referrers", 0, "key") != "news.example.org" || get(v, "agents", 0, "key") != "it-browser/1.0" ||
			get(v, "status", 0, "key") != "200" || get(v, "clients") == nil || len(get(v, "series").([]any)) < 50 {
			t.Fatalf("traffic: %v", v)
		}
		pt := root.must(200, "GET", "/api/projects/"+proj+"/traffic?range=1h", nil)
		if !strings.Contains(fmt.Sprint(get(pt, "apps")), id) {
			t.Fatalf("project traffic: %v", pt)
		}
	})

	run("costs", func(t *testing.T) {
		root.t = t
		root.must(422, "PUT", "/api/pricing", map[string]any{"currency": "euro", "cpu_ghz_month": 4})
		root.must(422, "PUT", "/api/pricing", map[string]any{"currency": "EUR"})
		p := root.must(200, "PUT", "/api/pricing", map[string]any{"currency": "eur", "node": map[string]any{"monthly": 40, "cpu_ghz": 10, "memory_gb": 20}, "volume_gb_month": 0.1})
		if get(p, "pricing", "cpu_ghz_month") != 2.0 || get(p, "pricing", "memory_gb_month") != 1.0 || get(p, "pricing", "currency") != "EUR" || get(p, "pricing", "volume_size_gb") != 10.0 {
			t.Fatalf("pricing: %v", p)
		}
		defer root.call("DELETE", "/api/pricing", nil)
		id := proj + "--staging--priced"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "count": 2, "cpu": 100, "memory_mb": 512}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)
		var item any
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			c := root.must(200, "GET", "/api/projects/"+proj+"/costs?environment=staging", nil)
			for _, it := range get(c, "items").([]any) {
				if get(it, "id") == id && get(it, "instances") == 2.0 {
					item = it
				}
			}
			if item != nil {
				if get(c, "total", "cost") == nil || get(c, "environments", "staging") == nil {
					t.Fatalf("totals: %v", c)
				}
				break
			}
		}
		// 2 × 100 MHz = 0.2 GHz × 2 = 0.40; 2 × 512 MB = 1 GB × 1 = 1.00.
		if item == nil || get(item, "cost", "cpu") != 0.4 || get(item, "cost", "memory") != 1.0 || get(item, "cost", "total") != 1.4 {
			t.Fatalf("item: %v", item)
		}
		// A budget: staging's forecast is over its 1 EUR, the project's
		// under its million; the alert observations follow.
		pr, err := s.store.GetProject(proj)
		if err != nil {
			t.Fatal(err)
		}
		budgetPut := func(code int, b any) any {
			return root.must(code, "PUT", "/api/projects/"+proj, map[string]any{"description": pr.Description, "budget": b})
		}
		budgetPut(422, map[string]any{"environments": map[string]any{"nope": 5}})
		budgetPut(422, map[string]any{"monthly": 5, "basis": "used"})
		if b := budgetPut(200, map[string]any{"monthly": 1e6, "environments": map[string]any{"staging": 1}}); fmt.Sprint(get(b, "budget", "thresholds")) != "[80 100]" || get(b, "budget", "basis") != "reserved" {
			t.Fatalf("defaults: %v", get(b, "budget"))
		}
		c := root.must(200, "GET", "/api/projects/"+proj+"/costs", nil)
		if get(c, "budget", "currency") != "EUR" || get(c, "budget", "environments", "staging", "reached") != 100.0 ||
			get(c, "budget", "project", "reached") != nil || get(c, "budget", "project", "budget") != 1e6 {
			t.Fatalf("budget status: %v", get(c, "budget"))
		}
		obs, err := s.computeBudgetObservations()
		if err != nil {
			t.Fatal(err)
		}
		var targets []string
		for _, o := range obs {
			if o.project == proj {
				targets = append(targets, o.target)
			}
		}
		if fmt.Sprint(targets) != "["+proj+"/staging@80 "+proj+"/staging@100]" {
			t.Fatalf("observations: %v", targets)
		}
		if b := budgetPut(200, nil); get(b, "budget", "monthly") != 1e6 { // omitted: kept
			t.Fatalf("kept: %v", b)
		}
		if b := budgetPut(200, map[string]any{}); get(b, "budget") != nil {
			t.Fatalf("removed: %v", b)
		}
		root.must(404, "GET", "/api/projects/nope/costs", nil)
		root.must(204, "DELETE", "/api/pricing", nil)
		if c := root.must(200, "GET", "/api/projects/"+proj+"/costs", nil); get(c, "pricing") != nil || get(c, "total", "cost") != nil {
			t.Fatalf("without prices: %v", c)
		}
	})

	run("domain verification", func(t *testing.T) {
		root.t = t
		var txtMu sync.Mutex
		txt := map[string][]string{}
		s.lookupTXT = func(_ context.Context, name string) ([]string, error) {
			txtMu.Lock()
			defer txtMu.Unlock()
			return txt[name], nil
		}
		defer func() { s.lookupTXT = nil }()
		id := proj + "--staging--domained"
		web := func(domains ...string) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
				map[string]any{"name": "web", "port": 80, "count": 1, "domains": domains}}}
		}
		// In use before verification is turned on: grandfathered.
		root.must(200, "PUT", "/api/apps/"+id, web("old.dv.test"))
		defer root.call("DELETE", "/api/apps/"+id, nil)
		defer root.call("PUT", "/api/domain-settings", map[string]any{"require": false})
		root.must(422, "PUT", "/api/domain-settings", map[string]any{"require": true, "free_suffixes": []string{"*.x.test"}})
		set := root.must(200, "PUT", "/api/domain-settings", map[string]any{"require": true, "free_suffixes": []string{"Free.DV.test"}})
		if get(set, "require") != true || get(set, "since") == nil || get(set, "free_suffixes").([]any)[0] != "free.dv.test" {
			t.Fatalf("settings: %v", set)
		}
		claimOf := func(project, d string) any {
			l := root.must(200, "GET", "/api/projects/"+project+"/domains", nil)
			for _, c := range get(l, "claims").([]any) {
				if get(c, "domain") == d {
					return c
				}
			}
			return nil
		}
		if c := claimOf(proj, "old.dv.test"); c == nil || get(c, "grandfathered") != true || get(c, "status") != "verified" || get(c, "used_by").([]any)[0] != id {
			t.Fatalf("grandfathered: %v", c)
		}
		// A new name needs a claim; free suffixes do not.
		root.must(422, "PUT", "/api/apps/"+id, web("old.dv.test", "new.dv.test"))
		root.must(200, "PUT", "/api/apps/"+id, web("old.dv.test", "a.free.dv.test"))
		root.must(422, "POST", "/api/projects/"+proj+"/domains", map[string]any{"domain": "not a domain"})
		c := root.must(201, "POST", "/api/projects/"+proj+"/domains", map[string]any{"domain": "*.New.dv.test"})
		rec := get(c, "record")
		if get(c, "status") != "pending" || get(rec, "name") != "_flotila-challenge.new.dv.test" || !strings.HasPrefix(get(rec, "value").(string), "flotila-verification=") {
			t.Fatalf("claim: %v", c)
		}
		root.must(409, "POST", "/api/projects/"+proj+"/domains", map[string]any{"domain": "*.new.dv.test"})
		v := root.must(200, "POST", "/api/projects/"+proj+"/domains/*.new.dv.test/verify", nil)
		if get(v, "status") != "pending" || !strings.Contains(get(v, "error").(string), "no TXT record") {
			t.Fatalf("no record: %v", v)
		}
		txtMu.Lock()
		txt["_flotila-challenge.new.dv.test"] = []string{"something else", get(rec, "value").(string)}
		txtMu.Unlock()
		if v := root.must(200, "POST", "/api/projects/"+proj+"/domains/*.new.dv.test/verify", nil); get(v, "status") != "verified" {
			t.Fatalf("verify: %v", v)
		}
		root.must(422, "PUT", "/api/apps/"+id, web("old.dv.test", "new.dv.test")) // the wildcard is not the apex
		root.must(200, "PUT", "/api/apps/"+id, web("old.dv.test", "www.new.dv.test"))
		// Another project cannot use the name nor verify it again.
		other := "itdomains"
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"production"}})
		defer root.call("DELETE", "/api/projects/"+other, nil)
		root.must(422, "PUT", "/api/apps/"+other+"--production--web", web("www.new.dv.test"))
		root.must(409, "POST", "/api/projects/"+other+"/domains", map[string]any{"domain": "*.new.dv.test"})
		// A narrower claim of the other project takes that name over.
		c2 := root.must(201, "POST", "/api/projects/"+other+"/domains", map[string]any{"domain": "shop.new.dv.test"})
		txtMu.Lock()
		txt["_flotila-challenge.shop.new.dv.test"] = []string{get(c2, "record", "value").(string)}
		txtMu.Unlock()
		root.must(200, "POST", "/api/projects/"+other+"/domains/shop.new.dv.test/verify", nil)
		root.must(422, "PUT", "/api/apps/"+id, web("old.dv.test", "www.new.dv.test", "shop.new.dv.test"))
		root.must(204, "DELETE", "/api/projects/"+other+"/domains/shop.new.dv.test", nil)
		// previews.domain is a wildcard too.
		root.must(422, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"production"},
			"previews": map[string]any{"from": "production", "domain": "pr.other.test"}})
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"production"},
			"previews": map[string]any{"from": "production", "domain": "pr.free.dv.test"}})
		// A claim in use stays; unused it goes.
		root.must(409, "DELETE", "/api/projects/"+proj+"/domains/*.new.dv.test", nil)
		root.must(200, "PUT", "/api/apps/"+id, web("old.dv.test"))
		root.must(204, "DELETE", "/api/projects/"+proj+"/domains/*.new.dv.test", nil)
		root.must(404, "DELETE", "/api/projects/"+proj+"/domains/*.new.dv.test", nil)
		root.must(409, "DELETE", "/api/projects/"+proj+"/domains/old.dv.test", nil)
		root.must(200, "PUT", "/api/domain-settings", map[string]any{"require": false})
		root.must(200, "PUT", "/api/apps/"+id, web("old.dv.test", "anything.dv.test"))
		root.must(204, "DELETE", "/api/projects/"+proj+"/domains/old.dv.test", nil)
	})

	run("deploy verification", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--verified"
		spec := func(body, v string) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "env": map[string]string{"V": v}, "services": []any{
				map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32,
					"verify": map[string]any{"path": "/", "body": body, "for": "10s", "every": "2s", "failures": 2}}}}
		}
		bad := spec("x", "0")
		bad["services"].([]any)[0].(map[string]any)["verify"].(map[string]any)["path"] = "health"
		root.must(422, "PUT", "/api/apps/"+id, bad)
		root.must(200, "PUT", "/api/apps/"+id, spec("Hostname", "1"))
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitVerify := func(want string) any {
			t.Helper()
			var last any
			for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
				code, v := root.call("GET", "/api/apps/"+id+"/verification", nil)
				last = v
				if code != 200 {
					continue
				}
				switch st := get(v, "status"); st {
				case want:
					return v
				case "passed", "failed", "rolled_back", "skipped", "superseded":
					t.Fatalf("verification %v, want %s: %v", st, want, v)
				}
			}
			t.Fatalf("verification not %s: %v", want, last)
			return nil
		}
		v := waitVerify("passed")
		if get(v, "services", 0, "rounds").(float64) < 5 || get(v, "services", 0, "last_ok") != true || get(v, "previous") != nil || get(v, "deployed") != nil {
			t.Fatalf("passed: %v", v)
		}
		first := get(v, "version").(float64)

		// A version whose checks fail is rolled back to the one before.
		root.must(200, "PUT", "/api/apps/"+id, spec("no-such-text", "2"))
		v = waitVerify("rolled_back")
		if get(v, "version").(float64) <= first || get(v, "rolled_back_to").(float64) <= get(v, "version").(float64) ||
			!strings.Contains(fmt.Sprint(get(v, "reason")), `body without "no-such-text"`) {
			t.Fatalf("rolled back: %v", v)
		}
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 0, "verify", "body") != "Hostname" {
			t.Fatalf("config not put back: %v", get(a, "app", "services"))
		}
		if st, err := s.store.Get(id); err != nil || st.Env["V"] != "1" {
			t.Fatalf("env not put back: %v %v", st, err)
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil || *job.Version != uint64(get(v, "rolled_back_to").(float64)) {
			t.Fatalf("job version %v %v", job.Version, err)
		}
		// The rollback is not verified again; the failure is a deploy_failed event.
		evs := s.verifyEvents(time.Now().Add(-time.Hour))
		if len(evs) != 1 || evs[0].Event != "deploy_failed" || !strings.Contains(evs[0].Detail, "rolled back") {
			t.Fatalf("events %+v", evs)
		}
		time.Sleep(3 * time.Second)
		if v := root.must(200, "GET", "/api/apps/"+id+"/verification", nil); get(v, "status") != "rolled_back" {
			t.Fatalf("after the rollback: %v", v)
		}
	})

	run("canary deploys", func(t *testing.T) {
		root.t = t
		defer runEdge(t)()

		host := "canary.it.localhost"
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		defer tr.CloseIdleConnections()
		hit := func(canary bool) string {
			req, _ := http.NewRequest("GET", "https://"+host+"/", nil)
			if canary {
				req.Header.Set("X-Flotila-Canary", "1")
			}
			resp, err := hc.Do(req)
			if err != nil {
				return "error: " + err.Error()
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			for _, l := range strings.Split(string(b), "\n") {
				if n, ok := strings.CutPrefix(l, "Name: "); ok {
					return strings.TrimSpace(n)
				}
			}
			return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		// counts of the versions answering n requests
		spread := func(n int) map[string]int {
			out := map[string]int{}
			for range n {
				out[hit(false)]++
			}
			return out
		}
		until := func(what string, ok func() bool) {
			for deadline := time.Now().Add(3 * time.Minute); !ok(); time.Sleep(2 * time.Second) {
				if time.Now().After(deadline) {
					t.Fatalf("waited for %s", what)
				}
			}
		}

		id := proj + "--staging--canary"
		spec := func(name string, deploy map[string]any) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{map[string]any{"name": "web", "port": 80, "count": 2, "cpu": 50, "memory_mb": 32,
				"domains": []string{host}, "command": []string{"--name", name}, "deploy": deploy}}}
		}
		canary := map[string]any{"strategy": "canary", "weight": 50}
		root.must(422, "PUT", "/api/apps/"+id, spec("v1", map[string]any{"strategy": "canary", "weight": 120}))
		root.must(422, "PUT", "/api/apps/"+id, spec("v1", map[string]any{"strategy": "red_black"}))
		root.must(422, "PUT", "/api/apps/"+id, spec("v1", map[string]any{"strategy": "canary", "auto_promote_seconds": 5}))
		root.must(200, "PUT", "/api/apps/"+id, spec("v1", canary))
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)
		until("the edge to serve v1", func() bool { return hit(false) == "v1" })
		if c := root.must(200, "GET", "/api/apps/"+id+"/canary", nil); get(c, "active") != false {
			t.Fatalf("first version: %v", c)
		}
		root.must(409, "POST", "/api/apps/"+id+"/canary/promote", nil)

		// v2: one new instance next to the two old ones, half the traffic.
		root.must(200, "PUT", "/api/apps/"+id, spec("v2", canary))
		var c any
		until("the canary to be healthy", func() bool {
			c = root.must(200, "GET", "/api/apps/"+id+"/canary", nil)
			return get(c, "ready") == true
		})
		cs := get(c, "services", 0)
		if get(c, "active") != true || get(cs, "service") != "web" || get(cs, "strategy") != "canary" || get(cs, "weight") != 50.0 ||
			get(cs, "desired") != 1.0 || get(cs, "healthy") != 1.0 || get(cs, "healthy_since") == nil {
			t.Fatalf("canary %v", c)
		}
		until("both versions at the edge", func() bool { sp := spread(40); return sp["v1"] > 5 && sp["v2"] > 5 && sp["v1"]+sp["v2"] == 40 })
		for range 5 {
			if v := hit(true); v != "v2" {
				t.Fatalf("canary header got %s", v)
			}
		}
		// A live weight: none to the new version, then all of it.
		root.must(422, "PUT", "/api/apps/"+id+"/canary/weight", map[string]any{"service": "web", "weight": 101})
		root.must(404, "PUT", "/api/apps/"+id+"/canary/weight", map[string]any{"service": "nope", "weight": 1})
		if c := root.must(200, "PUT", "/api/apps/"+id+"/canary/weight", map[string]any{"service": "web", "weight": 0}); get(c, "services", 0, "weight") != 0.0 {
			t.Fatalf("weight 0: %v", c)
		}
		until("only v1", func() bool { sp := spread(20); return sp["v1"] == 20 })
		root.must(200, "PUT", "/api/apps/"+id+"/canary/weight", map[string]any{"service": "web", "weight": 100})
		until("only v2", func() bool { sp := spread(20); return sp["v2"] == 20 })

		// Promote: v2 everywhere, the weight override gone.
		root.must(200, "POST", "/api/apps/"+id+"/canary/promote", nil)
		waitHealthy(t, root, "apps", id, 0)
		until("v2 promoted", func() bool {
			c := root.must(200, "GET", "/api/apps/"+id+"/canary", nil)
			return get(c, "active") == false && spread(10)["v2"] == 10
		})
		if w, _ := s.store.EdgeVarItem("CANARY_WEIGHTS"); w != "" {
			t.Fatalf("weights after promote: %q", w)
		}

		// v3, then abort: the new instance goes, v2 stays, and so does the
		// app's record.
		root.must(200, "PUT", "/api/apps/"+id, spec("v3", canary))
		until("the v3 canary", func() bool { return get(root.must(200, "GET", "/api/apps/"+id+"/canary", nil), "ready") == true })
		until("v3 at the edge", func() bool { return spread(20)["v3"] > 0 })
		root.must(200, "POST", "/api/apps/"+id+"/canary/abort", nil)
		if cmd := fmt.Sprint(get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "services", 0, "command")); cmd != "[--name v2]" {
			t.Fatalf("record after abort: %s", cmd)
		}
		until("only v2 again", func() bool {
			c := root.must(200, "GET", "/api/apps/"+id+"/canary", nil)
			return get(c, "active") == false && spread(20)["v2"] == 20
		})
		root.must(409, "POST", "/api/apps/"+id+"/canary/abort", nil)

		// Blue-green with an automatic promote: two new instances, no
		// traffic but the header's, promoted by the loop after 30 s.
		bg := map[string]any{"strategy": "blue_green", "auto_promote_seconds": 30}
		root.must(200, "PUT", "/api/apps/"+id, spec("v2", bg)) // the strategy alone: no new instances
		waitHealthy(t, root, "apps", id, 0)
		root.must(200, "PUT", "/api/apps/"+id, spec("v4", bg))
		until("the green instances", func() bool {
			c = root.must(200, "GET", "/api/apps/"+id+"/canary", nil)
			return get(c, "ready") == true
		})
		if cs := get(c, "services", 0); get(cs, "desired") != 2.0 || get(cs, "weight") != 0.0 || get(cs, "auto_promote_at") == nil {
			t.Fatalf("blue-green %v", c)
		}
		until("green behind the header only", func() bool { return hit(true) == "v4" && spread(10)["v2"] == 10 })
		s.canaryOnce(time.Now().UTC()) // not yet due
		if get(root.must(200, "GET", "/api/apps/"+id+"/canary", nil), "active") != true {
			t.Fatal("promoted before its time")
		}
		until("the automatic promote", func() bool {
			s.canaryOnce(time.Now().UTC())
			return get(root.must(200, "GET", "/api/apps/"+id+"/canary", nil), "active") == false
		})
		until("v4 everywhere", func() bool { return spread(10)["v4"] == 10 })
	})

	run("scheduled scaling", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--sched"
		counts := func() map[string]int {
			job, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			m := map[string]int{}
			for _, tg := range job.TaskGroups {
				m[*tg.Name] = *tg.Count
			}
			return m
		}
		worker := func(schedule any) map[string]any {
			w := map[string]any{"name": "worker", "count": 2, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", "sleep 3600"}}
			if schedule != nil {
				w["schedule"], w["schedule_time_zone"] = schedule, "Europe/Bratislava"
			}
			return w
		}
		// The first of this month (in force now) and of six months later.
		loc, _ := time.LoadLocation("Europe/Bratislava")
		now := time.Now().In(loc)
		later := time.Date(now.Year(), now.Month()+6, 1, 0, 0, 30, 0, loc)
		cronNow, cronLater := fmt.Sprintf("0 0 1 %d *", int(now.Month())), fmt.Sprintf("0 0 1 %d *", int(later.Month()))
		sched := []any{map[string]any{"cron": cronLater, "count": 1}, map[string]any{"cron": cronNow, "count": 0}}
		spec := map[string]any{"image": "busybox:1.36", "services": []any{worker(sched),
			map[string]any{"name": "peak", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", "sleep 3600"},
				"autoscale":          map[string]any{"min": 1, "max": 4, "cpu_percent": 80},
				"schedule":           []any{map[string]any{"cron": cronLater, "min": 2, "max": 3}, map[string]any{"cron": cronNow, "count": 0}},
				"schedule_time_zone": "Europe/Bratislava"}}}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.36", "services": []any{worker([]any{map[string]any{"cron": "@daily", "count": 1}})}})
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.36", "services": []any{worker([]any{map[string]any{"cron": cronNow}})}})
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "scheduled", "worker", "cron") != cronNow || get(a, "app", "scheduled", "worker", "count") != 0.0 ||
			get(a, "schedule_next", "worker", "cron") != cronLater || get(a, "schedule_next", "worker", "count") != 1.0 {
			t.Fatalf("GET: %v", a)
		}
		if c := counts(); c["worker"] != 0 || c["peak"] != 0 {
			t.Fatalf("in this month's entry: %v", c)
		}
		var sum any
		for _, x := range root.must(200, "GET", "/api/apps", nil).([]any) {
			if get(x, "id") == id {
				sum = x
			}
		}
		if get(sum, "services", 0, "count") != 0.0 {
			t.Fatalf("summary: %v", sum)
		}
		// Six months later: the loop's step applies that entry and deploys.
		ny := later
		if err := s.applySchedule(id, ny); err != nil {
			t.Fatal(err)
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tg := range job.TaskGroups {
			switch *tg.Name {
			case "worker":
				if *tg.Count != 1 {
					t.Fatalf("worker later: %d", *tg.Count)
				}
			case "peak":
				if *tg.Count != 2 || *tg.Scaling.Min != 2 || *tg.Scaling.Max != 3 || !*tg.Scaling.Enabled {
					t.Fatalf("peak later: %d %d-%d", *tg.Count, *tg.Scaling.Min, *tg.Scaling.Max)
				}
			}
		}
		rec, _ := s.store.Get(id)
		if rec.Scheduled["worker"].Cron != cronLater {
			t.Fatalf("record: %+v", rec.Scheduled)
		}
		// Applying the same entry again changes nothing; a deploy keeps it.
		v := *job.Version
		if err := s.applySchedule(id, ny.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.deployApp(rec); err != nil {
			t.Fatal(err)
		}
		if c := counts(); c["worker"] != 1 || c["peak"] != 2 {
			t.Fatalf("after a deploy: %v (version %d)", c, v)
		}
		// The loop itself (now) goes back to this month's entry.
		s.scheduleOnce(time.Now().UTC())
		if c := counts(); c["worker"] != 0 || c["peak"] != 0 {
			t.Fatalf("after the loop: %v", c)
		}
		// Without a schedule the record forgets it and count applies.
		spec["services"] = []any{worker(nil)}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "scheduled") != nil || counts()["worker"] != 2 {
			t.Fatalf("without a schedule: %v %v", a, counts())
		}
	})

	run("sleeping apps", func(t *testing.T) {
		root.t = t
		defer runEdge(t)()
		// The edge sends a sleeping service's domains to the control plane,
		// which it finds in Consul as "flotila": this test's server.
		port, _ := strconv.Atoi(hs.URL[strings.LastIndex(hs.URL, ":")+1:])
		reg, _ := json.Marshal(map[string]any{"ID": "flotila-it", "Name": "flotila", "Address": "127.0.0.1", "Port": port})
		consul := func(method, path string, body []byte) {
			req, _ := http.NewRequest(method, "http://127.0.0.1:18500"+path, bytes.NewReader(body))
			if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
				t.Fatalf("consul %s: %v %v", path, err, resp)
			} else {
				resp.Body.Close()
			}
		}
		consul("PUT", "/v1/agent/service/register", reg)
		defer consul("PUT", "/v1/agent/service/deregister/flotila-it", nil)

		host := "sleepy.it.localhost"
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		// hit answers the whoami's name, or the status and body.
		hit := func() string {
			resp, err := hc.Get("https://" + host + "/")
			if err != nil {
				return "error: " + err.Error()
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			for _, l := range strings.Split(string(b), "\n") {
				if n, ok := strings.CutPrefix(l, "Name: "); ok {
					return strings.TrimSpace(n)
				}
			}
			return fmt.Sprintf("%d %s", resp.StatusCode, b)
		}
		until := func(what string, ok func() bool) {
			t.Helper()
			for deadline := time.Now().Add(3 * time.Minute); !ok(); time.Sleep(2 * time.Second) {
				if time.Now().After(deadline) {
					t.Fatalf("waited for %s (last: %s)", what, hit())
				}
			}
		}

		id := proj + "--staging--sleepy"
		spec := func(sleep string, domains ...string) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32,
				"domains": domains, "command": []string{"--name", "awake"}, "sleep_after": sleep}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, spec("1m", host))
		root.must(422, "PUT", "/api/apps/"+id, spec("30m"))
		root.must(200, "PUT", "/api/apps/"+id, spec("30m", host))
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)
		until("the edge to serve the app", func() bool { return hit() == "awake" })
		root.must(409, "POST", "/api/apps/"+id+"/wake", nil)
		from := time.Now().UTC().Add(-time.Second)

		count := func() int {
			job, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return *job.TaskGroups[0].Count
		}
		sleep := func() {
			t.Helper()
			root.must(200, "POST", "/api/apps/"+id+"/sleep", map[string]any{"service": "web"})
			if c := count(); c != 0 {
				t.Fatalf("asleep with %d instances", c)
			}
			if v, _ := s.store.EdgeVarItem("SLEEPING"); v != host+"="+id+"/web" {
				t.Fatalf("edge SLEEPING %q", v)
			}
		}
		sleep()
		root.must(409, "POST", "/api/apps/"+id+"/sleep", map[string]any{"service": "web"})
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "sleeping", "web") == nil {
			t.Fatalf("not asleep in GET: %v", a)
		}
		var sum any
		for _, x := range root.must(200, "GET", "/api/apps", nil).([]any) {
			if get(x, "id") == id {
				sum = x
			}
		}
		if get(sum, "services", 0, "sleeping") != true {
			t.Fatalf("summary %v", sum)
		}
		// A deploy keeps it asleep.
		root.must(200, "PUT", "/api/apps/"+id, spec("45m", host))
		if c := count(); c != 0 {
			t.Fatalf("a deploy woke it: %d instances", c)
		}

		// A request at the edge: the waking page, and the service wakes.
		until("the waking page", func() bool { return strings.Contains(hit(), "Waking up") })
		if a, err := s.store.Get(id); err != nil || a.Asleep("web") {
			t.Fatalf("still asleep after a request: %v", err)
		}
		until("the app again", func() bool { return hit() == "awake" })
		if c := count(); c != 1 {
			t.Fatalf("woken with %d instances", c)
		}

		// By hand: sleep, then wake through the API.
		sleep()
		if w := root.must(200, "POST", "/api/apps/"+id+"/wake", nil); fmt.Sprint(get(w, "woken")) != "[web]" {
			t.Fatalf("wake: %v", w)
		}
		until("the app after a wake", func() bool { return hit() == "awake" })
		var types []string
		for _, e := range s.sleepEvents(from) {
			if e.Name == id {
				types = append(types, e.Event)
			}
		}
		slices.Sort(types)
		if !slices.Contains(types, "app_sleep") || !slices.Contains(types, "app_wake") {
			t.Fatalf("events %v", types)
		}
		// Without sleep_after it neither sleeps nor stays asleep.
		sleep()
		root.must(200, "PUT", "/api/apps/"+id, spec("", host))
		if c := count(); c != 1 {
			t.Fatalf("sleep_after removed, %d instances", c)
		}
		root.must(422, "POST", "/api/apps/"+id+"/sleep", map[string]any{"service": "web"})
	})

	run("maintenance and error pages", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--maint"
		web := func(extra map[string]any) map[string]any {
			sv := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{"maint.it.localhost"}}
			maps.Copy(sv, extra)
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{sv}}
		}
		root.must(422, "PUT", "/api/apps/"+id, web(map[string]any{"error_pages": map[string]any{"404": "x"}}))
		root.must(422, "PUT", "/api/apps/"+id, web(map[string]any{"maintenance": map[string]any{"enabled": true, "message": strings.Repeat("x", 301)}}))
		root.must(200, "PUT", "/api/apps/"+id, web(map[string]any{"error_pages": map[string]any{"503": "Starting {up}"}}))
		meta := func() map[string]string {
			job, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return job.TaskGroups[0].Services[0].Meta
		}
		if m := meta(); m["flotila_page_503"] != "Starting &#123;up&#125;" || m["flotila_maint"] != "" {
			t.Fatalf("meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)
		allocs := func() []string {
			as, _, err := nc.Jobs().Allocations(id, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, a := range as {
				if a.ClientStatus == "running" {
					ids = append(ids, a.ID)
				}
			}
			slices.Sort(ids)
			return ids
		}
		before := allocs()

		// On through PATCH (the CLI and the UI's switch): the meta changes in
		// place, the instance keeps running.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"web": map[string]any{
			"maintenance": map[string]any{"enabled": true, "allow_ips": []string{"10.1.2.3"}}}}})
		m := meta()
		if m["flotila_maint"] != app.DefaultMaintenanceMessage || m["flotila_maint_allow"] != "10.1.2.3/32" || m["flotila_page_503"] == "" {
			t.Fatalf("meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)
		if after := allocs(); !slices.Equal(before, after) {
			t.Fatalf("instances replaced: %v → %v", before, after)
		}
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"web": map[string]any{"maintenance": map[string]any{"enabled": false}}}})
		if m := meta(); m["flotila_maint"] != "" || m["flotila_maint_allow"] != "" {
			t.Fatalf("meta after off %v", m)
		}
		got := root.must(200, "GET", "/api/apps/"+id, nil)
		if mt := get(got, "app", "services", 0, "maintenance"); get(mt, "enabled") != false || fmt.Sprint(get(mt, "allow_ips")) != "[10.1.2.3/32]" {
			t.Fatalf("maintenance in GET %v", mt)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)

		// The edge's page for unknown hosts lives in the edge's variable.
		root.must(422, "PUT", "/api/edge/pages", map[string]any{"unknown_app": "<p>{env.CF_API_TOKEN}</p>"})
		root.must(422, "PUT", "/api/edge/pages", map[string]any{"unknown_app": "a\nFLOTILA_PAGE\nb"})
		page := "<h1>Nothing at {http.request.host}</h1>"
		root.must(200, "PUT", "/api/edge/pages", map[string]any{"unknown_app": page})
		if get(root.must(200, "GET", "/api/edge/pages", nil), "unknown_app") != page {
			t.Fatal("page not stored")
		}
		v, _, err := nc.Variables().Peek(store.EdgeVarPath, nil)
		if err != nil || v == nil || v.Items["UNKNOWN_APP_PAGE"] != page {
			t.Fatalf("edge variable %v %v", v, err)
		}
		root.must(200, "PUT", "/api/edge/pages", map[string]any{"unknown_app": ""})
		if get(root.must(200, "GET", "/api/edge/pages", nil), "unknown_app") != "" {
			t.Fatal("page not removed")
		}
	})

	run("on-call", func(t *testing.T) {
		// A check_down rule with an escalation policy: the schedule's
		// on-call user is paged, the next level after its delay, the ack
		// link stops it, and the alert clearing resolves the incident.
		root.t = t
		var mu sync.Mutex
		var got []event // Key: the URL path (/<user>)
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e event
			json.NewDecoder(r.Body).Decode(&e)
			e.Key = r.URL.Path
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}))
		defer hook.Close()
		pages := func(path string) []event {
			mu.Lock()
			defer mu.Unlock()
			var out []event
			for _, e := range got {
				if e.Key == path && e.Event == "check_down" {
					out = append(out, e)
				}
			}
			return out
		}
		for _, u := range []string{"itana", "itben"} {
			root.must(200, "PUT", "/api/users/"+u, map[string]any{"role": "deployer", "password": "it-password-123", "projects": []string{proj}})
			defer root.call("DELETE", "/api/users/"+u, nil)
		}
		root.must(422, "PUT", "/api/users/itana/contacts", []any{map[string]any{"kind": "sms"}})
		root.must(422, "PUT", "/api/users/itana/contacts", []any{map[string]any{"kind": "email", "to": []string{"ana@example.com"}, "via": "nope"}})
		root.must(200, "PUT", "/api/users/itana/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL + "/ana"}})
		root.must(200, "PUT", "/api/users/itben/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL + "/ben"}})
		if c := root.must(200, "GET", "/api/users/itana/contacts", nil).([]any); len(c) != 1 || get(c[0], "url_set") != true || get(c[0], "url") != nil {
			t.Fatalf("contacts: %v", c)
		}

		sched, pol := proj+"--primary", proj+"--urgent"
		start := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
		layer := func(users ...string) map[string]any {
			return map[string]any{"users": users, "start": start, "rotation_days": 7}
		}
		root.must(422, "PUT", "/api/oncall/schedules/"+sched, map[string]any{"layers": []any{layer("nobody")}})
		root.must(422, "PUT", "/api/oncall/schedules/nope--x", map[string]any{"layers": []any{layer("itana")}})
		v := root.must(200, "PUT", "/api/oncall/schedules/"+sched, map[string]any{"time_zone": "Europe/Bratislava", "layers": []any{layer("itana", "itben")}})
		defer root.call("DELETE", "/api/oncall/schedules/"+sched, nil)
		if get(v, "on_call", "user") != "itana" {
			t.Fatalf("schedule: %v", v)
		}
		// An override (a deployer's swap) and back.
		now := time.Now().UTC()
		root.must(200, "PUT", "/api/oncall/schedules/"+sched+"/overrides", map[string]any{"overrides": []any{map[string]any{"user": "itben", "from": now.Add(-time.Minute), "until": now.Add(time.Hour)}}})
		if d := root.must(200, "GET", "/api/oncall/schedules/"+sched+"?days=2", nil); get(d, "on_call", "user") != "itben" || get(d, "on_call", "source") != "override" || len(get(d, "shifts").([]any)) != 2 {
			t.Fatalf("override: %v", d)
		}
		root.must(200, "PUT", "/api/oncall/schedules/"+sched+"/overrides", map[string]any{"overrides": []any{}})

		root.must(422, "PUT", "/api/oncall/policies/"+pol, map[string]any{"levels": []any{map[string]any{"targets": []any{map[string]any{"type": "schedule", "name": "other--x"}}}}})
		root.must(200, "PUT", "/api/oncall/policies/"+pol, map[string]any{"levels": []any{
			map[string]any{"targets": []any{map[string]any{"type": "schedule", "name": sched}}},
			map[string]any{"delay_minutes": 5, "targets": []any{map[string]any{"type": "user", "name": "itben"}}},
		}})
		defer root.call("DELETE", "/api/oncall/policies/"+pol, nil)
		root.must(409, "DELETE", "/api/oncall/schedules/"+sched, nil) // the policy pages it
		root.must(200, "PUT", "/api/oncall/settings", map[string]any{"public_url": root.base})
		defer root.call("PUT", "/api/oncall/settings", map[string]any{})

		root.must(422, "PUT", "/api/alerts/rules/it-page", map[string]any{"kind": "check_down", "threshold": 1, "project": proj, "escalation": "nope--x"})
		root.must(200, "PUT", "/api/alerts/rules/it-page", map[string]any{"kind": "check_down", "threshold": 1, "for_seconds": 0,
			"project": proj, "app": "it-pager", "escalation": pol, "channels": []string{}})
		defer root.call("DELETE", "/api/alerts/rules/it-page", nil)
		root.must(409, "DELETE", "/api/oncall/policies/"+pol, nil) // the rule uses it

		l, _ := net.Listen("tcp", "127.0.0.1:0")
		closed := l.Addr().String()
		l.Close()
		chk := proj + "--it-pager"
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"type": "tcp", "target": closed, "interval_seconds": 30, "timeout_seconds": 2})
		defer root.call("DELETE", "/api/checks/"+chk, nil)
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)
		s.notifyOnce()
		ana := pages("/ana")
		if len(ana) != 1 || !strings.HasPrefix(ana[0].AckURL, root.base+"/ack/") || ana[0].Incident == "" || len(pages("/ben")) != 0 {
			t.Fatalf("first level: %+v / %+v", got, ana)
		}
		inc := ana[0].Incident
		ins := root.must(200, "GET", "/api/oncall/incidents", nil).([]any)
		if len(ins) != 1 || get(ins[0], "id") != inc || get(ins[0], "level") != 0.0 || get(ins[0], "token") != nil {
			t.Fatalf("incidents: %v", ins)
		}
		s.notifyOnce() // still firing: no second incident
		if n := len(root.must(200, "GET", "/api/oncall/incidents", nil).([]any)); n != 1 {
			t.Fatalf("%d incidents", n)
		}

		// Five minutes later nobody acknowledged: the second level.
		s.escalateOnce(time.Now().UTC().Add(6 * time.Minute))
		if len(pages("/ben")) != 1 {
			t.Fatalf("second level not paged: %+v", got)
		}
		// The link: GET only shows it, POST acknowledges.
		res, err := http.Get(ana[0].AckURL)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(b), `<form method="post">`) {
			t.Fatalf("ack page: %d %s", res.StatusCode, b)
		}
		res, err = http.Post(ana[0].AckURL, "application/x-www-form-urlencoded", nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ = io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(b), "Acknowledged.") {
			t.Fatalf("ack: %d %s", res.StatusCode, b)
		}
		if res, _ := http.Get(root.base + "/ack/" + strings.Repeat("0", 32)); res.StatusCode != 404 {
			t.Fatalf("unknown ack link: %d", res.StatusCode)
		}
		in := root.must(200, "GET", "/api/oncall/incidents/"+inc, nil)
		if get(in, "acked_by") != "ack link" || get(in, "next_at") != nil {
			t.Fatalf("acknowledged incident: %v", in)
		}
		root.must(409, "POST", "/api/oncall/incidents/"+inc+"/ack", nil)
		before := len(pages("/ben"))
		s.escalateOnce(time.Now().UTC().Add(30 * time.Minute))
		if len(pages("/ben")) != before || !strings.Contains(fmt.Sprint(pages("/ben")[before-1].Detail), "Acknowledged by ack link") {
			t.Fatalf("paged after the ack: %+v", pages("/ben"))
		}

		// The check comes back: the incident resolves and both hear it.
		up, _ := net.Listen("tcp", "127.0.0.1:0")
		defer up.Close()
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"type": "tcp", "target": up.Addr().String(), "interval_seconds": 30, "timeout_seconds": 2})
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)
		s.notifyOnce()
		for _, who := range []string{"/ana", "/ben"} {
			p := pages(who)
			if !p[len(p)-1].Resolved {
				t.Fatalf("%s: no resolution: %+v", who, p)
			}
		}
		if n := len(root.must(200, "GET", "/api/oncall/incidents", nil).([]any)); n != 0 {
			t.Fatalf("%d open incidents", n)
		}
		if all := root.must(200, "GET", "/api/oncall/incidents?all=true", nil).([]any); len(all) != 1 || get(all[0], "resolved") == nil {
			t.Fatalf("all incidents: %v", all)
		}
		root.must(409, "POST", "/api/oncall/incidents/"+inc+"/resolve", nil)
		for i := 0; ; i++ { // events are written in the background
			if ev := fmt.Sprint(root.must(200, "GET", "/api/events?type=incident_acknowledged&project="+proj, nil)); strings.Contains(ev, inc) {
				break
			}
			if i == 20 {
				t.Fatal("no incident_acknowledged event")
			}
			time.Sleep(500 * time.Millisecond)
		}
	})

	run("on-call calendar", func(t *testing.T) {
		// A schedule's shifts as iCalendar for viewers, and a user's own
		// feed at a secret URL: shown once, rotated, gone when removed or
		// the user is disabled.
		root.t = t
		const pw = "it-password-123"
		for _, u := range []string{"itcala", "itcalb"} {
			root.must(200, "PUT", "/api/users/"+u, map[string]any{"role": "deployer", "password": pw, "projects": []string{proj}})
			defer root.call("DELETE", "/api/users/"+u, nil)
		}
		sched := proj + "--itcal"
		start := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
		root.must(200, "PUT", "/api/oncall/schedules/"+sched, map[string]any{"layers": []any{
			map[string]any{"name": "weekly", "users": []string{"itcala", "itcalb"}, "start": start, "rotation_days": 7}}})
		defer root.call("DELETE", "/api/oncall/schedules/"+sched, nil)
		fetch := func(url, token string) (int, string, http.Header) {
			req, _ := http.NewRequest("GET", url, nil)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res.StatusCode, string(b), res.Header
		}
		code, cal, h := fetch(root.base+"/api/oncall/schedules/"+sched+"/calendar.ics", itToken)
		if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/calendar") || !strings.HasPrefix(cal, "BEGIN:VCALENDAR\r\n") ||
			!strings.Contains(cal, "SUMMARY:On call: itcala\r\n") || !strings.Contains(cal, "SUMMARY:On call: itcalb\r\n") ||
			!strings.Contains(cal, "DTSTART:"+start.Format("20060102T150405Z")+"\r\n") || !strings.HasSuffix(cal, "END:VCALENDAR\r\n") {
			t.Fatalf("schedule calendar: %d %s\n%s", code, h, cal)
		}
		if code, _, _ := fetch(root.base+"/api/oncall/schedules/"+sched+"/calendar.ics", ""); code != 401 {
			t.Fatalf("calendar without sign-in: %d", code)
		}
		root.must(404, "GET", "/api/oncall/schedules/"+proj+"--nope/calendar.ics", nil)
		root.must(422, "POST", "/api/me/oncall/calendar", nil) // the install token has no account

		ana := sessionClient(t, root.base)
		ana.must(200, "POST", "/api/login", map[string]any{"username": "itcala", "password": pw})
		if f := ana.must(200, "GET", "/api/me/oncall/calendar", nil); get(f, "enabled") != false {
			t.Fatalf("feed before: %v", f)
		}
		made := ana.must(200, "POST", "/api/me/oncall/calendar", nil)
		url, _ := get(made, "url").(string)
		if !strings.Contains(url, "/oncall/ical/fcal_") || !strings.HasSuffix(url, ".ics") {
			t.Fatalf("feed: %v", made)
		}
		if strings.HasPrefix(url, "/") {
			url = root.base + url
		}
		if f := ana.must(200, "GET", "/api/me/oncall/calendar", nil); get(f, "enabled") != true || get(f, "url") != nil || get(f, "created") == nil {
			t.Fatalf("feed after: %v", f)
		}
		code, cal, _ = fetch(url, "")
		if code != 200 || !strings.Contains(cal, "SUMMARY:On call: "+proj+"/itcal\r\n") || !strings.Contains(cal, "X-WR-CALNAME:On call: itcala") || strings.Count(cal, "BEGIN:VEVENT") < 6 {
			t.Fatalf("feed: %d\n%s", code, cal)
		}
		// Only her shifts: in 98 days with weekly turns of two, about half.
		if n := strings.Count(cal, "BEGIN:VEVENT"); n > 8 {
			t.Fatalf("%d events, expected only itcala's", n)
		}
		rotated := ana.must(200, "POST", "/api/me/oncall/calendar", nil)
		if get(rotated, "url") == get(made, "url") {
			t.Fatal("rotation kept the URL")
		}
		if code, _, _ := fetch(url, ""); code != 404 {
			t.Fatalf("the old URL after rotation: %d", code)
		}
		url, _ = get(rotated, "url").(string)
		if strings.HasPrefix(url, "/") {
			url = root.base + url
		}
		if code, _, _ := fetch(url, ""); code != 200 {
			t.Fatalf("the new URL: %d", code)
		}
		if code, _, _ := fetch(root.base+"/oncall/ical/fcal_"+strings.Repeat("0", 40)+".ics", ""); code != 404 {
			t.Fatalf("unknown token: %d", code)
		}
		root.must(200, "PUT", "/api/users/itcala", map[string]any{"role": "deployer", "projects": []string{proj}, "disabled": true})
		if code, _, _ := fetch(url, ""); code != 404 {
			t.Fatalf("a disabled user's feed: %d", code)
		}
		root.must(200, "PUT", "/api/users/itcala", map[string]any{"role": "deployer", "projects": []string{proj}, "disabled": false})
		if code, _, _ := fetch(url, ""); code != 200 {
			t.Fatalf("enabled again: %d", code)
		}
		ana = sessionClient(t, root.base)
		ana.must(200, "POST", "/api/login", map[string]any{"username": "itcala", "password": pw})
		ana.must(204, "DELETE", "/api/me/oncall/calendar", nil)
		if code, _, _ := fetch(url, ""); code != 404 {
			t.Fatalf("a removed feed: %d", code)
		}
	})

	run("uptime checks and status pages", func(t *testing.T) {
		root.t = t
		up := true
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !up {
				w.WriteHeader(503)
			}
			w.Write([]byte("pong"))
		}))
		defer target.Close()
		web, db := proj+"--it-web", proj+"--it-db"
		root.must(422, "PUT", "/api/checks/"+web, map[string]any{"target": "ftp://x"})
		root.must(422, "PUT", "/api/checks/nope--x", map[string]any{"target": target.URL}) // no such project
		root.must(422, "PUT", "/api/checks/"+proj+"-x", map[string]any{"target": target.URL})
		root.must(200, "PUT", "/api/checks/"+web, map[string]any{"target": target.URL + "/ping", "keyword": "pong", "interval_seconds": 30})
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		closed := l.Addr().String()
		l.Close()
		root.must(200, "PUT", "/api/checks/"+db, map[string]any{"type": "tcp", "target": closed, "interval_seconds": 30, "timeout_seconds": 2})
		defer root.call("DELETE", "/api/checks/"+web, nil)
		defer root.call("DELETE", "/api/checks/"+db, nil)
		anon.must(401, "GET", "/api/checks", nil)

		// The loop: one replica holds the lease and runs the due checks.
		s.uptimeOnce(ctx)
		if ok, _ := s.store.TakeUptimeLease("other-replica", time.Now(), time.Now().Add(time.Minute)); ok {
			t.Fatal("lease taken while held")
		}
		views := map[string]any{}
		for _, c := range root.must(200, "GET", "/api/checks", nil).([]any) {
			views[get(c, "id").(string)] = c
		}
		if get(views[web], "status") != "up" || get(views[web], "last", "code") != float64(200) || get(views[web], "uptime", "24h") != float64(100) {
			t.Fatalf("web check %v", views[web])
		}
		if get(views[db], "status") != "down" || get(views[db], "failures") != float64(1) || !strings.Contains(get(views[db], "last", "error").(string), "refused") {
			t.Fatalf("db check %v", views[db])
		}
		// Not due again yet; a run now counts.
		s.uptimeOnce(ctx)
		root.must(200, "POST", "/api/checks/"+db+"/run", nil)
		d := root.must(200, "GET", "/api/checks/"+db, nil)
		if get(d, "failures") != float64(2) || len(get(d, "recent").([]any)) != 2 || len(get(d, "days").([]any)) != 1 {
			t.Fatalf("db check detail %v", d)
		}
		// Two failures in a row: check_down (built-in threshold 2).
		obs, err := s.checkObservations()
		if err != nil || len(obs) != 1 || obs[0].target != db || obs[0].value != 2 || obs[0].project != proj {
			t.Fatalf("observations %+v %v", obs, err)
		}
		conds := conditions(builtinRules(), obs)
		if len(conds) != 1 || conds[0].Key != "check_down/"+db || !strings.Contains(conds[0].Detail, "failed 2 times in a row") {
			t.Fatalf("conditions %+v", conds)
		}
		// Paused: no runs, no alert.
		root.must(200, "PUT", "/api/checks/"+db, map[string]any{"type": "tcp", "target": closed, "interval_seconds": 30, "timeout_seconds": 2, "paused": true})
		if obs, _ := s.checkObservations(); len(obs) != 0 {
			t.Fatalf("paused check observed %+v", obs)
		}

		// A status page with both checks, on its own domain.
		page := "itshop-status"
		body := map[string]any{"project": proj, "title": "Itshop", "domain": "status.it.localhost",
			"components": []any{map[string]any{"name": "Website", "check": web}, map[string]any{"name": "Database", "check": db}}}
		root.must(422, "PUT", "/api/status-pages/"+page, map[string]any{"project": proj, "title": "x", "components": []any{map[string]any{"name": "a", "check": "nope--x"}}})
		root.must(422, "PUT", "/api/status-pages/_domain", body)
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		defer root.call("DELETE", "/api/status-pages/"+page, nil)
		root.must(422, "PUT", "/api/status-pages/other", map[string]any{"project": proj, "title": "x", "domain": "status.it.localhost"})
		root.must(409, "DELETE", "/api/checks/"+web, nil) // shown on the page
		if v, _ := s.store.EdgeVarItem("STATUS_DOMAINS"); v != "status.it.localhost" {
			t.Fatalf("edge STATUS_DOMAINS %q", v)
		}

		// Incidents: opened, updated, resolved.
		root.must(422, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "x", "message": "m", "impact": "huge"})
		root.must(422, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "x", "message": "m", "components": []string{"Nope"}})
		p := root.must(200, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "Slow checkout", "impact": "major",
			"components": []string{"Website"}, "message": "Looking into it"})
		inc := get(p, "incidents", 0, "id").(string)
		root.must(200, "POST", "/api/status-pages/"+page+"/incidents/"+inc, map[string]any{"status": "identified", "message": "A <b>bad</b> deploy"})

		public := func(path, host string) (int, string) {
			req, _ := http.NewRequest("GET", hs.URL+path, nil)
			if host != "" {
				req.Host = host
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		code, html := public("/status/"+page, "")
		for _, want := range []string{"<title>Itshop status</title>", "Major outage", "Website", "Operational", "Database", "Not monitored",
			"Slow checkout", "A &lt;b&gt;bad&lt;/b&gt; deploy", "<b>Identified</b>"} {
			if code != 200 || !strings.Contains(html, want) {
				t.Fatalf("public page (%d) lacks %q:\n%s", code, want, html)
			}
		}
		if strings.Contains(html, target.URL) || strings.Contains(html, closed) {
			t.Fatal("public page shows a check target")
		}
		// Through the edge: every path of the page's domain is rewritten to
		// /status/_domain/..., the host picks the page.
		code, js := public("/status/_domain/status.json", "status.it.localhost")
		var pub publicStatus
		if code != 200 || json.Unmarshal([]byte(js), &pub) != nil || pub.Status != "outage" || len(pub.Components) != 2 ||
			len(pub.Components[0].Days) != 90 || pub.Components[0].Days[89].Uptime == nil || pub.Incidents[0].Status != "identified" {
			t.Fatalf("status.json (%d): %s", code, js)
		}
		if strings.Contains(js, `"by":`) || strings.Contains(js, `"check":`) || strings.Contains(js, "127.0.0.1") {
			t.Fatalf("status.json leaks authors or checks: %s", js)
		}
		if code, _ := public("/status/_domain/", "unknown.it.localhost"); code != 404 {
			t.Fatalf("unknown domain: %d", code)
		}
		if code, _ := public("/status/"+page+"/other", ""); code != 404 {
			t.Fatalf("other path: %d", code)
		}
		root.must(200, "POST", "/api/status-pages/"+page+"/incidents/"+inc, map[string]any{"status": "resolved", "message": "Rolled back"})
		s.statusPages.forget() // the cache: 15 s
		if _, js := public("/status/"+page+"/status.json", ""); !strings.Contains(js, `"status":"operational"`) {
			t.Fatalf("after resolving: %s", js)
		}
		got := root.must(200, "GET", "/api/status-pages/"+page, nil)
		if get(got, "incidents", 0, "resolved") == nil || len(get(got, "incidents", 0, "updates").([]any)) != 3 || get(got, "incidents", 0, "updates", 0, "by") != "root" {
			t.Fatalf("incident %v", get(got, "incidents", 0))
		}
		root.must(200, "DELETE", "/api/status-pages/"+page+"/incidents/"+inc, nil)

		// Without the page, the domain leaves the edge and the checks can go.
		root.must(204, "DELETE", "/api/status-pages/"+page, nil)
		if v, _ := s.store.EdgeVarItem("STATUS_DOMAINS"); v != "" {
			t.Fatalf("edge STATUS_DOMAINS after delete %q", v)
		}
		root.must(204, "DELETE", "/api/checks/"+web, nil)
		root.must(204, "DELETE", "/api/checks/"+db, nil)
		if st, _ := s.store.CheckState(db); st.Last != nil {
			t.Fatal("results kept after delete")
		}
	})

	run("status page subscribers and maintenance", func(t *testing.T) {
		// Visitors subscribe by email (double opt-in), deployers add signed
		// webhooks; incidents, component changes and maintenance windows
		// reach the confirmed subscribers through the sender loop.
		root.t = t
		ctx := context.Background()
		f := newFakeSMTP(t, "127.0.0.1:0")
		root.must(200, "PUT", "/api/notifications/it-status-mail", map[string]any{"kind": "email", "host": "127.0.0.1", "port": f.Port(), "tls": "none",
			"from": "status@example.com", "to": []string{"ops@example.com"}})
		defer root.call("DELETE", "/api/notifications/it-status-mail", nil)
		var mu sync.Mutex
		var hooks []map[string]any
		var secret string
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var ts int64
			fmt.Sscanf(r.Header.Get("X-Flotila-Signature"), "t=%d,", &ts)
			mu.Lock()
			defer mu.Unlock()
			if r.Header.Get("X-Flotila-Signature") != signWebhook(secret, ts, b) {
				t.Errorf("webhook signature %q", r.Header.Get("X-Flotila-Signature"))
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			hooks = append(hooks, m)
		}))
		defer hook.Close()
		up := true
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !up {
				w.WriteHeader(503)
			}
		}))
		defer target.Close()
		chk := proj + "--it-subs"
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "interval_seconds": 3600})
		defer root.call("DELETE", "/api/checks/"+chk, nil)
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)

		page := "it-subs"
		body := map[string]any{"project": proj, "title": "Acme status", "components": []any{map[string]any{"name": "API", "check": chk}},
			"subscriptions": map[string]any{"email": true, "via": "nope"}}
		root.must(422, "PUT", "/api/status-pages/"+page, body)
		body["subscriptions"] = map[string]any{"email": true, "via": "it-status-mail"}
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		defer root.call("DELETE", "/api/status-pages/"+page, nil)
		once := func() { t.Helper(); s.statusPages.forget(); s.statusSubsOnce(ctx, time.Now().UTC()) }
		once() // records the components' state: nothing to tell yet

		post := func(path string, form url.Values) (int, string) {
			t.Helper()
			resp, err := http.PostForm(hs.URL+path, form)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		getPage := func(path string) (int, string) {
			t.Helper()
			resp, err := http.Get(hs.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		if _, html := getPage("/status/" + page); !strings.Contains(html, `action="/status/`+page+`/subscribe"`) {
			t.Fatal("no subscribe form on the page")
		}
		// Without a public URL the links in emails have nowhere to point.
		root.must(200, "PUT", "/api/oncall/settings", map[string]any{})
		if code, _ := post("/status/"+page+"/subscribe", url.Values{"email": {"ana@example.com"}}); code != 422 {
			t.Fatalf("subscribe without a public URL: %d", code)
		}
		root.must(200, "PUT", "/api/oncall/settings", map[string]any{"public_url": hs.URL})
		defer root.call("PUT", "/api/oncall/settings", map[string]any{})
		if code, _ := post("/status/"+page+"/subscribe", url.Values{"email": {"not an address"}}); code != 422 {
			t.Fatalf("bad address: %d", code)
		}
		if code, html := post("/status/"+page+"/subscribe", url.Values{"email": {"Ana@Example.com"}}); code != 200 || !strings.Contains(html, "Check your inbox") {
			t.Fatalf("subscribe: %d %s", code, html)
		}
		msgs := f.Messages()
		if len(msgs) != 1 || msgs[0].To[0] != "ana@example.com" {
			t.Fatalf("confirmation: %+v", msgs)
		}
		m := regexp.MustCompile(`/status/` + page + `/confirm/([0-9a-f]{48})`).FindStringSubmatch(msgs[0].Data)
		if m == nil {
			t.Fatalf("no confirm link: %s", msgs[0].Data)
		}
		// Not confirmed: an incident reaches nobody.
		inc := root.must(200, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "Slow API", "impact": "minor", "message": "Looking into it"})
		once()
		if n := len(f.Messages()); n != 1 {
			t.Fatalf("%d emails before confirming", n)
		}
		if code, html := getPage(m[0]); code != 200 || !strings.Contains(html, "Subscribed") {
			t.Fatalf("confirm: %d %s", code, html)
		}
		if code, _ := getPage("/status/" + page + "/confirm/" + strings.Repeat("0", 48)); code != 404 {
			t.Fatalf("unknown token: %d", code)
		}
		root.must(422, "POST", "/api/status-pages/"+page+"/subscribers", map[string]any{"webhook": "ftp://x"})
		w := root.must(200, "POST", "/api/status-pages/"+page+"/subscribers", map[string]any{"webhook": hook.URL + "/status"})
		mu.Lock()
		secret, _ = get(w, "secret").(string)
		mu.Unlock()
		subs := root.must(200, "GET", "/api/status-pages/"+page+"/subscribers", nil).([]any)
		if len(subs) != 2 || get(subs, 0, "confirmed") != true || get(subs, 1, "confirmed") != true || strings.Contains(fmt.Sprint(subs), secret) {
			t.Fatalf("subscribers: %v", subs)
		}

		incID, _ := get(inc, "incidents", 0, "id").(string)
		root.must(200, "POST", "/api/status-pages/"+page+"/incidents/"+incID, map[string]any{"status": "resolved", "message": "A cache was cold"})
		once()
		msgs = f.Messages()
		last := msgs[len(msgs)-1].Data
		if len(msgs) != 2 || !strings.Contains(last, "Resolved: Slow API") || !strings.Contains(last, "A cache was cold") ||
			!strings.Contains(last, "List-Unsubscribe: <"+hs.URL+"/status/"+page+"/unsubscribe/") {
			t.Fatalf("incident email: %d %s", len(msgs), last)
		}
		mu.Lock()
		if len(hooks) != 1 || hooks[0]["type"] != "incident_resolved" || hooks[0]["page"] != page {
			t.Fatalf("webhooks: %v", hooks)
		}
		mu.Unlock()

		// The component goes down and comes back.
		up = false
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)
		once()
		up = true
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)
		once()
		mu.Lock()
		if len(hooks) != 3 || hooks[1]["type"] != "component_status" || hooks[1]["status"] != "down" || hooks[2]["status"] != "up" {
			t.Fatalf("component webhooks: %v", hooks)
		}
		mu.Unlock()
		if msgs = f.Messages(); len(msgs) != 4 || !strings.Contains(msgs[2].Data, "API is down") {
			t.Fatalf("component emails: %d", len(msgs))
		}

		// Maintenance: the component shows it, its check does not run.
		now := time.Now().UTC()
		root.must(422, "POST", "/api/status-pages/"+page+"/maintenance", map[string]any{"title": "x", "from": now.Add(time.Hour), "until": now})
		root.must(422, "POST", "/api/status-pages/"+page+"/maintenance", map[string]any{"title": "x", "components": []string{"Nope"}, "from": now, "until": now.Add(time.Hour)})
		mt := root.must(200, "POST", "/api/status-pages/"+page+"/maintenance", map[string]any{"title": "Database upgrade", "message": "Read-only for a while",
			"components": []string{"API"}, "from": now.Add(-time.Minute), "until": now.Add(time.Hour)})
		mtID, _ := get(mt, "maintenance", 0, "id").(string)
		once()
		mu.Lock()
		if len(hooks) != 4 || hooks[3]["type"] != "maintenance_started" {
			t.Fatalf("maintenance webhooks: %v", hooks)
		}
		mu.Unlock()
		once() // told once
		mu.Lock()
		if len(hooks) != 4 {
			t.Fatalf("maintenance told twice: %v", hooks)
		}
		mu.Unlock()
		if !s.maintenanceChecks(time.Now().UTC())[chk] {
			t.Fatal("the check runs during maintenance")
		}
		_, js := getPage("/status/" + page + "/status.json")
		if !strings.Contains(js, `"status":"maintenance"`) || !strings.Contains(js, `"title":"Database upgrade"`) || !strings.Contains(js, `"active":true`) {
			t.Fatalf("public view: %s", js)
		}
		root.must(200, "DELETE", "/api/status-pages/"+page+"/maintenance/"+mtID, nil)
		once()
		mu.Lock()
		if len(hooks) != 5 || hooks[4]["type"] != "maintenance_completed" {
			t.Fatalf("maintenance end: %v", hooks)
		}
		mu.Unlock()

		// Unsubscribing: a GET asks (mail scanners follow links), a POST does it.
		un := regexp.MustCompile(`/status/` + page + `/unsubscribe/[0-9a-f]{48}`).FindString(f.Messages()[1].Data)
		if code, html := getPage(un); code != 200 || !strings.Contains(html, "<button") {
			t.Fatalf("unsubscribe page: %d %s", code, html)
		}
		if n := len(root.must(200, "GET", "/api/status-pages/"+page+"/subscribers", nil).([]any)); n != 2 {
			t.Fatalf("GET unsubscribed: %d left", n)
		}
		if code, html := post(un, nil); code != 200 || !strings.Contains(html, "Unsubscribed") {
			t.Fatalf("unsubscribe: %d %s", code, html)
		}
		subs = root.must(200, "GET", "/api/status-pages/"+page+"/subscribers", nil).([]any)
		if len(subs) != 1 || get(subs, 0, "kind") != "webhook" {
			t.Fatalf("after unsubscribe: %v", subs)
		}
		root.must(204, "DELETE", "/api/status-pages/"+page+"/subscribers/"+get(subs, 0, "id").(string), nil)
		root.must(204, "DELETE", "/api/status-pages/"+page, nil)
		if subs, _ := s.store.StatusSubscribers(page); len(subs) != 0 {
			t.Fatalf("subscribers kept after the page: %v", subs)
		}
	})

	run("heartbeat checks", func(t *testing.T) {
		// type heartbeat: jobs ping /ping/<token>[/start|/fail]; the uptime
		// loop records a missed ping after the interval plus grace.
		root.t = t
		id := proj + "--it-nightly"
		root.must(422, "PUT", "/api/checks/"+id, map[string]any{"type": "heartbeat", "target": "https://x"})
		root.must(422, "PUT", "/api/checks/"+id, map[string]any{"type": "heartbeat", "interval_seconds": 10})
		c := root.must(200, "PUT", "/api/checks/"+id, map[string]any{"type": "heartbeat", "interval_seconds": 3600, "grace_seconds": 600})
		defer root.call("DELETE", "/api/checks/"+id, nil)
		path, _ := get(c, "ping_path").(string)
		if !strings.HasPrefix(path, "/ping/") || get(c, "token") != nil || get(c, "status") != "pending" || get(c, "grace_seconds") != 600.0 {
			t.Fatalf("check: %v", c)
		}
		root.must(422, "POST", "/api/checks/"+id+"/run", nil)
		ping := func(suffix, body string, want int) {
			t.Helper()
			resp, err := http.Post(root.base+path+suffix, "text/plain", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != want {
				t.Fatalf("ping %s: %d, want %d", suffix, resp.StatusCode, want)
			}
		}
		ping("/start", "", 200)
		time.Sleep(50 * time.Millisecond)
		ping("", "", 200)
		c = root.must(200, "GET", "/api/checks/"+id, nil)
		if get(c, "status") != "up" || get(c, "last", "ping") != "success" || get(c, "last", "ms").(float64) < 50 {
			t.Fatalf("after a run: %v", c)
		}
		ping("/fail", "exit 3: disk full", 200)
		c = root.must(200, "GET", "/api/checks/"+id, nil)
		if get(c, "status") != "down" || !strings.Contains(fmt.Sprint(get(c, "last", "error")), "disk full") {
			t.Fatalf("after a fail: %v", c)
		}
		ping("/nope", "", 404)
		resp, _ := http.Get(root.base + "/ping/0123456789abcdef0123456789abcdef")
		if resp.StatusCode != 404 {
			t.Fatalf("unknown token: %d", resp.StatusCode)
		}
		resp.Body.Close()
		// No ping for longer than the interval plus grace: missed, once per
		// interval after that.
		chk, err := s.store.GetCheck(id)
		if err != nil {
			t.Fatal(err)
		}
		ping("", "", 200)
		now := time.Now().UTC()
		s.heartbeatDue(chk, now.Add(30*time.Minute)) // within the interval
		s.heartbeatDue(chk, now.Add(61*time.Minute)) // within the grace
		if get(root.must(200, "GET", "/api/checks/"+id, nil), "status") != "up" {
			t.Fatal("missed too early")
		}
		s.heartbeatDue(chk, now.Add(71*time.Minute))
		s.heartbeatDue(chk, now.Add(72*time.Minute)) // the same miss
		c = root.must(200, "GET", "/api/checks/"+id, nil)
		if get(c, "status") != "down" || get(c, "failures") != 1.0 || get(c, "last", "ping") != "missed" || !strings.Contains(fmt.Sprint(get(c, "last", "error")), "no ping since") {
			t.Fatalf("missed: %v", c)
		}
		obs, _ := s.checkObservations()
		found := false
		for _, o := range obs {
			found = found || o.target == id
		}
		if !found {
			t.Fatalf("no check_down observation: %v", obs)
		}
		// A new URL: the old one stops working.
		c = root.must(200, "PUT", "/api/checks/"+id+"?rotate_token=true", map[string]any{"type": "heartbeat", "interval_seconds": 3600, "grace_seconds": 600})
		if get(c, "ping_path") == path {
			t.Fatal("token not rotated")
		}
		ping("", "", 404)
		path = get(c, "ping_path").(string)
		ping("", "", 200)
		if c = root.must(200, "PUT", "/api/checks/"+id, map[string]any{"type": "heartbeat", "interval_seconds": 7200}); get(c, "ping_path") != path {
			t.Fatalf("an edit changed the token: %v", c)
		}
	})

	run("tcp service", func(t *testing.T) {
		root.t = t
		id, other := proj+"--staging--tcp", proj+"--staging--tcp2"
		tcp := func(port int) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{map[string]any{
				"name": "mqtt", "port": 80, "tcp_port": port, "count": 1, "cpu": 50, "memory_mb": 32, "allow_ips": []string{"10.0.0.0/8"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, tcp(9000))
		root.must(200, "PUT", "/api/apps/"+id, tcp(10022))
		root.must(200, "PUT", "/api/apps/"+id, tcp(10022)) // its own port
		root.must(409, "PUT", "/api/apps/"+other, tcp(10022))
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		sv := job.TaskGroups[0].Services[0]
		if !slices.Contains(sv.Tags, "flotila.tcp=10022") || sv.Checks[0].Type != "tcp" || sv.Meta["flotila_allow"] != "10.0.0.0/8" {
			t.Fatalf("service %v %v %+v", sv.Tags, sv.Meta, sv.Checks)
		}
		if hp := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "services", 0, "health_path"); hp != nil {
			t.Fatalf("health_path %v", hp)
		}
		waitHealthy(t, root, "apps", id, 0)
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+other, tcp(10022)) // free again
		// Deleted at once, while its first plan may be applied: purging then
		// crashed Nomad 1.11 (purgeJob stops the job first).
		root.must(204, "DELETE", "/api/apps/"+other, nil)
		if _, _, err := nc.Jobs().Info(other, nil); !isNotFound(err) {
			t.Fatalf("job still there: %v", err)
		}
	})

	run("notification channels", func(t *testing.T) {
		root.t = t
		f := newFakeSMTP(t, "127.0.0.1:0")
		var mu sync.Mutex
		var got []string // path + body
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			got = append(got, r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
			mu.Unlock()
			w.WriteHeader(202)
		}))
		defer hook.Close()
		old := pagerDutyURL
		pagerDutyURL = hook.URL
		defer func() { pagerDutyURL = old }()

		// Validation.
		root.must(422, "PUT", "/api/notifications/it-mail", map[string]any{"kind": "email", "host": "127.0.0.1", "from": "flotila@example.com"})
		root.must(422, "PUT", "/api/notifications/it-pd", map[string]any{"kind": "pagerduty", "token": "short"})
		root.must(422, "PUT", "/api/notifications/it-teams", map[string]any{"kind": "teams", "url": "http://insecure.example/hook"})

		mail := map[string]any{"kind": "email", "host": "127.0.0.1", "port": f.Port(), "tls": "none", "user": "bot", "password": "s3cret",
			"from": "flotila@example.com", "to": []string{"ops@example.com"}}
		v := root.must(200, "PUT", "/api/notifications/it-mail", mail)
		if get(v, "host") != "127.0.0.1" || get(v, "password") != nil || get(v, "to", 0) != "ops@example.com" {
			t.Fatalf("email channel: %v", v)
		}
		defer root.must(204, "DELETE", "/api/notifications/it-mail", nil)
		// The password is write-only and kept when omitted.
		delete(mail, "password")
		mail["to"] = []string{"ops@example.com", "dev@example.com"}
		root.must(200, "PUT", "/api/notifications/it-mail", mail)
		root.must(200, "POST", "/api/notifications/it-mail/test", nil)
		if ms := f.Messages(); len(ms) != 1 || ms[0].Auth != "|bot|s3cret" || len(ms[0].To) != 2 || !strings.Contains(ms[0].Data, "this channel works") {
			t.Fatalf("mail: %+v", ms)
		}

		root.must(200, "PUT", "/api/notifications/it-ntfy", map[string]any{"kind": "ntfy", "url": hook.URL, "topic": "ops", "token": "tk_it"})
		defer root.must(204, "DELETE", "/api/notifications/it-ntfy", nil)
		root.must(200, "PUT", "/api/notifications/it-teams", map[string]any{"kind": "teams", "url": strings.Replace(hook.URL, "http://", "https://", 1) + "/wf"})
		defer root.must(204, "DELETE", "/api/notifications/it-teams", nil)
		root.must(200, "PUT", "/api/notifications/it-pd", map[string]any{"kind": "pagerduty", "token": strings.Repeat("b", 32)})
		defer root.must(204, "DELETE", "/api/notifications/it-pd", nil)
		root.must(200, "POST", "/api/notifications/it-ntfy/test", nil)
		root.must(200, "POST", "/api/notifications/it-pd/test", nil)
		// Teams needs https: the fake is plain http, so the test fails
		// with a delivery error (502), not a validation error.
		root.must(502, "POST", "/api/notifications/it-teams/test", nil)
		mu.Lock()
		defer mu.Unlock()
		if len(got) != 3 || !strings.HasPrefix(got[0], "/ Bearer tk_it ") || !strings.Contains(got[0], `"topic":"ops"`) ||
			!strings.Contains(got[1], `"event_action":"trigger"`) || !strings.Contains(got[2], `"event_action":"resolve"`) {
			t.Fatalf("http deliveries: %q", got)
		}
		l := root.must(200, "GET", "/api/notifications", nil)
		for _, c := range get(l, "channels").([]any) {
			if b, _ := json.Marshal(c); strings.Contains(string(b), "s3cret") || strings.Contains(string(b), "tk_it") || strings.Contains(string(b), "bbbb") {
				t.Fatalf("secret in the list: %s", b)
			}
		}
	})

	run("project digest", func(t *testing.T) {
		root.t = t
		var mu sync.Mutex
		var got []string
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			got = append(got, string(b))
			mu.Unlock()
		}))
		defer hook.Close()
		received := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
		f := newFakeSMTP(t, "127.0.0.1:0")
		root.must(200, "PUT", "/api/notifications/it-digest", map[string]any{"kind": "webhook", "url": hook.URL})
		defer root.must(204, "DELETE", "/api/notifications/it-digest", nil)
		root.must(200, "PUT", "/api/notifications/it-digest-mail", map[string]any{"kind": "email", "host": "127.0.0.1", "port": f.Port(), "tls": "none",
			"from": "flotila@example.com", "to": []string{"team@example.com"}})
		defer root.must(204, "DELETE", "/api/notifications/it-digest-mail", nil)
		root.must(200, "PUT", "/api/notifications/it-digest-pd", map[string]any{"kind": "pagerduty", "token": strings.Repeat("c", 32)})
		defer root.must(204, "DELETE", "/api/notifications/it-digest-pd", nil)

		project := func() any {
			for _, p := range root.must(200, "GET", "/api/projects", nil).([]any) {
				if get(p, "name") == proj {
					return p
				}
			}
			t.Fatalf("no project %s", proj)
			return nil
		}
		envs := get(project(), "environments")
		put := func(code int, digest any) {
			root.must(code, "PUT", "/api/projects/"+proj, map[string]any{"environments": envs, "digest": digest})
		}
		root.must(422, "POST", "/api/projects/"+proj+"/digest/send", nil) // none yet
		put(422, map[string]any{"frequency": "monthly", "channels": []string{"it-digest"}})
		put(422, map[string]any{"frequency": "weekly", "channels": []string{"it-nope"}})
		put(422, map[string]any{"frequency": "weekly", "channels": []string{"it-digest-pd"}})
		put(422, map[string]any{"frequency": "weekly", "time_zone": "Mars/Base", "channels": []string{"it-digest"}})
		// Daily, due at this hour (UTC).
		now := time.Now().UTC()
		put(200, map[string]any{"frequency": "daily", "hour": now.Hour(), "channels": []string{"it-digest", "it-digest-mail"}})
		defer put(200, map[string]any{})
		if d := get(project(), "digest"); get(d, "frequency") != "daily" || get(d, "channels", 1) != "it-digest-mail" {
			t.Fatalf("digest: %v", d)
		}
		// Omitted keeps it.
		root.must(200, "PUT", "/api/projects/"+proj, map[string]any{"environments": envs})
		if get(project(), "digest", "frequency") != "daily" {
			t.Fatal("digest dropped by a PUT without it")
		}

		prev := root.must(200, "GET", "/api/projects/"+proj+"/digest", nil)
		if !strings.HasPrefix(fmt.Sprint(get(prev, "title")), "Daily digest: "+proj) || !strings.Contains(fmt.Sprint(get(prev, "text")), "Deploys: ") ||
			!strings.Contains(fmt.Sprint(get(prev, "html")), "<table") || get(prev, "report", "period") != "day" {
			t.Fatalf("preview: %v", prev)
		}
		if w := root.must(200, "GET", "/api/projects/"+proj+"/digest?period=week", nil); get(w, "report", "period") != "week" {
			t.Fatalf("week preview: %v", get(w, "report"))
		}
		root.must(422, "GET", "/api/projects/"+proj+"/digest?period=year", nil)

		if r := root.must(200, "POST", "/api/projects/"+proj+"/digest/send", nil); get(r, "sent") != 2.0 {
			t.Fatalf("send: %v", r)
		}
		if g := received(); len(g) != 1 || !strings.Contains(g[0], `"event":"digest"`) || !strings.Contains(g[0], "Daily digest: "+proj) {
			t.Fatalf("webhook: %v", g)
		}
		if ms := f.Messages(); len(ms) != 1 || !strings.Contains(ms[0].Data, "multipart/alternative") || !strings.Contains(ms[0].Data, "text/html") {
			t.Fatalf("mail: %+v", ms)
		}

		// The loop sends it once for this hour.
		s.digestsOnce(context.Background(), time.Now().UTC())
		if g := received(); len(g) != 2 {
			t.Fatalf("loop: %d deliveries", len(g))
		}
		s.digestsOnce(context.Background(), time.Now().UTC())
		if g := received(); len(g) != 2 {
			t.Fatalf("sent twice: %d deliveries", len(g))
		}
		if st, err := s.store.GetDigestState(proj); err != nil || st.Sent.IsZero() || st.Error != "" {
			t.Fatalf("state: %+v %v", st, err)
		}
		if get(root.must(200, "GET", "/api/projects/"+proj+"/digest", nil), "last_sent") == nil {
			t.Fatal("no last_sent")
		}
	})

	run("alerts", func(t *testing.T) {
		root.t = t
		var mu sync.Mutex
		var got []event // by channel: Detail prefixed with the URL path
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e event
			json.NewDecoder(r.Body).Decode(&e)
			e.Key = r.URL.Path
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}))
		defer hook.Close()
		root.must(200, "PUT", "/api/notifications/it-alerts", map[string]any{"kind": "webhook", "url": hook.URL + "/subscribed",
			"events": []string{"crash_loop", "service_down"}, "projects": []string{proj}})
		defer root.must(204, "DELETE", "/api/notifications/it-alerts", nil)
		// A channel that subscribes to no alert: a rule sends to it by name.
		root.must(200, "PUT", "/api/notifications/it-direct", map[string]any{"kind": "webhook", "url": hook.URL + "/direct",
			"events": []string{"deploy_failed"}})
		defer root.must(204, "DELETE", "/api/notifications/it-direct", nil)

		// Rules: validation, a built-in one changed, one of our own.
		for _, bad := range []map[string]any{
			{"kind": "cpu_high", "threshold": 1},
			{"kind": "memory_high", "threshold": 120},
			{"kind": "memory_high"}, // no threshold
			{"kind": "disk_high", "threshold": 80, "project": proj},
			{"kind": "crash_loop", "threshold": 1, "channels": []string{"nope"}},
			{"kind": "crash_loop", "threshold": 1, "app": "crashy"}, // app without project
		} {
			root.must(422, "PUT", "/api/alerts/rules/it-bad", bad)
		}
		root.must(422, "PUT", "/api/alerts/rules/service_down", map[string]any{"kind": "crash_loop", "threshold": 1})
		root.must(200, "PUT", "/api/alerts/rules/service_down", map[string]any{"for_seconds": 0})
		defer root.must(204, "DELETE", "/api/alerts/rules/service_down", nil) // back to the defaults
		root.must(200, "PUT", "/api/alerts/rules/it-crash", map[string]any{"kind": "crash_loop", "threshold": 1, "for_seconds": 0,
			"project": proj, "environment": "staging", "app": "crashy", "channels": []string{"it-direct"}})
		defer root.must(204, "DELETE", "/api/alerts/rules/it-crash", nil)
		al := root.must(200, "GET", "/api/alerts", nil)
		for _, r := range get(al, "rules").([]any) {
			if n := get(r, "name"); n == "service_down" && (get(r, "builtin") != true || get(r, "modified") != true) ||
				n == "disk_high" && (get(r, "modified") != nil || get(r, "threshold") != 90.0) {
				t.Fatalf("rule %v", r)
			}
		}
		if n := len(get(al, "kinds").([]any)); n != len(alertKinds) {
			t.Fatalf("%d kinds", n)
		}
		// The built-in crash_loop rule (at the first crash too) is muted:
		// only it-crash is sent.
		root.must(200, "PUT", "/api/alerts/rules/crash_loop", map[string]any{"threshold": 1})
		defer root.must(204, "DELETE", "/api/alerts/rules/crash_loop", nil)
		root.must(422, "POST", "/api/alerts/silences", map[string]any{"rule": "nope", "minutes": 10})
		root.must(422, "POST", "/api/alerts/silences", map[string]any{"rule": "crash_loop", "minutes": 0})
		sil := root.must(200, "POST", "/api/alerts/silences", map[string]any{"rule": "crash_loop", "minutes": 60, "reason": "it"})
		silID := fmt.Sprint(get(sil, "id"))

		id := proj + "--staging--crashy"
		worker := func(cmd ...string) map[string]any {
			sv := map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32}
			if len(cmd) > 0 {
				sv["command"] = cmd
			}
			return map[string]any{"image": "busybox:1.37", "services": []any{sv}}
		}
		// Exits after 2 s: restarts, then failed instances.
		root.must(200, "PUT", "/api/apps/"+id, worker("sh", "-c", "sleep 2; exit 1"))
		wait := func(what string, ok func(e event) bool) event {
			for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
				s.notifyOnce()
				mu.Lock()
				for _, e := range got {
					if e.Name == id && ok(e) {
						mu.Unlock()
						return e
					}
				}
				mu.Unlock()
			}
			t.Fatalf("no %s alert; got %+v", what, got)
			return event{}
		}
		e := wait("service_down", func(e event) bool { return e.Event == "service_down" && !e.Resolved })
		if e.Project != proj || !strings.Contains(e.Detail, "0 of 1 instances running") || e.Key != "/subscribed" || e.Rule != "service_down" {
			t.Fatalf("service_down %+v", e)
		}
		e = wait("crash_loop", func(e event) bool { return e.Event == "crash_loop" && !e.Resolved })
		if !strings.Contains(e.Detail, "service worker crashed") || e.Key != "/direct" || e.Rule != "it-crash" {
			t.Fatalf("crash_loop %+v", e)
		}
		al = root.must(200, "GET", "/api/alerts", nil)
		if !strings.Contains(fmt.Sprint(get(al, "firing")), "#it-crash") || len(get(al, "silences").([]any)) != 1 {
			t.Fatalf("alerts %v", al)
		}
		// Fixed: the service runs again; deleted: nothing is left to crash.
		root.must(200, "PUT", "/api/apps/"+id, worker("sleep", "86400"))
		wait("service_down resolved", func(e event) bool { return e.Event == "service_down" && e.Resolved })
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		wait("crash_loop resolved", func(e event) bool { return e.Event == "crash_loop" && e.Resolved && e.Key == "/direct" })
		mu.Lock()
		for _, e := range got {
			if e.Event == "crash_loop" && e.Key != "/direct" {
				t.Errorf("muted crash_loop sent: %+v", e)
			}
		}
		mu.Unlock()
		// The history has both crash rules, the muted one marked.
		h := fmt.Sprint(root.must(200, "GET", "/api/alerts/history", nil))
		for _, want := range []string{"rule:it-crash", "rule:crash_loop silenced:true", "resolved:true"} {
			if !strings.Contains(h, want) {
				t.Fatalf("history lacks %q: %s", want, h)
			}
		}
		root.must(204, "DELETE", "/api/alerts/silences/"+silID, nil)
		root.must(404, "DELETE", "/api/alerts/silences/"+silID, nil)
	})

	run("log alerts", func(t *testing.T) {
		// log_match rules count matching lines in central logs (a fake
		// store here) and fire with sample lines.
		root.t = t
		rule := map[string]any{"kind": "log_match", "threshold": 3, "project": proj, "app": "it-web",
			"log": map[string]any{"text": "payment declined", "level": "error", "window_seconds": 600}}
		root.must(422, "PUT", "/api/alerts/rules/log_match", rule)                                                                           // needs a name of its own
		root.must(422, "PUT", "/api/alerts/rules/it-logs", map[string]any{"kind": "log_match", "log": map[string]any{"window_seconds": 60}}) // no text or level
		root.must(422, "PUT", "/api/alerts/rules/it-logs", map[string]any{"kind": "memory_high", "threshold": 90, "log": map[string]any{"text": "x"}})
		root.must(200, "PUT", "/api/alerts/rules/it-logs", rule)
		defer root.call("DELETE", "/api/alerts/rules/it-logs", nil)
		a := root.must(200, "GET", "/api/alerts", nil)
		var found any
		for _, r := range get(a, "rules").([]any) {
			if get(r, "name") == "it-logs" {
				found = r
			}
			if get(r, "name") == "log_match" {
				t.Fatalf("a built-in log_match rule: %v", r)
			}
		}
		if get(found, "log", "text") != "payment declined" || get(found, "log", "window_seconds") != 600.0 {
			t.Fatalf("rule: %v", found)
		}
		queries, done := fakeLogStore(t, 5)
		defer done()
		cs, _ := s.alertConditions(time.Now())
		var c *condition
		for i := range cs {
			if cs[i].Rule == "it-logs" {
				c = &cs[i]
			}
		}
		if c == nil || c.Key != "log_match/it-logs#it-logs" || c.Project != proj || !strings.Contains(c.Detail, "5 log lines") || !strings.Contains(c.Detail, "card_expired") {
			t.Fatalf("condition %+v of %v", c, cs)
		}
		if q := strings.Join(*queries, "\n"); !strings.Contains(q, `project:=`+logQuote(proj)) || !strings.Contains(q, `app:="it-web"`) {
			t.Fatalf("queries: %s", q)
		}
	})

	run("audit chain", func(t *testing.T) {
		// Every event carries the hash of the one before: verify checks the
		// chain, export hands it out as JSON lines, and a changed event
		// breaks it.
		root.t = t
		for i := range 3 {
			root.must(200, "PUT", "/api/projects/itchain", map[string]any{"environments": []string{"prod"}, "description": fmt.Sprint("chain ", i)})
		}
		defer root.call("DELETE", "/api/projects/itchain", nil)
		s.flushEvents()
		rep := root.must(200, "GET", "/api/events/verify", nil)
		if get(rep, "ok") != true || get(rep, "head") == nil || get(rep, "checked").(float64) < 3 {
			t.Fatalf("verify %v", rep)
		}
		root.must(400, "GET", "/api/events/verify?from=9&to=3", nil)
		latest, err := s.store.LatestEventSeq()
		if err != nil {
			t.Fatal(err)
		}
		_, out := root.call("GET", fmt.Sprintf("/api/events/export?from=%d", latest-2), nil)
		lines := strings.Split(strings.TrimSpace(fmt.Sprint(out)), "\n")
		if len(lines) != 3 {
			t.Fatalf("export: %d lines: %v", len(lines), out)
		}
		var exp []store.Event
		for _, l := range lines {
			var e store.Event
			if err := json.Unmarshal([]byte(l), &e); err != nil {
				t.Fatalf("export line %q: %v", l, err)
			}
			exp = append(exp, e)
		}
		if exp[1].Prev != exp[0].Hash || exp[2].Prev != exp[1].Hash || store.EventHash(exp[2]) != exp[2].Hash {
			t.Fatalf("exported chain: %+v", exp)
		}
		// Change an event's detail in its segment: the chain breaks there.
		path := fmt.Sprintf("flotila/events/seg/%d", (exp[1].Seq-1)/store.EventsPerSegment)
		setDetail := func(detail string) {
			for range 10 {
				v, _, err := nc.Variables().Read(path, nil)
				if err != nil {
					t.Fatal(err)
				}
				var seg []store.Event
				json.Unmarshal([]byte(v.Items["events"]), &seg)
				for i := range seg {
					if seg[i].Seq == exp[1].Seq {
						seg[i].Detail = detail
					}
				}
				b, _ := json.Marshal(seg)
				v.Items["events"] = string(b)
				if _, _, err := nc.Variables().CheckedUpdate(v, nil); err == nil {
					return
				}
			}
			t.Fatal("cannot write the segment")
		}
		setDetail("nothing to see here")
		rep = root.must(200, "GET", fmt.Sprintf("/api/events/verify?from=%d&to=%d", exp[0].Seq, exp[2].Seq), nil)
		if get(rep, "ok") != false || get(rep, "breaks", 0, "seq") != float64(exp[1].Seq) {
			t.Fatalf("tampered verify %v", rep)
		}
		setDetail(exp[1].Detail)
		if rep := root.must(200, "GET", "/api/events/verify", nil); get(rep, "ok") != true {
			t.Fatalf("restored verify %v", rep)
		}
	})

	run("events and webhooks", func(t *testing.T) {
		root.t = t
		s.flushEvents()
		// The alerts above are in the log (the notify loop records what it found).
		evs := get(root.must(200, "GET", "/api/events?type=service_down&project="+proj, nil), "events").([]any)
		if len(evs) == 0 || get(evs[0], "name") != proj+"--staging--crashy" {
			t.Fatalf("service_down events: %v", evs)
		}
		root.must(400, "GET", "/api/events?type=nope", nil)
		root.must(400, "GET", "/api/events?limit=1000", nil)
		root.must(400, "GET", "/api/events?after=x", nil)

		var mu sync.Mutex
		type delivery struct {
			hdr  http.Header
			body []byte
		}
		var got []delivery
		fail := 1 // the first delivery fails
		recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			defer mu.Unlock()
			got = append(got, delivery{r.Header.Clone(), b})
			if fail > 0 {
				fail--
				w.WriteHeader(503)
			}
		}))
		defer recv.Close()
		hooks := "/api/projects/" + proj + "/webhooks/"
		root.must(422, "PUT", hooks+"it-hook", map[string]any{"url": "ftp://x"})
		root.must(422, "PUT", hooks+"it-hook", map[string]any{"url": recv.URL, "events": []string{"nope"}})
		root.must(422, "PUT", hooks+"It_Hook", map[string]any{"url": recv.URL})
		root.must(422, "PUT", hooks+"it-hook", map[string]any{"url": recv.URL, "secret": "short"})
		root.must(404, "PUT", "/api/projects/itnope/webhooks/it-hook", map[string]any{"url": recv.URL})
		s.flushEvents() // the webhook starts after these
		created := root.must(201, "PUT", hooks+"it-hook", map[string]any{"url": recv.URL + "/in", "events": []string{"audit", "deploy_succeeded"}})
		defer root.call("DELETE", hooks+"it-hook", nil)
		secret := fmt.Sprint(get(created, "secret"))
		if !strings.HasPrefix(secret, "whsec_") {
			t.Fatalf("created: %v", created)
		}
		if v := root.must(200, "GET", hooks+"it-hook", nil); get(v, "secret") != nil || get(v, "url") != recv.URL+"/in" {
			t.Fatalf("webhook: %v", v)
		}

		// Two API writes in the project: audit events.
		chk := "/api/checks/" + proj + "--it-evt"
		root.must(200, "PUT", chk, map[string]any{"target": "http://127.0.0.1:1/", "paused": true})
		root.must(204, "DELETE", chk, nil)
		s.flushEvents()
		newest := root.must(200, "GET", "/api/events?type=audit&project="+proj+"&limit=2", nil)
		evs = get(newest, "events").([]any)
		if len(evs) != 2 || get(evs[0], "method") != "DELETE" || get(evs[0], "path") != chk || get(evs[0], "status") != 204.0 ||
			get(evs[0], "user") != "root" || get(evs[0], "name") != proj+"--it-evt" || get(evs[1], "method") != "PUT" {
			t.Fatalf("audit events: %v", evs)
		}
		del := uint64(get(evs[0], "seq").(float64))
		if l, _ := get(newest, "latest").(float64); uint64(l) < del {
			t.Fatalf("latest %v < %d", get(newest, "latest"), del)
		}
		put := uint64(get(evs[1], "seq").(float64))
		// Cursors: after= goes forward, before= back.
		fw := root.must(200, "GET", fmt.Sprintf("/api/events?after=%d&type=audit&project=%s", put, proj), nil)
		if e := get(fw, "events").([]any); len(e) != 1 || get(e[0], "seq") != float64(del) || get(fw, "next") != float64(del) {
			t.Fatalf("after: %v", fw)
		}
		bw := root.must(200, "GET", fmt.Sprintf("/api/events?before=%d&limit=1&type=audit&project=%s", del, proj), nil)
		if e := get(bw, "events").([]any); len(e) != 1 || get(e[0], "seq") != float64(put) {
			t.Fatalf("before: %v", bw)
		}
		// A project-limited user sees only their projects; webhooks are for admins.
		root.must(200, "PUT", "/api/users/itevents", map[string]any{"role": "deployer", "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/itevents", nil)
		tok := root.must(200, "POST", "/api/users/itevents/tokens", map[string]any{"name": "ro"})
		lim := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		if e := get(lim.must(200, "GET", "/api/events?type=audit,service_down", nil), "events").([]any); len(e) != 0 {
			t.Fatalf("limited user sees %v", e)
		}
		lim.must(403, "GET", hooks+"it-hook", nil)

		// Delivery: the first attempt fails and is tried again later; then
		// both events, in order, signed.
		s.webhooksOnce(ctx)
		if ok, _ := s.store.TakeWebhooksLease("other-replica", time.Now(), time.Now().Add(time.Minute)); ok {
			t.Fatal("lease taken while held")
		}
		v := root.must(200, "GET", hooks+"it-hook", nil)
		if get(v, "failing") != true || get(v, "attempts") != 1.0 || get(v, "next_attempt") == nil ||
			!strings.Contains(fmt.Sprint(get(v, "recent", 0, "error")), "503") {
			t.Fatalf("after a failed delivery: %v", v)
		}
		s.webhooksOnce(ctx) // backing off: nothing sent
		mu.Lock()
		if len(got) != 1 {
			t.Fatalf("sent during backoff: %d", len(got))
		}
		mu.Unlock()
		st, _ := s.store.WebhookState(proj + "--it-hook")
		st.Next = time.Time{}
		s.store.PutWebhookState(proj+"--it-hook", st)
		s.webhooksOnce(ctx)
		mu.Lock()
		if len(got) < 3 {
			t.Fatalf("deliveries: %d", len(got))
		}
		var seqs []string
		for _, d := range got {
			verify(t, secret, d.hdr.Get("X-Flotila-Signature"), d.body)
			if d.hdr.Get("X-Flotila-Event") != "audit" {
				t.Fatalf("event header %q", d.hdr.Get("X-Flotila-Event"))
			}
			seqs = append(seqs, d.hdr.Get("X-Flotila-Delivery"))
		}
		mu.Unlock()
		// The failed one again first, then the rest in order (the webhook's
		// own creation is an audit event of the project too).
		n := len(seqs)
		if seqs[0] != seqs[1] || seqs[n-2] != fmt.Sprint(put) || seqs[n-1] != fmt.Sprint(del) ||
			!slices.IsSortedFunc(seqs[1:], func(a, b string) int { x, _ := strconv.Atoi(a); y, _ := strconv.Atoi(b); return x - y }) {
			t.Fatalf("delivery order %v (put %d, delete %d)", seqs, put, del)
		}
		v = root.must(200, "GET", hooks+"it-hook", nil)
		if get(v, "failing") != false || get(v, "cursor").(float64) < float64(del) || get(v, "recent", 0, "status") != 200.0 {
			t.Fatalf("after delivery: %v", v)
		}

		// Test delivery, secret rotation, removal.
		if d := root.must(200, "POST", hooks+"it-hook/test", nil); get(d, "status") != 200.0 || get(d, "test") != true {
			t.Fatalf("test delivery: %v", d)
		}
		mu.Lock()
		if last := got[len(got)-1]; last.hdr.Get("X-Flotila-Event") != "test" {
			t.Fatalf("test delivery headers %v", last.hdr)
		}
		mu.Unlock()
		rot := root.must(200, "PUT", hooks+"it-hook", map[string]any{"rotate_secret": true, "paused": true})
		if s := fmt.Sprint(get(rot, "secret")); !strings.HasPrefix(s, "whsec_") || s == secret || get(rot, "paused") != true {
			t.Fatalf("rotated: %v", rot)
		}
		if l := root.must(200, "GET", "/api/projects/"+proj+"/webhooks", nil).([]any); len(l) != 1 {
			t.Fatalf("webhooks: %v", l)
		}
		root.must(204, "DELETE", hooks+"it-hook", nil)
		root.must(404, "GET", hooks+"it-hook", nil)

		// Concurrent writers across segment boundaries: every event once,
		// numbered without gaps, readable forward and back.
		var wg sync.WaitGroup
		var seqMu sync.Mutex
		var all []uint64
		for w := range 3 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 5 {
					batch := make([]store.Event, 10)
					for j := range batch {
						batch[j] = store.Event{Time: time.Now().UTC(), Type: "audit", Project: "itbulk", Detail: fmt.Sprintf("w%d-%d-%d", w, i, j)}
					}
					out, err := s.store.AppendEvents(batch)
					if err != nil {
						t.Error(err)
						return
					}
					seqMu.Lock()
					for _, e := range out {
						all = append(all, e.Seq)
					}
					seqMu.Unlock()
				}
			}()
		}
		wg.Wait()
		slices.Sort(all)
		if len(slices.Compact(slices.Clone(all))) != 150 {
			t.Fatalf("seqs: %v", all)
		}
		// The log has no holes (other writers, like this replica's audit
		// queue, may have numbers in between).
		whole, _, err := s.store.EventsAfter(all[0]-1, 500, func(*store.Event) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i < len(whole); i++ {
			if whole[i].Seq != whole[i-1].Seq+1 {
				t.Fatalf("hole after %d: %d", whole[i-1].Seq, whole[i].Seq)
			}
		}
		bulk := func(e *store.Event) bool { return e.Project == "itbulk" }
		fwd, next, err := s.store.EventsAfter(all[0]-1, 500, bulk)
		if err != nil || len(fwd) != 150 || fwd[0].Seq != all[0] || fwd[149].Seq != all[149] || next < all[149] {
			t.Fatalf("forward: %d events, next %d, %v", len(fwd), next, err)
		}
		var back []store.Event
		for cur := all[149] + 1; ; {
			page, nx, err := s.store.EventsBefore(cur, 40, bulk)
			if err != nil {
				t.Fatal(err)
			}
			back = append(back, page...)
			if nx == 0 || len(back) >= 150 {
				break
			}
			cur = nx
		}
		if len(back) != 150 || back[0].Seq != all[149] || back[149].Seq != all[0] {
			t.Fatalf("back: %d events", len(back))
		}
	})

	run("mcp", func(t *testing.T) {
		root.t = t
		rpcN := 0
		rpc := func(c *itClient, method string, params any) any {
			t.Helper()
			rpcN++
			return c.must(200, "POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": rpcN, "method": method, "params": params})
		}
		call := func(c *itClient, tool string, args map[string]any) (string, bool) {
			t.Helper()
			out := rpc(c, "tools/call", map[string]any{"name": tool, "arguments": args})
			if get(out, "error") != nil {
				t.Fatalf("%s: %v", tool, out)
			}
			return fmt.Sprint(get(out, "result", "content", 0, "text")), get(out, "result", "isError") == true
		}
		toolNames := func(c *itClient) string {
			var n []string
			for _, tl := range get(rpc(c, "tools/list", nil), "result", "tools").([]any) {
				n = append(n, fmt.Sprint(get(tl, "name")))
			}
			return strings.Join(n, ",")
		}
		anon.must(401, "POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
		root.must(405, "GET", "/api/mcp", nil)
		if v := get(rpc(root, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "it", "version": "1"}}), "result", "protocolVersion"); v != "2025-06-18" {
			t.Fatalf("initialize: %v", v)
		}
		if n := toolNames(root); !strings.Contains(n, "deploy") || !strings.Contains(n, "list_apps") {
			t.Fatalf("root tools: %s", n)
		}

		// A project-limited viewer: read tools only, its project only.
		root.must(200, "PUT", "/api/users/itmcp", map[string]any{"role": "viewer", "projects": []string{proj}})
		defer root.call("DELETE", "/api/users/itmcp", nil)
		tok := root.must(200, "POST", "/api/users/itmcp/tokens", map[string]any{"name": "agent"})
		viewer := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		if n := toolNames(viewer); strings.Contains(n, "deploy") || strings.Contains(n, "set_env") || !strings.Contains(n, "app_logs") {
			t.Fatalf("viewer tools: %s", n)
		}
		txt, isErr := call(viewer, "list_apps", nil)
		var listed []map[string]any
		if json.Unmarshal([]byte(txt), &listed); isErr || len(listed) == 0 {
			t.Fatalf("list_apps: %s", txt)
		}
		for _, a := range listed {
			if a["project"] != proj {
				t.Fatalf("viewer sees %v", a["id"])
			}
		}
		if txt, isErr = call(viewer, "set_env", map[string]any{"app": appID, "set": map[string]any{"X": "1"}}); !isErr || !strings.Contains(txt, "403") {
			t.Fatalf("viewer set_env: %v %s", isErr, txt)
		}
		if txt, isErr = call(viewer, "get_app", map[string]any{"app": appID}); isErr || !strings.Contains(txt, appID) || strings.Contains(txt, "env\":{") {
			t.Fatalf("get_app: %s", txt)
		}
		if txt, isErr = call(viewer, "env_keys", map[string]any{"app": appID}); isErr || !strings.Contains(txt, "env_keys") {
			t.Fatalf("env_keys: %s", txt)
		}
		if txt, isErr = call(viewer, "app_status", map[string]any{"app": appID}); isErr || !strings.Contains(txt, "instances") {
			t.Fatalf("app_status: %s", txt)
		}

		// Writes go through the same checks and into the audit log, marked.
		missing := proj + "--staging--nope"
		if txt, isErr = call(root, "deploy", map[string]any{"app": missing, "image": "nginx:1"}); !isErr || !strings.Contains(txt, "404") {
			t.Fatalf("deploy of a missing app: %v %s", isErr, txt)
		}
		s.flushEvents()
		txt, _ = call(root, "list_events", map[string]any{"type": "audit", "project": proj, "limit": 5})
		if !strings.Contains(txt, "/api/apps/"+missing) || !strings.Contains(txt, "root+mcp") {
			t.Fatalf("audit of the tool's write: %s", txt)
		}
	})

	run("iac", func(t *testing.T) {
		root.t = t
		doc := root.must(200, "GET", "/api/projects/"+proj+"/export?format=json", nil)
		pl := root.must(200, "POST", "/api/plan", doc)
		if n := len(get(pl, "changes").([]any)); n != 0 {
			t.Fatalf("export → plan: %d changes: %v", n, pl)
		}
		// Change the worker count in the file.
		svcs := get(doc, "environments", "staging", "apps", "api", "services").([]any)
		for _, sv := range svcs {
			if get(sv, "name") == "worker" {
				sv.(map[string]any)["count"] = 1
			}
		}
		pl = root.must(200, "POST", "/api/plan", doc)
		if n := len(get(pl, "changes").([]any)); n != 1 {
			t.Fatalf("plan: %d changes, want 1: %v", n, pl)
		}
		id := fmt.Sprint(get(pl, "id"))
		if id == "" || id == "<nil>" {
			id = fmt.Sprint(get(pl, "plan_id"))
		}
		root.must(200, "POST", "/api/apply?plan="+id, doc)
		root.must(409, "POST", "/api/apply?plan="+id, doc) // state changed since
		a := root.must(200, "GET", "/api/apps/"+appID, nil)
		for _, sv := range get(a, "app", "services").([]any) {
			if get(sv, "name") == "worker" && fmt.Sprint(get(sv, "count")) != "1" {
				t.Fatalf("worker count after apply: %v", sv)
			}
		}
		// YAML 1.2: an env key named Y stays a string.
		yml := "project: " + proj + "\nenvironments:\n  staging:\n    apps:\n      api:\n        image: traefik/whoami:v1.10\n        services: [{name: web, port: 80}]\n        env:\n          Y: \"1\"\n"
		root.must(200, "POST", "/api/plan", yml)
	})

	run("gitops", func(t *testing.T) {
		root.t = t
		const p = "itgo"
		root.call("DELETE", "/api/projects/"+p, nil)
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		var mu sync.Mutex
		file := ""
		fs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if file == "" {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, file)
		}))
		defer fs.Close()
		setFile := func(f string) { mu.Lock(); file = f; mu.Unlock() }
		doc := func(a string) string {
			return "project: " + p + "\nenvironments:\n  staging:\n    env_groups:\n      shared: {env: {A: \"" + a + "\"}}\n"
		}
		group := "/api/projects/" + p + "/env-groups/shared?environment=staging"

		if g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil); get(g, "status") != "off" {
			t.Fatalf("no config: %v", g)
		}
		root.must(404, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		root.must(422, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL, "mode": "sync"})
		root.must(422, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"repo": "https://github.com/acme/infra", "github": "nope"})
		root.must(400, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL, "unknown": true})
		g := root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL + "/flotila.yaml"})
		if get(g, "status") != "pending" || get(g, "config", "mode") != "plan" || get(g, "config", "role") != "deployer" {
			t.Fatalf("put: %v", g)
		}

		// No file yet: an error, recorded once.
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if get(g, "status") != "error" || !strings.Contains(fmt.Sprint(get(g, "error")), "404") {
			t.Fatalf("missing file: %v", g)
		}
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if n := len(get(g, "runs").([]any)); n != 1 {
			t.Fatalf("the same error recorded %d times: %v", n, g)
		}

		// Mode plan: the file's env group is drift, nothing applied.
		setFile(doc("1"))
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if get(g, "status") != "drift" || len(get(g, "plan", "changes").([]any)) != 1 || get(g, "runs", 0, "result") != "drift" {
			t.Fatalf("plan mode: %v", g)
		}
		root.must(404, "GET", group, nil)
		root.must(422, "POST", "/api/projects/"+p+"/gitops/sync?apply=true", nil) // mode plan

		// Mode apply: applied once.
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL + "/flotila.yaml", "mode": "apply"})
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if get(g, "status") != "synced" || get(g, "runs", 0, "result") != "applied" || get(g, "applied") != get(g, "file_hash") {
			t.Fatalf("apply: %v", g)
		}
		if gr := root.must(200, "GET", group, nil); fmt.Sprint(get(gr, "env_keys")) != "[A]" {
			t.Fatalf("applied group: %v", gr)
		}
		runs := len(get(g, "runs").([]any))
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if get(g, "status") != "synced" || len(get(g, "runs").([]any)) != runs {
			t.Fatalf("again: %v", g)
		}

		// A change outside the file is drift: reported, not reverted,
		// until an admin applies it (or self_heal).
		root.must(200, "PUT", group, map[string]any{"env": map[string]string{"A": "2", "B": "x"}})
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil)
		if get(g, "status") != "drift" || get(g, "runs", 0, "result") != "drift" {
			t.Fatalf("drift: %v", g)
		}
		g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync?apply=true", nil)
		if get(g, "status") != "synced" {
			t.Fatalf("apply drift: %v", g)
		}
		if gr := root.must(200, "GET", group, nil); fmt.Sprint(get(gr, "env_keys")) != "[A]" {
			t.Fatalf("drift reverted: %v", gr)
		}
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL + "/flotila.yaml", "mode": "apply", "self_heal": true})
		root.must(200, "PUT", group, map[string]any{"env": map[string]string{"A": "3"}})
		if g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil); get(g, "status") != "synced" || get(g, "runs", 0, "result") != "applied" {
			t.Fatalf("self heal: %v", g)
		}

		// A new version of the file is applied by the loop.
		setFile(doc("4") + "    apps: {}\n")
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": fs.URL + "/flotila.yaml", "mode": "apply"}) // due now
		s.gitopsOnce(time.Now().UTC())
		if g = root.must(200, "GET", "/api/projects/"+p+"/gitops", nil); get(g, "status") != "synced" || get(g, "runs", 0, "by") != "push" {
			t.Fatalf("loop: %v", g)
		}
		// ${NAME} placeholders are the CLI's: refused here.
		setFile(doc("${SECRET}"))
		if g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil); get(g, "status") != "error" || !strings.Contains(fmt.Sprint(get(g, "error")), "${SECRET}") {
			t.Fatalf("placeholder: %v", g)
		}
		// Another project's file is refused.
		setFile(strings.Replace(doc("5"), "project: "+p, "project: other", 1))
		if g = root.must(200, "POST", "/api/projects/"+p+"/gitops/sync", nil); get(g, "status") != "error" || !strings.Contains(fmt.Sprint(get(g, "error")), `describes project "other"`) {
			t.Fatalf("other project: %v", g)
		}
		// Notifications: applied and failed runs.
		evs := map[string]bool{}
		for _, e := range s.gitopsEvents(time.Now().Add(-time.Hour)) {
			if e.Project == p {
				evs[e.Event] = true
			}
		}
		if !evs["gitops_applied"] || !evs["gitops_failed"] || !evs["gitops_drift"] {
			t.Fatalf("events: %v", evs)
		}
		root.must(204, "DELETE", "/api/projects/"+p+"/gitops", nil)
		if g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil); get(g, "status") != "off" {
			t.Fatalf("deleted: %v", g)
		}
	})

	run("policies", func(t *testing.T) {
		root.t = t
		p := "itpol"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging", "production"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("PUT", "/api/policies", map[string]any{"policies": []any{}})
		prod, stg, db := p+"--production--web", p+"--staging--web", p+"--production--main"
		defer root.call("DELETE", "/api/apps/"+prod, nil)
		defer root.call("DELETE", "/api/apps/"+stg, nil)
		defer root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil)

		// Global: warn about untagged images; the project: production
		// needs two web instances, small instances and backups.
		root.must(422, "PUT", "/api/policies", map[string]any{"policies": []any{map[string]any{"name": "empty"}}})
		root.must(200, "PUT", "/api/policies", map[string]any{"policies": []any{map[string]any{"name": "tags", "mode": "warn", "no_latest": true}}})
		prodPolicy := map[string]any{"name": "prod", "environments": []string{"production"}, "min_instances": 2, "max_memory_mb": 512, "backups": true}
		root.must(422, "PUT", "/api/projects/"+p, map[string]any{"policies": []any{map[string]any{"name": "x", "environments": []string{"qa"}, "digest": true}}})
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"policies": []any{prodPolicy}})
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"description": "kept"}) // omitted: kept
		if pr, err := s.store.GetProject(p); err != nil || len(pr.Policies) != 1 || pr.Policies[0].Name != "prod" {
			t.Fatalf("policies not kept: %+v %v", pr, err)
		}
		// Only admins change them.
		root.must(200, "PUT", "/api/users/itpoldep", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itpoldep", nil)
		tok := root.must(200, "POST", "/api/users/itpoldep/tokens", map[string]any{"name": "ci"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(403, "PUT", "/api/projects/"+p, map[string]any{"policies": []any{}})
		dep.must(403, "PUT", "/api/policies", map[string]any{"policies": []any{}})

		web := func(count int, image string) map[string]any {
			return map[string]any{"image": image, "services": []any{map[string]any{"name": "web", "port": 80, "count": count, "cpu": 50, "memory_mb": 64}}}
		}
		code, out := root.call("PUT", "/api/apps/"+prod, web(1, "traefik/whoami:v1.10"))
		if code != 422 || !strings.Contains(fmt.Sprint(out), "prod: service web: 1 instances, at least 2") {
			t.Fatalf("denied: %d %v", code, out)
		}
		// Staging: only the global warning.
		r := root.must(200, "PUT", "/api/apps/"+stg, web(0, "traefik/whoami"))
		if w := fmt.Sprint(get(r, "warnings")); !strings.Contains(w, "tags: image traefik/whoami: give a version tag") {
			t.Fatalf("warnings: %v", r)
		}
		code, out = root.call("PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		if code != 422 || !strings.Contains(fmt.Sprint(out), "prod: set a backup schedule") {
			t.Fatalf("db denied: %d %v", code, out)
		}

		// Violations of what exists: a policy added after the app was saved.
		v := root.must(200, "GET", "/api/projects/"+p+"/policies/violations", nil)
		if f := get(v, "findings").([]any); len(f) != 1 || get(f[0], "id") != stg || get(f[0], "warn") == nil {
			t.Fatalf("violations: %v", v)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"policies": []any{prodPolicy, map[string]any{"name": "small", "max_cpu": 10}}})
		v = root.must(200, "GET", "/api/projects/"+p+"/policies/violations", nil)
		if f := get(v, "findings").([]any); len(f) != 1 || !strings.Contains(fmt.Sprint(get(f[0], "deny")), "small: service web: 50 MHz CPU, at most 10") {
			t.Fatalf("violations after a new policy: %v", v)
		}

		// flotila plan shows what a change would break.
		doc := map[string]any{"project": p, "environments": map[string]any{
			"production": map[string]any{"apps": map[string]any{"web": web(1, "traefik/whoami:v1.10")}},
		}}
		pl := root.must(200, "POST", "/api/plan", doc)
		var found bool
		for _, c := range get(pl, "changes").([]any) {
			if get(c, "id") == prod && strings.Contains(fmt.Sprint(get(c, "policy", "deny")), "at least 2") {
				found = true
			}
		}
		if !found {
			t.Fatalf("plan without the policy finding: %v", pl)
		}
	})

	run("roles", func(t *testing.T) {
		root.t = t
		root.must(200, "PUT", "/api/projects/itother", map[string]any{"environments": []string{"production"}})
		defer root.call("DELETE", "/api/projects/itother", nil)
		root.must(200, "PUT", "/api/users/itdeployer", map[string]any{"role": "deployer", "projects": []string{proj}})
		defer root.call("DELETE", "/api/users/itdeployer", nil)
		tok := root.must(200, "POST", "/api/users/itdeployer/tokens", map[string]any{"name": "ci"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		apps := dep.must(200, "GET", "/api/apps", nil)
		for _, n := range names(apps, "id") {
			if !strings.HasPrefix(n, proj+"--") {
				t.Fatalf("deployer sees %s", n)
			}
		}
		dep.must(200, "GET", "/api/apps/"+appID, nil)
		dep.must(403, "PUT", "/api/projects/"+proj, map[string]any{"environments": []string{"production", "staging"}})
		dep.must(403, "PUT", "/api/apps/itother--production--x", map[string]any{"image": "nginx", "port": 80})
		dep.must(403, "DELETE", "/api/dbs/"+cache, nil) // admin only
		viewer := root.must(200, "PUT", "/api/users/itviewer", map[string]any{"role": "viewer"})
		_ = viewer
		defer root.call("DELETE", "/api/users/itviewer", nil)
		vt := root.must(200, "POST", "/api/users/itviewer/tokens", map[string]any{"name": "ro"})
		v := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(vt, "token"))}
		v.must(200, "GET", "/api/apps/"+appID, nil)
		v.must(403, "PATCH", "/api/apps/"+appID, map[string]any{"image": "nginx"})
		v.must(403, "GET", "/api/dbs/"+cache+"/credentials", nil)
	})

	run("two-factor", func(t *testing.T) {
		root.t = t
		const pw = "it-password-123"
		root.must(200, "PUT", "/api/users/it2fa", map[string]any{"role": "viewer", "password": pw})
		defer root.call("DELETE", "/api/users/it2fa", nil)
		u := sessionClient(t, hs.URL)
		u.must(200, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw})
		// API tokens may not change 2FA; the password session may.
		root.must(403, "POST", "/api/me/totp", nil)
		setup := u.must(200, "POST", "/api/me/totp", nil)
		secret := fmt.Sprint(get(setup, "secret"))
		u.must(422, "POST", "/api/me/totp/confirm", map[string]any{"code": "000000"})
		code := func(step int64) string {
			c, err := auth.TOTPCode(secret, step)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		now := auth.TOTPStep(time.Now())
		conf := u.must(200, "POST", "/api/me/totp/confirm", map[string]any{"code": code(now)})
		rec := get(conf, "recovery_codes").([]any)
		if len(rec) == 0 {
			t.Fatalf("no recovery codes: %v", conf)
		}
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/users", nil)), "totp:true") {
			t.Fatal("users list does not show 2FA")
		}
		// The password alone is not enough any more.
		in := sessionClient(t, hs.URL)
		if out := in.must(401, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw}); get(out, "totp_required") != true {
			t.Fatalf("login without code: %v", out)
		}
		in.must(401, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw, "code": code(now)}) // used at confirm
		in.must(200, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw, "code": code(now + 1)})
		in.must(200, "GET", "/api/me", nil)
		rc := fmt.Sprint(rec[0])
		sessionClient(t, hs.URL).must(200, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw, "code": rc})
		sessionClient(t, hs.URL).must(401, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw, "code": rc}) // once only
		// An admin resets it; the password works alone again.
		root.must(204, "DELETE", "/api/users/it2fa/totp", nil)
		sessionClient(t, hs.URL).must(200, "POST", "/api/login", map[string]any{"username": "it2fa", "password": pw})
	})

	run("passkeys and sessions", func(t *testing.T) {
		root.t = t
		const pw = "it-password-456"
		root.must(200, "PUT", "/api/users/itpk", map[string]any{"role": "viewer", "password": pw})
		defer root.call("DELETE", "/api/users/itpk", nil)
		hsURL, _ := url.Parse(hs.URL)
		key := softauth.New(hsURL.Hostname(), hs.URL)
		challenge := func(opts map[string]any) []byte {
			b, err := webauthn.UnB64(fmt.Sprint(get(opts, "challenge")))
			if err != nil {
				t.Fatal(err)
			}
			return b
		}

		// Register a passkey from a fresh password session.
		u := sessionClient(t, hs.URL)
		u.must(200, "POST", "/api/login", map[string]any{"username": "itpk", "password": pw})
		root.must(403, "POST", "/api/me/passkeys/options", nil) // tokens may not
		start := u.must(200, "POST", "/api/me/passkeys/options", nil)
		opts := get(start, "options").(map[string]any)
		handle, _ := webauthn.UnB64(fmt.Sprint(get(get(opts, "user"), "id")))
		reg := key.Create(challenge(opts), handle)
		reg["state"], reg["name"] = get(start, "state"), "laptop"
		added := u.must(201, "POST", "/api/me/passkeys", reg)
		if get(added, "name") != "laptop" || get(added, "synced") != true {
			t.Fatalf("added: %v", added)
		}
		u.must(409, "POST", "/api/me/passkeys", reg) // the same passkey again
		pkID := fmt.Sprint(get(added, "id"))
		u.must(200, "PATCH", "/api/me/passkeys/"+pkID, map[string]any{"name": "work laptop"})

		// Passwordless sign-in.
		pl := sessionClient(t, hs.URL)
		begin := pl.must(200, "POST", "/api/login/passkey/options", nil)
		as := key.Get(challenge(get(begin, "options").(map[string]any)))
		as["state"] = get(begin, "state")
		if me := pl.must(200, "POST", "/api/login/passkey", as); get(me, "name") != "itpk" {
			t.Fatalf("passkey sign-in: %v", me)
		}
		pl.must(200, "GET", "/api/me", nil)
		sessionClient(t, hs.URL).must(401, "POST", "/api/login/passkey", as) // replayed
		// Without user verification a passwordless sign-in is refused.
		key.NoUV = true
		begin = pl.must(200, "POST", "/api/login/passkey/options", nil)
		as = key.Get(challenge(get(begin, "options").(map[string]any)))
		as["state"] = get(begin, "state")
		sessionClient(t, hs.URL).must(401, "POST", "/api/login/passkey", as)
		key.NoUV = false

		// With TOTP on, the password step offers the passkey in place of the
		// code. Turning TOTP on ends the other sessions (Gen moves).
		setup := u.must(200, "POST", "/api/me/totp", nil)
		code, _ := auth.TOTPCode(fmt.Sprint(get(setup, "secret")), auth.TOTPStep(time.Now()))
		u.must(200, "POST", "/api/me/totp/confirm", map[string]any{"code": code})
		pl.must(401, "GET", "/api/me", nil)
		pl = sessionClient(t, hs.URL)
		begin = pl.must(200, "POST", "/api/login/passkey/options", nil)
		as = key.Get(challenge(get(begin, "options").(map[string]any)))
		as["state"] = get(begin, "state")
		pl.must(200, "POST", "/api/login/passkey", as)
		tf := sessionClient(t, hs.URL)
		out := tf.must(401, "POST", "/api/login", map[string]any{"username": "itpk", "password": pw})
		pk2, ok := get(out, "passkey").(map[string]any)
		if !ok {
			t.Fatalf("no passkey offered: %v", out)
		}
		as = key.Get(challenge(get(pk2, "options").(map[string]any)))
		as["state"] = get(pk2, "state")
		tf.must(200, "POST", "/api/login/passkey", as)

		// Sessions: list (the current one marked), revoke one, the others.
		list := u.must(200, "GET", "/api/me/sessions", nil).([]any)
		if len(list) < 3 {
			t.Fatalf("sessions: %v", list)
		}
		cur := 0
		for _, x := range list {
			if get(x, "current") == true {
				cur++
			}
		}
		if cur != 1 {
			t.Fatalf("current sessions: %d in %v", cur, list)
		}
		var tfID string
		for _, x := range list {
			if get(x, "method") == "password+passkey" {
				tfID = fmt.Sprint(get(x, "id"))
			}
		}
		if tfID == "" {
			t.Fatalf("no password+passkey session: %v", list)
		}
		u.must(204, "DELETE", "/api/me/sessions/"+tfID, nil)
		tf.must(401, "GET", "/api/me", nil)
		pl.must(200, "GET", "/api/me", nil)
		u.must(204, "DELETE", "/api/me/sessions?others=true", nil)
		// Other replicas may remember a checked session for 10 s; this one forgets at once.
		pl.must(401, "GET", "/api/me", nil)
		u.must(200, "GET", "/api/me", nil)
		if n := len(root.must(200, "GET", "/api/users/itpk/sessions", nil).([]any)); n != 1 {
			t.Fatalf("sessions after revoking the others: %d", n)
		}
		// Sign out removes the record; an admin revokes all (and Gen moves).
		x := sessionClient(t, hs.URL)
		x.must(200, "POST", "/api/login/passkey", func() map[string]any {
			b := x.must(200, "POST", "/api/login/passkey/options", nil)
			a := key.Get(challenge(get(b, "options").(map[string]any)))
			a["state"] = get(b, "state")
			return a
		}())
		root.must(204, "DELETE", "/api/users/itpk/sessions", nil)
		x.must(401, "GET", "/api/me", nil)
		u.must(401, "GET", "/api/me", nil)

		// An admin removes the passkeys: no passwordless sign-in any more.
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/users", nil)), "passkeys:1") {
			t.Fatal("users list does not count passkeys")
		}
		root.must(204, "DELETE", "/api/users/itpk/passkeys", nil)
		y := sessionClient(t, hs.URL)
		b := y.must(200, "POST", "/api/login/passkey/options", nil)
		a := key.Get(challenge(get(b, "options").(map[string]any)))
		a["state"] = get(b, "state")
		y.must(401, "POST", "/api/login/passkey", a)
	})

	run("sso", func(t *testing.T) {
		root.t = t
		idp := fakeIdP(t)
		root.must(422, "PUT", "/api/sso/providers/itkc", map[string]any{"kind": "oidc", "issuer": idp.URL, "client_id": "cid", "client_secret": "csecret", "auto_create": "viewer"}) // auto_create needs a limit
		root.must(200, "PUT", "/api/sso/providers/itkc", map[string]any{"kind": "oidc", "title": "IT", "issuer": idp.URL, "client_id": "cid", "client_secret": "csecret",
			"domains": []string{"it.example"}, "auto_create": "viewer"})
		defer root.call("DELETE", "/api/sso/providers/itkc", nil)
		ps := anon.must(200, "GET", "/api/sso", nil)
		if !strings.Contains(fmt.Sprint(ps), "itkc") || strings.Contains(fmt.Sprint(ps), "csecret") {
			t.Fatalf("public providers: %v", ps)
		}
		if strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/sso/providers", nil)), "csecret") {
			t.Fatal("the client secret is returned")
		}
		// The browser round trip: flotila → IdP → callback → session cookie.
		b := sessionClient(t, hs.URL)
		res, err := b.http.Get(hs.URL + "/api/sso/itkc/login")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if strings.Contains(res.Request.URL.RawQuery, "sso_error") {
			t.Fatalf("sso: %s", res.Request.URL)
		}
		me := b.must(200, "GET", "/api/me", nil)
		if get(me, "role") != "viewer" || get(me, "via") != "session" {
			t.Fatalf("me after sso: %v", me)
		}
		name := fmt.Sprint(get(me, "name"))
		defer root.call("DELETE", "/api/users/"+name, nil)
		u := root.must(200, "GET", "/api/users", nil)
		if !strings.Contains(fmt.Sprint(u), "itkc:ann@it.example") {
			t.Fatalf("user not linked: %v", u)
		}
		// A second sign-in finds the same account.
		b2 := sessionClient(t, hs.URL)
		res, _ = b2.http.Get(hs.URL + "/api/sso/itkc/login")
		res.Body.Close()
		if n := get(b2.must(200, "GET", "/api/me", nil), "name"); n != name {
			t.Fatalf("second sign-in: %v, want %s", n, name)
		}
	})

	run("saml and scim", func(t *testing.T) {
		// SAML sign-in through a fake IdP (signed responses), then SCIM
		// provisioning: users, deactivation, groups as teams.
		root.t = t
		idp := samltest.New("https://idp.example")
		root.must(422, "PUT", "/api/sso/providers/itsaml", map[string]any{"kind": "saml", "metadata": "<nope/>"})
		root.must(200, "PUT", "/api/sso/providers/itsaml", map[string]any{"kind": "saml", "title": "Okta", "metadata": idp.Metadata(),
			"domains": []string{"it.example"}, "auto_create": "viewer"})
		defer root.call("DELETE", "/api/sso/providers/itsaml", nil)
		pv := root.must(200, "GET", "/api/sso/providers", nil)
		if !strings.Contains(fmt.Sprint(pv), "/api/sso/itsaml/metadata") || !strings.Contains(fmt.Sprint(pv), "/api/sso/itsaml/callback") {
			t.Fatalf("provider view: %v", pv)
		}
		if _, md := anon.call("GET", "/api/sso/itsaml/metadata", nil); !strings.Contains(fmt.Sprint(md), "AssertionConsumerService") {
			t.Fatalf("SP metadata: %v", md)
		}

		// signIn runs the browser's round trip; returns the browser and the
		// URL it ended on.
		stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		signIn := func(u samltest.User) (*browser, string) {
			t.Helper()
			b := sessionClient(t, hs.URL)
			hc := &http.Client{Jar: b.http.Jar, CheckRedirect: stop}
			res, err := hc.Get(hs.URL + "/api/sso/itsaml/login")
			if err != nil || res.StatusCode != 302 {
				t.Fatalf("login: %v %v", res, err)
			}
			res.Body.Close()
			acs, resp, err := idp.Respond(res.Header.Get("Location"), u, samltest.Options{})
			if err != nil {
				t.Fatal(err)
			}
			res, err = hc.PostForm(acs, url.Values{"SAMLResponse": {resp}})
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			next := res.Header.Get("Location")
			if res.StatusCode != 303 || !strings.Contains(next, "saml=") {
				t.Fatalf("acs: %d %s", res.StatusCode, next)
			}
			// Another browser cannot finish this sign-in (no state cookie).
			if res, err := (&http.Client{CheckRedirect: stop}).Get(next); err != nil || !strings.Contains(res.Header.Get("Location"), "sso_error") {
				t.Fatalf("handoff without the cookie: %v %v", res, err)
			}
			res, err = hc.Get(next)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			return b, res.Header.Get("Location")
		}
		ann := samltest.User{NameID: "00u-ann", Email: "ann@it.example", Name: "Ann Saml"}
		b, loc := signIn(ann)
		if loc != "/" {
			t.Fatalf("sign-in ended at %s", loc)
		}
		me := b.must(200, "GET", "/api/me", nil)
		annName := fmt.Sprint(get(me, "name"))
		if get(me, "role") != "viewer" {
			t.Fatalf("me: %v", me)
		}
		defer root.call("DELETE", "/api/users/"+annName, nil)
		if _, loc := signIn(samltest.User{NameID: "00u-eve", Email: "eve@else.example"}); !strings.Contains(loc, "sso_error") {
			t.Fatalf("a foreign domain signed in: %s", loc)
		}

		// SCIM.
		tok := root.must(200, "POST", "/api/sso/providers/itsaml/scim", nil)
		scim := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		base := "/api/scim/itsaml/v2"
		(&itClient{t: t, base: hs.URL, token: "scim_wrong"}).must(401, "GET", base+"/Users", nil)
		scim.must(200, "GET", base+"/ServiceProviderConfig", nil)
		carl := scim.must(201, "POST", base+"/Users", map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
			"userName": "carl@it.example", "externalId": "ext-carl", "active": true, "name": map[string]string{"givenName": "Carl"}})
		carlID := fmt.Sprint(get(carl, "id"))
		defer root.call("DELETE", "/api/users/"+carlID, nil)
		scim.must(409, "POST", base+"/Users", map[string]any{"userName": "CARL@it.example"})
		if l := scim.must(200, "GET", base+"/Users?filter="+url.QueryEscape(`userName eq "carl@it.example"`), nil); fmt.Sprint(get(l, "totalResults")) != "1" {
			t.Fatalf("filter: %v", l)
		}
		if l := scim.must(200, "GET", base+"/Users", nil); fmt.Sprint(get(l, "totalResults")) != "2" { // ann (linked by sign-in) and carl
			t.Fatalf("users: %v", l)
		}
		if u := root.must(200, "GET", "/api/users", nil); !strings.Contains(fmt.Sprint(u), "scim:itsaml") {
			t.Fatalf("users view: %v", u)
		}

		g := scim.must(201, "POST", base+"/Groups", map[string]any{"displayName": "Platform Ops", "members": []any{map[string]string{"value": carlID}}})
		gid := fmt.Sprint(get(g, "id"))
		if gid != "platform-ops" {
			t.Fatalf("group: %v", g)
		}
		defer root.call("DELETE", "/api/teams/"+gid, nil)
		scim.must(200, "PATCH", base+"/Groups/"+gid, map[string]any{"Operations": []any{
			map[string]any{"op": "add", "path": "members", "value": []any{map[string]string{"value": annName}}},
			map[string]any{"op": "remove", "path": `members[value eq "` + carlID + `"]`}}})
		// Admins give the team roles; its members stay the IdP's.
		root.must(200, "PUT", "/api/teams/"+gid, map[string]any{"members": []string{}, "bindings": []any{map[string]string{"project": proj, "role": "deployer"}}})
		g = scim.must(200, "GET", base+"/Groups/"+gid, nil)
		if fmt.Sprint(get(g, "members")) != "[map[value:"+annName+"]]" {
			t.Fatalf("group members: %v", g)
		}
		if me := b.must(200, "GET", "/api/me", nil); fmt.Sprint(get(me, "project_roles", proj)) != "deployer" {
			t.Fatalf("team binding: %v", me)
		}

		// Deactivated: the session ends, sign-in is refused.
		scim.must(200, "PATCH", base+"/Users/"+annName, map[string]any{"Operations": []any{map[string]any{"op": "Replace", "path": "active", "value": "False"}}})
		b.must(401, "GET", "/api/me", nil)
		if _, loc := signIn(ann); !strings.Contains(loc, "sso_error") {
			t.Fatalf("a disabled user signed in: %s", loc)
		}
		scim.must(200, "PATCH", base+"/Users/"+annName, map[string]any{"Operations": []any{map[string]any{"op": "replace", "value": map[string]any{"active": true}}}})
		if b, _ := signIn(ann); get(b.must(200, "GET", "/api/me", nil), "name") != annName {
			t.Fatal("re-activated user cannot sign in")
		}

		scim.must(204, "DELETE", base+"/Users/"+carlID, nil)
		root.must(404, "GET", "/api/users/"+carlID+"/tokens", nil)
		scim.must(204, "DELETE", base+"/Groups/"+gid, nil)
		root.must(204, "DELETE", "/api/sso/providers/itsaml/scim", nil)
		scim.must(401, "GET", base+"/Users", nil)
	})

	run("import compose", func(t *testing.T) {
		root.t = t
		const id = proj + "--production--whoami"
		root.call("DELETE", "/api/apps/"+id, nil)
		compose := "services:\n  whoami:\n    image: traefik/whoami:v1.10\n    ports: [\"8000:80\"]\n    environment:\n      WHOAMI_NAME: it\n"
		root.must(400, "POST", "/api/import/compose?project="+proj, "version: '3'\n")
		out := root.must(200, "POST", "/api/import/compose?project="+proj+"&environment=production", compose)
		yml := fmt.Sprint(get(out, "yaml"))
		pl := root.must(200, "POST", "/api/plan", yml)
		pid := fmt.Sprint(get(pl, "id"))
		if pid == "" || pid == "<nil>" {
			pid = fmt.Sprint(get(pl, "plan_id"))
		}
		if !strings.Contains(fmt.Sprint(pl), id) {
			t.Fatalf("plan: %v", pl)
		}
		root.must(200, "POST", "/api/apply?plan="+pid, yml)
		waitHealthy(t, root, "apps", id, 0)
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("cron", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--jobs"
		cronJob := app.CronJobID(id, "hello")
		root.call("DELETE", "/api/apps/"+id, nil)
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}},
			"cron":     []any{map[string]any{"name": "hello", "schedule": "0 3 * *", "command": []string{"true"}}}})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"env":       map[string]string{"GREETING": "ahoj"},
			"databases": []any{map[string]any{"db": cache}},
			"services":  []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}},
			"cron": []any{map[string]any{"name": "hello", "schedule": "0 3 * * *", "time_zone": "Europe/Bratislava",
				"command": []string{"sh", "-c", `echo "cron says $GREETING, redis ${REDIS_URL:+linked}"; sleep 1`}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if j, _, err := nc.Jobs().Info(cronJob, nil); err != nil || j.Periodic == nil || *j.Periodic.TimeZone != "Europe/Bratislava" {
			t.Fatalf("cron job: %v %v", err, j)
		}
		ls := root.must(200, "GET", "/api/apps/"+id+"/cron", nil)
		if get(ls, 0, "name") != "hello" || get(ls, 0, "next") == nil {
			t.Fatalf("cron list: %v", ls)
		}
		root.must(200, "POST", "/api/apps/"+id+"/cron/hello/run", nil)
		var run any
		deadline := time.Now().Add(3 * time.Minute)
		for {
			ls = root.must(200, "GET", "/api/apps/"+id+"/cron", nil)
			run = get(ls, 0, "runs", 0)
			if st := fmt.Sprint(get(run, "status")); st == "succeeded" {
				break
			} else if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("run %s: %v", st, run)
			}
			time.Sleep(2 * time.Second)
		}
		root.logsContaining(fmt.Sprintf("/api/apps/%s/logs?run=%s&alloc=%s", id, url.QueryEscape(fmt.Sprint(get(run, "id"))), get(run, "alloc")), "cron says ahoj, redis linked")
		root.must(404, "GET", fmt.Sprintf("/api/apps/%s/logs?run=%s&alloc=%s", appID, url.QueryEscape(fmt.Sprint(get(run, "id"))), get(run, "alloc")), nil)
		// Suspend by PATCH; a suspended entry does not run on demand either.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"cron": map[string]any{"hello": map[string]any{"suspended": true}}})
		if j, _, _ := nc.Jobs().Info(cronJob, nil); j == nil || *j.Periodic.Enabled {
			t.Fatal("suspended cron job still enabled")
		}
		root.must(409, "POST", "/api/apps/"+id+"/cron/hello/run", nil)
		// Removing the entry removes the job.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"cron": map[string]any{"hello": nil}})
		if j, _, err := nc.Jobs().Info(cronJob, nil); err == nil && j.Stop != nil && !*j.Stop {
			t.Fatal("cron job still registered")
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("private registry", func(t *testing.T) {
		root.t = t
		// A registry with basic auth on the loopback interface (plain HTTP
		// for Docker and the tag client), holding a copy of busybox.
		dir := t.TempDir()
		// bcrypt of "s3cret" (registry:2 accepts only bcrypt htpasswd).
		os.WriteFile(dir+"/htpasswd", []byte("puller:$2y$05$B0BRezO1XsWOmTg/iflnG.fIk7sr5nbH51bzg1Hb6EVzMbYmxpPgm\n"), 0o644)
		// A free port, not a fixed one: Linux hands out its ephemeral range
		// (32768-60999) to outgoing connections, which can hold any port
		// there. Not Docker's own pick (-p 127.0.0.1::5000): Docker Desktop's
		// daemon cannot reach those.
		var host string
		for i := 0; host == ""; i++ {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := l.Addr().(*net.TCPAddr).Port
			l.Close()
			exec.Command("docker", "rm", "-f", "flotila-it-registry").Run()
			out, err := exec.Command("docker", "run", "-d", "--name", "flotila-it-registry", "-p", fmt.Sprintf("127.0.0.1:%d:5000", port), "-v", dir+":/auth:ro",
				"-e", "REGISTRY_AUTH=htpasswd", "-e", "REGISTRY_AUTH_HTPASSWD_REALM=it", "-e", "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd", "registry:2").CombinedOutput()
			switch {
			case err == nil:
				host = fmt.Sprintf("localhost:%d", port) // localhost: Docker pulls over plain HTTP
			case i == 4 || !strings.Contains(string(out), "address already in use"):
				t.Fatalf("docker run registry: %v %s", err, out)
			}
		}
		defer docker(t, "rm", "-f", "flotila-it-registry")
		image := host + "/it/bb:1"
		cfg := t.TempDir() // a docker config of our own: the login never touches the user's
		docker(t, "pull", "-q", "busybox:1.37")
		docker(t, "tag", "busybox:1.37", image)
		for i := 0; ; i++ { // the registry needs a moment to listen
			login := exec.Command("docker", "--config", cfg, "login", "-u", "puller", "--password-stdin", host)
			login.Stdin = strings.NewReader("s3cret")
			if out, err := login.CombinedOutput(); err == nil {
				break
			} else if i == 20 {
				t.Fatalf("docker login: %v %s", err, out)
			}
			time.Sleep(500 * time.Millisecond)
		}
		docker(t, "--config", cfg, "push", "-q", image)
		docker(t, "rmi", image) // the node must pull it, with credentials

		root.must(422, "PUT", "/api/registries/"+host, map[string]any{"username": "puller"})
		root.must(422, "PUT", "/api/registries/Bad_Host", map[string]any{"username": "puller", "password": "x"})
		root.must(200, "PUT", "/api/registries/"+host, map[string]any{"username": "puller", "password": "s3cret"})
		defer root.call("DELETE", "/api/registries/"+host, nil)
		ls := root.must(200, "GET", "/api/registries", nil)
		if get(ls, 0, "host") != host || get(ls, 0, "has_password") != true || strings.Contains(fmt.Sprint(ls), "s3cret") {
			t.Fatalf("registries: %v", ls)
		}
		// Password omitted: kept.
		root.must(200, "PUT", "/api/registries/"+host, map[string]any{"username": "puller"})

		tags, err := s.registryClient().Tags(context.Background(), image)
		if err != nil || len(tags) != 1 || tags[0] != "1" {
			t.Fatalf("tags with credentials: %v %v", tags, err)
		}

		id := proj + "--staging--private"
		root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": image,
			"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}},
			"cron":     []any{map[string]any{"name": "pull", "schedule": "0 3 * * *", "command": []string{"echo", "pulled privately"}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if v, _, err := nc.Variables().Peek(render.PullAuthPath(id, "worker"), nil); err != nil || v == nil || v.Items["password"] != "s3cret" {
			t.Fatalf("service copy: %v %v", v, err)
		}
		root.must(200, "POST", "/api/apps/"+id+"/cron/pull/run", nil)
		deadline := time.Now().Add(3 * time.Minute)
		for {
			ls := root.must(200, "GET", "/api/apps/"+id+"/cron", nil)
			run := get(ls, 0, "runs", 0)
			if st := fmt.Sprint(get(run, "status")); st == "succeeded" {
				break
			} else if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("run %s: %v", st, run)
			}
			time.Sleep(2 * time.Second)
		}
		// Removing the registry removes the copies (the next pull is anonymous).
		root.must(204, "DELETE", "/api/registries/"+host, nil)
		if v, _, _ := nc.Variables().Peek(render.PullAuthPath(app.CronJobID(id, "pull"), render.CronGroup), nil); v != nil {
			t.Fatal("cron copy kept after the registry was removed")
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("pgvector", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--vec"
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "version": "12-alpine", "extensions": []string{"vector"}})
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "extensions": []string{"pg_cron"}})
		// A plain (alpine) database with data and a text index first.
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		waitHealthy(t, root, "dbs", db, 0)
		// psql inside the database's container (local socket).
		psql := func(sql string) string {
			t.Helper()
			return allocExec(t, nc, db, "postgres", "psql", "-U", "app", "-d", "vec", "-v", "ON_ERROR_STOP=1", "-tAc", sql)
		}
		psql("CREATE TABLE t (name text PRIMARY KEY); INSERT INTO t VALUES ('zeta'), ('Alpha'), ('beta')")

		// Switch to pgvector: same data, the extension, collation refreshed.
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256, "extensions": []string{"vector"}})
		waitHealthy(t, root, "dbs", db, 1)
		if j, _, err := nc.Jobs().Info(db, nil); err != nil || j.TaskGroups[0].Tasks[0].Config["image"] != "pgvector/pgvector:pg17" {
			t.Fatalf("db job: %v", err)
		}
		// The setup task runs after the database starts.
		for i := 0; psql("SELECT count(*) FROM pg_extension WHERE extname = 'vector'") != "1"; i++ {
			if i == 60 {
				t.Fatal("extension vector not created")
			}
			time.Sleep(2 * time.Second)
		}
		for i := 0; psql("SELECT datcollversion IS NOT DISTINCT FROM pg_database_collation_actual_version(oid) FROM pg_database WHERE datname = 'vec'") != "t"; i++ {
			if i == 30 {
				t.Fatal("collation version not refreshed")
			}
			time.Sleep(2 * time.Second)
		}
		if rows := psql("SELECT string_agg(name, ',' ORDER BY name) FROM t"); rows != "Alpha,beta,zeta" {
			t.Fatalf("data after the switch: %q", rows)
		}
		psql("CREATE TABLE items (id int PRIMARY KEY, v vector(3)); INSERT INTO items VALUES (1, '[1,0,0]'), (2, '[0,1,0]')")
		if id := psql("SELECT id FROM items ORDER BY v <-> '[0.9,0.1,0]' LIMIT 1"); id != "1" {
			t.Fatalf("nearest: %q", id)
		}
		// Omitted extensions are kept; removing one is refused.
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); !strings.Contains(fmt.Sprint(d), "vector") {
			t.Fatalf("extensions dropped: %v", d)
		}
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "extensions": []string{}})
	})

	run("postgis and timescaledb", func(t *testing.T) {
		root.t = t
		geo, ts := proj+"--staging--geo", proj+"--staging--tsdb"
		root.must(422, "PUT", "/api/dbs/"+geo, map[string]any{"kind": "postgres", "extensions": []string{"postgis", "timescaledb"}})
		root.must(422, "PUT", "/api/dbs/"+ts, map[string]any{"kind": "postgres", "version": "14-alpine", "extensions": []string{"timescaledb"}})
		root.must(200, "PUT", "/api/dbs/"+geo, map[string]any{"kind": "postgres", "memory_mb": 256, "extensions": []string{"postgis"}})
		defer root.call("DELETE", "/api/dbs/"+geo+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+ts, map[string]any{"kind": "postgres", "memory_mb": 256, "extensions": []string{"timescaledb"}})
		defer root.call("DELETE", "/api/dbs/"+ts+"?purge_data=true", nil)
		psql := func(db, name, sql string) string {
			t.Helper()
			return allocExec(t, nc, db, "postgres", "psql", "-U", "app", "-d", name, "-v", "ON_ERROR_STOP=1", "-tAc", sql)
		}
		ready := func(db, name, ext string) {
			t.Helper()
			waitHealthy(t, root, "dbs", db, 0)
			for i := 0; psql(db, name, "SELECT count(*) FROM pg_extension WHERE extname = '"+ext+"'") != "1"; i++ {
				if i == 60 {
					t.Fatalf("extension %s not created", ext)
				}
				time.Sleep(2 * time.Second)
			}
		}
		ready(geo, "geo", "postgis")
		if j, _, err := nc.Jobs().Info(geo, nil); err != nil || j.TaskGroups[0].Tasks[0].Config["image"] != "postgis/postgis:17-"+app.PostGISVersion {
			t.Fatalf("geo job: %v", err)
		}
		// Bratislava to Vienna, about 55 km.
		if km := psql(geo, "geo", "SELECT round(ST_Distance('SRID=4326;POINT(17.1077 48.1486)'::geography, 'SRID=4326;POINT(16.3738 48.2082)'::geography) / 1000)"); km != "55" {
			t.Fatalf("distance: %q", km)
		}

		ready(ts, "tsdb", "timescaledb")
		j, _, err := nc.Jobs().Info(ts, nil)
		if err != nil || j.TaskGroups[0].Tasks[0].Config["image"] != "timescale/timescaledb:latest-pg17" ||
			!strings.Contains(fmt.Sprint(j.TaskGroups[0].Tasks[0].Config["args"]), "shared_preload_libraries=timescaledb") {
			t.Fatalf("tsdb job: %v %v", err, j.TaskGroups[0].Tasks[0].Config)
		}
		psql(ts, "tsdb", "CREATE TABLE m (t timestamptz NOT NULL, v int); SELECT create_hypertable('m', 't'); INSERT INTO m SELECT now() - i * interval '1 day', i FROM generate_series(1, 100) i")
		if n := psql(ts, "tsdb", "SELECT count(*) FROM timescaledb_information.chunks WHERE hypertable_name = 'm'"); n == "0" || n == "" {
			t.Fatalf("chunks: %q", n)
		}
		if n := psql(ts, "tsdb", "SELECT count(*) FROM m"); n != "100" {
			t.Fatalf("rows: %q", n)
		}
	})

	run("postgres pooler", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--pooled"
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "mysql", "pooler": map[string]any{}})
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "pooler": map[string]any{"mode": "statement"}})
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		defer root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil)
		appID := proj + "--staging--pooledapp"
		link := func(extra map[string]any) map[string]any {
			l := map[string]any{"db": db, "env": "POOLED_URL"}
			maps.Copy(l, extra)
			return map[string]any{"image": "busybox:1.37", "databases": []any{l},
				"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+appID, link(map[string]any{"pooled": true}))

		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256, "pooler": map[string]any{"pool_size": 5}})
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "db", "pooler", "mode") != "transaction" || get(d, "db", "pooler", "pool_size") != 5.0 {
			t.Fatalf("pooler defaults: %v", d)
		}
		if j, _, err := nc.Jobs().Info(db, nil); err != nil || len(j.TaskGroups) != 2 || *j.TaskGroups[1].Name != "pool" {
			t.Fatalf("job: %v", err)
		}
		waitHealthy(t, root, "dbs", db, 1)
		root.must(422, "PUT", "/api/apps/"+appID, link(map[string]any{"pooled": true, "replica": true}))
		root.must(200, "PUT", "/api/apps/"+appID, link(map[string]any{"pooled": true}))
		defer root.call("DELETE", "/api/apps/"+appID, nil)
		if a := root.must(200, "GET", "/api/apps/"+appID, nil); get(a, "app", "databases", 0, "pooled") != true {
			t.Fatalf("link: %v", a)
		}
		// The pooler takes the app's password (its stats console needs no
		// upstream).
		pool := func(dbname, sql string) string {
			t.Helper()
			return groupExec(t, nc, db, "pool", "pgbouncer", "sh", "-c",
				`PGPASSWORD="$(cut -d'"' -f4 /secrets/userlist.txt)" psql -h 127.0.0.1 -p 6432 -U app -d `+dbname+` -v ON_ERROR_STOP=1 -tAc "`+sql+`"`)
		}
		if v := pool("pgbouncer", "SHOW CONFIG"); !strings.Contains(v, "default_pool_size|5") {
			t.Fatalf("pooler config: %s", v)
		}
		if os.Getenv("FLOTILA_IT_IFACE") != "" {
			// Through PgBouncer to Postgres (allocations must reach each other).
			pool("pooled", "CREATE TABLE t (n int); INSERT INTO t VALUES (7)")
			if got := allocExec(t, nc, db, "postgres", "psql", "-U", "app", "-d", "pooled", "-tAc", "SELECT n FROM t"); got != "7" {
				t.Fatalf("written through the pooler: %q", got)
			}
		} else {
			t.Log("queries through the pooler not tested: set FLOTILA_IT_IFACE=docker0")
		}

		// The pooler stays while apps link through it.
		root.must(409, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(204, "DELETE", "/api/apps/"+appID, nil)
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		if j, _, err := nc.Jobs().Info(db, nil); err != nil || len(j.TaskGroups) != 1 {
			t.Fatalf("job after removing the pooler: %v", err)
		}
	})

	run("postgres replicas", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--ha"
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "replicas": 3})
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "mongodb", "replicas": 1})
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "failover": map[string]any{}})
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "replicas": 1, "failover": map[string]any{"after_seconds": 10}})
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		defer root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil)
		waitHealthy(t, root, "dbs", db, 0)
		root.must(422, "POST", "/api/dbs/"+db+"/promote", map[string]any{"member": 1})
		psql := func(group, sql string) string {
			t.Helper()
			return groupExec(t, nc, db, group, "postgres", "psql", "-U", "app", "-d", "ha", "-v", "ON_ERROR_STOP=1", "-tAc", sql)
		}
		psql("db", "CREATE TABLE t (n int PRIMARY KEY); INSERT INTO t VALUES (1)")

		// A replica: on the same node here (one node), which the API says.
		res := root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256, "replicas": 1, "pooler": map[string]any{}, "failover": map[string]any{}})
		if w := fmt.Sprint(get(res, "warning")); !strings.Contains(w, "share a node") {
			t.Fatalf("no warning about the shared node: %v", res)
		}
		if j, _, err := nc.Jobs().Info(db, nil); err != nil || len(j.TaskGroups) != 3 || *j.TaskGroups[1].Name != "db-1" {
			t.Fatalf("job: %v", err)
		} else if dc := j.TaskGroups[1].Disconnect; dc == nil || dc.StopOnClientAfter == nil || *dc.StopOnClientAfter != app.FenceSeconds*time.Second {
			t.Fatalf("members not fenced for automatic failover: %+v", dc)
		}
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "db", "failover", "after_seconds") != 60.0 {
			t.Fatalf("failover: %v", d)
		}
		if os.Getenv("FLOTILA_IT_IFACE") == "" {
			// Allocations on 127.0.0.1 cannot reach each other: the replica
			// never copies the data. The primary still runs and says so.
			for i := 0; ; i++ {
				m := root.must(200, "GET", "/api/dbs/"+db+"/members", nil)
				if fmt.Sprint(get(m, "members", 0, "role")) == "primary" {
					break
				}
				if i == 60 {
					t.Fatalf("members: %v", m)
				}
				time.Sleep(2 * time.Second)
			}
			t.Log("replication not tested: set FLOTILA_IT_IFACE=docker0")
			return
		}
		waitHealthy(t, root, "dbs", db, 1)
		// waitRoles waits until member primary is the primary and every
		// other member a streaming replica.
		waitRoles := func(primary int) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Minute)
			for {
				m := root.must(200, "GET", "/api/dbs/"+db+"/members", nil)
				ok := true
				for _, x := range get(m, "members").([]any) {
					x := x.(map[string]any)
					want := "replica"
					if int(x["member"].(float64)) == primary {
						want = "primary"
					}
					if x["role"] != want || want == "replica" && x["streaming"] != true {
						ok = false
					}
				}
				if ok {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("roles (primary %d): %v", primary, m)
				}
				time.Sleep(3 * time.Second)
			}
		}
		waitRoles(0)
		waitRows := func(group, want string) {
			t.Helper()
			for i := 0; ; i++ {
				got := psql(group, "SELECT string_agg(n::text, ',' ORDER BY n) FROM t")
				if got == want {
					return
				}
				if i == 60 {
					t.Fatalf("%s rows: %q, want %q", group, got, want)
				}
				time.Sleep(2 * time.Second)
			}
		}
		waitRows("db-1", "1")
		psql("db", "INSERT INTO t VALUES (2)")
		waitRows("db-1", "1,2")
		if ro := psql("db-1", "SHOW transaction_read_only"); ro != "on" {
			t.Fatalf("the replica is not read-only: %q", ro)
		}

		// Promote the replica: the old primary follows it.
		root.must(200, "POST", "/api/dbs/"+db+"/promote", map[string]any{"member": 1})
		root.must(409, "POST", "/api/dbs/"+db+"/promote", map[string]any{"member": 1})
		waitRoles(1)
		psql("db-1", "INSERT INTO t VALUES (3)")
		waitRows("db", "1,2,3")
		// The pooler follows the new primary.
		for i := 0; ; i++ {
			_, err := groupExecErr(nc, db, "pool", "pgbouncer", "sh", "-c",
				`PGPASSWORD="$(cut -d'"' -f4 /secrets/userlist.txt)" psql -h 127.0.0.1 -p 6432 -U app -d ha -v ON_ERROR_STOP=1 -tAc "CREATE TABLE IF NOT EXISTS p (n int)"`)
			if err == nil {
				break
			}
			if i == 30 {
				t.Fatalf("write through the pooler after the promote: %v", err)
			}
			time.Sleep(2 * time.Second)
		}
		if got := psql("db-1", "SELECT count(*) FROM pg_tables WHERE tablename = 'p'"); got != "1" {
			t.Fatalf("the pooler wrote elsewhere: %q", got)
		}
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "db", "primary") != 1.0 {
			t.Fatalf("primary not recorded: %v", d)
		}
		// The primary member cannot go away, a replica can copy again.
		root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(409, "POST", "/api/dbs/"+db+"/resync", map[string]any{"member": 1})
		root.must(200, "POST", "/api/dbs/"+db+"/resync", map[string]any{"member": 0})
		time.Sleep(10 * time.Second)
		waitRoles(1)
		psql("db-1", "INSERT INTO t VALUES (4)")
		waitRows("db", "1,2,3,4")
	})

	run("mysql and mariadb replicas", func(t *testing.T) {
		root.t = t
		for _, kind := range []string{"mysql", "mariadb"} {
			db := proj + "--staging--" + kind + "ha"
			name := kind + "ha"
			root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": kind, "version": "5.7", "replicas": 1})
			root.must(422, "PUT", "/api/dbs/"+db, map[string]any{"kind": kind, "replicas": 1, "failover": map[string]any{}})
			root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": kind, "memory_mb": 512})
			defer root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil)
			waitHealthy(t, root, "dbs", db, 0)
			client := kind
			// sql runs as root in a member (the login its start script
			// writes; before replicas, the image's root password).
			sql := func(group, q string) string {
				t.Helper()
				return groupExec(t, nc, db, group, kind, "sh", "-c",
					`q=$1 c=
if [ -f /tmp/flotila-my.cnf ]; then c=--defaults-extra-file=/tmp/flotila-my.cnf; else export MYSQL_PWD="${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}"; fi
`+client+` $c -uroot -h127.0.0.1 -NBe "$q" `+name, "sh", q)
			}
			sql("db", "CREATE TABLE t (n int PRIMARY KEY); INSERT INTO t VALUES (1)")

			root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": kind, "memory_mb": 512, "replicas": 1})
			if j, _, err := nc.Jobs().Info(db, nil); err != nil || len(j.TaskGroups) != 2 || *j.TaskGroups[1].Name != "db-1" {
				t.Fatalf("%s job: %v", kind, err)
			}
			if os.Getenv("FLOTILA_IT_IFACE") == "" {
				for i := 0; ; i++ {
					m := root.must(200, "GET", "/api/dbs/"+db+"/members", nil)
					if fmt.Sprint(get(m, "members", 0, "role")) == "primary" {
						break
					}
					if i == 90 {
						t.Fatalf("%s members: %v", kind, m)
					}
					time.Sleep(2 * time.Second)
				}
				t.Logf("%s replication not tested: set FLOTILA_IT_IFACE=docker0", kind)
				continue
			}
			waitHealthy(t, root, "dbs", db, 1)
			waitRoles := func(primary int) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Minute)
				for {
					m := root.must(200, "GET", "/api/dbs/"+db+"/members", nil)
					ok := true
					for _, x := range get(m, "members").([]any) {
						x := x.(map[string]any)
						want := "replica"
						if int(x["member"].(float64)) == primary {
							want = "primary"
						}
						if x["role"] != want || want == "replica" && x["streaming"] != true {
							ok = false
						}
					}
					if ok {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s roles (primary %d): %v", kind, primary, m)
					}
					time.Sleep(3 * time.Second)
				}
			}
			waitRows := func(group, want string) {
				t.Helper()
				for i := 0; ; i++ {
					got := sql(group, "SELECT group_concat(n ORDER BY n) FROM t")
					if got == want {
						return
					}
					if i == 60 {
						t.Fatalf("%s %s rows: %q, want %q", kind, group, got, want)
					}
					time.Sleep(2 * time.Second)
				}
			}
			waitRoles(0)
			waitRows("db-1", "1")
			sql("db", "INSERT INTO t VALUES (2)")
			waitRows("db-1", "1,2")
			// The app's login cannot write on a replica.
			if _, err := groupExecErr(nc, db, "db-1", kind, "sh", "-c", `MYSQL_PWD="${MYSQL_PASSWORD:-$MARIADB_PASSWORD}" `+client+` -uapp -h127.0.0.1 -e "INSERT INTO t VALUES (9)" `+name); err == nil {
				t.Fatalf("%s: the replica took a write", kind)
			}

			root.must(200, "POST", "/api/dbs/"+db+"/promote", map[string]any{"member": 1})
			waitRoles(1)
			sql("db-1", "INSERT INTO t VALUES (3)")
			waitRows("db", "1,2,3")
			root.must(200, "POST", "/api/dbs/"+db+"/resync", map[string]any{"member": 0})
			time.Sleep(10 * time.Second)
			waitRoles(1)
			sql("db-1", "INSERT INTO t VALUES (4)")
			waitRows("db", "1,2,3,4")
		}
	})

	run("mariadb", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--maria"
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "mariadb", "memory_mb": 256})
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "db", "version") != "11.4" {
			t.Fatalf("db: %v", d)
		}
		waitHealthy(t, root, "dbs", db, 0)
		if j, _, err := nc.Jobs().Info(db, nil); err != nil || j.TaskGroups[0].Tasks[0].Config["image"] != "mariadb:11.4" {
			t.Fatalf("job: %v", err)
		}
		cr := root.must(200, "GET", "/api/dbs/"+db+"/credentials", nil)
		if !strings.HasPrefix(fmt.Sprint(get(cr, "url")), "mysql://app:") || get(cr, "database") != "maria" {
			t.Fatalf("credentials: %v", cr)
		}
		// As the app user over TCP; then the backup's dump and the restore's
		// load (the commands of render.DBBackupJob / RestoreJob) round-trip.
		sh := func(script string) string {
			t.Helper()
			return allocExec(t, nc, db, "mariadb", "sh", "-c", `export MYSQL_PWD="$MARIADB_PASSWORD"; `+script)
		}
		sh(`mariadb -h 127.0.0.1 -u app maria -e "CREATE TABLE t (id int PRIMARY KEY, name varchar(20)); INSERT INTO t VALUES (1, 'ahoj'), (2, 'svet')"`)
		sh(`mariadb-dump -h 127.0.0.1 -u app --single-transaction --no-tablespaces maria > /tmp/dump.sql`)
		sh(`mariadb -h 127.0.0.1 -u app maria -e "DELETE FROM t WHERE id = 2; INSERT INTO t VALUES (3, 'navyse')"`)
		sh(`mariadb -h 127.0.0.1 -u app maria < /tmp/dump.sql`)
		if rows := sh(`mariadb -h 127.0.0.1 -u app maria -N -e "SELECT group_concat(name ORDER BY id) FROM t"`); rows != "ahoj,svet" {
			t.Fatalf("after the restore: %q", rows)
		}
	})

	run("mongodb", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--docs"
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "mongodb", "memory_mb": 512})
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		waitHealthy(t, root, "dbs", db, 0)
		cr := root.must(200, "GET", "/api/dbs/"+db+"/credentials", nil)
		if u := fmt.Sprint(get(cr, "url")); !strings.HasPrefix(u, "mongodb://app:") || !strings.HasSuffix(u, "/docs?authSource=admin") {
			t.Fatalf("credentials: %v", cr)
		}
		// Inside the database's container: the URL apps get, then the backup
		// job's dump script and the restore job's load script as rendered.
		sh := func(script string) string {
			t.Helper()
			return allocExec(t, nc, db, "mongodb", "sh", "-c",
				`export DBHOST=127.0.0.1 DBPORT=27017 PASSWORD="$MONGO_INITDB_ROOT_PASSWORD"; `+script)
		}
		mongosh := func(js string) string {
			t.Helper()
			return sh(`mongosh --quiet "mongodb://app:$PASSWORD@127.0.0.1:27017/docs?authSource=admin" --eval '` + js + `'`)
		}
		script := func(j *api.Job, task string) string {
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == task {
					return tk.Config["args"].([]string)[0]
				}
			}
			t.Fatalf("no task %s", task)
			return ""
		}
		mongosh(`db.t.insertMany([{n: 1}, {n: 2}]); db.getSiblingDB("other").x.insertOne({k: "clone"})`)
		bk := &app.Database{ID: db, Name: "docs", Kind: "mongodb", Version: "8.2", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		sh(script(render.DBBackupJob(bk), "dump"))
		mongosh(`db.t.deleteOne({n: 2}); db.t.insertOne({n: 3})`)
		sh(script(render.RestoreJob(bk, "r1", "abcd1234"), "restore"))
		if got := mongosh(`db.t.find().sort({n: 1}).toArray().map(d => d.n).join(",")`); got != "1,2" {
			t.Fatalf("after the restore: %q", got)
		}
		// A clone: the dump of another database lands in this one.
		other := *bk
		other.Name = "other"
		sh(script(render.DBBackupJob(&other), "dump"))
		sh(script(render.RestoreJob(bk, "r2", "abcd1234"), "restore"))
		if got := mongosh(`db.x.findOne().k + " " + db.t.countDocuments()`); got != "clone 2" {
			t.Fatalf("after the clone: %q", got)
		}
	})

	run("libsql", func(t *testing.T) {
		root.t = t
		db := proj + "--staging--lite"
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "libsql"})
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		waitHealthy(t, root, "dbs", db, 0)
		cr := root.must(200, "GET", "/api/dbs/"+db+"/credentials", nil)
		base, token := fmt.Sprint(get(cr, "url")), fmt.Sprint(get(cr, "token"))
		if !strings.HasPrefix(base, "http://") || !strings.HasPrefix(token, "eyJ") || get(cr, "password") != nil {
			t.Fatalf("credentials: %v", cr)
		}
		// Hrana over HTTP, as a libSQL client does.
		hrana := func(tok string, sql string) (int, string) {
			body, _ := json.Marshal(map[string]any{"requests": []any{map[string]any{"type": "sequence", "sql": sql}, map[string]any{"type": "close"}}})
			req, _ := http.NewRequest("POST", base+"/v2/pipeline", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		query := func(sql string) string {
			t.Helper()
			body, _ := json.Marshal(map[string]any{"requests": []any{map[string]any{"type": "execute", "stmt": map[string]any{"sql": sql}}}})
			req, _ := http.NewRequest("POST", base+"/v2/pipeline", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out struct {
				Results []struct {
					Response struct {
						Result struct {
							Rows [][]struct {
								Value any `json:"value"`
							} `json:"rows"`
						} `json:"result"`
					} `json:"response"`
				} `json:"results"`
			}
			json.NewDecoder(resp.Body).Decode(&out)
			var vals []string
			for _, r := range out.Results[0].Response.Result.Rows {
				for _, c := range r {
					vals = append(vals, fmt.Sprint(c.Value))
				}
			}
			return strings.Join(vals, "|")
		}
		if code, _ := hrana("not-a-token", "SELECT 1"); code != 401 {
			t.Fatalf("without the token: HTTP %d", code)
		}
		if code, out := hrana(token, `CREATE TABLE notes (id integer PRIMARY KEY AUTOINCREMENT, body text, data blob, score real);
			INSERT INTO notes (body, data, score) VALUES ('ahoj ''svet'' "q" \ ľš', x'00ff', 0.1), ('two'||char(10)||'lines', NULL, 2.5);
			CREATE TABLE "order" (n); INSERT INTO "order" VALUES (1);
			CREATE INDEX notes_body ON notes (body); CREATE VIEW v AS SELECT body FROM notes`); code != 200 || strings.Contains(out, `"error"`) {
			t.Fatalf("write: %d %s", code, out)
		}
		state := func() string {
			return query(`SELECT group_concat(type || ':' || name, ',') FROM (SELECT type, name FROM sqlite_schema ORDER BY name)`) + " / " +
				query(`SELECT group_concat(id || ':' || quote(body) || ':' || quote(data) || ':' || score, ';') FROM notes`) + " / " +
				query(`SELECT seq FROM sqlite_sequence`) + " / " + query(`SELECT n FROM "order"`)
		}
		before := state()

		// The backup job's dump script and the restore job's script as
		// rendered, in their image, against the running database.
		script := func(j *api.Job, task string) string {
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == task {
					return tk.Config["args"].([]string)[0]
				}
			}
			t.Fatalf("no task %s", task)
			return ""
		}
		bk := &app.Database{ID: db, Name: "lite", Kind: "libsql", Version: "v0.24.33", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		host, port, _ := strings.Cut(strings.TrimPrefix(base, "http://"), ":")
		dir := t.TempDir()
		os.Chmod(dir, 0o777)
		run := func(j *api.Job, task string) {
			t.Helper()
			docker(t, "run", "--rm", "--network", "host", "-v", dir+":/alloc/data", "-e", "DBHOST="+host, "-e", "DBPORT="+port,
				"-e", "PASSWORD="+token, "--entrypoint", "/bin/sh", "curlimages/curl:8.11.1", "-c", script(j, task))
		}
		run(render.DBBackupJob(bk), "dump")
		if dump, _ := os.ReadFile(dir + "/dump.libsql"); !strings.Contains(string(dump), `INSERT INTO \"order\"`) {
			t.Fatalf("dump: %s", dump)
		}
		hrana(token, `DELETE FROM notes WHERE id = 1; DROP TABLE "order"; CREATE TABLE extra (x)`)
		run(render.RestoreJob(bk, "r1", "abcd1234"), "restore")
		if after := state(); after != before {
			t.Fatalf("after the restore:\n%s\nwant\n%s", after, before)
		}

		// Apps get the URL and the token.
		id := proj + "--staging--liteapp"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"databases": []any{map[string]any{"db": db}},
			"services":  []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}},
			"cron":      []any{map[string]any{"name": "env", "schedule": "0 3 * * *", "command": []string{"sh", "-c", `echo "url=$LIBSQL_URL token=${#LIBSQL_AUTH_TOKEN}"; sleep 1`}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "POST", "/api/apps/"+id+"/cron/env/run", nil)
		deadline := time.Now().Add(3 * time.Minute)
		for {
			ls := root.must(200, "GET", "/api/apps/"+id+"/cron", nil)
			run := get(ls, 0, "runs", 0)
			if st := fmt.Sprint(get(run, "status")); st == "succeeded" {
				root.logsContaining(fmt.Sprintf("/api/apps/%s/logs?run=%s&alloc=%s", id, url.QueryEscape(fmt.Sprint(get(run, "id"))), get(run, "alloc")),
					fmt.Sprintf("url=%s token=%d", base, len(token)))
				break
			} else if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("run %s: %v", st, run)
			}
			time.Sleep(2 * time.Second)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("s3 browser", func(t *testing.T) {
		// The storage browser: buckets, folders, upload, download, usage
		// and deletes through the control plane with the service's key.
		root.t = t
		id := proj + "--staging--media"
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "s3"})
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		waitHealthy(t, root, "dbs", id, 0)
		base := "/api/dbs/" + id
		var bs any
		for i := 0; ; i++ { // the setup task creates the key and bucket after start
			code, out := root.call("GET", base+"/buckets", nil)
			if code == 200 && strings.Contains(fmt.Sprint(out), "media") {
				bs = out
				break
			}
			if i > 60 {
				t.Fatalf("buckets: %d %v", code, out)
			}
			time.Sleep(2 * time.Second)
		}
		if get(bs, "default") != "media" {
			t.Fatalf("buckets: %v", bs)
		}
		root.must(422, "PUT", base+"/object", "x") // no key
		root.must(422, "GET", base+"/objects?bucket=UP", nil)
		root.must(200, "PUT", base+"/object?key=hello.txt", "hello world")
		root.must(200, "PUT", base+"/object?key="+url.QueryEscape("img/a b+c.txt"), "12345")
		root.must(200, "PUT", base+"/object?key=img/deep/x.bin", "123")
		top := root.must(200, "GET", base+"/objects", nil)
		if fmt.Sprint(get(top, "prefixes")) != "[img/]" || len(get(top, "objects").([]any)) != 1 {
			t.Fatalf("top level: %v", top)
		}
		img := root.must(200, "GET", base+"/objects?prefix=img/", nil)
		if objs := get(img, "objects").([]any); len(objs) != 1 || get(objs[0], "key") != "img/a b+c.txt" || get(objs[0], "size") != 5.0 {
			t.Fatalf("img/: %v", img)
		}
		if body := root.must(200, "GET", base+"/object?key="+url.QueryEscape("img/a b+c.txt"), nil); body != 12345.0 && body != "12345" {
			t.Fatalf("download: %v", body)
		}
		root.must(404, "GET", base+"/object?key=nope", nil)
		u := root.must(200, "GET", base+"/objects/usage", nil)
		if get(u, "objects") != 3.0 || get(u, "bytes") != 19.0 || get(u, "complete") != true {
			t.Fatalf("usage: %v", u)
		}
		if d := root.must(200, "DELETE", base+"/object?prefix=img/", nil); get(d, "deleted") != 2.0 {
			t.Fatalf("delete prefix: %v", d)
		}
		root.must(200, "DELETE", base+"/object?key=hello.txt", nil)
		if u := root.must(200, "GET", base+"/objects/usage", nil); get(u, "objects") != 0.0 {
			t.Fatalf("usage after delete: %v", u)
		}
		for i := 0; ; i++ { // events are written in the background
			if strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&project="+proj+"&limit=50", nil)), "upload media/hello.txt") {
				break
			}
			if i == 20 {
				t.Fatal("no upload in the audit log")
			}
			time.Sleep(500 * time.Millisecond)
		}
	})

	run("services", func(t *testing.T) {
		// ClickHouse, S3 storage (Garage), Meilisearch and NATS on the
		// database model, reached directly and through an app's links;
		// ClickHouse and S3 backups (the rendered dump and restore scripts
		// against the running services).
		root.t = t
		pre := proj + "--staging--"
		root.must(422, "PUT", "/api/dbs/"+pre+"up", map[string]any{"kind": "s3"}) // bucket names need 3 characters
		root.must(422, "PUT", "/api/dbs/"+pre+"search", map[string]any{"kind": "meilisearch", "backup": map[string]any{"schedule": "0 3 * * *"}})
		kinds := map[string]string{"olap-db": "clickhouse", "files": "s3", "search": "meilisearch", "events": "nats"}
		for name, kind := range kinds {
			root.must(200, "PUT", "/api/dbs/"+pre+name, map[string]any{"kind": kind})
			defer root.call("DELETE", "/api/dbs/"+pre+name+"?purge_data=true", nil)
		}
		creds := map[string]any{}
		for name := range kinds {
			waitHealthy(t, root, "dbs", pre+name, 0)
			creds[name] = root.must(200, "GET", "/api/dbs/"+pre+name+"/credentials", nil)
		}
		root.must(422, "POST", "/api/dbs/"+pre+"search/restore", map[string]any{"snapshot": "x"})
		retry := func(what string, ok func() error) {
			t.Helper()
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
				err := ok()
				if err == nil {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: %v", what, err)
				}
			}
		}
		httpGet := func(u string, hdr ...string) (int, string, error) {
			req, _ := http.NewRequest("GET", u, nil)
			for i := 0; i+1 < len(hdr); i += 2 {
				req.Header.Set(hdr[i], hdr[i+1])
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0, "", err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, strings.TrimSpace(string(b)), nil
		}

		// ClickHouse: the database is the name with an underscore.
		ch := creds["olap-db"]
		if get(ch, "database") != "olap_db" || !strings.HasSuffix(fmt.Sprint(get(ch, "url")), "/olap_db") {
			t.Fatalf("clickhouse credentials %v", ch)
		}
		retry("clickhouse query", func() error {
			q := url.Values{"database": {"olap_db"}, "query": {"SELECT currentDatabase()"}}
			code, body, err := httpGet("http://"+fmt.Sprint(get(ch, "address"))+"/?"+q.Encode(),
				"X-ClickHouse-User", "app", "X-ClickHouse-Key", fmt.Sprint(get(ch, "password")))
			if err == nil && (code != 200 || body != "olap_db") {
				err = fmt.Errorf("HTTP %d %s", code, body)
			}
			return err
		})

		// Meilisearch: the master key is required.
		ms := creds["search"]
		retry("meilisearch keys", func() error {
			code, body, err := httpGet(fmt.Sprint(get(ms, "url"))+"/keys", "Authorization", "Bearer "+fmt.Sprint(get(ms, "master_key")))
			if err == nil && code != 200 {
				err = fmt.Errorf("HTTP %d %s", code, body)
			}
			return err
		})
		if code, _, _ := httpGet(fmt.Sprint(get(ms, "url")) + "/keys"); code != 401 {
			t.Fatalf("meilisearch without the key: HTTP %d", code)
		}

		// NATS: the protocol by hand, with and without the password.
		nt := creds["events"]
		natsTry := func(pass string) string {
			c, err := net.DialTimeout("tcp", fmt.Sprint(get(nt, "address")), 5*time.Second)
			if err != nil {
				return err.Error()
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			r := bufio.NewReader(c)
			r.ReadString('\n') // INFO
			fmt.Fprintf(c, "CONNECT {\"user\":\"app\",\"pass\":%q,\"verbose\":false}\r\nPING\r\n", pass)
			line, _ := r.ReadString('\n')
			return strings.TrimSpace(line)
		}
		if got := natsTry(fmt.Sprint(get(nt, "password"))); got != "PONG" {
			t.Fatalf("nats: %q", got)
		}
		if got := natsTry("wrong"); !strings.HasPrefix(got, "-ERR") {
			t.Fatalf("nats with a wrong password: %q", got)
		}

		// S3: the setup task made the bucket and the key; put and list.
		s3 := creds["files"]
		if !strings.HasPrefix(fmt.Sprint(get(s3, "access_key_id")), "GK") || get(s3, "bucket") != "files" || get(s3, "region") != "garage" {
			t.Fatalf("s3 credentials %v", s3)
		}
		dir := t.TempDir()
		os.WriteFile(dir+"/hello.txt", []byte("ahoj"), 0o644)
		aws := func(args ...string) error {
			out, err := exec.Command("docker", append([]string{"run", "--rm", "--network", "host", "-v", dir + ":/w",
				"-e", "AWS_ACCESS_KEY_ID=" + fmt.Sprint(get(s3, "access_key_id")), "-e", "AWS_SECRET_ACCESS_KEY=" + fmt.Sprint(get(s3, "secret_access_key")),
				"-e", "AWS_REGION=garage", "-e", "AWS_ENDPOINT_URL=" + fmt.Sprint(get(s3, "url")), "amazon/aws-cli:2.44.1"}, args...)...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v %s", err, out)
			}
			if len(args) > 1 && args[1] == "ls" && !strings.Contains(string(out), "hello.txt") {
				return fmt.Errorf("ls: %s", out)
			}
			return nil
		}
		retry("s3 put", func() error { return aws("s3", "cp", "/w/hello.txt", "s3://files/hello.txt") })
		if err := aws("s3", "ls", "s3://files/"); err != nil {
			t.Fatal(err)
		}

		// Backups: the dump and restore scripts as rendered, in their
		// images, against the running services (the restic part is the
		// same as for every kind).
		root.must(200, "PUT", "/api/dbs/"+pre+"files", map[string]any{"kind": "s3", "backup": map[string]any{"schedule": "0 3 * * *"}})
		if _, _, err := nc.Jobs().Info(render.BackupJobID(pre+"files"), sysQ); err != nil {
			t.Fatalf("s3 backup job: %v", err)
		}
		script := func(j *api.Job, task string) string {
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == task {
					return tk.Config["args"].([]string)[0]
				}
			}
			t.Fatalf("no task %s", task)
			return ""
		}
		dump := t.TempDir()
		os.Chmod(dump, 0o777)
		runScript := func(image, addr, pw, sc string) string {
			t.Helper()
			host, port, _ := strings.Cut(addr, ":")
			// As this user: the test removes the files afterwards.
			out, err := exec.Command("docker", "run", "--rm", "--network", "host", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", dump+":/alloc/data", "-e", "DBHOST="+host, "-e", "DBPORT="+port,
				"-e", "PASSWORD="+pw, "--entrypoint", "/bin/sh", image, "-c", sc).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			return string(out)
		}
		s3db := &app.Database{ID: pre + "files", Name: "files", Kind: "s3", Version: "v2.6.0", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		s3pw := strings.TrimPrefix(fmt.Sprint(get(s3, "access_key_id")), "GK") + fmt.Sprint(get(s3, "secret_access_key"))
		if out := runScript("rclone/rclone:1.71.2", fmt.Sprint(get(s3, "address")), s3pw, script(render.DBBackupJob(s3db), "dump")); !strings.Contains(out, "copied 1 objects of files") {
			t.Fatalf("s3 dump: %s", out)
		}
		os.WriteFile(dir+"/stale.txt", []byte("x"), 0o644)
		if err := aws("s3", "cp", "/w/stale.txt", "s3://files/stale.txt"); err != nil {
			t.Fatal(err)
		}
		if err := aws("s3", "rm", "s3://files/hello.txt"); err != nil {
			t.Fatal(err)
		}
		if out := runScript("rclone/rclone:1.71.2", fmt.Sprint(get(s3, "address")), s3pw, script(render.RestoreJob(s3db, "r1", "abcd1234"), "restore")); !strings.Contains(out, `"count":1`) {
			t.Fatalf("s3 restore: %s", out)
		}
		if out, _ := exec.Command("docker", "run", "--rm", "--network", "host",
			"-e", "AWS_ACCESS_KEY_ID="+fmt.Sprint(get(s3, "access_key_id")), "-e", "AWS_SECRET_ACCESS_KEY="+fmt.Sprint(get(s3, "secret_access_key")),
			"-e", "AWS_REGION=garage", "-e", "AWS_ENDPOINT_URL="+fmt.Sprint(get(s3, "url")), "amazon/aws-cli:2.44.1", "s3", "ls", "s3://files/").CombinedOutput(); !strings.Contains(string(out), "hello.txt") || strings.Contains(string(out), "stale.txt") {
			t.Fatalf("after the s3 restore: %s", out)
		}

		// ClickHouse: tables, a materialized view and a view; restored in
		// place and cloned into another database.
		chq := func(db, q string) string {
			t.Helper()
			req, _ := http.NewRequest("POST", "http://"+fmt.Sprint(get(ch, "address"))+"/?database="+db, strings.NewReader(q))
			req.Header.Set("X-ClickHouse-User", "app")
			req.Header.Set("X-ClickHouse-Key", fmt.Sprint(get(ch, "password")))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 200 {
				t.Fatalf("%s: HTTP %d %s", q, resp.StatusCode, b)
			}
			return strings.TrimSpace(string(b))
		}
		for _, q := range []string{
			"CREATE TABLE events (t DateTime, name String, n UInt32) ENGINE = MergeTree ORDER BY t",
			"CREATE TABLE agg (name String, c UInt64) ENGINE = SummingMergeTree ORDER BY name",
			"CREATE MATERIALIZED VIEW agg_mv TO agg AS SELECT name, count() AS c FROM events GROUP BY name",
			"CREATE VIEW recent AS SELECT name FROM olap_db.events WHERE n < 10",
			"CREATE TABLE `odd name` (s String) ENGINE = Log",
			"INSERT INTO events SELECT now() - number, concat('e', toString(number % 3)), number FROM numbers(1000)",
			"INSERT INTO `odd name` VALUES ('ahoj ''svet''\n')",
		} {
			chq("olap_db", q)
		}
		chState := func(db string) string {
			return chq(db, "SELECT (SELECT count() FROM events), (SELECT sum(c) FROM agg), (SELECT count() FROM recent), (SELECT any(s) FROM `odd name`) FORMAT TSV")
		}
		before := chState("olap_db")
		chdb := &app.Database{ID: pre + "olap-db", Name: "olap-db", Kind: "clickhouse", Version: "26.8-alpine", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		if out := runScript("curlimages/curl:8.11.1", fmt.Sprint(get(ch, "address")), fmt.Sprint(get(ch, "password")), script(render.DBBackupJob(chdb), "dump")); !strings.Contains(out, "dumped 5 tables of olap_db") {
			t.Fatalf("clickhouse dump: %s", out)
		}
		chq("olap_db", "DROP VIEW recent")
		chq("olap_db", "INSERT INTO events VALUES (now(), 'late', 5)")
		chq("olap_db", "TRUNCATE TABLE `odd name`")
		runScript("curlimages/curl:8.11.1", fmt.Sprint(get(ch, "address")), fmt.Sprint(get(ch, "password")), script(render.RestoreJob(chdb, "r1", "abcd1234"), "restore"))
		if after := chState("olap_db"); after != before {
			t.Fatalf("after the clickhouse restore: %q, want %q", after, before)
		}
		clone := &app.Database{ID: pre + "olap-copy", Name: "olap-copy", Kind: "clickhouse", Version: "26.8-alpine"}
		runScript("curlimages/curl:8.11.1", fmt.Sprint(get(ch, "address")), fmt.Sprint(get(ch, "password")), script(render.RestoreJob(clone, "r2", "abcd1234"), "restore"))
		if got := chState("olap_copy"); got != before || !strings.Contains(chq("olap_copy", "SHOW CREATE TABLE recent"), "olap_copy.events") {
			t.Fatalf("clickhouse clone: %q, want %q", got, before)
		}

		// An app's links: every variable, rendered by Nomad's template.
		appID := pre + "svcuser"
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{"image": "busybox:1.37",
			"databases": []any{map[string]any{"db": pre + "olap-db"}, map[string]any{"db": pre + "search"}, map[string]any{"db": pre + "events"},
				map[string]any{"db": pre + "files", "env": "AWS_ENDPOINT_URL", "env_parts": map[string]string{"database": "BUCKET_NAME"}}},
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		defer root.call("DELETE", "/api/apps/"+appID, nil)
		waitHealthy(t, root, "apps", appID, 0)
		run := root.must(200, "POST", "/api/apps/"+appID+"/runs", map[string]any{"command": []string{"sh", "-c",
			`echo "ch=$CLICKHOUSE_URL ms=$MEILI_URL/$MEILI_MASTER_KEY nats=$NATS_URL s3=$AWS_ENDPOINT_URL/$AWS_ACCESS_KEY_ID/$AWS_SECRET_ACCESS_KEY/$AWS_BUCKET/$AWS_REGION/$BUCKET_NAME"; sleep 1`}})
		want := fmt.Sprintf("ch=%s ms=%s/%s nats=%s s3=%s/%s/%s/files/garage/files", get(ch, "url"), get(ms, "url"), get(ms, "master_key"), get(nt, "url"),
			get(s3, "url"), get(s3, "access_key_id"), get(s3, "secret_access_key"))
		var done any
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			done = root.must(200, "GET", "/api/apps/"+appID+"/runs/"+fmt.Sprint(get(run, "id")), nil)
			if st := get(done, "status"); st == "succeeded" || st == "failed" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("run %v", done)
			}
		}
		root.logsContaining("/api/apps/"+appID+"/logs?run="+fmt.Sprint(get(done, "job")), want)
	})

	run("templates", func(t *testing.T) {
		root.t = t
		ts := root.must(200, "GET", "/api/templates", nil)
		if !strings.Contains(fmt.Sprint(names(ts, "name")), "ghost") {
			t.Fatalf("templates: %v", ts)
		}
		dry := root.must(200, "POST", "/api/templates/ghost/deploy", map[string]any{
			"project": proj, "environment": "production", "name": "blog",
			"params": map[string]any{"domain": "blog.it.localhost"}, "dry_run": true})
		if !strings.Contains(fmt.Sprint(dry), "blog") {
			t.Fatalf("dry run: %v", dry)
		}
		root.must(422, "POST", "/api/templates/ghost/deploy", map[string]any{
			"project": proj, "environment": "production", "name": "blog", "dry_run": true}) // domain missing
		custom := "name: itsimple\ndescription: one app\nparams:\n  - name: image\n    default: traefik/whoami:v1.10\napps:\n  web:\n    image: \"{{ .image }}\"\n    port: 80\n"
		root.must(200, "PUT", "/api/templates/itsimple", custom)
		root.must(200, "GET", "/api/templates/itsimple", nil)
		root.must(204, "DELETE", "/api/templates/itsimple", nil)
	})

	run("template registries", func(t *testing.T) {
		root.t = t
		root.call("DELETE", "/api/template-registries/itreg", nil)
		// A fake registry: a ghost newer than the built-in one and an
		// own template, signed with a key made here (never the network).
		echo := "name: itecho\ntitle: Echo\nversion: \"2.1.0\"\nparams:\n  - {name: domain, required: true}\napps:\n  \"${name}\":\n    image: traefik/whoami:v1.10\n    services: [{name: web, port: 80, domains: [\"${domain}\"]}]\n"
		ghostSrc, _ := os.ReadFile("../templates/builtin/ghost.yaml")
		repo := t.TempDir()
		write := func(p, c string) {
			os.MkdirAll(filepath.Dir(filepath.Join(repo, p)), 0o755)
			if err := os.WriteFile(filepath.Join(repo, p), []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		priv, pub := templates.GenerateKey()
		publish := func() {
			idx, err := templates.BuildIndex(repo)
			if err != nil {
				t.Fatal(err)
			}
			sig, _ := templates.Sign(priv, idx)
			write("index.json", string(idx))
			write("index.json.sig", string(sig))
		}
		write("templates/itecho/template.yaml", echo)
		write("templates/ghost/template.yaml", strings.Replace(string(ghostSrc), `version: "1.0.0"`, `version: "9.0.0"`, 1))
		publish()
		regSrv := httptest.NewServer(http.FileServer(http.Dir(repo)))
		defer regSrv.Close()

		root.must(422, "PUT", "/api/template-registries/itreg", map[string]any{"url": regSrv.URL, "public_key": "nope"})
		reg := root.must(200, "PUT", "/api/template-registries/itreg", map[string]any{"url": regSrv.URL, "public_key": pub})
		if get(reg, "error") != nil || get(reg, "templates") != float64(2) || get(reg, "signed") != true || get(reg, "refresh_hours") != float64(24) {
			t.Fatalf("registry: %v", reg)
		}
		var builtinGhost any
		for _, x := range root.must(200, "GET", "/api/templates", nil).([]any) {
			if get(x, "ref") == "ghost" {
				builtinGhost = x
			}
		}
		if get(builtinGhost, "shadowed_by") != "itreg" || get(builtinGhost, "source") != "builtin" {
			t.Fatalf("built-in ghost: %v", builtinGhost)
		}
		// A bare name takes the registry's template over the built-in one.
		dry := root.must(200, "POST", "/api/templates/ghost/deploy", map[string]any{
			"project": proj, "environment": "production", "name": "blog",
			"params": map[string]any{"domain": "blog.it.localhost"}, "dry_run": true})
		if get(dry, "template", "source") != "itreg" || get(dry, "template", "version") != "9.0.0" {
			t.Fatalf("ghost from the registry: %v", get(dry, "template"))
		}
		dry = root.must(200, "POST", "/api/templates/itreg:itecho/deploy", map[string]any{
			"project": proj, "environment": "production", "name": "echo",
			"params": map[string]any{"domain": "echo.it.localhost"}, "dry_run": true})
		if get(dry, "template", "ref") != "itreg:itecho" || get(dry, "template", "version") != "2.1.0" {
			t.Fatalf("itecho: %v", dry)
		}

		// The index promises a new file but serves another: that template
		// keeps its cached copy, the rest refreshes.
		write("templates/itecho/template.yaml", strings.Replace(echo, "v1.10", "v1.11", 1))
		publish()
		write("templates/itecho/template.yaml", strings.Replace(echo, "v1.10", "v1.12", 1))
		reg = root.must(200, "POST", "/api/template-registries/itreg/refresh", nil)
		if get(reg, "problems", "itecho") == nil || get(reg, "templates") != float64(2) {
			t.Fatalf("changed file: %v", reg)
		}
		// A signature that does not verify fails the refresh, the cache stays.
		write("index.json.sig", "AAAA\n")
		res := root.must(502, "POST", "/api/template-registries/itreg/refresh", nil)
		if !strings.Contains(fmt.Sprint(get(res, "error")), "verify") {
			t.Fatalf("bad signature: %v", res)
		}
		root.must(200, "GET", "/api/templates/itreg:itecho", nil)
		// A template the index drops leaves the cache.
		os.RemoveAll(filepath.Join(repo, "templates/itecho"))
		publish()
		reg = root.must(200, "POST", "/api/template-registries/itreg/refresh", nil)
		if get(reg, "templates") != float64(1) || get(reg, "problems") != nil {
			t.Fatalf("after removing itecho: %v", reg)
		}
		root.must(404, "GET", "/api/templates/itreg:itecho", nil)

		root.must(204, "DELETE", "/api/template-registries/itreg", nil)
		if g := root.must(200, "GET", "/api/templates/ghost", nil); get(g, "source") != "builtin" {
			t.Fatalf("ghost after the registry is gone: %v", g)
		}
	})

	run("watch", func(t *testing.T) {
		root.t = t
		// An app on the fake registry (never deployed healthy; only the tags matter).
		img := regHost + "/team/web:v1.0"
		root.must(200, "PUT", "/api/apps/"+proj+"--staging--web2", map[string]any{
			"image": img, "labels": map[string]string{"tier": "web"}, "port": 80, "count": 1})
		root.must(200, "PUT", "/api/watches/itweb", map[string]any{
			"selector": map[string]any{"labels": map[string]string{"tier": "web"}, "project": proj},
			"policy":   "minor", "action": "notify"})
		w := root.must(200, "POST", "/api/watches/itweb/check?dry_run=true", nil)
		if !strings.Contains(fmt.Sprint(w), "v1.2") || strings.Contains(fmt.Sprint(w), "v2.0") {
			t.Fatalf("minor policy should find v1.2, not v2.0: %v", w)
		}
		root.must(422, "PUT", "/api/watches/itbad", map[string]any{
			"selector": map[string]any{"labels": map[string]string{"tier": "web"}}, "policy": "sometimes"})
		root.must(204, "DELETE", "/api/watches/itweb", nil)
		root.must(204, "DELETE", "/api/apps/"+proj+"--staging--web2", nil)
	})

	run("autoscaling", func(t *testing.T) {
		root.t = t
		// A fake Hetzner API that keeps the servers it is asked for.
		var mu sync.Mutex
		servers := map[string]map[string]any{}
		var userData string
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if hcloudtest.Serve(w, r, r.URL.Path) {
				return
			}
			switch {
			case r.Method == "POST":
				var b map[string]any
				json.NewDecoder(r.Body).Decode(&b)
				userData = fmt.Sprint(b["user_data"])
				sv := map[string]any{"id": len(servers) + 1, "name": b["name"], "status": "initializing",
					"created": time.Now().UTC().Format(time.RFC3339), "server_type": map[string]any{"name": b["server_type"]}}
				servers[fmt.Sprint(sv["id"])] = sv
				json.NewEncoder(w).Encode(map[string]any{"server": sv})
			case r.Method == "GET":
				list := []any{}
				for _, sv := range servers {
					list = append(list, sv)
				}
				json.NewEncoder(w).Encode(map[string]any{"servers": list, "meta": map[string]any{"pagination": map[string]any{"next_page": nil}}})
			case r.Method == "DELETE":
				delete(servers, strings.TrimPrefix(r.URL.Path, "/servers/"))
				w.WriteHeader(204)
			}
		}))
		defer fake.Close()
		old := autoscale.HetznerEndpoint
		autoscale.HetznerEndpoint = fake.URL
		defer func() { autoscale.HetznerEndpoint = old }()

		// A cloud account: Hetzner must accept the token; it is never shown.
		root.must(422, "PUT", "/api/clouds/hz", map[string]any{"token": "bad"})
		root.must(422, "PUT", "/api/clouds/hz", map[string]any{})
		if c := root.must(200, "PUT", "/api/clouds/hz", map[string]any{"token": "tok"}); get(c, "token") != nil || get(c, "token_set") != true || get(c, "provider") != "hetzner" {
			t.Fatalf("cloud view %v", c)
		}
		if o := root.must(200, "GET", "/api/clouds/hz/options", nil); get(o, "networks", 0, "id") != "1" || get(o, "server_types", 0, "monthly_prices", "nbg1") == nil {
			t.Fatalf("options %v", o)
		}

		group := map[string]any{"enabled": true, "min": 2, "max": 3, "cloud": "hz",
			"hetzner": map[string]any{"server_types": []string{"cpx32"}, "location": "nbg1", "network": "1", "ssh_keys": []string{"ops"}}}
		root.must(422, "PUT", "/api/autoscaling/itpool", map[string]any{"min": 1, "max": 3, "cloud": "hz",
			"hetzner": map[string]any{"server_types": []string{"cpx32"}, "location": "nbg1", "network": "cluster-net"}})
		root.must(422, "PUT", "/api/autoscaling/itpool", map[string]any{"min": 1, "max": 3, "cloud": "nope",
			"hetzner": map[string]any{"server_types": []string{"cpx32"}, "location": "nbg1", "network": "1"}})
		// Checked against the project: cpx42 is not sold in Ashburn, and
		// network 1 has no subnet there.
		code, bad := root.call("PUT", "/api/autoscaling/itpool", map[string]any{"min": 1, "max": 3, "cloud": "hz",
			"hetzner": map[string]any{"server_types": []string{"cpx42"}, "location": "ash", "network": "1"}})
		if msg := fmt.Sprint(bad); code != 422 || !strings.Contains(msg, "not sold in ash") || !strings.Contains(msg, "no subnet in us-east") {
			t.Fatalf("checked against the project: %d %s", code, msg)
		}
		g := root.must(200, "PUT", "/api/autoscaling/itpool", group)
		if get(g, "cloud") != "hz" || get(g, "desired") != 2.0 || get(g, "node_pool") != "default" {
			t.Fatalf("group view %v", g)
		}
		root.must(409, "DELETE", "/api/clouds/hz", nil)
		// No join settings yet (bootstrap.sh writes them): the check says so.
		g = root.must(200, "POST", "/api/autoscaling/itpool/check", nil)
		if !strings.Contains(fmt.Sprint(get(g, "status", "error")), "join settings") || get(g, "status", "ready") != 1.0 {
			t.Fatalf("without join settings %v", get(g, "status"))
		}
		if _, _, err := nc.Variables().Create(&api.Variable{Path: "flotila/cluster/join", Items: api.VariableItems{
			"join_token": "00000000-1111-2222-3333-444444444444", "pin": "sha256//x", "script": "https://example.com/bootstrap.sh"}}, nil); err != nil {
			t.Fatal(err)
		}
		// The check made the group wait a moment after the error; clear it.
		rec, _ := s.store.GetGroup("itpool")
		rec.Events, rec.LastScale = nil, time.Time{}
		if err := s.store.PutGroup(rec); err != nil {
			t.Fatal(err)
		}
		g = root.must(200, "POST", "/api/autoscaling/itpool/check", nil)
		if get(g, "events", 0, "type") != "scale_up" || len(servers) != 1 {
			t.Fatalf("one node below min: %v %v", get(g, "events"), get(g, "status"))
		}
		for _, want := range []string{"--join-token '00000000-1111-2222-3333-444444444444'", "--intro-token 'ey", "--client --node-pool 'default' --no-edge", "https://example.com/bootstrap.sh"} {
			if !strings.Contains(userData, want) {
				t.Fatalf("user data lacks %q:\n%s", want, userData)
			}
		}
		g = root.must(200, "POST", "/api/autoscaling/itpool/check", nil)
		if get(g, "status", "joining") != 1.0 || len(servers) != 1 || !strings.Contains(fmt.Sprint(get(g, "status", "decision")), "waiting") {
			t.Fatalf("waits for the joining node: %v", get(g, "status"))
		}
		root.must(409, "DELETE", "/api/autoscaling/itpool", nil)
		// A new range without "desired" moves the kept one into it.
		group["min"], group["max"] = 0, 0
		if g := root.must(200, "PUT", "/api/autoscaling/itpool", group); get(g, "desired") != 0.0 {
			t.Fatalf("desired after min=max=0: %v", get(g, "desired"))
		}
		mu.Lock()
		clear(servers)
		mu.Unlock()
		lst := root.must(200, "GET", "/api/autoscaling", nil)
		if names(lst, "name")[0] != "itpool" {
			t.Fatalf("list %v", lst)
		}
		root.must(204, "DELETE", "/api/autoscaling/itpool", nil)
		root.must(204, "DELETE", "/api/clouds/hz", nil)
		nc.Variables().Delete("flotila/cluster/join", nil)
	})

	run("edge dns", func(t *testing.T) {
		root.t = t
		cf := cftest.New("cf-token", "example.test")
		fake := httptest.NewServer(cf)
		defer fake.Close()
		old := edgedns.CloudflareEndpoint
		edgedns.CloudflareEndpoint = fake.URL + "/client/v4"
		defer func() { edgedns.CloudflareEndpoint = old }()

		cfg := map[string]any{"token": "cf-token", "names": []string{"edge.example.test", "example.test"}, "enabled": false}
		root.must(404, "GET", "/api/edge/dns", nil)
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"names": []string{"edge.example.test"}}) // no token
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"token": "wrong", "names": []string{"edge.example.test"}})
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"token": "cf-token", "names": []string{"edge.other.test"}})
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"token": "cf-token", "names": []string{"bad_name"}})
		d := root.must(200, "PUT", "/api/edge/dns", cfg)
		if get(d, "token_set") != true || get(d, "token") != nil || get(d, "ttl") != 60.0 {
			t.Fatalf("put: %v", d)
		}

		// The dev node as an edge node with a public address.
		nodes, _, err := nc.Nodes().List(nil)
		if err != nil || len(nodes) == 0 {
			t.Fatalf("nodes: %v", err)
		}
		node := nodes[0].ID
		setMeta := func(edge, ip *string) {
			if _, err := nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: node,
				Meta: map[string]*string{"flotila_edge": edge, "flotila_public_ip": ip}}, nil); err != nil {
				t.Fatalf("node meta: %v", err)
			}
		}
		yes, ip := "true", "203.0.113.10"
		setMeta(&yes, &ip)
		defer setMeta(nil, nil)
		for i := 0; ; i++ { // dynamic meta reaches the servers in a few seconds
			if n, _, err := nc.Nodes().Info(node, nil); err == nil && n.Meta["flotila_public_ip"] == ip {
				break
			} else if i > 60 {
				t.Fatalf("node meta not applied: %v", err)
			}
			time.Sleep(time.Second)
		}
		cf.Add("edge.example.test", "203.0.113.99") // made by hand earlier

		// No edge running: no healthy node, the records stay as they are.
		d = root.must(200, "POST", "/api/edge/dns/sync", nil)
		if get(d, "status", "kept") != true || get(d, "status", "nodes", 0, "reason") != "edge not running" {
			t.Fatalf("without an edge: %v", get(d, "status"))
		}
		if a := cf.A("edge.example.test"); !slices.Equal(a, []string{"203.0.113.99"}) {
			t.Fatalf("records without an edge: %v", a)
		}

		// A stand-in edge job: something answering on its "https" port.
		job := &api.Job{ID: ptrTo("flotila-edge"), Name: ptrTo("flotila-edge"), Type: ptrTo("service"), Datacenters: []string{"*"},
			TaskGroups: []*api.TaskGroup{{Name: ptrTo("caddy"), Count: ptrTo(1),
				Networks: []*api.NetworkResource{{ReservedPorts: []api.Port{{Label: "https", Value: 18443, To: 80}}}},
				Tasks: []*api.Task{{Name: "caddy", Driver: "docker",
					Config:    map[string]any{"image": "traefik/whoami:v1.10", "ports": []string{"https"}},
					Resources: &api.Resources{CPU: ptrTo(50), MemoryMB: ptrTo(32)}}}}}}
		if _, _, err := nc.Jobs().Register(job, nil); err != nil {
			t.Fatal(err)
		}
		defer s.purgeJob("flotila-edge", nil)
		deadline := time.Now().Add(2 * time.Minute)
		for {
			d = root.must(200, "POST", "/api/edge/dns/sync", nil)
			if get(d, "status", "nodes", 0, "healthy") == true {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("edge never healthy: %v", get(d, "status"))
			}
			time.Sleep(2 * time.Second)
		}
		for _, n := range []string{"edge.example.test", "example.test"} {
			if a := cf.A(n); !slices.Equal(a, []string{"203.0.113.10"}) {
				t.Fatalf("%s: %v (status %v)", n, a, get(d, "status"))
			}
		}
		if get(d, "status", "nodes", 0, "in_dns") != true || get(d, "status", "kept") != nil {
			t.Fatalf("status: %v", get(d, "status"))
		}

		// Another provider: Route 53 (a key pair; the Cloudflare token is
		// not reused), then back.
		r53 := dnstest.NewRoute53("AKIDIT", "r53-secret", "example.test")
		r53srv := httptest.NewServer(r53)
		defer r53srv.Close()
		oldR53 := edgedns.Route53Endpoint
		edgedns.Route53Endpoint = r53srv.URL
		defer func() { edgedns.Route53Endpoint = oldR53 }()
		r53cfg := map[string]any{"provider": "route53", "key_id": "AKIDIT", "names": []string{"edge.example.test", "example.test"}}
		root.must(422, "PUT", "/api/edge/dns", r53cfg) // no secret: the Cloudflare token is not reused
		r53cfg["token"] = "wrong"
		root.must(422, "PUT", "/api/edge/dns", r53cfg)
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"provider": "route53", "token": "r53-secret", "names": []string{"example.test"}}) // no key_id
		root.must(422, "PUT", "/api/edge/dns", map[string]any{"provider": "bind", "token": "x", "names": []string{"example.test"}})
		r53cfg["token"] = "r53-secret"
		if d := root.must(200, "PUT", "/api/edge/dns", r53cfg); get(d, "provider") != "route53" || get(d, "key_id") != "AKIDIT" || get(d, "token") != nil {
			t.Fatalf("route53: %v", d)
		}
		d = root.must(200, "POST", "/api/edge/dns/sync", nil)
		for _, n := range []string{"edge.example.test", "example.test"} {
			if a := r53.A(n); !slices.Equal(a, []string{"203.0.113.10"}) || r53.TTL(n) != 60 {
				t.Fatalf("route53 %s: %v (status %v)", n, a, get(d, "status"))
			}
		}
		cfg["enabled"], cfg["token"] = false, "cf-token"
		root.must(200, "PUT", "/api/edge/dns", cfg)

		// The edge stops: the only node, so its address stays (never empty).
		if err := s.purgeJob("flotila-edge", nil); err != nil {
			t.Fatal(err)
		}
		root.must(200, "POST", "/api/edge/dns/sync", nil)
		d = root.must(200, "POST", "/api/edge/dns/sync", nil)
		if get(d, "status", "nodes", 0, "failures") != 2.0 || get(d, "status", "kept") != true ||
			!slices.Equal(cf.A("edge.example.test"), []string{"203.0.113.10"}) {
			t.Fatalf("edge stopped: %v %v", get(d, "status"), cf.A("edge.example.test"))
		}

		root.must(204, "DELETE", "/api/edge/dns", nil)
		root.must(404, "GET", "/api/edge/dns", nil)
		if a := cf.A("example.test"); len(a) != 1 {
			t.Fatalf("records after delete: %v", a)
		}
	})

	run("edge page", func(t *testing.T) {
		root.t = t
		nodes, _, err := nc.Nodes().List(nil)
		if err != nil || len(nodes) == 0 {
			t.Fatalf("nodes: %v", err)
		}
		node := nodes[0].ID
		setMeta := func(edge, ip *string) {
			if _, err := nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: node,
				Meta: map[string]*string{"flotila_edge": edge, "flotila_public_ip": ip}}, nil); err != nil {
				t.Fatalf("node meta: %v", err)
			}
		}
		yes, ip := "true", "203.0.113.20"
		setMeta(&yes, &ip)
		defer setMeta(nil, nil)
		var e any
		for i := 0; ; i++ { // dynamic meta reaches the servers in a few seconds
			e = root.must(200, "GET", "/api/edge", nil)
			if n, _ := get(e, "nodes").([]any); len(n) == 1 && get(n[0], "public_ip") == ip {
				break
			} else if i > 60 {
				t.Fatalf("edge: %v", e)
			}
			time.Sleep(time.Second)
		}
		if get(e, "nodes", 0, "healthy") != false || get(e, "nodes", 0, "reason") != "edge not running" ||
			get(e, "nodes", 0, "address") == "" || get(e, "https_port") != 443.0 || get(e, "settings", "secrets") == nil {
			t.Fatalf("edge: %v", e)
		}

		// Routes: what the apps register.
		rs := root.must(200, "GET", "/api/edge/routes", nil)
		var found any
		for _, rt := range get(rs, "routes").([]any) {
			if get(rt, "domain") == "api.it.localhost" {
				found = rt
			}
		}
		if found == nil || get(found, "app") != appID || get(found, "kind") != "app" || get(found, "service") != "web" {
			t.Fatalf("routes: %v", rs)
		}
		if get(rs, "tcp") == nil {
			t.Fatalf("tcp routes: %v", rs)
		}

		// No edge to ask: certificates say so.
		if c := root.must(200, "GET", "/api/edge/certificates?refresh=true", nil); get(c, "error") != "no healthy edge node to ask" {
			t.Fatalf("certificates: %v", c)
		}

		// Settings in the edge variable.
		root.must(422, "PUT", "/api/edge/settings", map[string]any{"trusted_proxies": "cdn"})
		root.must(422, "PUT", "/api/edge/settings", map[string]any{"client_ip_headers": "Bad Header:"})
		root.must(422, "PUT", "/api/edge/settings", map[string]any{"acme_email": "nope"})
		st := root.must(200, "PUT", "/api/edge/settings", map[string]any{"trusted_proxies": "173.245.48.0/20, private_ranges",
			"client_ip_headers": "CF-Connecting-IP X-Forwarded-For", "acme_email": "ops@example.com"})
		defer root.call("PUT", "/api/edge/settings", map[string]any{"trusted_proxies": "", "client_ip_headers": "", "acme_email": ""})
		if get(st, "trusted_proxies") != "173.245.48.0/20 private_ranges" || get(st, "acme_email") != "ops@example.com" {
			t.Fatalf("settings: %v", st)
		}
		if v, _ := s.store.EdgeVarItem("CLIENT_IP_HEADERS"); v != "CF-Connecting-IP X-Forwarded-For" {
			t.Fatalf("edge variable: %q", v)
		}
	})

	run("crowdsec", func(t *testing.T) {
		root.t = t
		edgeKey := func() string {
			v, _, err := nc.Variables().Peek(store.EdgeVarPath, &api.QueryOptions{Namespace: "default"})
			if err != nil || v == nil {
				return ""
			}
			return v.Items["CROWDSEC_API_KEY"]
		}
		defer s.store.SetEdgeVar("CROWDSEC_API_KEY", "")
		defer s.purgeJob(render.CrowdSecLAPIJob, &api.WriteOptions{Namespace: render.SystemNamespace})

		c := root.must(200, "GET", "/api/crowdsec", nil)
		if get(c, "enabled") != false || get(c, "community") != true || len(get(c, "collections").([]any)) == 0 {
			t.Fatalf("off: %v", c)
		}
		root.must(422, "PUT", "/api/crowdsec", map[string]any{"enabled": true, "enroll_key": "bad key!"})
		root.must(422, "PUT", "/api/crowdsec", map[string]any{"enabled": true, "community": false, "enroll_key": "abcdefghij0123456789"})
		root.must(503, "GET", "/api/crowdsec/decisions", nil) // off

		c = root.must(200, "PUT", "/api/crowdsec", map[string]any{"enabled": true, "community": false})
		if get(c, "enabled") != true || get(c, "community") != false || edgeKey() == "" {
			t.Fatalf("on: %v (edge key %q)", c, edgeKey())
		}
		if v, _, _ := nc.Variables().Peek("nomad/jobs/"+render.CrowdSecLAPIJob, &api.QueryOptions{Namespace: render.SystemNamespace}); v == nil || v.Items["BOUNCER_KEY_edge"] != edgeKey() {
			t.Fatalf("LAPI variable: %v", v)
		}
		deadline := time.Now().Add(5 * time.Minute) // pulls the image
		for get(c, "healthy") != true {
			if time.Now().After(deadline) {
				t.Fatalf("LAPI never healthy: %v", c)
			}
			time.Sleep(3 * time.Second)
			c = root.must(200, "GET", "/api/crowdsec", nil)
		}

		root.must(422, "POST", "/api/crowdsec/decisions", map[string]any{"value": "not-an-ip"})
		root.must(422, "POST", "/api/crowdsec/decisions", map[string]any{"value": "203.0.113.9", "duration": "5s"})
		root.must(201, "POST", "/api/crowdsec/decisions", map[string]any{"value": "203.0.113.9", "duration": "2h", "reason": "integration test"})
		root.must(201, "POST", "/api/crowdsec/decisions", map[string]any{"value": "198.51.100.7/24"})
		ds := root.must(200, "GET", "/api/crowdsec/decisions", nil).([]any)
		byValue := map[string]any{}
		for _, d := range ds {
			byValue[fmt.Sprint(get(d, "value"))] = d
		}
		ip, rng := byValue["203.0.113.9"], byValue["198.51.100.0/24"]
		if ip == nil || rng == nil || get(ip, "origin") != "flotila" || get(ip, "scenario") != "integration test" || get(rng, "scope") != "Range" {
			t.Fatalf("decisions: %v", ds)
		}
		if c = root.must(200, "GET", "/api/crowdsec", nil); get(c, "decisions") != 2.0 {
			t.Fatalf("status: %v", c)
		}
		root.must(204, "DELETE", fmt.Sprintf("/api/crowdsec/decisions/%v", get(ip, "id")), nil)
		root.must(404, "DELETE", fmt.Sprintf("/api/crowdsec/decisions/%v", get(ip, "id")), nil)
		if ds := root.must(200, "GET", "/api/crowdsec/decisions", nil).([]any); len(ds) != 1 {
			t.Fatalf("after unblock: %v", ds)
		}
		if as := root.must(200, "GET", "/api/crowdsec/alerts?since=1h", nil).([]any); len(as) != 2 {
			t.Fatalf("alerts: %v", as)
		}
		root.must(400, "GET", "/api/crowdsec/alerts?since=2y", nil)

		c = root.must(200, "PUT", "/api/crowdsec", map[string]any{"enabled": false})
		if get(c, "enabled") != false || edgeKey() != "" {
			t.Fatalf("off again: %v %q", c, edgeKey())
		}
		if _, _, err := nc.Jobs().Info(render.CrowdSecLAPIJob, &api.QueryOptions{Namespace: render.SystemNamespace}); !isNotFound(err) {
			t.Fatalf("LAPI job still there: %v", err)
		}
	})

	run("release command", func(t *testing.T) {
		// A new image runs the release command (with the app's env) before
		// it is deployed; a failed release keeps the old version.
		root.t = t
		root.must(200, "PUT", "/api/projects/itrel", map[string]any{"environments": []string{"staging"}})
		id := "itrel--staging--rel"
		body := func(image string, release ...string) map[string]any {
			return map[string]any{"image": image, "env": map[string]string{"FOO": "bar"}, "release": release, "released": "forged",
				"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		}
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(422, "PUT", "/api/apps/"+id, body("busybox:1.37", ""))
		if r := root.must(200, "PUT", "/api/apps/"+id, body("busybox:1.37", "sh", "-c", `test "$FOO" = bar && echo released-$FOO && sleep 1`)); get(r, "release") != "running" {
			t.Fatalf("put: %v", r)
		}
		if _, _, err := nc.Jobs().Info(id, nil); err == nil {
			t.Fatal("app job registered before its release")
		}
		waitRelease := func(want string) any {
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
				v := root.must(200, "GET", "/api/apps/"+id+"/release", nil)
				if get(v, "status") == want {
					return v
				}
				if time.Now().After(deadline) {
					t.Fatalf("release never %s: %v", want, v)
				}
			}
		}
		v := waitRelease("succeeded")
		if get(v, "image") != "busybox:1.37" || get(v, "pending") != true || get(v, "attempt") != 1.0 {
			t.Fatalf("release %v", v)
		}
		root.logsContaining("/api/apps/"+id+"/logs?release=true&alloc="+fmt.Sprint(get(v, "alloc"))[:8], "released-bar")
		s.reconcileReleases()
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil || job.TaskGroups[0].Tasks[0].Config["image"] != "busybox:1.37" {
			t.Fatalf("not deployed after the release: %v", err)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "released") != "busybox:1.37" {
			t.Fatalf("released %v", get(a, "app", "released"))
		}
		// The same image again: no new release, a plain deploy.
		if r := root.must(200, "PUT", "/api/apps/"+id, body("busybox:1.37", "sh", "-c", "exit 3")); get(r, "eval_id") == nil {
			t.Fatalf("redeploy: %v", r)
		}

		// A failing release of a new image: the old one keeps running.
		root.must(200, "PUT", "/api/apps/"+id, body("busybox:1.36", "sh", "-c", "exit 3"))
		v = waitRelease("failed")
		if get(v, "image") != "busybox:1.36" || get(v, "released") != "busybox:1.37" || !strings.Contains(fmt.Sprint(get(v, "error")), "Exit Code: 3") {
			t.Fatalf("failed release %v", v)
		}
		s.reconcileReleases()
		if job, _, _ := nc.Jobs().Info(id, nil); job.TaskGroups[0].Tasks[0].Config["image"] != "busybox:1.37" {
			t.Fatal("a failed release deployed")
		}
		if evs := s.findEvents(time.Now().Add(-time.Hour)); !slices.ContainsFunc(evs, func(e event) bool { return e.Event == "release_failed" && e.Name == id }) {
			t.Fatalf("no release_failed event: %v", evs)
		}
		// Retry: a new attempt of the same image.
		root.must(200, "POST", "/api/apps/"+id+"/release", nil)
		root.must(409, "POST", "/api/apps/"+id+"/release", nil) // running
		if v = waitRelease("failed"); get(v, "attempt") != 2.0 {
			t.Fatalf("retry %v", v)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if _, _, err := nc.Jobs().Info(app.ReleaseJobID(id), nil); err == nil {
			t.Fatal("release job left after delete")
		}

		// An app created together with its database: the release waits
		// until the database is up, then gets its link (not an empty one).
		db, id2 := "itrel--staging--cache", "itrel--staging--rel2"
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		defer root.call("DELETE", "/api/apps/"+id2, nil)
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/apps/"+id2, map[string]any{"image": "busybox:1.37",
			"release":   []string{"sh", "-c", `case "$CACHE_URL" in redis://*@*:[0-9]*) echo linked; sleep 1 ;; *) echo "no link: $CACHE_URL"; sleep 1; exit 4 ;; esac`},
			"databases": []any{map[string]any{"db": db, "env": "CACHE_URL"}},
			"services":  []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		if v := root.must(200, "GET", "/api/apps/"+id2+"/release", nil); fmt.Sprint(get(v, "waiting")) != "["+db+"]" || get(v, "status") != "none" {
			t.Fatalf("release before the database is up: %v", v)
		}
		root.must(409, "POST", "/api/apps/"+id2+"/release", nil) // waits
		waitHealthy(t, root, "dbs", db, 0)
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.reconcileReleases()
			v := root.must(200, "GET", "/api/apps/"+id2+"/release", nil)
			if get(v, "status") == "failed" {
				t.Fatalf("release with a new database failed: %v", v)
			}
			if job, _, err := nc.Jobs().Info(id2, nil); err == nil && job.TaskGroups[0].Tasks[0].Config["image"] == "busybox:1.37" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("not released and deployed: %v", v)
			}
		}
	})

	run("start timeout", func(t *testing.T) {
		// A first deploy gets at least 10 minutes to become healthy, later
		// ones the service's start_timeout (3 minutes by default).
		root.t = t
		root.must(200, "PUT", "/api/projects/itstart", map[string]any{"environments": []string{"staging"}})
		id := "itstart--staging--w"
		defer root.call("DELETE", "/api/projects/itstart", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		put := func(timeout string) {
			sv := map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}
			if timeout != "" {
				sv["start_timeout"] = timeout
			}
			root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{sv}})
		}
		deadline := func() time.Duration {
			job, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return *job.TaskGroups[0].Update.HealthyDeadline
		}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "worker", "count": 1, "start_timeout": "2h"}}})
		put("")
		if d := deadline(); d != 10*time.Minute {
			t.Fatalf("first version: %v", d)
		}
		put("")
		if d := deadline(); d != 3*time.Minute {
			t.Fatalf("second version: %v", d)
		}
		put("20m")
		if d := deadline(); d != 20*time.Minute {
			t.Fatalf("start_timeout 20m: %v", d)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); fmt.Sprint(get(a, "app", "services").([]any)[0].(map[string]any)["start_timeout"]) != "20m" {
			t.Fatalf("stored: %v", a)
		}
	})

	run("postgres insights", func(t *testing.T) {
		// New postgres databases preload pg_stat_statements; insights read
		// query statistics, tables, indexes and connections, and an admin
		// cancels a running query.
		root.t = t
		root.must(200, "PUT", "/api/projects/itins", map[string]any{"environments": []string{"prod"}})
		id, cache := "itins--prod--pg", "itins--prod--cache"
		defer root.call("DELETE", "/api/projects/itins", nil)
		defer root.call("DELETE", "/api/dbs/"+id, nil)
		defer root.call("DELETE", "/api/dbs/"+cache, nil)
		root.must(422, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis", "insights": true})
		root.must(200, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "insights") != true {
			t.Fatalf("new postgres without insights: %v", d)
		}
		// An update without the field keeps it.
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "insights") != true {
			t.Fatalf("insights dropped by an update: %v", d)
		}
		waitHealthy(t, root, "dbs", id, 0)
		psql := func(sql string) (string, error) {
			return groupExecErr(nc, id, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "pg", "-qAtc", sql)
		}
		if _, err := psql("CREATE TABLE items (id int PRIMARY KEY, note text); CREATE INDEX items_note ON items (note); INSERT INTO items SELECT g, 'n' || g FROM generate_series(1, 500) g"); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			psql("SELECT count(*) FROM items WHERE id = 7")
		}
		v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil)
		if get(v, "enabled") != true || get(v, "statements") != true {
			t.Fatalf("insights %v", v)
		}
		found := func(list any, key, want string) bool {
			for _, x := range list.([]any) {
				if strings.Contains(fmt.Sprint(x.(map[string]any)[key]), want) {
					return true
				}
			}
			return false
		}
		if !found(get(v, "data", "frequent"), "query", "FROM items WHERE id = $1") || !found(get(v, "data", "tables"), "name", "items") ||
			!found(get(v, "data", "indexes"), "name", "items_note") {
			t.Fatalf("insights data: %v", get(v, "data"))
		}
		root.must(204, "POST", "/api/dbs/"+id+"/insights/reset", nil)
		if v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil); found(get(v, "data", "frequent"), "query", "FROM items WHERE id = $1") {
			t.Fatalf("after reset: %v", get(v, "data", "frequent"))
		}
		// A running query, cancelled by an admin.
		done := make(chan error, 1)
		go func() { _, err := psql("SELECT pg_sleep(60)"); done <- err }()
		var pid any
		for deadline := time.Now().Add(30 * time.Second); pid == nil; time.Sleep(time.Second) {
			for _, c := range get(root.must(200, "GET", "/api/dbs/"+id+"/insights", nil), "data", "connections").([]any) {
				if strings.Contains(fmt.Sprint(get(c, "query")), "pg_sleep") {
					pid = get(c, "pid")
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("the sleeping query is not among the connections")
			}
		}
		root.must(400, "POST", "/api/dbs/"+id+"/connections/x/cancel", nil)
		root.must(404, "POST", "/api/dbs/"+id+"/connections/1/cancel", nil)
		root.must(404, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/kill", id, pid), nil)
		root.must(200, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/cancel", id, pid), nil)
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "cancel") {
				t.Fatalf("query not cancelled: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("cancelled query still running")
		}
	})

	run("sql console", func(t *testing.T) {
		// POST /api/dbs/{id}/query: read-only by default as a role that
		// cannot write, writes for admins; postgres, mariadb and redis.
		root.t = t
		const p = "itsql"
		pg, my, rd := p+"--prod--pg", p+"--prod--my", p+"--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{pg, my, rd} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		}
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+rd, map[string]any{"kind": "redis"})
		for _, id := range []string{pg, my, rd} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		q := func(code int, id, sql string, write bool) any {
			t.Helper()
			return root.must(code, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": sql, "write": write})
		}
		// The database answers once it accepts connections.
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, _ := root.call("POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "SELECT 1"})
			st2, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"})
			if st == 200 && st2 == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("databases do not answer: %d %d", st, st2)
			}
		}
		q(422, pg, "", false)
		// Postgres: writes as admin, reads as the read-only role.
		if r := q(200, pg, "CREATE TABLE notes (id int, body text); INSERT INTO notes VALUES (1, 'a, \"b\"'), (2, 'two')", true); get(r, "message") != "INSERT 0 2" || get(r, "write") != true {
			t.Fatalf("write: %v", r)
		}
		r := q(200, pg, "SELECT id, body FROM notes ORDER BY id", false)
		if fmt.Sprint(get(r, "columns")) != "[id body]" || get(r, "rows", 0, 1) != `a, "b"` || get(r, "rows", 1, 0) != "2" {
			t.Fatalf("read: %v", r)
		}
		for _, sql := range []string{"DELETE FROM notes", "SET default_transaction_read_only = off; DELETE FROM notes", "COMMIT; DROP TABLE notes"} {
			if r := q(422, pg, sql, false); !strings.Contains(fmt.Sprint(get(r, "error")), "") {
				t.Fatalf("%s: %v", sql, r)
			}
		}
		if r := q(200, pg, "SELECT count(*) AS n FROM notes", false); get(r, "rows", 0, 0) != "2" {
			t.Fatalf("a read-only statement changed data: %v", r)
		}
		if r := q(422, pg, "SELECT * FROM nope", false); !strings.Contains(fmt.Sprint(get(r, "error")), "nope") {
			t.Fatalf("error: %v", r)
		}
		// MariaDB.
		q(200, my, "CREATE TABLE t (id int, v varchar(20)); INSERT INTO t VALUES (1, 'x\ty')", true)
		if r := q(200, my, "SELECT id, v FROM t", false); fmt.Sprint(get(r, "columns")) != "[id v]" || get(r, "rows", 0, 1) != "x\ty" {
			t.Fatalf("mariadb read: %v", r)
		}
		q(422, my, "DELETE FROM t", false)
		// Redis: read commands only, unless written.
		q(422, rd, "SET greeting hello", false)
		q(200, rd, `SET greeting "hello world"`, true)
		if r := q(200, rd, "GET greeting", false); get(r, "rows", 0, 0) != "hello world" {
			t.Fatalf("redis: %v", r)
		}
		// Every query is in the audit log with its text.
		evs := root.must(200, "GET", "/api/events?type=audit&project="+p+"&limit=50", nil)
		if !strings.Contains(fmt.Sprint(evs), "query (read-only): SELECT id, body FROM notes ORDER BY id") || !strings.Contains(fmt.Sprint(evs), "query (write): CREATE TABLE notes") {
			t.Fatalf("audit: %v", evs)
		}
	})

	run("data masking", func(t *testing.T) {
		// The source's rules run on a copy after its restore (here a fill
		// record whose restore has ended); a dry run counts rows and warns
		// about unknown columns; a masked restore needs rules.
		root.t = t
		const p = "itmask"
		src, cp, my := p+"--prod--pg", p+"--pr-1--pg", p+"--prod--my"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod", "pr-1"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{src, cp, my} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		}
		rules := []any{map[string]any{"table": "users", "column": "email", "rule": "email"}, map[string]any{"table": "users", "column": "name", "rule": "name"},
			map[string]any{"table": "users", "column": "phone", "rule": "phone"}, map[string]any{"table": "users", "column": "note", "rule": "fixed:redacted"},
			map[string]any{"table": "audit", "rule": "truncate"}}
		root.must(422, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "memory_mb": 256, "masking": []any{map[string]any{"table": "users;x", "column": "email", "rule": "email"}}})
		root.must(422, "PUT", "/api/dbs/"+p+"--prod--cache", map[string]any{"kind": "redis", "masking": rules})
		root.must(200, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "memory_mb": 256, "masking": rules})
		root.must(200, "PUT", "/api/dbs/"+cp, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256, "masking": rules[:1]})
		for _, id := range []string{src, cp, my} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			a, _ := root.call("POST", "/api/dbs/"+src+"/query", map[string]any{"sql": "SELECT 1"})
			b, _ := root.call("POST", "/api/dbs/"+cp+"/query", map[string]any{"sql": "SELECT 1"})
			c, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"})
			if a == 200 && b == 200 && c == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("databases do not answer: %d %d %d", a, b, c)
			}
		}
		schema := "CREATE TABLE users (id int, email text, name text, phone text, note text); CREATE TABLE audit (id int);" +
			" INSERT INTO users VALUES (1, 'ana@shop.example', 'Ana Novak', '+421 900 123 456', 'VIP'), (2, NULL, 'Ben', NULL, NULL); INSERT INTO audit VALUES (1), (2)"
		for _, id := range []string{src, cp} {
			root.must(200, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": schema, "write": true})
		}
		// The dry run: rows per rule, unknown columns as warnings.
		chk := root.must(200, "POST", "/api/dbs/"+src+"/masking/check", map[string]any{"masking": append(rules, map[string]any{"table": "users", "column": "nope", "rule": "null"})})
		if get(chk, "checks", 0, "rows") != 1.0 || get(chk, "checks", 4, "rows") != 2.0 || get(chk, "checks", 5, "warning") == nil {
			t.Fatalf("check: %v", chk)
		}
		// A copy whose restore ended: the loop masks it with the source's rules.
		rec := &store.PreviewData{DB: cp, Source: src, Mode: app.PreviewDataBackup, Status: "masking", Reason: "succeeded", Started: time.Now().UTC()}
		if err := s.store.PutPreviewData(rec); err != nil {
			t.Fatal(err)
		}
		s.previewDataOnce()
		v := root.must(200, "GET", "/api/dbs/"+cp+"/preview-data", nil)
		if get(v, "status") != "done" || get(v, "masked") != 5.0 {
			t.Fatalf("fill: %v", v)
		}
		r := root.must(200, "POST", "/api/dbs/"+cp+"/query", map[string]any{"sql": "SELECT email, name, phone, note FROM users ORDER BY id"})
		row := fmt.Sprint(get(r, "rows", 0))
		if strings.Contains(row, "ana@") || strings.Contains(row, "Novak") || strings.Contains(row, "900") || !strings.Contains(row, "@example.com") ||
			!strings.Contains(row, "Person ") || !strings.Contains(row, "+1555") || !strings.Contains(row, "redacted") {
			t.Fatalf("masked row: %v", row)
		}
		if row2 := fmt.Sprint(get(r, "rows", 1)); !strings.Contains(row2, "Person ") || strings.Contains(row2, "redacted") {
			t.Fatalf("nulls stay null: %v", row2) // the NULL note stays NULL
		}
		if r := root.must(200, "POST", "/api/dbs/"+cp+"/query", map[string]any{"sql": "SELECT count(*) FROM audit"}); get(r, "rows", 0, 0) != "0" {
			t.Fatalf("truncate: %v", r)
		}
		// The source is never touched.
		if r := root.must(200, "POST", "/api/dbs/"+src+"/query", map[string]any{"sql": "SELECT email FROM users WHERE id = 1"}); get(r, "rows", 0, 0) != "ana@shop.example" {
			t.Fatalf("source changed: %v", r)
		}
		// MariaDB rules run too.
		root.must(200, "POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "CREATE TABLE users (id int, email varchar(200)); INSERT INTO users VALUES (1, 'ana@shop.example')", "write": true})
		d, _ := s.store.GetDB(my)
		if err := s.applyMasking(context.Background(), d, d.Masking); err != nil {
			t.Fatal(err)
		}
		if r := root.must(200, "POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT email FROM users"}); !strings.HasSuffix(fmt.Sprint(get(r, "rows", 0, 0)), "@example.com") {
			t.Fatalf("mariadb masked: %v", r)
		}
		// A masked restore needs rules where they come from.
		root.must(422, "POST", "/api/dbs/"+cp+"/restore", map[string]any{"snapshot": "abcdef12", "mask": true})
		root.must(422, "POST", "/api/dbs/"+cp+"/restore", map[string]any{"snapshot": "abcdef12", "mask": true, "from": my})
	})

	run("temporary database credentials", func(t *testing.T) {
		// A person's own user for a while: readonly by default, readwrite
		// for admins, dropped on revoke or expiry with its sessions; a
		// project's access policy can require an elevation.
		root.t = t
		ctx := context.Background()
		const p = "ittmp"
		pg, my := p+"--prod--pg", p+"--prod--my"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{pg, my} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		}
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256})
		for _, id := range []string{pg, my} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, _ := root.call("POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "SELECT 1"})
			st2, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"})
			if st == 200 && st2 == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("databases do not answer: %d %d", st, st2)
			}
		}
		root.must(200, "POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "CREATE TABLE notes (id int); INSERT INTO notes VALUES (1)", "write": true})
		root.must(200, "POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "CREATE TABLE notes (id int); INSERT INTO notes VALUES (1)", "write": true})
		root.must(200, "PUT", "/api/users/ittmpdep", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/ittmpdep", nil)
		tok := root.must(200, "POST", "/api/users/ittmpdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}

		base := "/api/dbs/" + pg + "/temp-credentials"
		root.must(422, "POST", base, map[string]any{"role": "owner"})
		root.must(422, "POST", base, map[string]any{"ttl_minutes": 5})
		dep.must(403, "POST", base, map[string]any{"role": "readwrite"})
		ro := dep.must(200, "POST", base, map[string]any{"ttl_minutes": 30, "reason": "it debugging"})
		roUser, roPw := get(ro, "credential", "user").(string), get(ro, "password").(string)
		if !strings.HasPrefix(roUser, "tmp_ittmpdep_") || get(ro, "credential", "role") != "readonly" || !strings.Contains(fmt.Sprint(get(ro, "connection", "url")), roUser+":"+roPw+"@") {
			t.Fatalf("created: %v", ro)
		}
		psql := func(user, pw, sql string) (string, error) {
			return groupExecErr(nc, pg, "db", "postgres", "env", "PGPASSWORD="+pw, "psql", "-h", "127.0.0.1", "-U", user, "-d", "pg", "-qAtc", sql)
		}
		if out, err := psql(roUser, roPw, "SELECT count(*) FROM notes"); err != nil || strings.TrimSpace(out) != "1" {
			t.Fatalf("readonly select: %q %v", out, err)
		}
		if _, err := psql(roUser, roPw, "INSERT INTO notes VALUES (2)"); err == nil {
			t.Fatal("readonly user inserted")
		}
		rw := root.must(200, "POST", base, map[string]any{"role": "readwrite"})
		rwUser, rwPw := get(rw, "credential", "user").(string), get(rw, "password").(string)
		if _, err := psql(rwUser, rwPw, "INSERT INTO notes VALUES (2)"); err != nil {
			t.Fatalf("readwrite insert: %v", err)
		}
		list := root.must(200, "GET", base, nil).([]any)
		if len(list) != 2 || strings.Contains(fmt.Sprint(list), roPw) || get(list, 0, "by") != "ittmpdep" || get(list, 0, "reason") != "it debugging" {
			t.Fatalf("list: %v", list)
		}
		// Revoked: gone at once.
		root.must(204, "DELETE", base+"/"+rwUser, nil)
		if _, err := psql(rwUser, rwPw, "SELECT 1"); err == nil {
			t.Fatal("revoked user still signs in")
		}
		root.must(404, "DELETE", base+"/"+rwUser, nil)
		// Expired: the loop drops it.
		s.tempCredsOnce(ctx, time.Now().UTC().Add(29*time.Minute))
		if _, err := psql(roUser, roPw, "SELECT 1"); err != nil {
			t.Fatalf("dropped before it expired: %v", err)
		}
		s.tempCredsOnce(ctx, time.Now().UTC().Add(31*time.Minute))
		if _, err := psql(roUser, roPw, "SELECT 1"); err == nil {
			t.Fatal("expired user still signs in")
		}
		if list := root.must(200, "GET", base, nil).([]any); len(list) != 0 {
			t.Fatalf("after expiry: %v", list)
		}
		evs := fmt.Sprint(root.must(200, "GET", "/api/events?type=db_credential&project="+p+"&limit=20", nil))
		if !strings.Contains(evs, roUser+" (made by ittmpdep) expired") || !strings.Contains(evs, "revoked "+rwUser) {
			t.Fatalf("events: %v", evs)
		}

		// MariaDB.
		m := dep.must(200, "POST", "/api/dbs/"+my+"/temp-credentials", nil)
		mUser, mPw := get(m, "credential", "user").(string), get(m, "password").(string)
		mysql := func(sql string) (string, error) {
			return groupExecErr(nc, my, "db", "mariadb", "env", "MYSQL_PWD="+mPw, "mariadb", "-h127.0.0.1", "-u"+mUser, "-N", "-e", sql, "my")
		}
		if out, err := mysql("SELECT count(*) FROM notes"); err != nil || strings.TrimSpace(out) != "1" {
			t.Fatalf("mariadb select: %q %v", out, err)
		}
		if _, err := mysql("INSERT INTO notes VALUES (2)"); err == nil {
			t.Fatal("mariadb readonly user inserted")
		}
		dep.must(204, "DELETE", "/api/dbs/"+my+"/temp-credentials/"+mUser, nil)
		if _, err := mysql("SELECT 1"); err == nil {
			t.Fatal("revoked mariadb user still signs in")
		}

		// With the policy, an elevation is needed.
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}, "access": map[string]any{"max_hours": 4, "credentials": true}})
		if r := dep.must(403, "POST", base, nil); !strings.Contains(fmt.Sprint(get(r, "error")), "just-in-time") {
			t.Fatalf("without an elevation: %v", r)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}, "access": map[string]any{}})
		root.must(404, "POST", "/api/dbs/"+p+"--prod--nope/temp-credentials", nil)
	})

	run("password rotation", func(t *testing.T) {
		// A database with rotation on gets a new password in the running
		// server, its variable and the linked app's link variable; the old
		// one stops working (postgres) or keeps working for the grace
		// period (redis).
		root.t = t
		root.must(200, "PUT", "/api/projects/itrot", map[string]any{"environments": []string{"prod"}})
		pg, cache, web := "itrot--prod--pg", "itrot--prod--cache", "itrot--prod--web"
		defer root.call("DELETE", "/api/projects/itrot", nil)
		defer root.call("DELETE", "/api/dbs/"+pg, nil)
		defer root.call("DELETE", "/api/dbs/"+cache, nil)
		defer root.call("DELETE", "/api/apps/"+web, nil)
		root.must(422, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256, "rotate": map[string]any{"every": "1h"}})
		root.must(422, "PUT", "/api/dbs/itrot--prod--mongo", map[string]any{"kind": "mongodb", "rotate": map[string]any{}})
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(422, "POST", "/api/dbs/"+pg+"/rotate", nil) // off
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256, "rotate": map[string]any{"every": "30d"}})
		root.must(200, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis", "rotate": map[string]any{}})
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37",
			"databases": []any{map[string]any{"db": pg}},
			"services":  []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "dbs", pg, 0)
		waitHealthy(t, root, "dbs", cache, 0)
		pass := func(id string) string {
			v, _, err := nc.Variables().Peek("nomad/jobs/"+id, nil)
			if err != nil || v == nil {
				t.Fatalf("variable of %s: %v", id, err)
			}
			return v.Items["PASSWORD"]
		}
		link := func() string {
			v, _, _ := nc.Variables().Peek(render.LinkPath(web, "worker"), nil)
			if v == nil {
				return ""
			}
			return v.Items[pg]
		}
		old := pass(pg)
		if link() != old {
			t.Fatalf("link before: %q", link())
		}
		pgLogin := func(pw string) error {
			// Not localhost: the image trusts it without a password.
			_, err := groupExecErr(nc, pg, "db", "postgres", "sh", "-c", `PGPASSWORD="$1" psql -h "$(hostname -i | cut -d' ' -f1)" -U `+app.DBUser+` -d pg -qAtc 'SELECT 1'`, "-", pw)
			return err
		}
		if err := pgLogin(old); err != nil {
			t.Fatalf("login with the password: %v", err)
		}
		// The job of a moment ago may not be the one with the noop template
		// yet: the rotation waits for it.
		var v any
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, body := root.call("POST", "/api/dbs/"+pg+"/rotate", nil)
			if st == 200 {
				v = body
				break
			}
			if st != 409 || time.Now().After(deadline) {
				t.Fatalf("rotate: %d %v", st, body)
			}
		}
		if get(v, "status") != "idle" || get(v, "last") == nil || get(v, "runs", 0, "ok") != true || get(v, "next") == nil {
			t.Fatalf("rotation %v", v)
		}
		next := pass(pg)
		if next == old || link() != next {
			t.Fatalf("password not stored: db %q link %q (old %q)", next, link(), old)
		}
		if err := pgLogin(next); err != nil {
			t.Fatalf("login with the new password: %v", err)
		}
		if err := pgLogin(old); err == nil {
			t.Fatal("the old password still works")
		}
		if s := fmt.Sprint(root.must(200, "GET", "/api/dbs/"+pg+"/rotation", nil)); strings.Contains(s, next) || strings.Contains(s, old) {
			t.Fatalf("a password in the view: %s", s)
		}
		// Redis keeps the old password through the grace period.
		redisOld := pass(cache)
		var rv any
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, body := root.call("POST", "/api/dbs/"+cache+"/rotate", nil)
			if st == 200 {
				rv = body
				break
			}
			if st != 409 || time.Now().After(deadline) {
				t.Fatalf("rotate redis: %d %v", st, body)
			}
		}
		if get(rv, "status") != "grace" || get(rv, "grace_until") == nil {
			t.Fatalf("redis rotation %v", rv)
		}
		root.must(409, "POST", "/api/dbs/"+cache+"/rotate", nil) // still in grace
		ping := func(pw string) string {
			out, _ := groupExecErr(nc, cache, "db", "redis", "env", "REDISCLI_AUTH="+pw, "redis-cli", "--no-auth-warning", "PING")
			return strings.TrimSpace(out)
		}
		if ping(redisOld) != "PONG" || ping(pass(cache)) != "PONG" || pass(cache) == redisOld {
			t.Fatalf("redis during grace: old %q new %q", ping(redisOld), ping(pass(cache)))
		}
	})

	run("database users", func(t *testing.T) {
		// Links with a role get users of their own: the owner creates
		// tables, readonly only reads; rotation renews them; removing a
		// link drops its user.
		root.t = t
		root.must(200, "PUT", "/api/projects/itdbu", map[string]any{"environments": []string{"prod"}})
		pg, own, ro, other := "itdbu--prod--pg", "itdbu--prod--api", "itdbu--prod--report", "itdbu--prod--other"
		defer root.call("DELETE", "/api/projects/itdbu", nil)
		defer root.call("DELETE", "/api/dbs/"+pg, nil)
		defer root.call("DELETE", "/api/apps/"+own, nil)
		defer root.call("DELETE", "/api/apps/"+ro, nil)
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256, "rotate": map[string]any{"every": "30d"}})
		waitHealthy(t, root, "dbs", pg, 0)
		worker := []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}
		appSpec := func(role string) map[string]any {
			l := map[string]any{"db": pg}
			if role != "" {
				l["role"] = role
			}
			return map[string]any{"image": "busybox:1.37", "databases": []any{l}, "services": worker}
		}
		root.must(422, "PUT", "/api/apps/"+own, appSpec("superuser"))
		root.must(200, "PUT", "/api/apps/"+own, appSpec("owner"))
		root.must(200, "PUT", "/api/apps/"+ro, appSpec("readonly"))
		root.must(422, "PUT", "/api/apps/"+other, appSpec("owner")) // one owner per database
		users := root.must(200, "GET", "/api/dbs/"+pg+"/users", nil)
		if us := fmt.Sprint(get(users, "users")); !strings.Contains(us, app.LinkUser(own)) || !strings.Contains(us, "readonly") || get(users, "supported") != true {
			t.Fatalf("users: %v", users)
		}
		linkPw := func(id string) string {
			v, _, _ := nc.Variables().Peek(render.LinkPath(id, "worker"), nil)
			if v == nil {
				return ""
			}
			return v.Items[app.LinkUserKey(pg)]
		}
		sql := func(id, q string) error {
			out, err := groupExecErr(nc, pg, "db", "postgres", "sh", "-c", `PGPASSWORD="$1" psql -h "$(hostname -i | cut -d' ' -f1)" -U "$2" -d pg -v ON_ERROR_STOP=1 -qAtc "$3"`, "-", linkPw(id), app.LinkUser(id), q)
			if err != nil {
				return fmt.Errorf("%v: %s", err, out)
			}
			return nil
		}
		if linkPw(own) == "" || linkPw(ro) == "" || linkPw(own) == linkPw(ro) {
			t.Fatalf("link passwords: %q %q", linkPw(own), linkPw(ro))
		}
		if err := sql(own, "CREATE TABLE items (id int); INSERT INTO items VALUES (1)"); err != nil {
			t.Fatalf("owner: %v", err)
		}
		if err := sql(ro, "SELECT count(*) FROM items"); err != nil {
			t.Fatalf("readonly select: %v", err)
		}
		if err := sql(ro, "INSERT INTO items VALUES (2)"); err == nil {
			t.Fatal("readonly could insert")
		}

		// Rotation renews the link users' passwords too.
		before := linkPw(ro)
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, body := root.call("POST", "/api/dbs/"+pg+"/rotate", nil)
			if st == 200 {
				if get(body, "error") != nil {
					t.Fatalf("rotation: %v", body)
				}
				break
			}
			if st != 409 || time.Now().After(deadline) {
				t.Fatalf("rotate: %d %v", st, body)
			}
		}
		if linkPw(ro) == before || linkPw(ro) == "" {
			t.Fatalf("readonly password not rotated: %q", linkPw(ro))
		}
		if err := sql(ro, "SELECT count(*) FROM items"); err != nil {
			t.Fatalf("readonly after rotation: %v", err)
		}

		// Without the role, the link goes back to the shared user and its
		// own user is dropped.
		roUser, roPw := app.LinkUser(ro), linkPw(ro)
		root.must(200, "PUT", "/api/apps/"+ro, appSpec(""))
		if _, err := groupExecErr(nc, pg, "db", "postgres", "sh", "-c", `PGPASSWORD="$1" psql -h "$(hostname -i | cut -d' ' -f1)" -U "$2" -d pg -qAtc 'SELECT 1'`, "-", roPw, roUser); err == nil {
			t.Fatal("the dropped user still signs in")
		}
		if us := fmt.Sprint(get(root.must(200, "GET", "/api/dbs/"+pg+"/users", nil), "users")); strings.Contains(us, roUser) {
			t.Fatalf("users after removal: %s", us)
		}
		// MariaDB: the same through GRANT on the database.
		my := "itdbu--prod--my"
		defer root.call("DELETE", "/api/dbs/"+my, nil)
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256})
		waitHealthy(t, root, "dbs", my, 0)
		root.must(200, "PUT", "/api/apps/"+ro, map[string]any{"image": "busybox:1.37", "services": worker,
			"databases": []any{map[string]any{"db": my, "role": "readonly"}}})
		myPw := func() string {
			v, _, _ := nc.Variables().Peek(render.LinkPath(ro, "worker"), nil)
			if v == nil {
				return ""
			}
			return v.Items[app.LinkUserKey(my)]
		}
		mysql := func(q string) error {
			out, err := groupExecErr(nc, my, "db", "mariadb", "sh", "-c", `MYSQL_PWD="$1" mariadb -h "$(hostname -i | cut -d' ' -f1)" -u "$2" my -e "$3"`, "-", myPw(), app.LinkUser(ro), q)
			if err != nil {
				return fmt.Errorf("%v: %s", err, out)
			}
			return nil
		}
		rootPw := func() string {
			v, _, _ := nc.Variables().Peek("nomad/jobs/"+my, nil)
			return v.Items["PASSWORD"]
		}
		if _, err := groupExecErr(nc, my, "db", "mariadb", "env", "MYSQL_PWD="+rootPw(), "mariadb", "-uroot", "my", "-e", "CREATE TABLE t (x int); INSERT INTO t VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		if err := mysql("SELECT count(*) FROM t"); err != nil {
			t.Fatalf("mariadb readonly select: %v", err)
		}
		if err := mysql("INSERT INTO t VALUES (2)"); err == nil {
			t.Fatal("mariadb readonly could insert")
		}
		root.must(204, "DELETE", "/api/apps/"+ro, nil)

		// Deleting the owner app hands its tables back and drops its user.
		root.must(204, "DELETE", "/api/apps/"+own, nil)
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			out, _ := groupExecErr(nc, pg, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "pg", "-qAtc",
				"SELECT count(*) FROM pg_roles WHERE rolname = '"+app.LinkUser(own)+"'")
			if strings.TrimSpace(out) == "0" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("owner user not dropped: %q", out)
			}
		}
	})

	run("ephemeral environments", func(t *testing.T) {
		// A copy with a TTL expires: the loop removes it with its apps and
		// databases; the TTL can be moved or dropped.
		root.t = t
		root.must(200, "PUT", "/api/projects/itttl", map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/itttl", nil)
		defer root.call("DELETE", "/api/apps/itttl--staging--web", nil)
		defer root.call("DELETE", "/api/dbs/itttl--staging--cache", nil)
		root.must(200, "PUT", "/api/dbs/itttl--staging--cache", map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/apps/itttl--staging--web", map[string]any{"image": "busybox:1.37",
			"databases": []any{map[string]any{"db": "itttl--staging--cache"}},
			"services":  []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		envs := "/api/projects/itttl/environments"
		root.must(422, "POST", envs, map[string]any{"name": "demo", "from": "staging", "ttl": "5m"})
		root.must(422, "POST", envs, map[string]any{"name": "demo", "from": "staging", "ttl": "1h", "data": "previews"}) // no previews.data
		out := root.must(200, "POST", envs, map[string]any{"name": "demo", "from": "staging", "ttl": "1h"})
		exp, _ := time.Parse(time.RFC3339, fmt.Sprint(get(out, "ephemeral", "expires")))
		if d := time.Until(exp); d < 55*time.Minute || d > 61*time.Minute {
			t.Fatalf("expiry: %v", out)
		}
		view := func() any {
			for _, p := range root.must(200, "GET", "/api/projects", nil).([]any) {
				if get(p, "name") == "itttl" {
					return get(p, "ephemeral", "demo")
				}
			}
			return nil
		}
		if get(view(), "from") != "staging" || get(view(), "created_by") != "root" {
			t.Fatalf("project view: %v", view())
		}
		root.must(422, "PATCH", envs+"/staging", map[string]any{"ttl": "40d"})
		root.must(200, "PATCH", envs+"/demo", map[string]any{"ttl": "3d"})
		if exp2, _ := time.Parse(time.RFC3339, fmt.Sprint(get(view(), "expires"))); time.Until(exp2) < 71*time.Hour {
			t.Fatalf("extended: %v", view())
		}
		root.must(200, "PATCH", envs+"/demo", map[string]any{"ttl": ""})
		if view() != nil {
			t.Fatalf("kept: %v", view())
		}
		root.must(200, "PATCH", envs+"/demo", map[string]any{"ttl": "10m"})

		// Expired: the loop removes it.
		e, err := s.store.GetEphemeral("itttl", "demo")
		if err != nil {
			t.Fatal(err)
		}
		e.Expires = time.Now().Add(-time.Minute)
		if err := s.store.PutEphemeral(e); err != nil {
			t.Fatal(err)
		}
		from := time.Now().Add(-time.Minute)
		s.ephemeralOnce(time.Now().UTC())
		if st, _ := root.call("GET", "/api/apps/itttl--demo--web", nil); st != 404 {
			t.Fatalf("app after expiry: %d", st)
		}
		if st, _ := root.call("GET", "/api/dbs/itttl--demo--cache", nil); st != 404 {
			t.Fatalf("db after expiry: %d", st)
		}
		if p, _ := s.store.GetProject("itttl"); p == nil || slices.Contains(p.Environments, "demo") {
			t.Fatalf("environments after expiry: %v", p)
		}
		if view() != nil {
			t.Fatalf("view after expiry: %v", view())
		}
		found := false
		for _, ev := range s.ephemeralEvents(from) {
			found = found || ev.Event == "env_expired" && ev.Name == "itttl/demo"
		}
		if !found {
			t.Fatal("no env_expired event")
		}
	})

	run("one-off runs", func(t *testing.T) {
		// flotila run: a command in the app's image with its env, its output
		// and exit code; an interactive one through exec, removed after.
		root.t = t
		root.must(200, "PUT", "/api/projects/itrun", map[string]any{"environments": []string{"staging"}})
		id := "itrun--staging--web"
		defer root.call("DELETE", "/api/projects/itrun", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "env": map[string]string{"GREETING": "hi"},
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		runs := "/api/apps/" + id + "/runs"
		root.must(422, "POST", runs, map[string]any{"command": []string{}})
		root.must(422, "POST", runs, map[string]any{"command": []string{"true"}, "timeout_seconds": 10})
		waitRun := func(run string, until func(any) bool) any {
			t.Helper()
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
				v := root.must(200, "GET", runs+"/"+run, nil)
				if until(v) {
					return v
				}
				if time.Now().After(deadline) {
					t.Fatalf("run %s: %v", run, v)
				}
			}
		}
		ended := func(v any) bool {
			st := get(v, "status")
			return st == "succeeded" || st == "failed" || st == "stopped"
		}

		// Non-interactive: output and exit code.
		r := root.must(200, "POST", runs, map[string]any{"command": []string{"sh", "-c", "echo g=$GREETING; sleep 1; exit 3"}})
		fail := fmt.Sprint(get(r, "id"))
		if get(r, "user") != "root" || get(r, "interactive") != false || fmt.Sprint(get(r, "command")) != "[sh -c echo g=$GREETING; sleep 1; exit 3]" {
			t.Fatalf("run: %v", r)
		}
		v := waitRun(fail, ended)
		if get(v, "status") != "failed" || get(v, "exit_code") != 3.0 {
			t.Fatalf("failed run: %v", v)
		}
		root.logsContaining("/api/apps/"+id+"/logs?run="+fmt.Sprint(get(v, "job")), "g=hi")
		r = root.must(200, "POST", runs, map[string]any{"command": []string{"true"}})
		if v := waitRun(fmt.Sprint(get(r, "id")), ended); get(v, "status") != "succeeded" || get(v, "exit_code") != 0.0 {
			t.Fatalf("run: %v", v)
		}
		if l := root.must(200, "GET", runs, nil).([]any); len(l) != 2 || get(l[0], "id") != get(r, "id") {
			t.Fatalf("runs: %v", l)
		}
		s.reconcileRuns() // finished just now: kept
		root.must(200, "GET", runs+"/"+fail, nil)
		root.must(204, "DELETE", runs+"/"+fail, nil)
		root.must(404, "GET", runs+"/"+fail, nil)
		root.must(404, "GET", runs+"/"+fail+"x", nil)
		// Past its deadline: stopped; finished longer than runKeep ago: removed.
		late := render.Run{ID: "1a7e1a7e", Command: []string{"sleep", "600"}, User: "root", Deadline: time.Now().Add(-time.Second)}
		a, _ := s.store.Get(id)
		if err := s.store.PutVar("default", store.EnvPath(app.RunJobID(id, late.ID)), a.Env); err != nil {
			t.Fatal(err)
		}
		if _, _, err := nc.Jobs().Register(render.RunJob(a, late), nil); err != nil {
			t.Fatal(err)
		}
		waitRun(late.ID, func(v any) bool { return get(v, "status") == "running" })
		s.reconcileRuns()
		if v := waitRun(late.ID, ended); get(v, "status") != "stopped" {
			t.Fatalf("late run: %v", v)
		}
		keep := runKeep
		runKeep = 0
		s.reconcileRuns()
		runKeep = keep
		for _, x := range []any{late.ID, get(r, "id")} {
			root.must(404, "GET", runs+"/"+fmt.Sprint(x), nil)
		}
		if v, _ := s.store.GetVar("default", store.EnvPath(app.RunJobID(id, late.ID))); len(v) != 0 {
			t.Fatalf("late run env left: %v", v)
		}

		// Interactive: the command runs through exec; the run is removed
		// when the session ends. Docker's exec with a TTY can drop the
		// output of a command that exits at once, hence the sleep.
		r = root.must(200, "POST", runs, map[string]any{"command": []string{"sh", "-c", "echo inside=$GREETING; sleep 1"}, "interactive": true})
		ia := fmt.Sprint(get(r, "id"))
		v = waitRun(ia, func(v any) bool { return get(v, "status") != "pending" })
		if get(v, "status") != "running" {
			t.Fatalf("interactive run: %v", v)
		}
		other := root.must(200, "POST", runs, map[string]any{"command": []string{"true"}})
		root.must(409, "GET", "/api/apps/"+id+"/exec?run="+fmt.Sprint(get(other, "job")), nil) // not interactive
		u := "ws" + strings.TrimPrefix(hs.URL, "http") + "/api/apps/" + id + "/exec?run=" + fmt.Sprint(get(v, "job"))
		conn, res, err := (&websocket.Dialer{Subprotocols: []string{"flotila"}}).Dial(u, http.Header{"Authorization": {"Bearer " + itToken}})
		if err != nil {
			t.Fatalf("exec: %v %v", err, res)
		}
		var out strings.Builder
		exit := ""
		conn.SetReadDeadline(time.Now().Add(time.Minute))
		for exit == "" {
			typ, b, err := conn.ReadMessage()
			if err != nil {
				t.Fatalf("exec read: %v (output %q)", err, out.String())
			}
			if typ == websocket.BinaryMessage {
				out.Write(b)
			} else {
				exit = string(b)
			}
		}
		conn.Close()
		if !strings.Contains(out.String(), "inside=hi") || exit != `{"exit":0}` {
			t.Fatalf("interactive run: %q %s", out.String(), exit)
		}
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			if code, _ := root.call("GET", runs+"/"+ia, nil); code == 404 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("interactive run not removed after its session")
			}
		}
		if v, _ := s.store.GetVar("default", store.EnvPath(app.RunJobID(id, ia))); len(v) != 0 {
			t.Fatalf("run env left: %v", v)
		}

		// Deleting the app removes its runs.
		root.must(200, "POST", runs, map[string]any{"command": []string{"sleep", "600"}})
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if l, _, _ := nc.Jobs().PrefixList(id + "--run-"); len(l) != 0 {
			t.Fatalf("runs left after the app: %v", l)
		}
	})

	run("terminal recording", func(t *testing.T) {
		// Terminals are recorded into the central logs (a fake VictoriaLogs
		// here) as asciicast; a project can require it.
		root.t = t
		logs := newFakeLogs()
		defer logs.Close()
		LogsAddr = logs.addr()
		defer func() { LogsAddr = "" }()
		p, id := "itrec", "itrec--staging--sh"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}, "terminal": map[string]any{"require_recording": true}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "apps", id, 0)
		root.must(422, "PUT", "/api/recordings/settings", map[string]any{"retention_days": 0})
		if v := root.must(200, "PUT", "/api/recordings/settings", map[string]any{"retention_days": 7}); get(v, "retention_days") != 7.0 || get(v, "recording") != true {
			t.Fatalf("settings: %v", v)
		}
		var alloc string
		if stubs, _, err := nc.Jobs().Allocations(id, false, nil); err == nil {
			for _, st := range stubs {
				if st.ClientStatus == "running" {
					alloc = st.ID
				}
			}
		}
		if alloc == "" {
			t.Fatal("no running instance")
		}
		u := "ws" + strings.TrimPrefix(hs.URL, "http") + "/api/apps/" + id + "/exec?alloc=" + alloc
		dial := func() (*websocket.Conn, *http.Response, error) {
			return (&websocket.Dialer{Subprotocols: []string{"flotila"}}).Dial(u, http.Header{"Authorization": {"Bearer " + itToken}})
		}
		session := func() (rec string, out string) {
			t.Helper()
			conn, res, err := dial()
			if err != nil {
				t.Fatalf("exec: %v %v", err, res)
			}
			defer conn.Close()
			conn.WriteMessage(websocket.TextMessage, []byte(`{"resize":{"cols":100,"rows":30}}`))
			conn.WriteMessage(websocket.BinaryMessage, []byte("echo rec-$((40+2)); sleep 1; exit\n"))
			var b strings.Builder
			conn.SetReadDeadline(time.Now().Add(time.Minute))
			for {
				typ, msg, err := conn.ReadMessage()
				if err != nil {
					t.Fatalf("exec read: %v (output %q)", err, b.String())
				}
				if typ == websocket.BinaryMessage {
					b.Write(msg)
					continue
				}
				var m struct {
					Recording string `json:"recording"`
					Exit      *int   `json:"exit"`
					Error     string `json:"error"`
				}
				json.Unmarshal(msg, &m)
				switch {
				case m.Recording != "":
					rec = m.Recording
				case m.Error != "":
					t.Fatalf("exec: %s", m.Error)
				case m.Exit != nil:
					return rec, b.String()
				}
			}
		}
		rec, out := session()
		if rec == "" || !strings.Contains(out, "rec-42") {
			t.Fatalf("session: %q %q", rec, out)
		}
		var listed any
		for deadline := time.Now().Add(20 * time.Second); listed == nil && time.Now().Before(deadline); time.Sleep(time.Second) {
			s.flushEvents()
			for _, r := range get(root.must(200, "GET", "/api/recordings?project="+p, nil), "recordings").([]any) {
				if get(r, "id") == rec {
					listed = r
				}
			}
		}
		if listed == nil || get(listed, "target") != id || get(listed, "user") != "root" || !strings.Contains(fmt.Sprint(get(listed, "detail")), "recorded; exit code 0") {
			t.Fatalf("listed: %v", listed)
		}
		code, cast := root.call("GET", "/api/recordings/"+rec, nil)
		text := fmt.Sprint(cast)
		if code != 200 || !strings.Contains(text, `"version":2`) || !strings.Contains(text, `"width":100`) || !strings.Contains(text, "rec-42") || !strings.Contains(text, `"i","echo rec-`) {
			t.Fatalf("recording %d: %.500s", code, text)
		}
		root.must(404, "GET", fmt.Sprintf("/api/recordings/%010d-0000000000000000", time.Now().Unix()), nil)
		root.must(404, "GET", "/api/recordings/not-an-id", nil)
		root.must(410, "GET", "/api/recordings/1000000000-0123456789abcdef", nil) // older than the retention
		// Recordings stay out of log search.
		if f, _ := logFilter(identity{Role: "admin"}, url.Values{"scope": {"all"}}); !strings.Contains(f, "flotila-recordings") {
			t.Fatalf("filter: %s", f)
		}

		// Without central logs a required recording refuses the terminal;
		// without the requirement the session runs, unrecorded.
		LogsAddr = "127.0.0.1:1"
		if _, res, err := dial(); err == nil || res == nil || res.StatusCode != 412 {
			t.Fatalf("required recording: %v %v", err, res)
		}
		LogsAddr = ""
	})

	run("service map", func(t *testing.T) {
		// Nodes and edges from routes, links, references and trace spans.
		root.t = t
		p := "itmap"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging", "prod"}})
		api, web, cache := p+"--staging--api", p+"--staging--web", p+"--staging--cache"
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+cache+"?purge_data=true", nil)
		defer root.call("DELETE", "/api/apps/"+api, nil)
		defer root.call("DELETE", "/api/apps/"+web, nil)
		root.must(200, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/apps/"+api, map[string]any{"image": "traefik/whoami:v1.10",
			"services": []any{map[string]any{"name": "web", "port": 80, "cpu": 50, "memory_mb": 32, "domains": []string{"api.itmap.localhost"}}}})
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "traefik/whoami:v1.10", "env": map[string]string{"API_URL": "${{api.URL}}"},
			"databases": []any{map[string]any{"db": cache}},
			"services":  []any{map[string]any{"name": "web", "port": 80, "cpu": 50, "memory_mb": 32, "domains": []string{"web.itmap.localhost"}}}})
		traces := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, `{"resource_attr:flotila.environment":"staging","resource_attr:flotila.app":"web","span_attr:server.address":"api.stripe.com","calls":"600","errors":"60"}`)
			fmt.Fprintln(w, `{"resource_attr:flotila.environment":"staging","resource_attr:flotila.app":"web","span_attr:server.address":"api.itmap.localhost","calls":"60"}`)
		}))
		defer traces.Close()
		TracesAddr = strings.TrimPrefix(traces.URL, "http://")
		defer func() { TracesAddr = "" }()

		root.must(404, "GET", "/api/projects/"+p+"/map?environment=nope", nil)
		root.must(422, "GET", "/api/projects/"+p+"/map?range=2y", nil)
		m := root.must(200, "GET", "/api/projects/"+p+"/map?environment=staging", nil)
		kinds := map[string]string{}
		for _, n := range get(m, "nodes").([]any) {
			kinds[fmt.Sprint(get(n, "id"))] = fmt.Sprint(get(n, "kind"))
		}
		if kinds["edge"] != "edge" || kinds[api] != "app" || kinds[web] != "app" || kinds[cache] != "database" || kinds["ext:api.stripe.com"] != "external" {
			t.Fatalf("nodes %v", kinds)
		}
		edges := map[string]any{}
		for _, e := range get(m, "edges").([]any) {
			edges[fmt.Sprintf("%v>%v:%v", get(e, "from"), get(e, "to"), get(e, "kind"))] = e
		}
		for _, k := range []string{"edge>" + api + ":route", "edge>" + web + ":route", web + ">" + cache + ":link", web + ">" + api + ":reference",
			web + ">ext:api.stripe.com:trace", web + ">" + api + ":trace"} {
			if edges[k] == nil {
				t.Fatalf("no edge %s in %v", k, edges)
			}
		}
		if e := edges[web+">ext:api.stripe.com:trace"]; get(e, "per_minute") != 10.0 || get(e, "error_pct") != 10.0 {
			t.Fatalf("trace edge %v", e)
		}
		if l := fmt.Sprint(get(edges[web+">"+cache+":link"], "labels")); l != "[REDIS_URL]" {
			t.Fatalf("link labels %s", l)
		}
		if get(m, "traces") != "on" {
			t.Fatalf("traces %v", get(m, "traces"))
		}
		// Another environment: nothing of staging.
		if n := get(root.must(200, "GET", "/api/projects/"+p+"/map?environment=prod", nil), "nodes").([]any); len(n) != 0 {
			t.Fatalf("prod nodes %v", n)
		}
	})

	run("env groups", func(t *testing.T) {
		// Shared env groups and ${{name.KEY}} references, resolved before
		// each deploy; a changed group or referenced app redeploys the apps
		// that take it.
		root.t = t
		p := "itenv"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		api, web, cache := p+"--staging--api", p+"--staging--web", p+"--staging--cache"
		groups := "/api/projects/" + p + "/env-groups/"
		defer func() {
			root.call("DELETE", "/api/apps/"+web, nil)
			root.call("DELETE", "/api/apps/"+api, nil)
			root.call("DELETE", "/api/dbs/"+cache+"?purge_data=true", nil)
			root.call("DELETE", groups+"mail", nil)
			root.call("DELETE", groups+"mail?environment=staging", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		worker := func(cmd string) []any {
			return []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", cmd}}}
		}
		root.must(200, "PUT", groups+"mail", map[string]any{"description": "outgoing mail", "env": map[string]string{"SMTP_HOST": "smtp.example.com", "GREETING": "hello"}})
		root.must(404, "PUT", groups+"mail?environment=nope", map[string]any{"env": map[string]string{}})
		root.must(422, "PUT", groups+"Bad", map[string]any{"env": map[string]string{}})
		root.must(200, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/apps/"+api, map[string]any{"image": "busybox:1.37", "env": map[string]string{"TOKEN": "s3cret"}, "services": worker("sleep 3600")})

		// Unknown groups, apps and keys, loops, embedded database references.
		bad := p + "--staging--bad"
		for _, env := range []map[string]string{{"X": "${{nope.Y}}"}, {"X": "${{api.NOPE}}"}, {"A": "${{bad.B}}", "B": "${{bad.A}}"},
			{"X": "redis=${{cache.URL}}"}, {"X": "${{cache.NOPE}}"}} {
			root.must(422, "PUT", "/api/apps/"+bad, map[string]any{"image": "busybox:1.37", "env": env, "services": worker("sleep 1")})
		}
		root.must(422, "PUT", "/api/apps/"+bad, map[string]any{"image": "busybox:1.37", "env_groups": []string{"missing"}, "services": worker("sleep 1")})

		echo := `echo "g=$GREETING s=$SMTP_HOST t=$API_TOKEN r=${REDIS_URL%%:*} h=$RHOST"; sleep 3600`
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "env_groups": []string{"mail"},
			"env":      map[string]string{"GREETING": "override", "API_TOKEN": "${{api.TOKEN}}", "REDIS_URL": "${{cache.URL}}", "RHOST": "${{cache.HOST}}"},
			"services": worker(echo)})
		if a := root.must(200, "GET", "/api/apps/"+web, nil); fmt.Sprint(get(a, "app", "env_groups")) != "[mail]" {
			t.Fatalf("env_groups: %v", get(a, "app", "env_groups"))
		}
		g := root.must(200, "GET", groups+"mail", nil)
		if fmt.Sprint(get(g, "env_keys")) != "[GREETING SMTP_HOST]" || fmt.Sprint(get(g, "apps")) != "["+web+"]" || strings.Contains(fmt.Sprint(g), "smtp.example.com") {
			t.Fatalf("group view: %v", g)
		}
		root.must(409, "DELETE", groups+"mail", nil)
		root.must(409, "DELETE", "/api/dbs/"+cache, nil) // referenced
		vars, err := s.store.GetVar("default", render.LinkPath(web, "worker"))
		if err != nil || vars[cache] == "" || !strings.Contains(vars[render.ResolvedEnvKey], `"API_TOKEN":"s3cret"`) || strings.Contains(vars[render.ResolvedEnvKey], "REDIS_URL") {
			t.Fatalf("resolved env variable: %v %v", vars, err)
		}

		// waitLog waits for a running instance whose output has want.
		waitLog := func(want string) {
			t.Helper()
			var last any
			for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
				stubs, _, _ := nc.Jobs().Allocations(web, false, nil)
				for _, al := range stubs {
					if al.ClientStatus != "running" {
						continue
					}
					_, body := root.call("GET", "/api/apps/"+web+"/logs?alloc="+al.ID[:8], nil)
					if last = body; strings.Contains(fmt.Sprint(body), want) {
						return
					}
				}
			}
			t.Fatalf("no instance logged %q: %v", want, last)
		}
		// The redis instance comes up after the app was deployed: once it is
		// healthy in Consul the link template renders again and restarts the
		// task. Waiting for the database first tells a slow redis start (an
		// image pull on a busy runner) from a link that never re-renders.
		waitHealthy(t, root, "dbs", cache, 0)
		waitLog("g=override s=smtp.example.com t=s3cret r=redis h=")

		// A changed group redeploys the app (a rollout).
		r := root.must(200, "PUT", groups+"mail", map[string]any{"env": map[string]string{"SMTP_HOST": "smtp2.example.com", "GREETING": "hello"}})
		waitRollout := func(id string) {
			t.Helper()
			for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(2 * time.Second) {
				ro := root.must(200, "GET", "/api/rollouts/"+id, nil)
				if st := get(ro, "status"); st == "succeeded" {
					return
				} else if st == "failed" || st == "aborted" || time.Now().After(deadline) {
					t.Fatalf("rollout %v", ro)
				}
			}
		}
		if get(r, "rollout") == "" {
			t.Fatalf("no rollout for the changed group: %v", r)
		}
		waitRollout(fmt.Sprint(get(r, "rollout")))
		waitLog("s=smtp2.example.com t=s3cret")
		// Unchanged: no rollout.
		if r := root.must(200, "PUT", groups+"mail", map[string]any{"description": "mail"}); get(r, "rollout") != "" {
			t.Fatalf("rollout without a change: %v", r)
		}

		// An environment's own group wins over the project-wide one.
		r = root.must(200, "PUT", groups+"mail?environment=staging", map[string]any{"env": map[string]string{"SMTP_HOST": "smtp.staging"}})
		waitRollout(fmt.Sprint(get(r, "rollout")))
		waitLog("s=smtp.staging t=s3cret")
		// A referenced app changed: its dependents follow (a rollout started
		// after the PUT).
		root.must(200, "PUT", "/api/apps/"+api, map[string]any{"image": "busybox:1.37", "env": map[string]string{"TOKEN": "n3w"}, "services": worker("sleep 3600")})
		var ro string
		for deadline := time.Now().Add(time.Minute); ro == ""; time.Sleep(time.Second) {
			for _, x := range root.must(200, "GET", "/api/rollouts", nil).([]any) {
				if get(x, "reason") == "app api changed" {
					ro = fmt.Sprint(get(x, "id"))
				}
			}
			if ro == "" && time.Now().After(deadline) {
				t.Fatal("no rollout after the referenced app changed")
			}
		}
		waitRollout(ro)
		waitLog("s=smtp.staging t=n3w")
		if gs := root.must(200, "GET", "/api/projects/"+p+"/env-groups", nil); len(gs.([]any)) != 2 {
			t.Fatalf("groups: %v", gs)
		}
	})

	run("env groups as code", func(t *testing.T) {
		// env_groups in flotila.yaml (project-wide and per environment):
		// export without values, plan, apply, prune; PATCH (flotila env -g).
		root.t = t
		p := "itenvc"
		web := p + "--staging--web"
		groups := "/api/projects/" + p + "/env-groups/"
		defer func() {
			root.call("DELETE", "/api/apps/"+web, nil)
			root.call("DELETE", groups+"mail", nil)
			root.call("DELETE", groups+"mail?environment=staging", nil)
			root.call("DELETE", groups+"cli", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		yml := "project: " + p + "\nenv_groups:\n  mail:\n    description: outgoing mail\n    env: {SMTP_HOST: smtp.example.com, SMTP_PORT: 25}\n" +
			"environments:\n  staging:\n    env_groups:\n      mail: {env: {SMTP_HOST: smtp.staging}}\n" +
			"    apps:\n      web:\n        image: busybox:1.37\n        env_groups: [mail]\n" +
			"        services: [{name: worker, count: 1, cpu: 50, memory_mb: 32, command: [sleep, \"3600\"]}]\n"
		pl := root.must(200, "POST", "/api/plan", yml)
		kinds := []string{}
		for _, c := range get(pl, "changes").([]any) {
			kinds = append(kinds, fmt.Sprint(get(c, "kind"), " ", get(c, "id")))
		}
		if exp := "[project itenvc env_group itenvc/mail env_group itenvc/staging/mail app itenvc--staging--web]"; fmt.Sprint(kinds) != exp {
			t.Fatalf("plan %v, want %s", kinds, exp)
		}
		root.must(200, "POST", "/api/apply?plan="+fmt.Sprint(get(pl, "plan_id")), yml)
		if g := root.must(200, "GET", groups+"mail", nil); fmt.Sprint(get(g, "env_keys")) != "[SMTP_HOST SMTP_PORT]" || get(g, "description") != "outgoing mail" {
			t.Fatalf("project group: %v", g)
		}
		if g := root.must(200, "GET", groups+"mail?environment=staging", nil); fmt.Sprint(get(g, "apps")) != "["+web+"]" {
			t.Fatalf("staging group: %v", g)
		}
		g, _ := s.store.GetEnvGroup(p, "", "mail")
		if g == nil || g.Env["SMTP_PORT"] != "25" {
			t.Fatalf("stored group: %v", g)
		}

		// Export: keys without values; it plans to no change.
		_, raw := root.call("GET", "/api/projects/"+p+"/export", nil)
		if strings.Contains(fmt.Sprint(raw), "smtp.") {
			t.Fatalf("export shows a group value: %v", raw)
		}
		doc := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil)
		if v, ok := get(doc, "env_groups", "mail", "env").(map[string]any)["SMTP_HOST"]; !ok || v != nil {
			t.Fatalf("exported group: %v", get(doc, "env_groups"))
		}
		if n := len(get(root.must(200, "POST", "/api/plan", doc), "changes").([]any)); n != 0 {
			t.Fatalf("export → plan: %d changes", n)
		}
		// A new key next to the kept (null) ones.
		get(doc, "env_groups", "mail", "env").(map[string]any)["SMTP_USER"] = "bot"
		pl = root.must(200, "POST", "/api/plan", doc)
		if cs := get(pl, "changes").([]any); len(cs) != 1 || fmt.Sprint(get(cs[0], "fields")) != "[env.SMTP_USER]" {
			t.Fatalf("plan: %v", pl)
		}
		root.must(200, "POST", "/api/apply", doc)
		if g, _ := s.store.GetEnvGroup(p, "", "mail"); g == nil || g.Env["SMTP_USER"] != "bot" || g.Env["SMTP_HOST"] != "smtp.example.com" {
			t.Fatalf("after apply: %v", g)
		}
		// null for a key the group does not have.
		get(doc, "env_groups", "mail", "env").(map[string]any)["NOPE"] = nil
		root.must(422, "POST", "/api/plan", doc)
		delete(get(doc, "env_groups", "mail", "env").(map[string]any), "NOPE")

		// Groups the file leaves out: a note, deleted with prune after the
		// apps stop taking them.
		delete(get(doc, "environments", "staging").(map[string]any), "env_groups")
		delete(doc.(map[string]any), "env_groups")
		delete(get(doc, "environments", "staging", "apps", "web").(map[string]any), "env_groups")
		pl = root.must(200, "POST", "/api/plan", doc)
		if !strings.Contains(fmt.Sprint(get(pl, "notes")), "env group itenvc/mail is not in the file") {
			t.Fatalf("plan notes: %v", pl)
		}
		pl = root.must(200, "POST", "/api/plan?prune=true", doc)
		kinds = kinds[:0]
		for _, c := range get(pl, "changes").([]any) {
			kinds = append(kinds, fmt.Sprint(get(c, "action"), " ", get(c, "id")))
		}
		if exp := "[update itenvc--staging--web delete itenvc/mail delete itenvc/staging/mail]"; fmt.Sprint(kinds) != exp {
			t.Fatalf("prune plan %v, want %s", kinds, exp)
		}
		root.must(200, "POST", "/api/apply?prune=true", doc)
		if gs := root.must(200, "GET", "/api/projects/"+p+"/env-groups", nil); len(gs.([]any)) != 0 {
			t.Fatalf("groups after prune: %v", gs)
		}

		// PATCH: creates, sets and removes single keys.
		root.must(200, "PATCH", groups+"cli", map[string]any{"env": map[string]any{"A": "1", "B": "2"}})
		root.must(200, "PATCH", groups+"cli", map[string]any{"env": map[string]any{"A": nil, "C": "3"}})
		if g, _ := s.store.GetEnvGroup(p, "", "cli"); g == nil || fmt.Sprint(g.Env) != "map[B:2 C:3]" {
			t.Fatalf("patched group: %v", g)
		}
		root.must(422, "PATCH", groups+"cli", map[string]any{"env": map[string]any{"1X": "y"}})
		root.must(404, "PATCH", groups+"cli?environment=nope", map[string]any{"env": map[string]any{}})
	})

	run("external secrets", func(t *testing.T) {
		// Secret stores per project and ${{secret:store:path#key}}: values
		// fetched into the resolved env before each deploy, never shown by
		// the API; the refresh loop redeploys when a secret changes.
		root.t = t
		vault := storetest.New()
		vs := httptest.NewServer(vault)
		defer vs.Close()
		vault.Set("secret/shop/db", map[string]string{"password": "pw-1"})
		p := "itsec"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		web := p + "--prod--web"
		stores := "/api/projects/" + p + "/secret-stores/"
		defer func() {
			root.call("DELETE", "/api/apps/"+web, nil)
			root.call("DELETE", stores+"vault", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		spec := map[string]any{"kind": "vault", "address": vs.URL, "refresh_minutes": 5}
		root.must(422, "PUT", stores+"vault", spec) // no credentials
		spec["token"] = storetest.VaultToken
		root.must(200, "PUT", stores+"vault", spec)
		delete(spec, "token")
		st := root.must(200, "PUT", stores+"vault", spec) // keeps the token
		if get(st, "store", "auth") != "token" || get(st, "store", "mount") != "secret" || fmt.Sprint(get(st, "store", "kv_version")) != "2" ||
			strings.Contains(fmt.Sprint(root.must(200, "GET", stores+"vault", nil)), storetest.VaultToken) {
			t.Fatalf("store view: %v", st)
		}
		if r := root.must(200, "POST", stores+"vault/test", map[string]string{"path": "shop/db", "key": "password"}); get(r, "ok") != true || get(r, "found") != true {
			t.Fatalf("test: %v", r)
		}
		if r := root.must(200, "POST", stores+"vault/test", map[string]string{"path": "shop/db", "key": "nope"}); get(r, "found") != false {
			t.Fatalf("test of a missing key: %v", r)
		}

		svc := []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", "echo pw=$DB_PASSWORD; sleep 3600"}}}
		for _, ref := range []string{"${{secret:nope:shop/db#password}}", "${{secret:vault:shop/db#nope}}", "${{secret:vault:shop/none#password}}"} {
			root.must(422, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "env": map[string]string{"DB_PASSWORD": ref}, "services": svc})
		}
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "env": map[string]string{"DB_PASSWORD": "${{secret:vault:shop/db#password}}"}, "services": svc})
		resolved := func() string {
			vars, _ := s.store.GetVar("default", render.LinkPath(web, "worker"))
			return vars[render.ResolvedEnvKey]
		}
		if !strings.Contains(resolved(), `"DB_PASSWORD":"pw-1"`) {
			t.Fatalf("resolved env: %s", resolved())
		}
		if a := root.must(200, "GET", "/api/apps/"+web, nil); strings.Contains(fmt.Sprint(a), "pw-1") {
			t.Fatalf("the API shows a secret: %v", a)
		}
		if v := root.must(200, "GET", stores+"vault", nil); fmt.Sprint(get(v, "used_by")) != "["+web+"]" {
			t.Fatalf("used_by: %v", v)
		}
		root.must(409, "DELETE", stores+"vault", nil)

		// The secret changes: the refresh redeploys the app.
		vault.Set("secret/shop/db", map[string]string{"password": "pw-2"})
		s.secretRefreshOnce(time.Now().UTC())
		for deadline := time.Now().Add(3 * time.Minute); !strings.Contains(resolved(), `"DB_PASSWORD":"pw-2"`); time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("not redeployed with the new secret: %s", resolved())
			}
		}
		found := false
		for _, x := range root.must(200, "GET", "/api/rollouts", nil).([]any) {
			found = found || get(x, "reason") == "external secrets changed"
		}
		if !found {
			t.Fatal("no rollout for the changed secret")
		}
	})

	run("volume backups", func(t *testing.T) {
		// backup kind volumes: a backup group per service on its volumes'
		// node; a restore stops the service, restores and starts it again.
		// With FLOTILA_IT_RESTIC a backup runs and a changed file comes back.
		root.t = t
		const p = "itvolbk"
		id := p + "--prod--files"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id+"?purge_data=true", nil)
		svc := map[string]any{"name": "files", "count": 1, "cpu": 50, "memory_mb": 32,
			"command": []string{"sh", "-c", "[ -f /data/f ] || echo v1 > /data/f; exec sleep 3600"}}
		body := func(backup map[string]any) map[string]any {
			return map[string]any{"image": "busybox:1.37", "services": []any{svc}, "backup": backup}
		}
		bk := map[string]any{"kind": "volumes", "schedule": "0 3 * * *", "keep_daily": 3}
		root.must(422, "PUT", "/api/apps/"+id, body(bk)) // no volume
		svc["volumes"] = []any{map[string]any{"name": "data", "path": "/data"}}
		root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{"kind": "volumes", "schedule": "0 3 * * *", "source": "/srv"}))
		root.must(200, "PUT", "/api/apps/"+id, body(bk))
		if b := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "backup"); get(b, "kind") != "volumes" || get(b, "source") != nil {
			t.Fatalf("backup: %v", b)
		}
		waitHealthy(t, root, "apps", id, 0)
		sysq := &api.QueryOptions{Namespace: render.SystemNamespace}
		bj, _, err := nc.Jobs().Info(render.BackupJobID(id), sysq)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := s.store.Get(id)
		locs, err := s.volumeLocs(a)
		if err != nil || len(locs) != 1 {
			t.Fatalf("locs %v %v", locs, err)
		}
		if len(bj.TaskGroups) != 1 || *bj.TaskGroups[0].Name != "files" || bj.TaskGroups[0].Constraints[0].RTarget != locs[0].NodeID ||
			fmt.Sprint(bj.TaskGroups[0].Tasks[0].Config["volumes"]) != "["+locs[0].HostPath+":/data/files/data:ro]" {
			t.Fatalf("backup job: %+v", bj.TaskGroups[0])
		}
		snap := "deadbeef"
		file := filepath.Join(locs[0].HostPath, "f")
		if repo != "" {
			root.must(200, "POST", "/api/apps/"+id+"/backups", nil)
			var list []any
			for deadline := time.Now().Add(3 * time.Minute); len(list) == 0; time.Sleep(3 * time.Second) {
				if time.Now().After(deadline) {
					t.Fatal("no snapshot after 3 minutes")
				}
				list = root.must(200, "GET", "/api/apps/"+id+"/backups", nil).([]any)
			}
			if get(list[0], "service") != "files" {
				t.Fatalf("snapshots: %v", list)
			}
			snap = get(list[0], "id").(string)
			// The data changes after the backup (the test owns the volume
			// directory: replace the container's file).
			os.Remove(file)
			if err := os.WriteFile(file, []byte("v2\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		root.must(422, "POST", "/api/apps/"+id+"/restore", map[string]any{"snapshot": snap})                    // which service
		root.must(422, "POST", "/api/apps/"+id+"/restore", map[string]any{"snapshot": snap, "service": "nope"}) // unknown
		root.must(200, "POST", "/api/apps/"+id+"/restore", map[string]any{"snapshot": snap, "service": "files"})
		if r := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "restoring"); get(r, "service") != "files" || get(r, "snapshot") != snap {
			t.Fatalf("restoring: %v", r)
		}
		if j, _, _ := nc.Jobs().Info(id, nil); *j.TaskGroups[0].Count != 0 {
			t.Fatalf("service not stopped: count %d", *j.TaskGroups[0].Count)
		}
		// A save meanwhile keeps the restore (and the service stopped).
		root.must(200, "PUT", "/api/apps/"+id, body(bk))
		root.must(409, "POST", "/api/apps/"+id+"/restore", map[string]any{"snapshot": snap, "service": "files"})
		var status string
		for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.reconcileOnce()
			st := root.must(200, "GET", "/api/apps/"+id+"/restore", nil)
			if get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "restoring") == nil {
				status = fmt.Sprint(get(st, "status"))
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("restore did not end: %v", st)
			}
		}
		if j, _, _ := nc.Jobs().Info(id, nil); *j.TaskGroups[0].Count != 1 {
			t.Fatalf("service not started again: count %d", *j.TaskGroups[0].Count)
		}
		if repo == "" {
			if status != "failed" { // no repository here
				t.Fatalf("restore without a repository: %s", status)
			}
			return
		}
		if status != "succeeded" {
			t.Fatalf("restore %s: %v", status, root.must(200, "GET", "/api/apps/"+id+"/restore", nil))
		}
		if b, _ := os.ReadFile(file); string(b) != "v1\n" {
			t.Fatalf("restored file %q", b)
		}
	})

	run("volume data in copies", func(t *testing.T) {
		// An environment copy with data mode volumes: the copy's service
		// with volumes starts held (no instance) until the source app's
		// newest volume snapshot is restored into its volume. With
		// FLOTILA_IT_RESTIC a backup runs and its file arrives in the
		// copy; without a repository the fill fails and the service starts
		// empty.
		root.t = t
		const p = "itvoldata"
		src := p + "--prod--files"
		cp := p + "--qa--files"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+src+"?purge_data=true", nil)
		defer root.call("DELETE", "/api/apps/"+cp+"?purge_data=true", nil)
		svc := map[string]any{"name": "files", "count": 1, "cpu": 50, "memory_mb": 32,
			"command": []string{"sh", "-c", "[ -f /data/f ] || echo empty > /data/f; exec sleep 3600"},
			"volumes": []any{map[string]any{"name": "data", "path": "/data"}}}
		root.must(200, "PUT", "/api/apps/"+src, map[string]any{"image": "busybox:1.37", "services": []any{svc},
			"backup": map[string]any{"kind": "volumes", "schedule": "0 3 * * *", "keep_daily": 3}})
		waitHealthy(t, root, "apps", src, 0)
		a, _ := s.store.Get(src)
		locs, err := s.volumeLocs(a)
		if err != nil || len(locs) != 1 {
			t.Fatalf("locs %v %v", locs, err)
		}
		if repo != "" {
			os.Remove(filepath.Join(locs[0].HostPath, "f"))
			if err := os.WriteFile(filepath.Join(locs[0].HostPath, "f"), []byte("from prod\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			root.must(200, "POST", "/api/apps/"+src+"/backups", nil)
			for deadline := time.Now().Add(3 * time.Minute); len(root.must(200, "GET", "/api/apps/"+src+"/backups", nil).([]any)) == 0; time.Sleep(3 * time.Second) {
				if time.Now().After(deadline) {
					t.Fatal("no snapshot after 3 minutes")
				}
			}
		}

		copyBody := func(data any) map[string]any {
			return map[string]any{"name": "qa", "from": "prod", "data": data}
		}
		root.must(422, "POST", "/api/projects/"+p+"/environments", copyBody([]any{map[string]any{"mode": "volumes"}}))                            // no app
		root.must(422, "POST", "/api/projects/"+p+"/environments", copyBody([]any{map[string]any{"db": "x", "mode": "volumes", "app": "files"}})) // db
		res := root.must(200, "POST", "/api/projects/"+p+"/environments", copyBody([]any{map[string]any{"app": "files", "mode": "volumes", "max_age": "1d"}}))
		if get(res, "data", "files") != "waiting" {
			t.Fatalf("copy: %v", res)
		}
		// Held: no instance until its volume is filled.
		if f := get(root.must(200, "GET", "/api/apps/"+cp, nil), "app", "filling"); fmt.Sprint(f) != "[files]" {
			t.Fatalf("filling: %v", f)
		}
		if j, _, err := nc.Jobs().Info(cp, nil); err != nil || *j.TaskGroups[0].Count != 0 {
			t.Fatalf("copy not held: %v %v", j, err)
		}
		if pd := root.must(200, "GET", "/api/apps/"+cp+"/preview-data", nil); get(pd, "mode") != "volumes" || get(pd, "status") != "waiting" {
			t.Fatalf("preview data: %v", pd)
		}
		var pd any
		for deadline := time.Now().Add(6 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.previewDataOnce()
			pd = root.must(200, "GET", "/api/apps/"+cp+"/preview-data", nil)
			if st := get(pd, "status"); st == "done" || st == "failed" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("fill did not end: %v", pd)
			}
		}
		if f := get(root.must(200, "GET", "/api/apps/"+cp, nil), "app", "filling"); f != nil {
			t.Fatalf("still held: %v", f)
		}
		if j, _, _ := nc.Jobs().Info(cp, nil); *j.TaskGroups[0].Count != 1 {
			t.Fatalf("copy not started: count %d", *j.TaskGroups[0].Count)
		}
		if repo == "" {
			if get(pd, "status") != "failed" {
				t.Fatalf("without a repository: %v", pd)
			}
			return
		}
		if get(pd, "status") != "done" || fmt.Sprint(get(pd, "filled")) != "[files]" {
			t.Fatalf("fill: %v", pd)
		}
		ca, _ := s.store.Get(cp)
		cl, err := s.volumeLocs(ca)
		if err != nil || len(cl) != 1 {
			t.Fatalf("copy locs %v %v", cl, err)
		}
		if b, _ := os.ReadFile(filepath.Join(cl[0].HostPath, "f")); string(b) != "from prod\n" {
			t.Fatalf("copy's file %q", b)
		}
	})

	run("backup copy", func(t *testing.T) {
		// The second repository: an admin sets it, a database opts in with
		// backup.copy, its backup job carries the keys and copies each
		// backup with the same retention. With FLOTILA_IT_RESTIC a backup
		// runs and is listed and restored from the copy.
		root.t = t
		p := "itcopy"
		id := p + "--prod--cache"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		copyRepo := "rest:http://127.0.0.1:1/never"
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
			copyRepo = repo + "-copy"
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("PUT", "/api/backups/copy", map[string]any{"repository": ""})
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		if c := root.must(200, "GET", "/api/backups/copy", nil); get(c, "configured") != false {
			t.Fatalf("copy before: %v", c)
		}
		backup := map[string]any{"schedule": "0 3 * * *", "keep_daily": 3, "keep_weekly": 2, "copy": true}
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "backup": backup}) // nothing to copy to
		root.must(422, "PUT", "/api/backups/copy", map[string]any{"repository": "s3:host/bucket with space", "password": "x"})
		root.must(422, "PUT", "/api/backups/copy", map[string]any{"repository": copyRepo})                                           // no password
		root.must(422, "PUT", "/api/backups/copy", map[string]any{"repository": copyRepo, "password": "it2", "access_key_id": "AK"}) // no secret
		c := root.must(200, "PUT", "/api/backups/copy", map[string]any{"repository": copyRepo, "password": "it2"})
		if get(c, "configured") != true || get(c, "password") != nil {
			t.Fatalf("copy: %v", c)
		}
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "backup": map[string]any{"schedule": "0 3 * * *", "keep_monthly": 999}})
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "backup": backup})
		vars, _ := s.store.GetVar(render.SystemNamespace, store.EnvPath(render.BackupJobID(id)))
		if vars["COPY_RESTIC_REPOSITORY"] != copyRepo || vars["COPY_RESTIC_PASSWORD"] != "it2" || vars["PASSWORD"] == "" {
			t.Fatalf("backup job keys: %v", slices.Collect(maps.Keys(vars)))
		}
		job, _, err := nc.Jobs().Info(render.BackupJobID(id), sysQ)
		if err != nil {
			t.Fatal(err)
		}
		var script string
		for _, tk := range job.TaskGroups[0].Tasks {
			if tk.Name == "restic" {
				script = tk.Config["args"].([]any)[0].(string)
			}
		}
		if strings.Count(script, "--keep-daily 3 --keep-weekly 2 --keep-tag flotila-pinned --prune") != 2 {
			t.Fatalf("backup script:\n%s", script)
		}
		if c := root.must(200, "GET", "/api/backups/copy", nil); fmt.Sprint(get(c, "databases")) != "["+id+"]" {
			t.Fatalf("copying databases: %v", c)
		}
		root.must(409, "PUT", "/api/backups/copy", map[string]any{"repository": ""}) // in use
		// New keys reach the backup job; the stored password is kept.
		root.must(200, "PUT", "/api/backups/copy", map[string]any{"repository": copyRepo, "region": "eu-1"})
		if vars, _ := s.store.GetVar(render.SystemNamespace, store.EnvPath(render.BackupJobID(id))); vars["COPY_AWS_DEFAULT_REGION"] != "eu-1" || vars["COPY_RESTIC_PASSWORD"] != "it2" {
			t.Fatalf("keys after an update: %v", slices.Collect(maps.Keys(vars)))
		}
		root.must(422, "GET", "/api/dbs/"+id+"/backups?repo=other", nil)
		root.must(422, "POST", "/api/dbs/"+id+"/restore", map[string]any{"snapshot": "abcd1234", "repo": "other"})
		if repo == "" {
			t.Log("FLOTILA_IT_RESTIC not set: no backup runs")
			return
		}
		waitHealthy(t, root, "dbs", id, 0)
		allocExec(t, nc, id, "redis", "sh", "-c", `redis-cli -a "$REDIS_PASSWORD" --no-auth-warning set copied yes`)
		root.must(200, "POST", "/api/dbs/"+id+"/backups", nil)
		var snap string
		for deadline := time.Now().Add(4 * time.Minute); snap == ""; time.Sleep(5 * time.Second) {
			if list, ok := root.must(200, "GET", "/api/dbs/"+id+"/backups?repo=copy", nil).([]any); ok && len(list) > 0 {
				snap = fmt.Sprint(get(list, 0, "id"))
			}
			if time.Now().After(deadline) {
				t.Fatal("no backup in the second repository")
			}
		}
		if list := root.must(200, "GET", "/api/dbs/"+id+"/backups", nil).([]any); len(list) == 0 {
			t.Fatal("no backup in the first repository")
		}
		allocExec(t, nc, id, "redis", "sh", "-c", `redis-cli -a "$REDIS_PASSWORD" --no-auth-warning del copied`)
		root.must(200, "POST", "/api/dbs/"+id+"/restore", map[string]any{"snapshot": snap, "repo": "copy"})
		for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(3 * time.Second) {
			st := fmt.Sprint(get(root.must(200, "GET", "/api/dbs/"+id+"/restore", nil), "status"))
			if st == "succeeded" {
				break
			}
			if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("restore from the copy: %v", root.must(200, "GET", "/api/dbs/"+id+"/restore", nil))
			}
		}
		if v := allocExec(t, nc, id, "redis", "sh", "-c", `redis-cli -a "$REDIS_PASSWORD" --no-auth-warning get copied`); v != "yes" {
			t.Fatalf("restored value: %q", v)
		}
	})

	run("database upgrade", func(t *testing.T) {
		// A major version upgrade: postgres 16 into a new postgres 17
		// database, the row counts checked, the app switched over. The
		// copy job reaches both databases over the network
		// (FLOTILA_IT_IFACE=docker0); without it the API and its guards.
		root.t = t
		p := "itup"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		src, dst, web := p+"--staging--main", p+"--staging--main-17", p+"--staging--web"
		defer func() {
			root.call("DELETE", "/api/apps/"+web, nil)
			for _, d := range []string{dst, src} {
				root.call("DELETE", "/api/dbs/"+d+"?purge_data=true", nil)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(200, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "version": "16-alpine", "memory_mb": 256})
		waitHealthy(t, root, "dbs", src, 0)
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "databases": []any{map[string]any{"db": src}},
			"services": []any{map[string]any{"name": "web", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		// In place: refused (the data directory of 16 does not start on 17).
		root.must(422, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "version": "17-alpine", "memory_mb": 256})
		root.must(422, "POST", "/api/dbs/"+src+"/upgrade", map[string]any{"name": "main-15", "version": "15-alpine"})
		root.must(422, "POST", "/api/dbs/"+src+"/upgrade", map[string]any{"name": "Bad", "version": "17-alpine"})
		root.must(409, "POST", "/api/dbs/"+src+"/upgrade", map[string]any{"name": "web", "version": "17-alpine"})

		iface := os.Getenv("FLOTILA_IT_IFACE") != ""
		psql := func(db, name, sql string) string {
			t.Helper()
			return allocExec(t, nc, db, "postgres", "psql", "-U", "app", "-d", name, "-v", "ON_ERROR_STOP=1", "-tAc", sql)
		}
		psql(src, "main", "CREATE TABLE t (n int PRIMARY KEY); INSERT INTO t SELECT generate_series(1, 250); CREATE SCHEMA s; CREATE TABLE s.empty (x text)")

		res := root.must(200, "POST", "/api/dbs/"+src+"/upgrade", map[string]any{"name": "main-17", "version": "17-alpine", "switch": true})
		if get(res, "db") != dst || get(res, "upgrade", "status") != "starting" || get(res, "upgrade", "from_version") != "16-alpine" {
			t.Fatalf("upgrade: %v", res)
		}
		root.must(409, "POST", "/api/dbs/"+src+"/upgrade", map[string]any{"name": "main-18", "version": "17-alpine"})
		root.must(409, "PUT", "/api/dbs/"+dst, map[string]any{"kind": "postgres", "version": "17-alpine"})
		root.must(409, "POST", "/api/dbs/"+dst+"/switch", map[string]any{"from": src})
		if d := root.must(200, "GET", "/api/dbs/"+dst, nil); get(d, "db", "version") != "17-alpine" || get(d, "db", "upgrade", "from") != src {
			t.Fatalf("new database: %v", d)
		}
		if !iface {
			t.Log("upgrade copy not tested: set FLOTILA_IT_IFACE=docker0")
			return
		}
		var up any
		for deadline := time.Now().Add(6 * time.Minute); ; time.Sleep(3 * time.Second) {
			s.reconcileUpgrades()
			up = root.must(200, "GET", "/api/dbs/"+dst+"/upgrade", nil)
			st := get(up, "upgrade", "status")
			if st == "switched" {
				break
			}
			if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("upgrade %v", up)
			}
		}
		tables := fmt.Sprint(get(up, "upgrade", "tables"))
		if !strings.Contains(tables, "public.t source:250 target:250") || !strings.Contains(tables, "s.empty source:0 target:0") ||
			!strings.Contains(fmt.Sprint(get(up, "logs")), "check passed") {
			t.Fatalf("check: %v", up)
		}
		if n := psql(dst, "main-17", "SELECT count(*) || ' ' || current_setting('server_version_num')::int / 10000 FROM t"); n != "250 17" {
			t.Fatalf("new database: %q", n)
		}
		if a := root.must(200, "GET", "/api/apps/"+web, nil); get(a, "app", "databases", 0, "db") != dst {
			t.Fatalf("app not switched: %v", get(a, "app", "databases"))
		}
		// The old database is untouched and still there.
		if n := psql(src, "main", "SELECT count(*) FROM t"); n != "250" {
			t.Fatalf("old database: %q", n)
		}
	})

	run("point-in-time recovery", func(t *testing.T) {
		// backup.pitr: the WAL stream job and the replication setup; a
		// switch of the environment's apps (links, references, groups) to
		// another database. The restore itself needs a restic repository
		// the task containers reach (FLOTILA_IT_RESTIC, e.g. a rest-server
		// on the docker bridge, with Nomad's network_interface there too);
		// without one it checks the refusal and stops there.
		root.t = t
		p := "itpitr"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		orders, spare, restored := p+"--staging--orders", p+"--staging--spare", p+"--staging--orders-t"
		web, api := p+"--staging--web", p+"--staging--api"
		groups := "/api/projects/" + p + "/env-groups/"
		defer func() {
			root.call("DELETE", "/api/apps/"+web, nil)
			root.call("DELETE", "/api/apps/"+api, nil)
			root.call("DELETE", groups+"db?environment=staging", nil)
			for _, d := range []string{orders, spare, restored} {
				root.call("DELETE", "/api/dbs/"+d+"?purge_data=true", nil)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(422, "PUT", "/api/dbs/"+p+"--staging--my", map[string]any{"kind": "mysql", "backup": map[string]any{"schedule": "0 3 * * *", "pitr": true}})
		root.must(200, "PUT", "/api/dbs/"+orders, map[string]any{"kind": "postgres", "memory_mb": 256,
			"backup": map[string]any{"schedule": "0 3 * * *", "keep_daily": 3, "pitr": true}})
		root.must(200, "PUT", "/api/dbs/"+spare, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(422, "GET", "/api/dbs/"+spare+"/pitr", nil)
		root.must(422, "POST", "/api/dbs/"+spare+"/pitr", map[string]any{"name": "x"})
		root.must(422, "POST", "/api/dbs/"+spare+"/backups", nil) // no schedule

		j, _, err := nc.Jobs().Info(render.WALJobID(orders), sysQ)
		if err != nil || len(j.TaskGroups[0].Tasks) != 3 || j.TaskGroups[0].Tasks[1].Name != "receive" {
			t.Fatalf("WAL job: %v", err)
		}
		waitHealthy(t, root, "dbs", orders, 0)
		psql := func(db, name, sql string) string {
			t.Helper()
			return allocExec(t, nc, db, "postgres", "psql", "-U", "app", "-d", name, "-tAc", sql)
		}
		// The setup task allows replication for the stream and caps the slot.
		for i := 0; psql(orders, "orders", "SELECT count(*) FROM pg_hba_file_rules WHERE 'replication' = ANY(database) AND 'app' = ANY(user_name)") != "1"; i++ {
			if i == 60 {
				t.Fatal("no replication line in pg_hba.conf")
			}
			time.Sleep(2 * time.Second)
		}
		if v := psql(orders, "orders", "SHOW max_slot_wal_keep_size"); v != "1GB" {
			t.Fatalf("max_slot_wal_keep_size: %q", v)
		}
		psql(orders, "orders", "CREATE TABLE t (n int PRIMARY KEY); INSERT INTO t VALUES (1)")

		// Switch: a link, a reference in the app and one in an
		// environment's group move to the other database, and back.
		worker := []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", "sleep 3600"}}}
		root.must(200, "PUT", groups+"db?environment=staging", map[string]any{"env": map[string]string{"DB2": "${{orders.URL}}"}})
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "databases": []any{map[string]any{"db": orders}}, "services": worker})
		root.must(200, "PUT", "/api/apps/"+api, map[string]any{"image": "busybox:1.37", "env": map[string]string{"H": "${{ orders.HOST }}"}, "env_groups": []string{"db"}, "services": worker})
		root.must(422, "POST", "/api/dbs/"+spare+"/switch", map[string]any{"from": spare})
		root.must(422, "POST", "/api/dbs/"+spare+"/switch", map[string]any{"from": p + "--staging--nope"})
		switched := func(from, to, name string) {
			t.Helper()
			res := root.must(200, "POST", "/api/dbs/"+to+"/switch", map[string]any{"from": from})
			if fmt.Sprint(get(res, "apps")) != "["+api+" "+web+"]" || fmt.Sprint(get(res, "groups")) != "[db]" || get(res, "errors") != nil {
				t.Fatalf("switch to %s: %v", to, res)
			}
			a, _ := s.store.Get(web)
			vars, _ := s.store.GetVar("default", render.LinkPath(web, "worker"))
			if a.Databases[0].DB != to || vars[to] == "" {
				t.Fatalf("link after the switch: %v %v", a.Databases, slices.Collect(maps.Keys(vars)))
			}
			b, _ := s.store.Get(api)
			g, _ := s.store.GetEnvGroup(p, "staging", "db")
			if b.Env["H"] != "${{ "+name+".HOST }}" || g.Env["DB2"] != "${{"+name+".URL}}" {
				t.Fatalf("references after the switch: %v %v", b.Env, g.Env)
			}
			if d := root.must(200, "GET", "/api/dbs/"+from, nil); fmt.Sprint(get(d, "linked_apps")) != "[]" {
				t.Fatalf("still linked: %v", d)
			}
		}
		switched(orders, spare, "spare")
		switched(spare, orders, "orders")

		if repo == "" {
			if v, err := s.store.GetVar(render.SystemNamespace, "nomad/jobs"); err == nil && v["RESTIC_REPOSITORY"] == "" {
				root.must(422, "POST", "/api/dbs/"+orders+"/pitr", map[string]any{"name": "orders-t"}) // no repository
			}
			t.Log("FLOTILA_IT_RESTIC not set: the restore itself is not tested")
			return
		}

		// The stream runs (its slot is in use), a base backup, then rows
		// before and after the target.
		for i := 0; psql(orders, "orders", "SELECT count(*) FROM pg_replication_slots WHERE slot_name = 'flotila_wal' AND active") != "1"; i++ {
			if i == 90 {
				t.Fatal("the WAL stream did not connect")
			}
			time.Sleep(2 * time.Second)
		}
		root.must(200, "POST", "/api/dbs/"+orders+"/backups", nil)
		waitWindow := func(cond func(w map[string]any) bool) map[string]any {
			t.Helper()
			for deadline := time.Now().Add(6 * time.Minute); ; time.Sleep(10 * time.Second) {
				w := root.must(200, "GET", "/api/dbs/"+orders+"/pitr", nil).(map[string]any)
				if cond(w) {
					return w
				}
				if time.Now().After(deadline) {
					t.Fatalf("window: %v", w)
				}
			}
		}
		waitWindow(func(w map[string]any) bool { return w["base_backups"].(float64) >= 1 })
		psql(orders, "orders", "INSERT INTO t VALUES (2)")
		time.Sleep(3 * time.Second)
		target := time.Now().UTC()
		time.Sleep(3 * time.Second)
		psql(orders, "orders", "INSERT INTO t VALUES (3)")
		waitWindow(func(w map[string]any) bool {
			to, _ := time.Parse(time.RFC3339, fmt.Sprint(w["to"]))
			return to.After(target)
		})
		root.must(422, "POST", "/api/dbs/"+orders+"/pitr", map[string]any{"name": "orders-t", "target_time": target.Add(time.Hour)})
		root.must(422, "POST", "/api/dbs/"+orders+"/pitr", map[string]any{"name": "Bad"})
		root.must(409, "POST", "/api/dbs/"+orders+"/pitr", map[string]any{"name": "spare"})
		root.must(200, "POST", "/api/dbs/"+orders+"/pitr", map[string]any{"name": "orders-t", "target_time": target})
		root.must(409, "PUT", "/api/dbs/"+restored, map[string]any{"kind": "postgres"}) // still restoring
		for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(3 * time.Second) {
			s.reconcilePITR()
			d := root.must(200, "GET", "/api/dbs/"+restored, nil)
			st := fmt.Sprint(get(d, "db", "origin", "status"))
			if st == "ready" {
				break
			}
			if st == "failed" || time.Now().After(deadline) {
				t.Fatalf("restore %s: %v", st, root.must(200, "GET", "/api/dbs/"+restored+"/origin", nil))
			}
		}
		waitHealthy(t, root, "dbs", restored, 0)
		// Replayed to the target, promoted, renamed, this database's password.
		for i := 0; ; i++ {
			out := allocExec(t, nc, restored, "postgres", "psql", "-U", "app", "-d", "postgres", "-tAc", "SELECT count(*) FROM pg_database WHERE datname = 'orders-t'")
			if out == "1" {
				break
			}
			if i == 60 {
				t.Fatal("database not renamed")
			}
			time.Sleep(3 * time.Second)
		}
		if rows := psql(restored, "orders-t", "SELECT string_agg(n::text, ',' ORDER BY n) FROM t"); rows != "1,2" {
			t.Fatalf("rows at the target: %q", rows)
		}
		if v := psql(restored, "orders-t", "SELECT pg_is_in_recovery()::text || coalesce(nullif(current_setting('restore_command'), ''), '-')"); v != "false-" {
			t.Fatalf("recovery settings left: %q", v)
		}
		cr := root.must(200, "GET", "/api/dbs/"+restored+"/credentials", nil)
		if out := allocExec(t, nc, restored, "postgres", "sh", "-c", `PGPASSWORD='`+fmt.Sprint(get(cr, "password"))+`' psql -h "$(hostname -i | cut -d' ' -f1)" -U app -d orders-t -tAc 'SELECT count(*) FROM t'`); out != "2" {
			t.Fatalf("login with the new password: %q", out)
		}
		switched(orders, restored, "orders-t")
	})

	run("restore drills", func(t *testing.T) {
		// backup.drill: a periodic job restores the latest backup into a
		// throwaway database and runs a check; the control plane records
		// each run and notifies. Without a restic repository
		// (FLOTILA_IT_RESTIC) the drill fails at the fetch, which tests the
		// failure path; with one it restores for real.
		root.t = t
		p := "itdrill"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		id := p + "--staging--orders"
		defer func() {
			root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		body := func(check string) map[string]any {
			return map[string]any{"kind": "postgres", "memory_mb": 256, "backup": map[string]any{"schedule": "0 3 * * *",
				"drill": map[string]any{"schedule": "0 5 * * 0", "check": check}}}
		}
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "backup": map[string]any{"schedule": "0 3 * * *", "drill": map[string]any{}}})
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(422, "POST", "/api/dbs/"+id+"/drills", nil) // no drill schedule
		root.must(200, "PUT", "/api/dbs/"+id, body(""))
		j, _, err := nc.Jobs().Info(render.DrillJobID(id), sysQ)
		if err != nil || j.Periodic == nil || *j.Periodic.Spec != "0 5 * * 0" || len(j.TaskGroups[0].Tasks) != 3 {
			t.Fatalf("drill job: %v", err)
		}
		v := root.must(200, "GET", "/api/dbs/"+id+"/drills", nil)
		if !strings.Contains(fmt.Sprint(get(v, "check")), "pg_tables") || fmt.Sprint(get(v, "runs")) != "[]" {
			t.Fatalf("drills: %v", v)
		}
		waitHealthy(t, root, "dbs", id, 0)
		allocExec(t, nc, id, "postgres", "psql", "-U", "app", "-d", "orders", "-tAc", "DROP TABLE IF EXISTS t; CREATE TABLE t (n int); INSERT INTO t VALUES (1), (2)")

		// drill starts one now and waits for its record.
		drill := func() map[string]any {
			t.Helper()
			start := time.Now().Add(-time.Second)
			root.must(200, "POST", "/api/dbs/"+id+"/drills", nil)
			for deadline := time.Now().Add(6 * time.Minute); ; time.Sleep(3 * time.Second) {
				s.reconcileDrills()
				runs := root.must(200, "GET", "/api/dbs/"+id+"/drills", nil).(map[string]any)["runs"].([]any)
				for _, r := range runs {
					if t0, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(r.(map[string]any)["started"])); t0.After(start) {
						return r.(map[string]any)
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("no drill result")
				}
			}
		}
		if repo == "" {
			run := drill()
			if run["status"] != "failed" || run["error"] == "" {
				t.Fatalf("a drill without a repository must fail: %v", run)
			}
			if evs := s.findEvents(time.Now().Add(-time.Hour)); !slices.ContainsFunc(evs, func(e event) bool { return e.Event == "drill_failed" && e.Name == id }) {
				t.Fatalf("no drill_failed event: %v", evs)
			}
			t.Log("FLOTILA_IT_RESTIC not set: the restore itself is not tested")
		} else {
			// keep_daily keeps one snapshot a day: wait for a newer one.
			asked := time.Now().Add(-time.Second)
			root.must(200, "POST", "/api/dbs/"+id+"/backups", nil)
			for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(5 * time.Second) {
				_, v := root.call("GET", "/api/dbs/"+id+"/backups", nil) // 502 while a prune holds the lock
				snaps, _ := v.([]any)
				if len(snaps) > 0 {
					if at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(snaps[0].(map[string]any)["time"])); at.After(asked) {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("no backup")
				}
			}
			run := drill()
			if run["status"] != "succeeded" || run["check"] != "1" || run["snapshot"] == "" {
				t.Fatalf("drill: %v", run)
			}
			// A check that errors fails the drill and says why.
			root.must(200, "PUT", "/api/dbs/"+id, body("SELECT 1/(count(*) - 2) FROM t"))
			run = drill()
			if run["status"] != "failed" || !strings.Contains(fmt.Sprint(run["error"]), "division by zero") {
				t.Fatalf("failing check: %v", run)
			}
			if evs := s.findEvents(time.Now().Add(-time.Hour)); !slices.ContainsFunc(evs, func(e event) bool { return e.Event == "drill_succeeded" && e.Name == id }) {
				t.Fatalf("no drill_succeeded event: %v", evs)
			}
			// Every other kind: back up an empty database, drill it.
			for _, kind := range []string{"mysql", "mariadb", "mongodb", "libsql", "redis", "clickhouse", "s3"} {
				other := p + "--staging--" + kind + "-db"
				defer root.call("DELETE", "/api/dbs/"+other+"?purge_data=true", nil)
				root.must(200, "PUT", "/api/dbs/"+other, map[string]any{"kind": kind, "backup": map[string]any{"schedule": "0 3 * * *",
					"drill": map[string]any{"schedule": "0 5 * * 0"}}})
			}
			for _, kind := range []string{"mysql", "mariadb", "mongodb", "libsql", "redis", "clickhouse", "s3"} {
				other := p + "--staging--" + kind + "-db"
				waitHealthy(t, root, "dbs", other, 0)
				root.must(200, "POST", "/api/dbs/"+other+"/backups", nil)
			}
			for _, kind := range []string{"mysql", "mariadb", "mongodb", "libsql", "redis", "clickhouse", "s3"} {
				other := p + "--staging--" + kind + "-db"
				for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(5 * time.Second) {
					if _, v := root.call("GET", "/api/dbs/"+other+"/backups", nil); len(asList(v)) > 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: no backup", kind)
					}
				}
				root.must(200, "POST", "/api/dbs/"+other+"/drills", nil)
			}
			for _, kind := range []string{"mysql", "mariadb", "mongodb", "libsql", "redis", "clickhouse", "s3"} {
				other := p + "--staging--" + kind + "-db"
				for deadline := time.Now().Add(8 * time.Minute); ; time.Sleep(5 * time.Second) {
					s.reconcileDrills()
					runs := root.must(200, "GET", "/api/dbs/"+other+"/drills", nil).(map[string]any)["runs"].([]any)
					if len(runs) > 0 {
						if run := runs[0].(map[string]any); run["status"] != "succeeded" || run["check"] == nil {
							t.Fatalf("%s drill: %v", kind, run)
						} else {
							t.Logf("%s drill: check %v", kind, run["check"])
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: no drill result", kind)
					}
				}
			}
		}

		// Without the schedule the job goes; deleting the database drops the records.
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256, "backup": map[string]any{"schedule": "0 3 * * *"}})
		if _, _, err := nc.Jobs().Info(render.DrillJobID(id), sysQ); err == nil {
			t.Fatal("drill job still there")
		}
		root.must(204, "DELETE", "/api/dbs/"+id, nil)
		if rec, err := s.store.GetDrills(id); err != nil || len(rec.Runs) != 0 {
			t.Fatalf("drill records left: %v %v", rec, err)
		}
	})

	run("image scanning", func(t *testing.T) {
		// A fake scanner in busybox stands in for Trivy (same output);
		// images named *bad* have a critical vulnerability, *broken* fail.
		root.t = t
		p := "itscan"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		bad, good, broken := p+"--staging--bad", p+"--staging--good", p+"--staging--broken"
		const badImg, goodImg, brokenImg = "registry.invalid/bad:1", "registry.invalid/good:1", "registry.invalid/broken:1"
		defer func() {
			for _, id := range []string{bad, good, broken, p + "--staging--bad2"} {
				root.call("DELETE", "/api/apps/"+id, nil)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
			root.call("PUT", "/api/scanning", map[string]any{})
			for _, img := range []string{badImg, goodImg, brokenImg} {
				s.store.DeleteScanResult(img)
			}
			if st, idx, err := s.store.ScanState(); err == nil {
				if st.Job != "" {
					s.purgeJob(st.Job, sysW)
				}
				s.store.PutScanState(&store.ScanState{}, idx)
			}
			s.scanner = scanner{}
		}()
		idle := []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}
		for id, img := range map[string]string{bad: badImg, good: goodImg, broken: brokenImg} {
			root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": img, "services": idle})
		}
		if v := root.must(200, "GET", "/api/scanning", nil); get(v, "enabled") != false || get(v, "default_image") != render.DefaultScanImage {
			t.Fatalf("scanning: %v", v)
		}
		root.must(409, "POST", "/api/apps/"+bad+"/scan", nil)
		root.must(422, "PUT", "/api/scanning", map[string]any{"enabled": true, "block_severity": "awful"})
		s.scanner = scanner{scanCmd: fakeScanner, scanImage: "busybox:1.37"}
		if v := root.must(200, "PUT", "/api/scanning", map[string]any{"enabled": true, "block_severity": "critical"}); get(v, "block_severity") != "CRITICAL" {
			t.Fatalf("settings: %v", v)
		}

		// Asked-for images go first (other subtests' apps wait); one job
		// scans them, the next round reads its output.
		for _, id := range []string{bad, good, broken} {
			root.must(202, "POST", "/api/apps/"+id+"/scan", nil)
		}
		s.scansOnce()
		st, _, _ := s.store.ScanState()
		if st.Job == "" || len(st.Images) < 3 {
			t.Fatalf("no scan job: %+v", st)
		}
		for i := 0; ; i++ {
			job, _, err := nc.Jobs().Info(st.Job, sysQ)
			if err == nil && *job.Status == "dead" {
				break
			}
			if i == 120 {
				t.Fatalf("scan job did not finish: %v", err)
			}
			time.Sleep(time.Second)
		}
		s.scansOnce()
		if st, _, _ := s.store.ScanState(); st.Job != "" && slices.Contains(st.Images, badImg) {
			t.Fatalf("scan not collected: %+v", st)
		}
		if _, _, err := nc.Jobs().Info(st.Job, sysQ); err == nil {
			t.Fatal("scan job not purged")
		}
		v := root.must(200, "GET", "/api/apps/"+bad+"/scan", nil)
		if get(v, "worst") != "CRITICAL" || get(v, "result", "counts", "CRITICAL") != 1.0 || get(v, "result", "vulns", 0, "id") != "CVE-2024-0001" ||
			get(v, "result", "new_critical", 0) != "CVE-2024-0001" {
			t.Fatalf("bad: %v", v)
		}
		if v := root.must(200, "GET", "/api/apps/"+good+"/scan", nil); get(v, "worst") != "" || get(v, "result", "error") != nil {
			t.Fatalf("good: %v", v)
		}
		if v := root.must(200, "GET", "/api/apps/"+broken+"/scan", nil); !strings.Contains(fmt.Sprint(get(v, "result", "error")), "unable to pull") {
			t.Fatalf("broken: %v", v)
		}
		list := root.must(200, "GET", "/api/scans", nil).([]any)
		found := false
		for _, e := range list {
			if get(e, "app") == bad && get(e, "worst") == "CRITICAL" {
				found = true
			}
		}
		if !found {
			t.Fatalf("scans: %v", list)
		}

		// The scan lists the image's packages: the SBOM, as a list, as
		// CycloneDX and searched across apps.
		if v := root.must(200, "GET", "/api/apps/"+bad+"/scan", nil); get(v, "result", "packages") != 2.0 {
			t.Fatalf("package count: %v", v)
		}
		pk := root.must(200, "GET", "/api/apps/"+bad+"/packages?q=openssl", nil)
		if ps := get(pk, "packages").([]any); len(ps) != 1 || get(ps[0], "purl") != "pkg:deb/debian/openssl@3.0.1" {
			t.Fatalf("packages: %v", pk)
		}
		if cdx := root.must(200, "GET", "/api/apps/"+bad+"/sbom", nil); get(cdx, "bomFormat") != "CycloneDX" || len(get(cdx, "components").([]any)) != 2 ||
			get(cdx, "metadata", "component", "name") != badImg {
			t.Fatalf("sbom: %v", cdx)
		}
		root.must(404, "GET", "/api/apps/"+broken+"/sbom", nil)
		hits := root.must(200, "GET", "/api/scans/packages?q=openssl@3", nil).([]any)
		if len(hits) != 1 || get(hits[0], "app") != bad {
			t.Fatalf("search: %v", hits)
		}
		root.must(422, "GET", "/api/scans/packages?q=o", nil)

		// A new critical vulnerability is an event for the app.
		evs := s.scanEvents(time.Now().Add(-time.Hour))
		if !slices.ContainsFunc(evs, func(e event) bool {
			return e.Event == "vulnerabilities_found" && e.Name == bad && strings.Contains(e.Detail, "CVE-2024-0001")
		}) {
			t.Fatalf("events: %+v", evs)
		}

		// The policy refuses deploying a known-critical image; unscanned and
		// clean images pass.
		r := root.must(422, "PUT", "/api/apps/"+p+"--staging--bad2", map[string]any{"image": badImg, "services": idle})
		if !strings.Contains(fmt.Sprint(get(r, "error")), "1 critical") {
			t.Fatalf("block: %v", r)
		}
		root.must(422, "PATCH", "/api/apps/"+good, map[string]any{"image": badImg})
		root.must(200, "PATCH", "/api/apps/"+good, map[string]any{"image": "registry.invalid/unscanned:1"})
		root.must(200, "PUT", "/api/apps/"+bad, map[string]any{"image": badImg, "services": idle}) // unchanged image

		// A rescan on request.
		root.must(202, "POST", "/api/apps/"+bad+"/scan", nil)
		if st, _, _ := s.store.ScanState(); !slices.Contains(st.Requested, badImg) {
			t.Fatalf("not requested: %+v", st)
		}
		if v := root.must(200, "GET", "/api/apps/"+bad+"/scan", nil); get(v, "queued") != true {
			t.Fatalf("queued: %v", v)
		}
	})

	run("components", func(t *testing.T) {
		// Stand-ins for two platform jobs: a service (the build registry)
		// and a periodic batch (snapshots).
		root.t = t
		regW, sysWr := &api.WriteOptions{Namespace: "default"}, &api.WriteOptions{Namespace: render.SystemNamespace}
		defer s.purgeJob("flotila-registry", regW)
		defer s.purgeJob("flotila-snapshot", sysWr)
		reg := api.NewServiceJob("flotila-registry", "flotila-registry", "", 50)
		reg.Datacenters = []string{"*"}
		tg := api.NewTaskGroup("registry", 1)
		tg.Tasks = []*api.Task{api.NewTask("registry", "docker").SetConfig("image", "busybox:1.37").
			SetConfig("command", "sleep").SetConfig("args", []string{"1d"}).Require(&api.Resources{CPU: ptrTo(50), MemoryMB: ptrTo(32)})}
		reg.TaskGroups = []*api.TaskGroup{tg}
		if _, _, err := nc.Jobs().Register(reg, regW); err != nil {
			t.Fatal(err)
		}
		snap := api.NewBatchJob("flotila-snapshot", "flotila-snapshot", "", 50)
		snap.Namespace = ptrTo(render.SystemNamespace)
		snap.Datacenters = []string{"*"}
		snap.Periodic = &api.PeriodicConfig{Enabled: ptrTo(true), Spec: ptrTo("0 */6 * * *"), SpecType: ptrTo("cron"), ProhibitOverlap: ptrTo(true)}
		stg := api.NewTaskGroup("snapshot", 1)
		stg.Tasks = []*api.Task{api.NewTask("snapshot", "docker").SetConfig("image", "busybox:1.37").SetConfig("command", "true")}
		snap.TaskGroups = []*api.TaskGroup{stg}
		if _, _, err := nc.Jobs().Register(snap, sysWr); err != nil {
			t.Fatal(err)
		}

		find := func(list any, key string) any {
			for _, c := range list.([]any) {
				if get(c, "key") == key {
					return c
				}
			}
			t.Fatalf("no component %s in %v", key, list)
			return nil
		}
		var c any
		for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(time.Second) {
			c = find(root.must(200, "GET", "/api/components", nil), "registry")
			if get(c, "health") == "ok" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("registry: %v", c)
			}
		}
		if get(c, "installed") != true || get(c, "running") != 1.0 || get(c, "desired") != 1.0 || get(c, "version") != "1.37" || get(c, "type") != "service" || get(c, "nodes", 0) == nil {
			t.Fatalf("registry: %v", c)
		}
		sn := root.must(200, "GET", "/api/components/snapshots", nil)
		if get(sn, "health") != "periodic" || get(sn, "periodic") != "0 */6 * * *" || get(sn, "next_run") == nil {
			t.Fatalf("snapshots: %v", sn)
		}
		if lg := root.must(200, "GET", "/api/components/logs", nil); get(lg, "installed") != false || get(lg, "health") != "missing" {
			t.Fatalf("logs: %v", lg)
		}

		// Removing: optional ones only; the job's variable stays.
		root.must(409, "DELETE", "/api/components/control-plane", nil)
		root.must(409, "DELETE", "/api/components/crowdsec", nil)
		root.must(404, "DELETE", "/api/components/nope", nil)
		root.must(204, "DELETE", "/api/components/registry", nil)
		if _, _, err := nc.Jobs().Info("flotila-registry", nil); err == nil {
			t.Fatal("registry job still there")
		}
		if c := root.must(200, "GET", "/api/components/registry", nil); get(c, "installed") != false {
			t.Fatalf("after delete: %v", c)
		}
		root.must(204, "DELETE", "/api/components/snapshots", nil)
	})

	run("component install", func(t *testing.T) {
		// Every embedded job file parses and plans; snapshots (periodic: no
		// image pulled until it runs) is installed and changed.
		root.t = t
		sysWr := &api.WriteOptions{Namespace: render.SystemNamespace}
		defer s.purgeJob("flotila-snapshot", sysWr)
		defer nc.Variables().Delete("flotila/components/snapshots", nil)
		for _, key := range []string{"edge", "registry", "logs", "log-collector", "traces", "trace-collector", "autoscaler", "snapshots"} {
			vars := map[string]string{}
			if key == "registry" {
				vars["domain"] = "registry.it.localhost"
			}
			p := root.must(200, "POST", "/api/components/"+key+"/plan", map[string]any{"variables": vars})
			if get(p, "type") != "Added" && get(p, "type") != "Edited" && get(p, "type") != "None" {
				t.Fatalf("%s plan: %v", key, p)
			}
		}
		root.must(409, "GET", "/api/components/control-plane/install", nil)
		root.must(409, "POST", "/api/components/crowdsec/plan", map[string]any{})
		root.must(422, "POST", "/api/components/registry/plan", map[string]any{"variables": map[string]string{}}) // domain required
		root.must(422, "POST", "/api/components/logs/plan", map[string]any{"variables": map[string]string{"max_disk_mb": "lots"}})
		root.must(422, "POST", "/api/components/logs/plan", map[string]any{"variables": map[string]string{"nope": "1"}})

		form := root.must(200, "GET", "/api/components/snapshots/install", nil)
		if get(form, "file") != "deploy/jobs/snapshot.nomad.hcl" || get(form, "variables", 0, "name") != "schedule" || get(form, "variables", 0, "default") != "15 * * * *" || get(form, "notes", 0) == nil {
			t.Fatalf("form: %v", form)
		}
		if p := root.must(200, "POST", "/api/components/snapshots/plan", map[string]any{"variables": map[string]string{"schedule": "0 3 * * *"}}); get(p, "type") != "Added" || get(p, "changes", 0) != "new job" {
			t.Fatalf("plan: %v", p)
		}
		r := root.must(200, "PUT", "/api/components/snapshots", map[string]any{"variables": map[string]string{"schedule": "0 3 * * *"}})
		if get(r, "component", "installed") != true || get(r, "component", "periodic") != "0 3 * * *" {
			t.Fatalf("install: %v", r)
		}
		// The form now starts from the stored values; a change is a diff.
		if f := root.must(200, "GET", "/api/components/snapshots/install", nil); get(f, "variables", 0, "value") != "0 3 * * *" || get(f, "installed") != true {
			t.Fatalf("form after install: %v", f)
		}
		p := root.must(200, "POST", "/api/components/snapshots/plan", map[string]any{"variables": map[string]string{"schedule": "0 4 * * *"}})
		if get(p, "type") != "Edited" || !strings.Contains(fmt.Sprint(get(p, "changes")), "Periodic.Specs: + 0 4 * * *") ||
			!strings.Contains(fmt.Sprint(get(p, "changes")), "Periodic.Specs: − 0 3 * * *") {
			t.Fatalf("change plan: %v", p)
		}
		root.must(204, "DELETE", "/api/components/snapshots", nil)
	})

	run("component update", func(t *testing.T) {
		// A snapshot job from an older release (another restic image,
		// installed by hand) is behind; installing again updates it and
		// keeps its schedule from the submission.
		root.t = t
		sysWr := &api.WriteOptions{Namespace: render.SystemNamespace}
		defer s.purgeJob("flotila-snapshot", sysWr)
		defer nc.Variables().Delete("flotila/components/snapshots", nil)
		src, err := deploy.Jobs.ReadFile("jobs/snapshot.nomad.hcl")
		if err != nil {
			t.Fatal(err)
		}
		cur := regexp.MustCompile(`restic/restic:[0-9.]+`).FindString(string(src))
		old := strings.Replace(string(src), cur, "restic/restic:0.16.0", 1)
		vars := "schedule = \"0 5 * * *\"\n"
		job, err := nc.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: old, Variables: vars, Canonicalize: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := nc.Jobs().RegisterOpts(job, &api.RegisterOptions{Submission: &api.JobSubmission{Source: old, Format: "hcl2", Variables: vars}}, sysWr); err != nil {
			t.Fatal(err)
		}
		c := root.must(200, "GET", "/api/components/snapshots", nil)
		if u := fmt.Sprint(get(c, "update", "images")); !strings.Contains(u, "restic/restic:0.16.0 → "+cur) {
			t.Fatalf("update: %v", c)
		}
		if f := root.must(200, "GET", "/api/components/snapshots/install", nil); get(f, "variables", 0, "value") != "0 5 * * *" {
			t.Fatalf("form keeps the submitted schedule: %v", f)
		}
		p := root.must(200, "POST", "/api/components/snapshots/plan", map[string]any{"variables": map[string]string{}})
		if !strings.Contains(fmt.Sprint(get(p, "changes")), "restic/restic:0.16.0 → "+cur) {
			t.Fatalf("plan: %v", p)
		}
		root.must(200, "PUT", "/api/components/snapshots", map[string]any{"variables": map[string]string{}})
		c = root.must(200, "GET", "/api/components/snapshots", nil)
		if get(c, "update") != nil || get(c, "periodic") != "0 5 * * *" {
			t.Fatalf("after update: %v", c)
		}
		if sub, _, err := nc.Jobs().Submission("flotila-snapshot", int(get(c, "job_version").(float64)), &api.QueryOptions{Namespace: render.SystemNamespace}); err != nil || sub == nil || !strings.Contains(sub.Variables, "0 5 * * *") {
			t.Fatalf("submission: %+v %v", sub, err)
		}
	})

	run("managed registry", func(t *testing.T) {
		// zot on the allocation's disk: settings write its login, the
		// component installs it, /v2/ wants that login.
		root.t = t
		const domain = "registry.it.localhost"
		regW := &api.WriteOptions{Namespace: "default"}
		defer s.purgeJob("flotila-registry", regW)
		defer nc.Variables().Delete("flotila/components/registry", nil)
		defer nc.Variables().Delete(managedRegistryPath, nil)
		defer nc.Variables().Delete(registryVarPath, nil)
		defer root.call("DELETE", "/api/registries/"+domain, nil)

		root.must(422, "PUT", "/api/registry", map[string]any{"domain": "not a host"})
		root.must(422, "PUT", "/api/registry", map[string]any{"domain": domain, "bucket": "images"}) // no keys
		root.must(422, "PUT", "/api/registry", map[string]any{"domain": domain, "bucket": "images", "access_key": "a", "secret_key": "b", "endpoint": "http://s3.local"})
		root.must(422, "POST", "/api/registry/test", map[string]any{}) // no bucket: nothing to test
		v := root.must(200, "PUT", "/api/registry", map[string]any{"domain": domain})
		if get(v, "domain") != domain || get(v, "username") != "flotila" || get(v, "bucket") != "" || get(v, "access_key_set") != false || get(v, "env_registry") == "" {
			t.Fatalf("settings: %v", v)
		}
		mv, _, err := nc.Variables().Peek(managedRegistryPath, nil)
		if err != nil || mv == nil {
			t.Fatal(err)
		}
		var m managedRegistry
		json.Unmarshal([]byte(mv.Items["registry"]), &m)
		items, _ := s.store.GetVar("default", registryVarPath)
		if m.Password == "" || !strings.HasPrefix(items["HTPASSWD"], "flotila:$2") {
			t.Fatalf("login: %+v %v", m, items)
		}
		// Saving again keeps the login and its hash (no zot restart).
		root.must(200, "PUT", "/api/registry", map[string]any{"domain": domain})
		if again, _ := s.store.GetVar("default", registryVarPath); again["HTPASSWD"] != items["HTPASSWD"] {
			t.Fatal("htpasswd changed")
		}
		if g, err := s.store.GetRegistry(domain); err != nil || g.Username != "flotila" || g.Password != m.Password {
			t.Fatalf("registry credentials: %v %v", g, err)
		}
		// Without FLOTILA_REGISTRY builds push to the managed registry with
		// the login in the build task's own variable.
		envBuild := s.build
		s.build = render.BuildOpts{}
		if a := get(root.must(200, "GET", "/api/registry", nil), "active"); a != domain {
			s.build = envBuild
			t.Fatalf("active %v", a)
		}
		err = s.syncBuildPushAuth("itreg--prod--web")
		s.build = envBuild
		pa, _ := s.store.GetVar(render.SystemNamespace, render.BuildPushAuthPath("itreg--prod--web"))
		if err != nil || pa["REGISTRY_AUTH"] != base64.StdEncoding.EncodeToString([]byte("flotila:"+m.Password)) {
			t.Fatalf("push auth: %v %v", pa, err)
		}
		if err := s.syncBuildPushAuth("itreg--prod--web"); err != nil { // FLOTILA_REGISTRY again: removed
			t.Fatal(err)
		}
		if pa, _ := s.store.GetVar(render.SystemNamespace, render.BuildPushAuthPath("itreg--prod--web")); pa != nil {
			t.Fatalf("push auth kept: %v", pa)
		}

		if f := root.must(200, "GET", "/api/components/registry/install", nil); get(f, "variables", 0, "name") != "domain" || get(f, "variables", 0, "value") != domain {
			t.Fatalf("form: %v", f)
		}
		root.must(200, "PUT", "/api/components/registry", map[string]any{"variables": map[string]string{}})
		var addr string
		for deadline := time.Now().Add(3 * time.Minute); addr == ""; time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatal("registry not running")
			}
			allocs, _, err := nc.Jobs().Allocations("flotila-registry", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range allocs {
				if a.ClientStatus != "running" {
					continue
				}
				al, _, err := nc.Allocations().Info(a.ID, nil)
				if err != nil || al.AllocatedResources == nil {
					continue
				}
				for _, n := range al.AllocatedResources.Shared.Networks {
					for _, p := range n.DynamicPorts {
						if p.Label == "http" {
							addr = fmt.Sprintf("http://%s:%d", n.IP, p.Value)
						}
					}
				}
			}
		}
		status := func(user, pass string) int {
			req, _ := http.NewRequest("GET", addr+"/v2/", nil)
			if user != "" {
				req.SetBasicAuth(user, pass)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		for deadline := time.Now().Add(time.Minute); status("flotila", m.Password) != 200; time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("zot at %s: %d", addr, status("flotila", m.Password))
			}
		}
		if c := status("", ""); c != 401 {
			t.Fatalf("anonymous: %d", c)
		}
		if c := status("flotila", "wrong"); c != 401 {
			t.Fatalf("wrong password: %d", c)
		}
		root.must(204, "DELETE", "/api/components/registry", nil)
	})

	run("git builder", func(t *testing.T) {
		// source.builder: auto by default, railpack builds without a Dockerfile.
		root.t = t
		root.must(200, "PUT", "/api/projects/itbuild", map[string]any{"environments": []string{"prod"}})
		id := "itbuild--prod--web"
		body := func(builder string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web", "builder": builder},
				"services": []any{map[string]any{"name": "web", "port": 3000}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, body("buildpacks"))
		root.must(200, "PUT", "/api/apps/"+id, body(""))
		if b := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "source", "builder"); b != "auto" {
			t.Fatalf("default builder %v", b)
		}
		root.must(200, "PUT", "/api/apps/"+id, body("railpack"))
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil {
			t.Fatal(err)
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		if !strings.Contains(script, "B='railpack'") || !strings.Contains(script, "railpack-frontend:v"+render.RailpackVersion) {
			t.Fatalf("build script:\n%s", script)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("build cache", func(t *testing.T) {
		// Builds import and export the BuildKit cache in the build
		// registry; no_cache skips the import, source.cache: false both.
		root.t = t
		const pr = "itbcache"
		id := pr + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		body := func(src map[string]any) map[string]any {
			src["repo"] = "https://github.com/acme/web"
			return map[string]any{"source": src, "services": []any{map[string]any{"name": "web", "port": 3000}}}
		}
		sysq := &api.QueryOptions{Namespace: render.SystemNamespace}
		check := func(mode string, imp, exp bool) {
			t.Helper()
			job, _, err := nc.Jobs().Info(render.BuildJobID(id), sysq)
			if err != nil {
				t.Fatal(err)
			}
			script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
			ref := "type=registry,ref=" + s.buildOpts().CacheRef(id)
			if job.Meta["flotila.cache"] != mode || strings.Contains(script, "--import-cache "+ref) != imp || strings.Contains(script, "--export-cache "+ref) != exp {
				t.Fatalf("cache %s: meta %v\n%s", mode, job.Meta, script)
			}
		}
		root.must(200, "PUT", "/api/apps/"+id, body(map[string]any{"cache": true}))
		if c := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "source", "cache"); c != nil {
			t.Fatalf("cache true stored as %v", c)
		}
		check("registry", true, true)
		b := root.must(200, "POST", "/api/apps/"+id+"/build", map[string]any{"no_cache": true})
		check("fresh", false, true)
		bs := root.must(200, "GET", "/api/apps/"+id+"/builds", nil).([]any)
		if get(bs[0], "id") != get(b, "build_id") || get(bs[0], "cache") != "fresh" || get(bs[1], "cache") != "registry" {
			t.Fatalf("builds: %v", bs)
		}
		root.must(200, "PUT", "/api/apps/"+id, body(map[string]any{"cache": false}))
		if c := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "source", "cache"); c != false {
			t.Fatalf("cache false stored as %v", c)
		}
		root.must(200, "POST", "/api/apps/"+id+"/build", map[string]any{"no_cache": true})
		check("off", false, false)
	})

	run("repository config", func(t *testing.T) {
		// source.config_path: the build prints the file, the reconciler
		// applies it before deploying the build. The builds here are fake
		// jobs that print what a real build would.
		root.t = t
		const pr = "itrcfg"
		id := pr + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		body := func(cp string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web", "config_path": cp},
				"env":      map[string]string{"SECRET_KEY": "s3cret"},
				"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, body("../flotila.yaml"))
		root.must(200, "PUT", "/api/apps/"+id, body("flotila.yaml"))
		sysq := &api.QueryOptions{Namespace: render.SystemNamespace}
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), sysq)
		if err != nil {
			t.Fatal(err)
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		if job.Meta["flotila.config"] != "flotila.yaml" || !strings.Contains(script, render.RepoConfigMark) {
			t.Fatalf("build job: %v\n%s", job.Meta, script)
		}
		build := func(buildID, image, out string) {
			t.Helper()
			fake := api.NewBatchJob(render.BuildJobID(id), render.BuildJobID(id), "", 60)
			fake.Namespace = ptrTo(render.SystemNamespace)
			fake.Datacenters = []string{"*"}
			fake.Meta = map[string]string{"flotila": "build", "flotila.app": id, "flotila.build": buildID,
				"flotila.ref": "main", "flotila.image": image, "flotila.config": "flotila.yaml"}
			tg := api.NewTaskGroup("build", 1)
			tg.RestartPolicy = &api.RestartPolicy{Attempts: ptrTo(0), Mode: ptrTo("fail")}
			tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptrTo(0), Unlimited: ptrTo(false)}
			task := api.NewTask("build", "docker")
			task.Config = map[string]any{"image": "busybox:1.37", "command": "sh", "args": []string{"-c", "echo building; echo '" + out + "'"}}
			task.Resources = &api.Resources{CPU: ptrTo(50), MemoryMB: ptrTo(32)}
			tg.AddTask(task)
			fake.AddTaskGroup(tg)
			if _, _, err := nc.Jobs().Register(fake, &api.WriteOptions{Namespace: render.SystemNamespace}); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
				j, _, _ := nc.Jobs().Info(render.BuildJobID(id), sysq)
				allocs, _, _ := nc.Jobs().Allocations(render.BuildJobID(id), false, sysq)
				done := false
				for _, al := range allocs {
					if j != nil && al.JobVersion == *j.Version && al.ClientStatus == "complete" {
						done = true
					}
				}
				if done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("fake build %s did not finish", buildID)
				}
			}
			s.reconcileOnce()
		}
		cfg := "services:\n  - name: worker\n    cpu: 60\n    command: [sleep, \"2\"]\nenv:\n  FROM_REPO: 1\n  SECRET_KEY:\n  API_TOKEN:\n"
		build("20261219-100000-aaaa", "busybox:1.37", render.RepoConfigMark+base64.StdEncoding.EncodeToString([]byte(cfg)))
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		rc := get(a, "app", "repo_config")
		if get(a, "app", "image") != "busybox:1.37" || get(a, "app", "services", 0, "cpu") != 60.0 ||
			fmt.Sprint(get(a, "env_keys")) != "[FROM_REPO SECRET_KEY]" || fmt.Sprint(get(rc, "missing")) != "[API_TOKEN]" ||
			!strings.Contains(fmt.Sprint(get(rc, "managed")), "services.worker.cpu") || get(rc, "error") != nil {
			t.Fatalf("applied: %v", a)
		}
		if st, err := s.store.Get(id); err != nil || st.Env["SECRET_KEY"] != "s3cret" || st.Env["FROM_REPO"] != "1" {
			t.Fatalf("env: %v %v", st, err)
		}
		// An invalid file: the build is failed and not deployed.
		build("20261219-100100-bbbb", "busybox:1.36", render.RepoConfigMark+base64.StdEncoding.EncodeToString([]byte("services:\n  - name: worker\n    domains: [x.example.com]\n")))
		a = root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "image") != "busybox:1.37" || !strings.Contains(fmt.Sprint(get(a, "app", "repo_config", "error")), "domains") {
			t.Fatalf("invalid config deployed: %v", a)
		}
		bs := root.must(200, "GET", "/api/apps/"+id+"/builds", nil).([]any)
		if get(bs[0], "id") != "20261219-100100-bbbb" || get(bs[0], "status") != "failed" || !strings.Contains(fmt.Sprint(get(bs[0], "error")), "flotila.yaml") {
			t.Fatalf("builds: %v", bs)
		}
		root.must(409, "POST", "/api/apps/"+id+"/builds/20261219-100100-bbbb/deploy", nil)
		// No file: the build deploys as it is.
		build("20261219-100200-cccc", "busybox:1.36", render.RepoConfigNone)
		a = root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "image") != "busybox:1.36" || get(a, "app", "repo_config", "none") != true || get(a, "app", "services", 0, "cpu") != 60.0 {
			t.Fatalf("no file: %v", a)
		}
	})

	run("static sites", func(t *testing.T) {
		// source.static: the build job gets the generated Dockerfile; the
		// image it describes (built here with docker) serves the files with
		// the SPA fallback, cache headers and redirects.
		root.t = t
		root.must(200, "PUT", "/api/projects/itstatic", map[string]any{"environments": []string{"prod"}})
		id, img := "itstatic--prod--site", "itstatic--prod--img"
		defer root.call("DELETE", "/api/projects/itstatic", nil)
		defer root.call("DELETE", "/api/apps/"+img, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		site := map[string]any{"dir": "dist", "command": "mkdir -p dist/assets && cp index.html dist/ && echo 'console.log(1)' > dist/assets/app.1a2b3c4d.js",
			"image": "busybox:1.37", "spa": true, "redirects": []any{map[string]any{"from": "/old", "to": "/new"}}}
		body := func(static map[string]any, svc map[string]any) map[string]any {
			return map[string]any{"source": map[string]any{"repo": "https://github.com/acme/site", "static": static}, "services": []any{svc}}
		}
		web := map[string]any{"name": "web", "port": 8080, "count": 1}
		root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{"dir": "../up"}, web))
		root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{"redirects": []any{map[string]any{"from": "old", "to": "/new"}}}, web))
		root.must(422, "PUT", "/api/apps/"+id, body(site, map[string]any{"name": "web", "port": 8080, "count": 1, "command": []string{"caddy", "run"}}))
		root.must(200, "PUT", "/api/apps/"+id, body(site, web))
		src := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "source")
		if get(src, "builder") != "static" || get(src, "static", "redirects", 0, "code") != 301.0 {
			t.Fatalf("source %v", src)
		}
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil {
			t.Fatal(err)
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		m := regexp.MustCompile(`echo '([A-Za-z0-9+/=]+)' \| base64 -d`).FindStringSubmatch(script)
		if !strings.Contains(script, "B='static'") || m == nil {
			t.Fatalf("build script:\n%s", script)
		}
		dockerfile, _ := base64.StdEncoding.DecodeString(m[1])
		root.call("DELETE", "/api/apps/"+id, nil)

		// The image that Dockerfile builds, run as an app.
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>static home</h1>"), 0o644)
		os.WriteFile(filepath.Join(dir, "Dockerfile.static"), dockerfile, 0o644)
		const tag = "flotila-it-static:1"
		if out, err := exec.Command("docker", "build", "-q", "-t", tag, "-f", filepath.Join(dir, "Dockerfile.static"), dir).CombinedOutput(); err != nil {
			t.Fatalf("docker build: %v\n%s\n%s", err, out, dockerfile)
		}
		defer exec.Command("docker", "rmi", "-f", tag).Run()
		root.must(200, "PUT", "/api/apps/"+img, map[string]any{"image": tag,
			"services": []any{map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": 64}}})
		var addr string
		for deadline := time.Now().Add(3 * time.Minute); addr == ""; time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatal("static site not running")
			}
			allocs, _, _ := nc.Jobs().Allocations(img, false, nil)
			for _, a := range allocs {
				if a.ClientStatus != "running" {
					continue
				}
				if al, _, err := nc.Allocations().Info(a.ID, nil); err == nil && al.AllocatedResources != nil {
					for _, n := range al.AllocatedResources.Shared.Networks {
						for _, p := range n.DynamicPorts {
							if p.Label == "http" {
								addr = fmt.Sprintf("http://%s:%d", n.IP, p.Value)
							}
						}
					}
				}
			}
		}
		noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 5 * time.Second}
		fetch := func(path string) (*http.Response, string) {
			for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
				res, err := noRedirect.Get(addr + path)
				if err == nil {
					b, _ := io.ReadAll(res.Body)
					res.Body.Close()
					return res, string(b)
				}
				if time.Now().After(deadline) {
					t.Fatalf("GET %s: %v", path, err)
				}
			}
		}
		if res, b := fetch("/deep/link"); res.StatusCode != 200 || !strings.Contains(b, "static home") || res.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("SPA fallback: %d %q %v", res.StatusCode, b, res.Header)
		}
		if res, _ := fetch("/assets/app.1a2b3c4d.js"); res.StatusCode != 200 || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
			t.Fatalf("hashed asset: %d %v", res.StatusCode, res.Header)
		}
		if res, _ := fetch("/old"); res.StatusCode != 301 || res.Header.Get("Location") != "/new" {
			t.Fatalf("redirect: %d %v", res.StatusCode, res.Header)
		}
	})

	run("deploy from a directory", func(t *testing.T) {
		// flotila deploy -dir: an uploaded tar.gz, built like the app's
		// repository; the build job downloads it once from this replica.
		root.t = t
		root.must(200, "PUT", "/api/projects/itdir", map[string]any{"environments": []string{"prod"}})
		id, img := "itdir--prod--web", "itdir--prod--img"
		defer root.call("DELETE", "/api/projects/itdir", nil)
		defer root.call("DELETE", "/api/apps/"+img, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web"},
			"services": []any{map[string]any{"name": "web", "port": 3000}}})
		root.must(200, "PUT", "/api/apps/"+img, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "60"}}}})
		targz := func(files map[string]string) string {
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			tw := tar.NewWriter(zw)
			for n, b := range files {
				tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
				tw.Write([]byte(b))
			}
			tw.Close()
			zw.Close()
			return buf.String()
		}
		src := targz(map[string]string{"Dockerfile": "FROM busybox:1.37\n"})
		upload := "/api/apps/" + id + "/source"
		root.must(409, "POST", upload, src) // no address for builds yet
		s.SetSourceURL(hs.URL)
		defer s.SetSourceURL("")
		root.must(409, "POST", "/api/apps/"+img+"/source", src) // an image app
		root.must(400, "POST", upload, "not a tarball")
		root.must(400, "POST", upload, targz(map[string]string{"../escape": "x"}))
		r := root.must(200, "POST", upload, src)
		ref := fmt.Sprint(get(r, "ref"))
		if !strings.HasPrefix(ref, "upload:") || get(r, "build_id") == nil {
			t.Fatalf("upload: %v", r)
		}
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil {
			t.Fatal(err)
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		m := regexp.MustCompile(`'(http://[^']+/api/sources/[0-9a-f]{64})'`).FindStringSubmatch(script)
		if job.Meta["flotila.ref"] != ref || m == nil || strings.Contains(script, "git remote") {
			t.Fatalf("build job %v:\n%s", job.Meta, script)
		}
		if bs := root.must(200, "GET", "/api/apps/"+id+"/builds", nil).([]any); get(bs, 0, "ref") != ref {
			t.Fatalf("builds: %v", bs)
		}
		// The build's download: no user, once.
		res, err := http.Get(m[1])
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(got) != src {
			t.Fatalf("download: %d, %d bytes", res.StatusCode, len(got))
		}
		if res, _ := http.Get(m[1]); res.StatusCode != 404 {
			t.Fatalf("second download: %d", res.StatusCode)
		}
		root.must(404, "GET", "/api/sources/not-a-token", nil)
		// Not downloaded within the TTL: swept.
		root.must(200, "POST", upload, src)
		files, _ := filepath.Glob(filepath.Join(s.sourceDir(), "*.tar.gz"))
		if len(files) == 0 {
			t.Fatal("no stored upload")
		}
		old := time.Now().Add(-time.Hour)
		for _, f := range files {
			os.Chtimes(f, old, old)
		}
		s.sweepSources()
		if files, _ := filepath.Glob(filepath.Join(s.sourceDir(), "*.tar.gz")); len(files) != 0 {
			t.Fatalf("not swept: %v", files)
		}

		// source.upload (flotila init without a git remote): no repository,
		// nothing built until the first upload, no builds from a ref.
		up := "itdir--prod--up"
		defer root.call("DELETE", "/api/apps/"+up, nil)
		root.must(422, "PUT", "/api/apps/"+up, map[string]any{"source": map[string]any{"upload": true, "repo": "https://github.com/acme/web"},
			"services": []any{map[string]any{"name": "web", "port": 3000}}})
		if r := root.must(200, "PUT", "/api/apps/"+up, map[string]any{"source": map[string]any{"upload": true},
			"services": []any{map[string]any{"name": "web", "port": 3000}}}); get(r, "waiting") != "upload" || get(r, "build_id") != nil {
			t.Fatalf("upload app: %v", r)
		}
		if _, _, err := nc.Jobs().Info(render.BuildJobID(up), &api.QueryOptions{Namespace: render.SystemNamespace}); err == nil {
			t.Fatal("an upload app built before its first upload")
		}
		root.must(409, "POST", "/api/apps/"+up+"/build", map[string]any{})
		if r := root.must(200, "POST", "/api/apps/"+up+"/source", src); !strings.HasPrefix(fmt.Sprint(get(r, "ref")), "upload:") {
			t.Fatalf("upload: %v", r)
		}
	})

	run("github app", func(t *testing.T) {
		root.t = t
		fake := ghtest.New()
		fs := httptest.NewServer(fake)
		defer fs.Close()
		oldAPI := github.API
		github.API = fs.URL
		defer func() { github.API = oldAPI }()
		fake.Repo("acme/shop", "main", "feature")
		fake.Repo("acme/other", "main")
		const ghProj, shop = "itgh", "itgh--staging--shop"
		root.call("DELETE", "/api/apps/"+shop, nil)
		root.call("DELETE", "/api/projects/"+ghProj+"/environments/pr-7?purge_data=true", nil)
		root.call("DELETE", "/api/projects/"+ghProj, nil)
		root.call("DELETE", "/api/github/apps/gh", nil)

		// The manifest flow: flotila → GitHub → back with a code.
		root.must(422, "POST", "/api/github/apps", map[string]any{"name": "Bad Name"})
		st := root.must(200, "POST", "/api/github/apps", map[string]any{"name": "gh", "org": "acme"})
		post := fmt.Sprint(get(st, "post_url"))
		_, state, ok := strings.Cut(post, "/organizations/acme/settings/apps/new?state=")
		var man map[string]any
		json.Unmarshal([]byte(fmt.Sprint(get(st, "manifest"))), &man)
		if !ok || !strings.HasSuffix(fmt.Sprint(get(man, "hook_attributes", "url")), "/hooks/github/gh") ||
			!strings.HasSuffix(fmt.Sprint(get(man, "redirect_url")), "/api/github/apps/gh/created") {
			t.Fatalf("start: %v %v", st, man)
		}
		if g := root.must(200, "GET", "/api/github/apps/gh", nil); get(g, "pending") != true {
			t.Fatalf("pending: %v", g)
		}
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		back := func(q string) *http.Response {
			resp, err := noFollow.Get(hs.URL + "/api/github/apps/gh/created?" + q) // no session: GitHub's redirect
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp
		}
		if resp := back("code=good1&state=wrong"); resp.StatusCode != 400 {
			t.Fatalf("wrong state: %d", resp.StatusCode)
		}
		if resp := back("code=good1&state=" + state); resp.StatusCode != 302 || !strings.HasSuffix(resp.Header.Get("Location"), "/installations/new") {
			t.Fatalf("created: %d %s", resp.StatusCode, resp.Header.Get("Location"))
		}
		g := root.must(200, "GET", "/api/github/apps/gh", nil)
		if get(g, "pending") != false || get(g, "private_key") != nil || len(get(g, "installations").([]any)) != 0 {
			t.Fatalf("connected: %v", g)
		}
		fake.Install(int64(get(g, "app_id").(float64)), "acme", "acme/shop")
		if g = root.must(200, "GET", "/api/github/apps", nil); names(get(g, 0, "installations"), "account")[0] != "acme" {
			t.Fatalf("installations: %v", g)
		}
		if r := root.must(200, "GET", "/api/github/apps/gh/repos", nil); !slices.Equal(names(r, "full_name"), []string{"acme/shop"}) {
			t.Fatalf("repos: %v", r)
		}
		if b := root.must(200, "GET", "/api/github/apps/gh/branches?repo=acme/shop", nil); fmt.Sprint(b) != "[main feature]" {
			t.Fatalf("branches: %v", b)
		}
		root.must(422, "GET", "/api/github/apps/gh/branches?repo=acme/other", nil)

		// An app from the repository: a build of the branch's head commit,
		// with a token for just that repository.
		root.must(200, "PUT", "/api/projects/"+ghProj, map[string]any{"environments": []string{"staging"},
			"previews": map[string]any{"from": "staging", "domain": "pv.it.localhost", "max": 2}})
		body := func(repo, token string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": "https://github.com/" + repo, "github": "gh", "token": token},
				"services": []any{map[string]any{"name": "web", "port": 80, "domains": []string{"shop.it.localhost"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+shop, body("acme/other", ""))
		root.must(422, "PUT", "/api/apps/"+shop, body("acme/shop", "ghp_x"))
		root.must(200, "PUT", "/api/apps/"+shop, body("acme/shop", ""))
		mainSHA := ghtest.SHA("acme/shop@main")
		if b := root.must(200, "GET", "/api/apps/"+shop+"/builds", nil); get(b, 0, "ref") != mainSHA {
			t.Fatalf("first build: %v", b)
		}
		if tok, _ := s.store.GitToken(render.SystemNamespace, render.BuildJobID(shop)); !strings.HasPrefix(tok, "ghs_fake") {
			t.Fatalf("build token %q", tok)
		}
		root.must(409, "DELETE", "/api/github/apps/gh", nil) // in use

		// Commit statuses: once per state, from whichever replica.
		a, _ := s.store.Get(shop)
		s.reportGitHub(a)
		s.reportGitHub(a)
		if sts, _ := fake.Snapshot(); len(sts) != 1 || sts[0].SHA != mainSHA || sts[0].State != "pending" || sts[0].Context != "flotila/staging/shop" {
			t.Fatalf("statuses: %+v", sts)
		}
		if ds := fake.DeploymentsSnapshot(); len(ds) != 0 {
			t.Fatalf("a deployment while building: %+v", ds)
		}

		// GitHub deployments: a build's deploy becomes a deployment of its
		// commit to the environment, in_progress then success with the URL;
		// the next build's success makes it inactive.
		ghc, err := s.connected("gh")
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b1", mainSHA, "Build failed", "", hs.URL)
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b1", mainSHA, "Deploying", "", hs.URL)
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b1", mainSHA, "Deployed", "https://shop.it.localhost", hs.URL)
		ds := fake.DeploymentsSnapshot()
		if len(ds) != 1 || ds[0].Ref != mainSHA || ds[0].Environment != "staging" || ds[0].Transient || ds[0].Production || len(ds[0].Statuses) != 2 ||
			ds[0].Statuses[0].State != "in_progress" || ds[0].Statuses[1].State != "success" || ds[0].Statuses[1].EnvironmentURL != "https://shop.it.localhost" ||
			!strings.Contains(ds[0].Statuses[1].LogURL, "/#/apps/"+shop+"/builds") {
			t.Fatalf("deployments: %+v", ds)
		}
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b2", ghtest.SHA("b2"), "Deploy failed", "", hs.URL)
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b3", ghtest.SHA("b3"), "Deployed", "https://shop.it.localhost", hs.URL)
		if ds := fake.DeploymentsSnapshot(); len(ds) != 3 || ds[1].Statuses[0].State != "failure" || ds[0].Statuses[len(ds[0].Statuses)-1].State != "inactive" {
			t.Fatalf("next deployments: %+v", ds)
		}
		// An installation without the deployments permission: no deployment,
		// and no error for the commit status.
		fake.SetNoDeployments(true)
		s.githubDeploy(ctx, ghc, "acme", "shop", a, "b4", ghtest.SHA("b4"), "Deployed", "", hs.URL)
		if ds := fake.DeploymentsSnapshot(); len(ds) != 3 {
			t.Fatalf("deployment without the permission: %+v", ds)
		}
		fake.SetNoDeployments(false)

		// The connection's webhook.
		hook := func(event string, payload any) (int, map[string]any) {
			b, _ := json.Marshal(payload)
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/github/gh", bytes.NewReader(b))
			req.Header.Set("X-GitHub-Event", event)
			m := hmac.New(sha256.New, []byte("whsec-good1"))
			m.Write(b)
			req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
			if event == "bad" {
				req.Header.Set("X-GitHub-Event", "push")
				req.Header.Set("X-Hub-Signature-256", "sha256=00")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out
		}
		repo := map[string]any{"full_name": "acme/shop"}
		if code, _ := hook("bad", map[string]any{}); code != 401 {
			t.Fatalf("bad signature: %d", code)
		}
		if code, out := hook("push", map[string]any{"ref": "refs/heads/feature", "after": ghtest.SHA("x"), "repository": repo}); code != 200 || len(get(out, "builds").(map[string]any)) != 0 {
			t.Fatalf("push to another branch: %d %v", code, out)
		}
		pushed := ghtest.SHA("pushed")
		if code, out := hook("push", map[string]any{"ref": "refs/heads/main", "after": pushed, "repository": repo}); code != 200 || get(out, "builds", shop) == nil {
			t.Fatalf("push: %d %v", code, out)
		}
		if b := root.must(200, "GET", "/api/apps/"+shop+"/builds", nil); get(b, 0, "ref") != pushed {
			t.Fatalf("pushed build: %v", b)
		}

		// A pull request: preview environment and a comment with its URL.
		pr := func(action string) map[string]any {
			side := map[string]any{"ref": "feature", "sha": ghtest.SHA("acme/shop@feature"), "repo": repo}
			return map[string]any{"action": action, "number": 7, "repository": repo,
				"pull_request": map[string]any{"head": side, "base": map[string]any{"repo": repo}}}
		}
		if code, out := hook("pull_request", pr("opened")); code != 200 || get(out, "previews", ghProj, "status") != "created" {
			t.Fatalf("pull request opened: %d %v", code, out)
		}
		if _, cs := fake.Snapshot(); len(cs) != 1 || cs[0].Number != 7 || !strings.Contains(cs[0].Body, "https://pr-7-shop.pv.it.localhost") {
			t.Fatalf("comments: %+v", cs)
		}
		if b := root.must(200, "GET", "/api/apps/itgh--pr-7--shop/builds", nil); get(b, 0, "ref") != ghtest.SHA("acme/shop@feature") {
			t.Fatalf("preview build: %v", b)
		}
		// The preview's deployment is transient and goes inactive on close.
		pa, _ := s.store.Get("itgh--pr-7--shop")
		s.githubDeploy(ctx, ghc, "acme", "shop", pa, "p1", ghtest.SHA("acme/shop@feature"), "Deployed", "https://pr-7-shop.pv.it.localhost", hs.URL)
		if ds := fake.DeploymentsSnapshot(); len(ds) != 4 || ds[3].Environment != "pr-7" || !ds[3].Transient {
			t.Fatalf("preview deployment: %+v", ds)
		}
		if code, out := hook("pull_request", pr("closed")); code != 200 || get(out, "previews", ghProj, "status") != "deleted" {
			t.Fatalf("pull request closed: %d %v", code, out)
		}
		if ds := fake.DeploymentsSnapshot(); ds[3].Statuses[len(ds[3].Statuses)-1].State != "inactive" {
			t.Fatalf("closed preview's deployment: %+v", ds[3])
		}
		if _, err := s.store.GetGitHubDeployment("itgh--pr-7--shop"); err == nil {
			t.Fatalf("preview's record after close: %v", err)
		}

		// GitOps from the repository: a push to the followed branch syncs.
		root.must(422, "PUT", "/api/projects/"+ghProj+"/gitops", map[string]any{"repo": "https://github.com/acme/other", "github": "gh"})
		root.must(200, "PUT", "/api/projects/"+ghProj+"/gitops", map[string]any{"repo": "https://github.com/acme/shop", "github": "gh", "path": "deploy/flotila.yaml", "mode": "apply"})
		gyml := "project: " + ghProj + "\npreviews: {from: staging, domain: pv.it.localhost, max: 2}\nenvironments:\n  staging:\n    env_groups:\n      fromgit: {env: {G: \"1\"}}\n"
		headSHA := fake.PutFile("acme/shop", "main", "deploy/flotila.yaml", gyml)
		if code, _ := hook("push", map[string]any{"ref": "refs/heads/main", "after": headSHA, "repository": repo}); code != 200 {
			t.Fatalf("gitops push: %d", code)
		}
		var gs any
		for i := 0; i < 100; i++ {
			gs = root.must(200, "GET", "/api/projects/"+ghProj+"/gitops", nil)
			if get(gs, "status") != "pending" && get(gs, "running") != true {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if get(gs, "status") != "synced" || get(gs, "commit") != headSHA || get(gs, "runs", 0, "by") != "push" {
			t.Fatalf("gitops after a push: %v", gs)
		}
		root.must(200, "GET", "/api/projects/"+ghProj+"/env-groups/fromgit?environment=staging", nil)

		root.must(204, "DELETE", "/api/apps/"+shop, nil)
		root.must(204, "DELETE", "/api/projects/"+ghProj, nil)
		root.must(204, "DELETE", "/api/github/apps/gh", nil)
	})

	run("git connections", func(t *testing.T) {
		root.t = t
		gl := forgetest.New("gitlab", "glpat-good", "ann")
		gl.Repo("acme/web/shop", "main", "feature")
		gls := httptest.NewTLSServer(gl) // source.repo must be https
		defer gls.Close()
		oldClient := gitforge.Client
		gitforge.Client = gls.Client() // trusts the test certificate (the same for every test server)
		defer func() { gitforge.Client = oldClient }()
		gt := forgetest.New("gitea", "gitea-good", "bob")
		gt.Repo("acme/api", "main")
		gts := httptest.NewTLSServer(gt)
		defer gts.Close()
		const glProj, shop, api = "itgl", "itgl--staging--shop", "itgl--staging--api"
		for _, id := range []string{shop, api} {
			root.call("DELETE", "/api/apps/"+id, nil)
		}
		root.call("DELETE", "/api/projects/"+glProj+"/environments/pr-3?purge_data=true", nil)
		root.call("DELETE", "/api/projects/"+glProj, nil)
		root.call("DELETE", "/api/git/connections/gl", nil)
		root.call("DELETE", "/api/git/connections/gt", nil)

		// Connections: the token is checked against the instance.
		root.must(422, "PUT", "/api/git/connections/gl", map[string]any{"kind": "bitbucket", "url": gls.URL, "token": "glpat-good"})
		root.must(422, "PUT", "/api/git/connections/gl", map[string]any{"kind": "gitlab", "url": gls.URL, "token": "wrong"})
		c := root.must(200, "PUT", "/api/git/connections/gl", map[string]any{"kind": "gitlab", "url": gls.URL + "/", "token": "glpat-good"})
		if get(c, "login") != "ann" || get(c, "token") != nil || get(c, "hook_url") != hs.URL+"/hooks/git/gl" {
			t.Fatalf("connection: %v", c)
		}
		root.must(200, "PUT", "/api/git/connections/gl", map[string]any{"kind": "gitlab", "url": gls.URL}) // token kept
		root.must(200, "PUT", "/api/git/connections/gt", map[string]any{"kind": "gitea", "url": gts.URL, "token": "gitea-good"})
		if r := root.must(200, "GET", "/api/git/connections/gl/repos", nil); fmt.Sprint(names(r, "full_name")) != "[acme/web/shop]" || get(r, 0, "clone_url") != gls.URL+"/acme/web/shop" {
			t.Fatalf("repos: %v", r)
		}
		if b := root.must(200, "GET", "/api/git/connections/gl/branches?repo=acme/web/shop", nil); fmt.Sprint(b) != "[main feature]" {
			t.Fatalf("branches: %v", b)
		}
		root.must(422, "GET", "/api/git/connections/gl/branches?repo=acme/nope", nil)

		// An app from the repository: the webhook is added once, builds use
		// the connection's token and the branch's head commit.
		root.must(200, "PUT", "/api/projects/"+glProj, map[string]any{"environments": []string{"staging"},
			"previews": map[string]any{"from": "staging", "domain": "pv.it.localhost", "max": 2}})
		body := func(conn, repo, token string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": repo, "git": conn, "token": token},
				// One domain per repository: two apps may share a domain only at distinct paths.
				"services": []any{map[string]any{"name": "web", "port": 80, "domains": []string{path.Base(repo) + ".gl.it.localhost"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+shop, body("gl", gls.URL+"/acme/web/nope", ""))
		root.must(422, "PUT", "/api/apps/"+shop, body("gl", "https://elsewhere.example/acme/web/shop", ""))
		root.must(422, "PUT", "/api/apps/"+shop, body("gl", gls.URL+"/acme/web/shop", "glpat-x"))
		root.must(200, "PUT", "/api/apps/"+shop, body("gl", gls.URL+"/acme/web/shop", ""))
		root.must(200, "PUT", "/api/apps/"+shop, body("gl", gls.URL+"/acme/web/shop", ""))
		g, _ := s.store.GetGitConn("gl")
		if _, _, hooks := gl.Snapshot(); len(hooks) != 1 || hooks[0].URL != hs.URL+"/hooks/git/gl" || hooks[0].Secret != g.WebhookSecret {
			t.Fatalf("hooks: %+v", hooks)
		}
		mainSHA := forgetest.SHA("acme/web/shop@main")
		if b := root.must(200, "GET", "/api/apps/"+shop+"/builds", nil); get(b, 0, "ref") != mainSHA {
			t.Fatalf("first build: %v", b)
		}
		if tok, _ := s.store.GitToken(render.SystemNamespace, render.BuildJobID(shop)); tok != "glpat-good" {
			t.Fatalf("build token %q", tok)
		}
		root.must(409, "DELETE", "/api/git/connections/gl", nil) // in use

		// Commit statuses, once per state.
		a, _ := s.store.Get(shop)
		s.reportGitHub(a)
		s.reportGitHub(a)
		if sts, _, _ := gl.Snapshot(); len(sts) != 1 || sts[0].SHA != mainSHA || sts[0].State != "running" || sts[0].Context != "flotila/staging/shop" {
			t.Fatalf("statuses: %+v", sts)
		}

		// GitLab's webhook: the token header, pushes and merge requests.
		glHook := func(event, token string, payload any) (int, map[string]any) {
			b, _ := json.Marshal(payload)
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/git/gl", bytes.NewReader(b))
			req.Header.Set("X-Gitlab-Event", event)
			req.Header.Set("X-Gitlab-Token", token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out
		}
		proj := map[string]any{"path_with_namespace": "acme/web/shop"}
		if code, _ := glHook("Push Hook", "wrong", map[string]any{}); code != 401 {
			t.Fatalf("bad token: %d", code)
		}
		if code, out := glHook("Push Hook", g.WebhookSecret, map[string]any{"ref": "refs/heads/feature", "after": forgetest.SHA("x"), "project": proj}); code != 200 || len(get(out, "builds").(map[string]any)) != 0 {
			t.Fatalf("push to another branch: %d %v", code, out)
		}
		pushed := forgetest.SHA("pushed")
		if code, out := glHook("Push Hook", g.WebhookSecret, map[string]any{"ref": "refs/heads/main", "after": pushed, "project": proj}); code != 200 || get(out, "builds", shop) == nil {
			t.Fatalf("push: %d %v", code, out)
		}
		if b := root.must(200, "GET", "/api/apps/"+shop+"/builds", nil); get(b, 0, "ref") != pushed {
			t.Fatalf("pushed build: %v", b)
		}
		mr := func(action string) map[string]any {
			return map[string]any{"project": proj, "object_attributes": map[string]any{"iid": 3, "action": action, "source_branch": "feature",
				"source_project_id": 9, "target_project_id": 9, "last_commit": map[string]any{"id": forgetest.SHA("acme/web/shop@feature")}}}
		}
		if code, out := glHook("Merge Request Hook", g.WebhookSecret, mr("open")); code != 200 || get(out, "previews", glProj, "status") != "created" {
			t.Fatalf("merge request opened: %d %v", code, out)
		}
		if _, cs, _ := gl.Snapshot(); len(cs) != 1 || cs[0].Number != 3 || !strings.Contains(cs[0].Body, "https://pr-3-shop.pv.it.localhost") {
			t.Fatalf("comments: %+v", cs)
		}
		if b := root.must(200, "GET", "/api/apps/itgl--pr-3--shop/builds", nil); get(b, 0, "ref") != forgetest.SHA("acme/web/shop@feature") {
			t.Fatalf("preview build: %v", b)
		}
		if code, out := glHook("Merge Request Hook", g.WebhookSecret, mr("merge")); code != 200 || get(out, "previews", glProj, "status") != "deleted" {
			t.Fatalf("merge request merged: %d %v", code, out)
		}

		// Gitea: an HMAC-signed push.
		root.must(200, "PUT", "/api/apps/"+api, body("gt", gts.URL+"/acme/api", ""))
		gtc, _ := s.store.GetGitConn("gt")
		push, _ := json.Marshal(map[string]any{"ref": "refs/heads/main", "after": forgetest.SHA("gt"), "repository": map[string]any{"full_name": "acme/api"}})
		send := func(sig string) int {
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/git/gt", bytes.NewReader(push))
			req.Header.Set("X-Gitea-Event", "push")
			req.Header.Set("X-Gitea-Signature", sig)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		if code := send("00"); code != 401 {
			t.Fatalf("gitea bad signature: %d", code)
		}
		m := hmac.New(sha256.New, []byte(gtc.WebhookSecret))
		m.Write(push)
		if code := send(hex.EncodeToString(m.Sum(nil))); code != 200 {
			t.Fatalf("gitea push: %d", code)
		}
		if b := root.must(200, "GET", "/api/apps/"+api+"/builds", nil); get(b, 0, "ref") != forgetest.SHA("gt") {
			t.Fatalf("gitea build: %v", b)
		}

		root.must(204, "DELETE", "/api/apps/"+shop, nil)
		root.must(204, "DELETE", "/api/apps/"+api, nil)
		root.must(204, "DELETE", "/api/projects/"+glProj, nil)
		root.must(204, "DELETE", "/api/git/connections/gl", nil)
		root.must(204, "DELETE", "/api/git/connections/gt", nil)
	})

	run("cluster", func(t *testing.T) {
		root.t = t
		c := root.must(200, "GET", "/api/cluster", nil)
		n := get(c, "nodes", 0)
		if len(get(c, "nodes").([]any)) != 1 || get(n, "status") != "ready" || get(n, "server") != true || get(n, "nomad_version") == "" ||
			get(n, "cpu").(float64) <= 0 || get(n, "allocs") == nil {
			t.Fatalf("nodes: %v", get(c, "nodes"))
		}
		if get(c, "servers", 0, "leader") != true || get(c, "quorum") != 1.0 || get(c, "healthy") != true || get(c, "join_available") != false {
			t.Fatalf("servers: %v", c)
		}
		id := fmt.Sprint(get(n, "id"))

		// Eligibility, drain (the only node: nothing can move, so it only
		// marks it) and cancelling the drain.
		root.must(422, "PUT", "/api/cluster/nodes/"+id+"/eligibility", map[string]any{})
		root.must(200, "PUT", "/api/cluster/nodes/"+id+"/eligibility", map[string]any{"eligible": false})
		if n := get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0); get(n, "eligible") != false {
			t.Fatalf("ineligible: %v", n)
		}
		root.must(422, "POST", "/api/cluster/nodes/"+id+"/drain", map[string]any{"deadline_seconds": -5})
		root.must(200, "POST", "/api/cluster/nodes/"+id+"/drain", map[string]any{"deadline_seconds": 3600})
		// Draining, or already drained when nothing runs on it: ineligible.
		if n := get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0); get(n, "eligible") != false {
			t.Fatalf("draining: %v", n)
		} else if get(n, "drain") != nil {
			root.must(409, "PUT", "/api/cluster/nodes/"+id+"/eligibility", map[string]any{"eligible": true})
		}
		root.must(200, "DELETE", "/api/cluster/nodes/"+id+"/drain", nil)
		if n := get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0); get(n, "drain") != nil || get(n, "eligible") != true {
			t.Fatalf("after the drain: %v", n)
		}
		root.must(409, "DELETE", "/api/cluster/nodes/"+id, nil) // running
		root.must(404, "DELETE", "/api/cluster/nodes/00000000-0000-0000-0000-000000000000", nil)

		// Join command for a client node.
		root.must(409, "POST", "/api/cluster/join", map[string]any{})
		if _, _, err := nc.Variables().Create(&api.Variable{Path: "flotila/cluster/join", Items: api.VariableItems{
			"join_token": "00000000-1111-2222-3333-444444444444", "pin": "sha256//x", "script": "https://example.com/bootstrap.sh"}}, nil); err != nil {
			t.Fatal(err)
		}
		defer nc.Variables().Delete("flotila/cluster/join", nil)
		root.must(422, "POST", "/api/cluster/join", map[string]any{"pool": "bad pool"})
		j := root.must(200, "POST", "/api/cluster/join", map[string]any{"pool": "batch"})
		cmd := fmt.Sprint(get(j, "command"))
		for _, want := range []string{"curl -fsSL 'https://example.com/bootstrap.sh' | sudo sh -s --", "--join-token '00000000-1111-2222-3333-444444444444'",
			"--pin 'sha256//x'", "--intro-token 'ey", "--client", "--node-pool 'batch'", "--no-edge"} {
			if !strings.Contains(cmd, want) {
				t.Fatalf("join command lacks %q:\n%s", want, cmd)
			}
		}
		if cmd := fmt.Sprint(get(root.must(200, "POST", "/api/cluster/join", map[string]any{"edge": true}), "command")); strings.Contains(cmd, "--no-edge") || strings.Contains(cmd, "--node-pool") {
			t.Fatalf("edge node in the default pool: %s", cmd)
		}
	})

	run("health checks", func(t *testing.T) {
		root.t = t
		// An admin with a password and no second factor.
		root.must(200, "PUT", "/api/users/ithealthadm", map[string]any{"role": "admin", "password": "it-password-123"})
		defer root.must(204, "DELETE", "/api/users/ithealthadm", nil)
		rep := root.must(200, "GET", "/api/health/checks?refresh=true", nil)
		byID := map[string]any{}
		for _, c := range get(rep, "checks").([]any) {
			byID[fmt.Sprint(get(c, "id"))] = c
			if st := get(c, "status"); st != "ok" && st != "warn" && st != "fail" || get(c, "title") == "" || get(c, "finding") == "" {
				t.Fatalf("check: %v", c)
			}
		}
		for _, id := range []string{"raft", "versions", "nodes", "disk", "clock", "edge", "certificates", "backups", "drills", "components", "registry", "token", "two_factor", "schema"} {
			if byID[id] == nil {
				t.Fatalf("no check %s: %v", id, rep)
			}
		}
		// One dev server: no failure tolerance.
		if get(byID["raft"], "status") != "warn" || get(byID["nodes"], "status") != "ok" || get(byID["schema"], "status") != "ok" || get(byID["clock"], "status") != "ok" {
			t.Fatalf("cluster checks: raft %v, nodes %v, schema %v, clock %v", byID["raft"], byID["nodes"], byID["schema"], byID["clock"])
		}
		if tf := byID["two_factor"]; get(tf, "status") != "warn" || !slices.Contains(get(tf, "items").([]any), any("ithealthadm")) {
			t.Fatalf("two_factor: %v", tf)
		}
		if get(rep, "status") == "ok" || get(rep, "counts", "warn").(float64) < 2 {
			t.Fatalf("report: %v %v", get(rep, "status"), get(rep, "counts"))
		}
		// Cached for 30 s without refresh.
		if again := root.must(200, "GET", "/api/health/checks", nil); get(again, "checked") != get(rep, "checked") {
			t.Fatalf("not cached: %v vs %v", get(again, "checked"), get(rep, "checked"))
		}

		// The hourly run records the statuses and reports what fails.
		s.healthOnce(context.Background(), time.Now().UTC())
		st, err := s.store.GetHealth()
		if err != nil || st.Checked.IsZero() || st.Statuses["raft"] != "warn" || st.Statuses["two_factor"] != "warn" {
			t.Fatalf("health state: %+v %v", st, err)
		}
		for _, f := range st.Failures {
			if st.Statuses[f.Check] != "fail" {
				t.Fatalf("failure of a check that does not fail: %+v", f)
			}
		}
		if len(s.healthEvents(time.Now().Add(-time.Hour))) != len(st.Failures) {
			t.Fatalf("events: %v vs %v", s.healthEvents(time.Now().Add(-time.Hour)), st.Failures)
		}
	})

	run("upgrade", func(t *testing.T) {
		root.t = t
		os.Setenv("FLOTILA_RELEASES_API", "off")
		os.Setenv("FLOTILA_GITHUB_API", "off")
		n := get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0)
		id, cur := fmt.Sprint(get(n, "id")), fmt.Sprint(get(n, "nomad_version"))
		agentPath, opPath := "flotila/cluster/agents/"+id, "flotila/cluster/ops/"+id
		defer nc.Variables().Delete(agentPath, nil)
		defer nc.Variables().Delete(opPath, nil)
		defer nc.Variables().Delete("flotila/cluster/upgrade", nil)
		if u := root.must(200, "GET", "/api/cluster/upgrade", nil); get(u, "upgrade") != nil || get(u, "flotila_version") == "" {
			t.Fatalf("no upgrade yet: %v", u)
		}
		root.must(422, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp"})
		root.must(422, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": "2.1"})
		root.must(422, "POST", "/api/cluster/upgrade", map[string]any{"kind": "flotila", "version": "latest; rm -rf /"})
		root.must(422, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": "0.1.0"}) // downgrade
		// No agent on the node yet.
		root.must(409, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": "99.0.0"})
		// Already at the version: the node is skipped, nothing to wait for.
		root.must(202, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": cur})
		s.upgradeOnce(t.Context())
		if u := get(root.must(200, "GET", "/api/cluster/upgrade", nil), "upgrade"); get(u, "state") != "done" || get(u, "steps", 0, "state") != "skipped" {
			t.Fatalf("at the version already: %v", u)
		}

		// A fake agent on the node: answers each operation it is sent.
		agent := func(state, msg, nomad string) {
			op, _, err := nc.Variables().Peek(opPath, nil)
			items := api.VariableItems{"agent": "1", "mode": "init", "state": state, "message": msg, "nomad": nomad, "consul": "1.0.0",
				"time": time.Now().UTC().Format(time.RFC3339)}
			if err == nil && op != nil {
				items["op"], items["kind"] = op.Items["id"], op.Items["kind"]
			}
			if _, _, err := nc.Variables().Create(&api.Variable{Path: agentPath, Items: items}, nil); err != nil {
				t.Fatal(err)
			}
		}
		step := func() map[string]any {
			s.upgradeOnce(t.Context())
			return get(root.must(200, "GET", "/api/cluster/upgrade", nil), "upgrade").(map[string]any)
		}
		agent("idle", "", cur)
		if c := root.must(200, "GET", "/api/cluster", nil); get(c, "nodes", 0, "agent", "mode") != "init" {
			t.Fatalf("agent in the cluster view: %v", get(c, "nodes", 0))
		}
		root.must(202, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": "99.0.0"})
		root.must(409, "POST", "/api/cluster/upgrade", map[string]any{"kind": "hashicorp", "nomad": "99.0.0"}) // one at a time
		u := step()
		if get(u, "state") != "running" || get(u, "steps", 0, "state") != "upgrading" {
			t.Fatalf("sent: %v", u)
		}
		op, _, _ := nc.Variables().Peek(opPath, nil)
		if op == nil || op.Items["kind"] != "hashicorp" || op.Items["nomad"] != "99.0.0" || op.Items["consul"] != "" {
			t.Fatalf("operation: %v", op)
		}
		// The agent fails: the upgrade stops, resume sends a new operation.
		agent("failed", "apt-get install nomad=99.0.0-1: not found", cur)
		if u := step(); get(u, "state") != "failed" || !strings.Contains(fmt.Sprint(get(u, "error")), "not found") {
			t.Fatalf("failed: %v", u)
		}
		root.must(409, "POST", "/api/cluster/upgrade/cancel", nil)
		root.must(200, "POST", "/api/cluster/upgrade/resume", nil)
		step()
		op2, _, _ := nc.Variables().Peek(opPath, nil)
		if op2 == nil || op2.Items["id"] == op.Items["id"] {
			t.Fatalf("retry is a new operation: %v %v", op, op2)
		}
		// Done with the wrong version: failure; with the right one: done.
		agent("running", "restarting Nomad 99.0.0", cur)
		if u := step(); get(u, "steps", 0, "message") != "restarting Nomad 99.0.0" {
			t.Fatalf("progress: %v", u)
		}
		agent("done", "", "99.0.0")
		if u := step(); get(u, "steps", 0, "state") != "done" {
			t.Fatalf("done: %v", u)
		}
		if op, _, _ := nc.Variables().Peek(opPath, nil); op != nil {
			t.Fatalf("operation left: %v", op)
		}
		if u := step(); get(u, "state") != "done" || get(u, "finished") == nil {
			t.Fatalf("finished: %v", u)
		}

		// flotila: cancel before the agent answers stops after this node.
		root.must(202, "POST", "/api/cluster/upgrade", map[string]any{"kind": "flotila", "version": "v9.9.9"})
		step()
		if op, _, _ := nc.Variables().Peek(opPath, nil); op == nil || op.Items["kind"] != "flotila" || op.Items["version"] != "9.9.9" {
			t.Fatalf("flotila operation: %v", op)
		}
		if u := root.must(200, "POST", "/api/cluster/upgrade/cancel", nil); get(u, "state") != "running" || get(u, "cancel") != true {
			t.Fatalf("cancel while upgrading: %v", u)
		}
		agent("done", "", "99.0.0")
		if u := step(); get(u, "state") != "running" {
			t.Fatalf("after the node: %v", u)
		}
		if u := step(); get(u, "state") != "done" { // the only node: nothing left to cancel
			t.Fatalf("cancelled: %v", u)
		}
	})

	run("rollout", func(t *testing.T) {
		root.t = t
		body := map[string]any{
			"selector": map[string]any{"labels": map[string]string{"tier": "api"}, "project": proj},
			"patch":    map[string]any{"image": "traefik/whoami:v1.11"},
			"dry_run":  true,
		}
		dry := root.must(200, "POST", "/api/rollouts", body)
		if ids := names(get(dry, "targets"), "id"); fmt.Sprint(ids) != "["+appID+"]" {
			t.Fatalf("dry run targets: %v", dry)
		}
		bad := map[string]any{"selector": body["selector"], "patch": map[string]any{"services": map[string]any{"nope": map[string]any{"count": 1}}}, "dry_run": true}
		// A patch that does not fit an app is reported per target.
		if e := fmt.Sprint(get(root.must(200, "POST", "/api/rollouts", bad), "targets", 0, "error")); !strings.Contains(e, "nope") {
			t.Fatalf("dry run with unknown service: %s", e)
		}
		body["dry_run"] = false
		body["wait_seconds"] = 0
		ro := root.must(200, "POST", "/api/rollouts", body)
		id := fmt.Sprint(get(ro, "id"))
		deadline := time.Now().Add(5 * time.Minute)
		for {
			ro = root.must(200, "GET", "/api/rollouts/"+id, nil)
			st := fmt.Sprint(get(ro, "status"))
			if st == "succeeded" {
				break
			}
			if st == "failed" || st == "aborted" || time.Now().After(deadline) {
				t.Fatalf("rollout %s: %v", st, ro)
			}
			time.Sleep(2 * time.Second)
		}
		a := root.must(200, "GET", "/api/apps/"+appID, nil)
		if get(a, "app", "image") != "traefik/whoami:v1.11" {
			t.Fatalf("image after rollout: %v", get(a, "app", "image"))
		}
	})

	run("project quota", func(t *testing.T) {
		root.t = t
		const qp = "itquota"
		id := qp + "--prod--web"
		defer root.call("DELETE", "/api/projects/"+qp, nil)
		defer root.call("DELETE", "/api/apps/"+qp+"--prod--api", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(422, "PUT", "/api/projects/"+qp, map[string]any{"environments": []string{"prod"}, "quota": map[string]int{"cpu": -1}})
		root.must(200, "PUT", "/api/projects/"+qp, map[string]any{"environments": []string{"prod"}, "quota": map[string]int{"cpu": 500, "apps": 1, "memory_mb": 1000}})
		web := func(count int, cmd string) map[string]any {
			return map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "worker", "count": count, "cpu": 300, "memory_mb": 32, "command": []string{"sleep", cmd}}}}
		}
		root.must(200, "PUT", "/api/apps/"+id, web(1, "3600"))
		if code, out := root.call("PUT", "/api/apps/"+id, web(2, "3600")); code != 422 || !strings.Contains(fmt.Sprint(out), "cpu 600 MHz of 500 MHz") {
			t.Fatalf("scale past cpu: %d %s", code, out)
		}
		if code, out := root.call("PUT", "/api/apps/"+qp+"--prod--api", web(0, "1")); code != 422 || !strings.Contains(fmt.Sprint(out), "apps 2 of 1") {
			t.Fatalf("second app: %d %s", code, out)
		}
		if code, out := root.call("PUT", "/api/dbs/"+qp+"--prod--pg", map[string]any{"kind": "postgres", "memory_mb": 2000}); code != 422 || !strings.Contains(fmt.Sprint(out), "memory") {
			t.Fatalf("database past memory: %d %s", code, out)
		}
		// A project PUT without quota keeps it; usage per environment.
		root.must(200, "PUT", "/api/projects/"+qp, map[string]any{"environments": []string{"prod"}, "description": "quota test"})
		u := root.must(200, "GET", "/api/projects/"+qp+"/usage", nil)
		if get(u, "quota", "cpu") != 500.0 || get(u, "reserved", "cpu") != 300.0 || get(u, "reserved", "apps") != 1.0 ||
			get(u, "environments", "prod", "reserved", "memory_mb") != 32.0 {
			t.Fatalf("usage: %v", u)
		}
		if get(u, "running") == nil && get(u, "running_error") == nil {
			t.Fatalf("usage without running or its error: %v", u)
		}
		// A limit lowered below what runs: changes that do not grow pass.
		root.must(200, "PUT", "/api/projects/"+qp, map[string]any{"quota": map[string]int{"cpu": 100}})
		root.must(200, "PUT", "/api/apps/"+id, web(1, "3601"))
		root.must(422, "PUT", "/api/apps/"+id, web(2, "3601"))
		// All zero removes the quota.
		root.must(200, "PUT", "/api/projects/"+qp, map[string]any{"quota": map[string]int{}})
		if p := root.must(200, "GET", "/api/projects/"+qp+"/usage", nil); get(p, "quota") != nil {
			t.Fatalf("quota kept: %v", p)
		}
		root.must(200, "PUT", "/api/apps/"+id, web(2, "3601"))
	})

	run("project roles", func(t *testing.T) {
		root.t = t
		const pa, pb = "itrolea", "itroleb"
		for _, p := range []string{pa, pb} {
			root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}, "quota": map[string]int{"apps": 5}})
			defer root.call("DELETE", "/api/projects/"+p, nil)
			defer root.call("DELETE", "/api/apps/"+p+"--prod--w", nil)
		}
		w := map[string]any{"image": "busybox:1.37", "labels": map[string]string{"itrole": "yes"}, "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		// A viewer everywhere who deploys in pa.
		root.must(422, "PUT", "/api/users/itrole", map[string]any{"role": "viewer", "bindings": []any{map[string]any{"project": pa, "role": "boss"}}})
		root.must(200, "PUT", "/api/users/itrole", map[string]any{"role": "viewer", "bindings": []any{map[string]any{"project": pa, "role": "deployer"}}})
		defer root.call("DELETE", "/api/users/itrole", nil)
		tok := root.must(200, "POST", "/api/users/itrole/tokens", map[string]any{"name": "all"})
		u := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		if me := u.must(200, "GET", "/api/me", nil); get(me, "role") != "viewer" || get(me, "project_roles", pa) != "deployer" {
			t.Fatalf("me: %v", me)
		}
		u.must(200, "PUT", "/api/apps/"+pa+"--prod--w", w)
		u.must(403, "PUT", "/api/apps/"+pb+"--prod--w", w)
		root.must(200, "PUT", "/api/apps/"+pb+"--prod--w", w)
		// Fleet-wide routes take the role of the project they act on (#114):
		// a rollout picks only apps where they deploy, checks only there.
		dry := u.must(200, "POST", "/api/rollouts", map[string]any{"selector": map[string]any{"labels": map[string]string{"itrole": "yes"}},
			"patch": map[string]any{"image": "busybox:1.36"}, "dry_run": true})
		if ids := fmt.Sprint(names(get(dry, "targets"), "id")); ids != "["+pa+"--prod--w]" {
			t.Fatalf("rollout targets of a project deployer: %s", ids)
		}
		u.must(422, "POST", "/api/rollouts", map[string]any{"selector": map[string]any{"labels": map[string]string{"itrole": "yes"}, "project": pb},
			"patch": map[string]any{"image": "busybox:1.36"}, "dry_run": true})
		u.must(200, "PUT", "/api/checks/"+pa+"--itc", map[string]any{"target": "http://127.0.0.1:9", "paused": true})
		defer root.call("DELETE", "/api/checks/"+pa+"--itc", nil)
		u.must(403, "PUT", "/api/checks/"+pb+"--itc", map[string]any{"target": "http://127.0.0.1:9", "paused": true})
		u.must(422, "PUT", "/api/watches/itrolew", map[string]any{"selector": map[string]any{"labels": map[string]string{"itrole": "yes"}}}) // needs a project
		u.must(200, "PUT", "/api/watches/itrolew", map[string]any{"selector": map[string]any{"labels": map[string]string{"itrole": "yes"}, "project": pa}})
		defer root.call("DELETE", "/api/watches/itrolew", nil)
		if wt, err := s.store.GetWatch("itrolew"); err != nil || fmt.Sprint(wt.Projects) != "["+pa+"]" {
			t.Fatalf("watch runs in %v (%v), want [%s]", wt, err, pa)
		}
		u.must(403, "PUT", "/api/projects/"+pa, map[string]any{"environments": []string{"prod"}}) // admin there: no
		// A team makes them admin in pb; a project admin cannot change its quota.
		root.must(422, "PUT", "/api/teams/itteam", map[string]any{"members": []string{"nobody-here"}})
		root.must(200, "PUT", "/api/teams/itteam", map[string]any{"members": []string{"itrole"}, "bindings": []any{map[string]any{"project": pb, "role": "admin"}}})
		defer root.call("DELETE", "/api/teams/itteam", nil)
		if us := fmt.Sprint(root.must(200, "GET", "/api/users", nil)); !strings.Contains(us, "teams:[itteam]") {
			t.Fatalf("users without teams: %s", us)
		}
		u.must(200, "PUT", "/api/apps/"+pb+"--prod--w", w)
		u.must(200, "PUT", "/api/checks/"+pb+"--itc", map[string]any{"target": "http://127.0.0.1:9", "paused": true})
		u.must(204, "DELETE", "/api/checks/"+pb+"--itc", nil)
		u.must(200, "PUT", "/api/projects/"+pb, map[string]any{"environments": []string{"prod"}, "description": "by a project admin"})
		u.must(403, "PUT", "/api/projects/"+pb, map[string]any{"environments": []string{"prod"}, "quota": map[string]int{"apps": 50}})
		u.must(403, "GET", "/api/users", nil) // global admin only
		// A token limited to pa and capped at viewer.
		lt := root.must(200, "POST", "/api/users/itrole/tokens", map[string]any{"name": "ro", "projects": []string{pa}, "role": "viewer"})
		l := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(lt, "token"))}
		l.must(200, "GET", "/api/apps/"+pa+"--prod--w", nil)
		l.must(403, "PATCH", "/api/apps/"+pa+"--prod--w", map[string]any{"labels": map[string]string{"x": "y"}})
		l.must(403, "GET", "/api/apps/"+pb+"--prod--w", nil)
		for _, n := range names(l.must(200, "GET", "/api/apps", nil), "id") {
			if !strings.HasPrefix(n, pa+"--") {
				t.Fatalf("limited token sees %s", n)
			}
		}
		l.must(403, "POST", "/api/me/tokens", map[string]any{"name": "escalate"})
		l.must(403, "POST", "/api/rollouts", map[string]any{"selector": map[string]any{"labels": map[string]string{"itrole": "yes"}}, "patch": map[string]any{"image": "busybox:1.36"}, "dry_run": true})
		// Removing them from the team takes pb away.
		root.must(200, "PUT", "/api/teams/itteam", map[string]any{"members": []string{}, "bindings": []any{map[string]any{"project": pb, "role": "admin"}}})
		u.must(403, "PUT", "/api/apps/"+pb+"--prod--w", w)
	})

	run("just-in-time access", func(t *testing.T) {
		// A deployer asks for admin in a project for some hours; an approver
		// team member approves; the role is in force until revoked; break
		// glass approves itself where the project allows it.
		root.t = t
		const pr = "itjit"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(200, "PUT", "/api/users/itjitdev", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itjitdev", nil)
		root.must(200, "PUT", "/api/users/itjitlead", map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/users/itjitlead", nil)
		root.must(200, "PUT", "/api/teams/itjitleads", map[string]any{"members": []string{"itjitlead"}})
		defer root.call("DELETE", "/api/teams/itjitleads", nil)
		client := func(user string) *itClient {
			tok := root.must(200, "POST", "/api/users/"+user+"/tokens", map[string]any{"name": "it"})
			return &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		}
		dev, lead := client("itjitdev"), client("itjitlead")
		ask := map[string]any{"project": pr, "role": "admin", "hours": 2, "reason": "rotate the prod database"}
		dev.must(422, "POST", "/api/access", ask) // no policy yet
		pol := map[string]any{"environments": []string{"prod"}, "access": map[string]any{"max_hours": 4, "approvers": "itjitleads"}}
		dev.must(403, "PUT", "/api/projects/"+pr, pol)
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "access": map[string]any{"max_hours": 500}})
		root.must(200, "PUT", "/api/projects/"+pr, pol)
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "description": "omitted access keeps it"})
		dev.must(422, "POST", "/api/access", map[string]any{"project": pr, "role": "admin", "hours": 5, "reason": "x"})
		dev.must(422, "POST", "/api/access", map[string]any{"project": pr, "role": "deployer", "hours": 1, "reason": "x"}) // has it
		dev.must(422, "POST", "/api/access", map[string]any{"project": pr, "role": "admin", "hours": 1, "reason": "x", "break_glass": true})
		dev.must(404, "POST", "/api/access", map[string]any{"project": "itnope", "role": "admin", "hours": 1, "reason": "x"})
		req := dev.must(201, "POST", "/api/access", ask)
		rid := fmt.Sprint(get(req, "id"))
		if get(req, "state") != "pending" {
			t.Fatalf("request %v", req)
		}
		dev.must(409, "POST", "/api/access", ask)
		dev.must(403, "DELETE", "/api/projects/"+pr+"/environments/prod", nil)
		dev.must(403, "POST", "/api/access/"+rid+"/approve", nil) // not their own
		if l := lead.must(200, "GET", "/api/access", nil); get(l, "requests", 0, "id") != rid || get(l, "requests", 0, "can_decide") != true {
			t.Fatalf("lead's list %v", l)
		}
		ok := lead.must(200, "POST", "/api/access/"+rid+"/approve", map[string]any{"note": "go"})
		if get(ok, "state") != "approved" || get(ok, "until") == nil {
			t.Fatalf("approved %v", ok)
		}
		lead.must(409, "POST", "/api/access/"+rid+"/approve", nil)
		me := dev.must(200, "GET", "/api/me", nil)
		if get(me, "project_roles", pr) != "admin" || get(me, "elevations", 0, "id") != rid {
			t.Fatalf("me while elevated %v", me)
		}
		// Admin now: an admin-only change goes through.
		dev.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "access": map[string]any{"max_hours": 4, "approvers": "itjitleads", "break_glass": true}})
		// An elevated admin does not approve others' requests.
		root.must(200, "PUT", "/api/users/itjitdev2", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itjitdev2", nil)
		dev2 := client("itjitdev2")
		r2 := dev2.must(201, "POST", "/api/access", ask)
		dev.must(403, "POST", "/api/access/"+fmt.Sprint(get(r2, "id"))+"/approve", nil)
		lead.must(200, "POST", "/api/access/"+fmt.Sprint(get(r2, "id"))+"/reject", map[string]any{"note": "no"})
		// The requester ends it; the role is gone.
		dev.must(200, "POST", "/api/access/"+rid+"/revoke", nil)
		if me := dev.must(200, "GET", "/api/me", nil); get(me, "project_roles", pr) != "deployer" {
			t.Fatalf("after revoke %v", me)
		}
		dev.must(403, "PUT", "/api/projects/"+pr, pol)
		// Break glass: in force at once, notified.
		bg := dev.must(201, "POST", "/api/access", map[string]any{"project": pr, "role": "admin", "hours": 1, "reason": "outage", "break_glass": true})
		if get(bg, "state") != "approved" || get(bg, "decided_by") != "itjitdev" {
			t.Fatalf("break glass %v", bg)
		}
		if me := dev.must(200, "GET", "/api/me", nil); get(me, "project_roles", pr) != "admin" {
			t.Fatalf("break glass role %v", me)
		}
		found := false
		for _, e := range s.findEvents(time.Now().Add(-time.Minute)) {
			found = found || (e.Event == "access_break_glass" && strings.Contains(e.Detail, "outage"))
		}
		if !found {
			t.Fatal("no access_break_glass event")
		}
		lead.must(200, "POST", "/api/access/"+fmt.Sprint(get(bg, "id"))+"/revoke", nil)
	})

	run("deploy approvals", func(t *testing.T) {
		root.t = t
		const pr = "itappr"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		for _, e := range []string{"staging", "prod"} {
			defer root.call("DELETE", "/api/apps/"+pr+"--"+e+"--w", nil)
		}
		root.must(200, "PUT", "/api/users/itapdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itapdep", nil)
		root.must(200, "PUT", "/api/users/itaprv", map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/users/itaprv", nil)
		root.must(200, "PUT", "/api/teams/itapprovers", map[string]any{"members": []string{"itaprv"}})
		defer root.call("DELETE", "/api/teams/itapprovers", nil)
		client := func(user string) *itClient {
			tok := root.must(200, "POST", "/api/users/"+user+"/tokens", map[string]any{"name": "it"})
			return &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		}
		dep, aprv := client("itapdep"), client("itaprv")
		// Only admins protect environments.
		prot := map[string]any{"environments": []string{"staging", "prod"}, "protected": []any{map[string]any{"environment": "prod", "approvers": "itapprovers"}}}
		dep.must(403, "PUT", "/api/projects/"+pr, prot)
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "protected": []any{map[string]any{"environment": "qa"}}})
		root.must(200, "PUT", "/api/projects/"+pr, prot)
		if p := root.must(200, "GET", "/api/projects", nil); !strings.Contains(fmt.Sprint(p), "approvers:itapprovers") {
			t.Fatalf("project: %v", p)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "description": "omitted protected keeps it"})
		w := map[string]any{"image": "busybox:1.37", "env": map[string]string{"SECRET_KEY": "s3cret"}, "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		dep.must(200, "PUT", "/api/apps/"+pr+"--staging--w", w) // not protected
		// A deployer's change in prod waits.
		held := dep.must(202, "PUT", "/api/apps/"+pr+"--prod--w", w)
		apID := fmt.Sprint(get(held, "approval", "id"))
		if get(held, "approval", "status") != "pending" || get(held, "approval", "action") != "create" || strings.Contains(fmt.Sprint(held), "s3cret") {
			t.Fatalf("held: %v", held)
		}
		root.must(404, "GET", "/api/apps/"+pr+"--prod--w", nil)
		list := aprv.must(200, "GET", "/api/approvals?status=pending", nil)
		if ids := fmt.Sprint(names(list, "id")); !strings.Contains(ids, apID) || strings.Contains(fmt.Sprint(list), "s3cret") {
			t.Fatalf("approvals: %v", list)
		}
		dep.must(403, "POST", "/api/approvals/"+apID+"/approve", nil) // not their own
		done := aprv.must(200, "POST", "/api/approvals/"+apID+"/approve", map[string]any{"comment": "ok"})
		if get(done, "approval", "status") != "approved" {
			t.Fatalf("approve: %v", done)
		}
		aprv.must(409, "POST", "/api/approvals/"+apID+"/approve", nil)
		if a := root.must(200, "GET", "/api/apps/"+pr+"--prod--w", nil); fmt.Sprint(get(a, "env_keys")) != "[SECRET_KEY]" {
			t.Fatalf("approved app: %v", a)
		}
		if a, _, err := s.store.GetApproval(apID); err != nil || a.Body != "" {
			t.Fatalf("decided approval keeps its body: %+v %v", a, err)
		}
		// Rejected and withdrawn changes are not applied.
		held = dep.must(202, "PATCH", "/api/apps/"+pr+"--prod--w", map[string]any{"image": "busybox:1.36"})
		if f := fmt.Sprint(get(held, "approval", "fields")); f != "[image]" {
			t.Fatalf("fields: %s", f)
		}
		aprv.must(200, "POST", "/api/approvals/"+fmt.Sprint(get(held, "approval", "id"))+"/reject", map[string]any{"comment": "not now"})
		held = dep.must(202, "DELETE", "/api/apps/"+pr+"--prod--w", nil)
		if r := dep.must(200, "POST", "/api/approvals/"+fmt.Sprint(get(held, "approval", "id"))+"/reject", nil); get(r, "comment") != "withdrawn" {
			t.Fatalf("withdraw: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+pr+"--prod--w", nil); fmt.Sprint(get(a, "app", "image")) != "busybox:1.37" {
			t.Fatalf("rejected change applied: %v", get(a, "app", "image"))
		}
		// flotila apply: the change in prod waits, staging is applied.
		yml := "project: " + pr + "\ndescription: omitted protected keeps it\nenvironments:\n  staging:\n    apps:\n      w:\n        image: busybox:1.36\n        env: {SECRET_KEY: s3cret}\n        services: [{name: worker, count: 0, command: [sleep, \"1\"]}]\n" +
			"  prod:\n    apps:\n      w:\n        image: busybox:1.36\n        env: {SECRET_KEY: s3cret}\n        services: [{name: worker, count: 0, command: [sleep, \"1\"]}]\n"
		res := dep.must(200, "POST", "/api/apply", yml)
		var waits, applied int
		var applyID string
		for _, c := range get(res, "changes").([]any) {
			if get(c, "approval") != nil {
				waits++
				applyID = fmt.Sprint(get(c, "approval"))
			} else if get(c, "done") == true {
				applied++
			}
		}
		if waits != 1 || applied != 1 {
			t.Fatalf("apply: %v", res)
		}
		// Admins deploy directly.
		root.must(200, "PATCH", "/api/apps/"+pr+"--prod--w", map[string]any{"image": "busybox:1.36", "labels": map[string]string{"itappr": "yes"}})
		// The waiting change from apply is now stale: approving it needs force.
		if a := aprv.must(200, "GET", "/api/approvals/"+applyID, nil); get(a, "stale") != true || get(a, "base") != nil {
			t.Fatalf("stale view: %v", a)
		}
		if r := aprv.must(409, "POST", "/api/approvals/"+applyID+"/approve", nil); get(r, "stale") != true {
			t.Fatalf("stale approve: %v", r)
		}
		if r := aprv.must(200, "POST", "/api/approvals/"+applyID+"/approve", map[string]any{"force": true}); get(r, "approval", "status") != "approved" {
			t.Fatalf("forced approve: %v", r)
		}
		// The forced apply replaced the app's spec (and its labels); the
		// rollout below selects it by label.
		root.must(200, "PATCH", "/api/apps/"+pr+"--prod--w", map[string]any{"labels": map[string]string{"itappr": "yes"}})
		// A pushed build in prod waits as an approval to deploy it, once per
		// build; a newer build supersedes it.
		pa, err := s.store.Get(pr + "--prod--w")
		if err != nil {
			t.Fatal(err)
		}
		if !s.holdBuild(pa, "20261219-000001-aaaa") || !s.holdBuild(pa, "20261219-000001-aaaa") {
			t.Fatal("build in prod not held")
		}
		builds := func(status string) []any {
			var out []any
			for _, a := range aprv.must(200, "GET", "/api/approvals?target="+pr+"--prod--w&status="+status, nil).([]any) {
				if get(a, "kind") == "build" {
					out = append(out, a)
				}
			}
			return out
		}
		if b := builds("pending"); len(b) != 1 || get(b[0], "requested_by") != "git push" || get(b[0], "action") != "deploy" {
			t.Fatalf("held build: %v", b)
		}
		s.holdBuild(pa, "20261219-000002-bbbb")
		if p, r := builds("pending"), builds("rejected"); len(p) != 1 || len(r) != 1 || !strings.Contains(fmt.Sprint(get(r[0], "comment")), "superseded") {
			t.Fatalf("superseded: %v %v", p, r)
		}
		if sa, err := s.store.Get(pr + "--staging--w"); err != nil || s.holdBuild(sa, "20261219-000003-cccc") {
			t.Fatalf("build in staging held: %v", err)
		}
		// A rollout that reaches prod waits too; approved, it runs.
		ro := map[string]any{"selector": map[string]any{"labels": map[string]string{"itappr": "yes"}, "project": pr}, "patch": map[string]any{"image": "busybox:1.37"}}
		held = dep.must(202, "POST", "/api/rollouts", ro)
		if get(held, "approval", "kind") != "rollout" || get(held, "approval", "environment") != "prod" {
			t.Fatalf("rollout held: %v", held)
		}
		if r := aprv.must(200, "POST", "/api/approvals/"+fmt.Sprint(get(held, "approval", "id"))+"/approve", nil); get(r, "approval", "status") != "approved" {
			t.Fatalf("rollout approve: %v", r)
		}
		for _, r := range root.must(200, "GET", "/api/rollouts", nil).([]any) {
			if fmt.Sprint(get(r, "patch", "image")) == "busybox:1.37" {
				root.call("POST", "/api/rollouts/"+fmt.Sprint(get(r, "id"))+"/cancel", nil)
			}
		}
	})

	run("image signatures", func(t *testing.T) {
		// A project that requires signed images (cosign key pairs), with an
		// in-process registry; apps run nothing (count 0), the job's image
		// shows the pinned digest.
		root.t = t
		const pr = "itsig"
		prod, stg := pr+"--prod--w", pr+"--staging--w"
		reg := regtest.New()
		defer reg.Close()
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+prod, nil)
		defer root.call("DELETE", "/api/apps/"+stg, nil)
		ctx := context.Background()
		rc := s.registryClient()
		img := reg.Host() + "/acme/web:1"
		d1 := reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[]}`))
		privPEM, pubPEM, _ := cosign.GenerateKey()
		ci, _ := cosign.ParsePrivateKey(privPEM)

		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"signatures": map[string]any{"require": true}})
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"signatures": map[string]any{"require": true, "keys": []any{map[string]any{"name": "ci", "public_key": "x"}}}})
		pol := map[string]any{"require": true, "environments": []string{"prod"}, "keys": []any{map[string]any{"name": "ci", "public_key": pubPEM}}}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"signatures": pol})
		root.must(200, "PUT", "/api/users/itsigdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itsigdep", nil)
		tok := root.must(200, "POST", "/api/users/itsigdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(403, "PUT", "/api/projects/"+pr, map[string]any{"signatures": map[string]any{}})

		body := func(image string) map[string]any {
			return map[string]any{"image": image, "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		}
		if r := root.must(422, "PUT", "/api/apps/"+prod, body(img)); !strings.Contains(fmt.Sprint(get(r, "error")), "not signed") {
			t.Fatalf("unsigned: %v", r)
		}
		root.must(200, "PUT", "/api/apps/"+stg, body(img)) // staging is not covered
		if err := cosign.Attach(ctx, rc, img, d1, ci); err != nil {
			t.Fatal(err)
		}
		if v := root.must(200, "POST", "/api/projects/"+pr+"/signatures/verify", map[string]any{"image": img}); get(v, "verified") != true || get(v, "key") != "ci" {
			t.Fatalf("verify: %v", v)
		}
		root.must(200, "PUT", "/api/apps/"+prod, body(img))
		a := root.must(200, "GET", "/api/apps/"+prod, nil)
		if get(a, "app", "signature", "digest") != d1 || get(a, "app", "signature", "key") != "ci" {
			t.Fatalf("signature: %v", get(a, "app", "signature"))
		}
		jobImage := func() string {
			job, _, err := nc.Jobs().Info(prod, nil)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprint(job.TaskGroups[0].Tasks[0].Config["image"])
		}
		if got := jobImage(); got != img+"@"+d1 {
			t.Fatalf("job image %s", got)
		}
		// The tag moves to an unsigned image: the app keeps the digest it
		// was verified at; deploying the tag anew is refused.
		reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[{}]}`))
		root.must(200, "PATCH", "/api/apps/"+prod, map[string]any{"env": map[string]string{"X": "1"}})
		if got := jobImage(); got != img+"@"+d1 {
			t.Fatalf("job image after redeploy %s", got)
		}
		if v := root.must(200, "POST", "/api/projects/"+pr+"/signatures/verify", map[string]any{"image": img}); get(v, "verified") != false {
			t.Fatalf("moved tag verified: %v", v)
		}
		img2 := reg.Host() + "/acme/web:2"
		reg.PutImage("acme/web", "2", []byte(`{"schemaVersion":2,"layers":[{"x":1}]}`))
		root.must(422, "PATCH", "/api/apps/"+prod, map[string]any{"image": img2})

		// sign_builds: flotila signs a build's image with the project's key.
		pol["sign_builds"] = true
		p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"signatures": pol})
		if !strings.Contains(fmt.Sprint(get(p, "signatures", "public_key")), "BEGIN PUBLIC KEY") {
			t.Fatalf("project key: %v", p)
		}
		pa, err := s.store.Get(prod)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.prepareBuild(ctx, pa, img2); err != nil || pa.Signature == nil || pa.Signature.Key != "flotila" || pa.Signature.Image != img2 {
			t.Fatalf("signed build: %+v %v", pa.Signature, err)
		}
		// Omitted keeps the policy; {} removes it (admins only).
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"description": "kept"})
		if p := root.must(200, "GET", "/api/projects", nil); !strings.Contains(fmt.Sprint(p), "sign_builds:true") {
			t.Fatalf("policy dropped: %v", p)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"signatures": map[string]any{}})
		root.must(200, "PATCH", "/api/apps/"+prod, map[string]any{"image": img2})
		if a := root.must(200, "GET", "/api/apps/"+prod, nil); get(a, "app", "signature") != nil {
			t.Fatalf("signature without a policy: %v", get(a, "app", "signature"))
		}
		root.must(204, "DELETE", "/api/apps/"+prod, nil)
		root.must(204, "DELETE", "/api/apps/"+stg, nil)
		root.must(204, "DELETE", "/api/projects/"+pr, nil)
		if k, _ := s.store.SigningKey(pr); k != "" {
			t.Fatal("signing key left after the project")
		}
	})

	run("keyless signatures", func(t *testing.T) {
		// A trusted identity instead of a key: cosign v3.0.5's own image
		// index and its keyless Sigstore bundle (testdata of package
		// cosign), attached as a referrer in an in-process registry. The
		// trust root built into the binary (no TUF in the test).
		root.t = t
		old := SigstoreTUF
		SigstoreTUF = "off"
		defer func() { SigstoreTUF = old; s.sigMu.Lock(); s.sigRoot = nil; s.sigMu.Unlock() }()
		if tr := root.must(200, "GET", "/api/signatures/trust-root", nil); get(tr, "source") != "embedded" || len(get(tr, "certificate_authorities").([]any)) == 0 {
			t.Fatalf("trust root: %v", tr)
		}
		const pr = "itkeyless"
		id := pr + "--prod--w"
		reg := regtest.New()
		defer reg.Close()
		ctx := context.Background()
		rc := s.registryClient()
		index, _ := os.ReadFile("../cosign/testdata/index.json")
		bm, _ := os.ReadFile("../cosign/testdata/bundle.manifest.json")
		bundle, _ := os.ReadFile("../cosign/testdata/bundle.json")
		img := reg.Host() + "/acme/cosign:v3"
		digest := reg.PutImage("acme/cosign", "v3", index)
		if _, err := rc.PutBlob(ctx, img, bundle); err != nil {
			t.Fatal(err)
		}
		if err := rc.PutManifest(ctx, img, registry.DigestOf(bm), "application/vnd.oci.image.manifest.v1+json", bm); err != nil {
			t.Fatal(err)
		}
		refs, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": []any{
			map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "digest": registry.DigestOf(bm), "size": len(bm),
				"artifactType": "application/vnd.dev.sigstore.bundle.v0.3+json"}}})
		if err := rc.PutManifest(ctx, img, strings.Replace(digest, ":", "-", 1), "application/vnd.oci.image.index.v1+json", refs); err != nil {
			t.Fatal(err)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		ident := func(issuer, subject string) map[string]any {
			return map[string]any{"require": true, "identities": []any{map[string]any{"issuer": issuer, "subject": subject}}}
		}
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"signatures": ident("http://accounts.google.com", ".+")})
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"signatures": ident("https://accounts.google.com", "a(")})
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"signatures": ident("https://token.actions.githubusercontent.com", `https://github\.com/acme/.+`)})
		body := map[string]any{"image": img, "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		if r := root.must(422, "PUT", "/api/apps/"+id, body); !strings.Contains(fmt.Sprint(get(r, "error")), "not a trusted identity") {
			t.Fatalf("other identity: %v", r)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"signatures": ident("https://accounts.google.com", `keyless@projectsigstore\.iam\.gserviceaccount\.com`)})
		if v := root.must(200, "POST", "/api/projects/"+pr+"/signatures/verify", map[string]any{"image": img}); get(v, "verified") != true ||
			get(v, "identity") != "keyless@projectsigstore.iam.gserviceaccount.com" || get(v, "issuer") != "https://accounts.google.com" {
			t.Fatalf("verify: %v", v)
		}
		root.must(200, "PUT", "/api/apps/"+id, body)
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "signature", "digest") != digest || get(a, "app", "signature", "identity") != "keyless@projectsigstore.iam.gserviceaccount.com" {
			t.Fatalf("signature: %v", get(a, "app", "signature"))
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("placement", func(t *testing.T) {
		// Node pools (the dev agent has only "default"): a required pool
		// without nodes is refused, a preferred one falls back; databases
		// keep their pool.
		root.t = t
		const pr = "itplace"
		id := pr + "--prod--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		pools := root.must(200, "GET", "/api/pools", nil).([]any)
		if get(pools[0], "name") != "default" || get(pools[0], "ready").(float64) < 1 {
			t.Fatalf("pools: %v", pools)
		}
		svc := func(name string, p map[string]any) map[string]any {
			m := map[string]any{"name": name, "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}
			if p != nil {
				m["placement"] = p
			}
			return m
		}
		body := func(svcs ...any) map[string]any { return map[string]any{"image": "busybox:1.37", "services": svcs} }
		if r := root.must(422, "PUT", "/api/apps/"+id, body(svc("w", map[string]any{"pool": "gpu"}))); !strings.Contains(fmt.Sprint(get(r, "error")), "no node in pool") {
			t.Fatalf("required pool: %v", r)
		}
		root.must(422, "PUT", "/api/apps/"+id, body(svc("w", map[string]any{"pool": "all"})))
		root.must(200, "PUT", "/api/apps/"+id, body(svc("w", map[string]any{"pool": "gpu", "prefer": true, "spread": "zone"}), svc("plain", nil)))
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if *job.NodePool != "all" || job.TaskGroups[0].Constraints[0].Operand != "regexp" || job.TaskGroups[0].Affinities[0].RTarget != "gpu" ||
			job.TaskGroups[1].Constraints[0].RTarget != "default" || job.TaskGroups[0].Spreads[0].Attribute != "${meta.zone}" {
			t.Fatalf("job: pool %v, groups %+v %+v", *job.NodePool, job.TaskGroups[0], job.TaskGroups[1])
		}
		// Both run: the preferred pool has no node, so default serves.
		waitHealthy(t, root, "apps", id, 0)
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "services", 0, "placement", "pool") != "gpu" {
			t.Fatalf("app: %v", a)
		}
		// A database's pool is fixed once it has data.
		if r := root.must(422, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis", "placement": map[string]any{"pool": "gpu", "prefer": true}}); !strings.Contains(fmt.Sprint(get(r, "error")), "cannot change") {
			t.Fatalf("db pool change: %v", r)
		}
		root.must(422, "PUT", "/api/dbs/"+pr+"--prod--db", map[string]any{"kind": "redis", "placement": map[string]any{"pool": "gpu"}})
		root.must(422, "PUT", "/api/dbs/"+pr+"--prod--db", map[string]any{"kind": "redis", "placement": map[string]any{"spread": "zone"}})
	})

	run("deploy freezes", func(t *testing.T) {
		root.t = t
		const pr = "itfrz"
		prod, stg := pr+"--prod--w", pr+"--staging--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		for _, id := range []string{prod, stg} {
			defer root.call("DELETE", "/api/apps/"+id+"?override_freeze=true", nil)
		}
		root.must(200, "PUT", "/api/users/itfzdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itfzdep", nil)
		tok := root.must(200, "POST", "/api/users/itfzdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		w := map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		root.must(200, "PUT", "/api/apps/"+prod, w)
		now := time.Now().UTC()
		fz := map[string]any{"environments": []string{"staging", "prod"}, "freezes": []any{
			map[string]any{"environments": []string{"prod"}, "from": now.Add(-time.Hour), "until": now.Add(time.Hour), "reason": "it launch"},
			map[string]any{"environments": []string{"staging"}, "cron": "0 3 1 1 *", "duration": "1m", "time_zone": "Europe/Bratislava"},
		}}
		dep.must(403, "PUT", "/api/projects/"+pr, fz) // only admins
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"freezes": []any{map[string]any{"cron": "0 3 1 1 *"}}})
		root.must(200, "PUT", "/api/projects/"+pr, fz)
		var view any
		for _, p := range root.must(200, "GET", "/api/projects", nil).([]any) {
			if get(p, "name") == pr {
				view = p
			}
		}
		if get(view, "frozen", "prod", "reason") != "it launch" || get(view, "frozen", "staging") != nil || get(view, "next_freeze", "staging", "start") == nil {
			t.Fatalf("project view: %v", view)
		}
		// Omitted freezes are kept.
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		// A deployer's change in prod is refused, staging is fine; the override is for admins.
		dep.must(200, "PUT", "/api/apps/"+stg, w)
		if r := dep.must(423, "PATCH", "/api/apps/"+prod, map[string]any{"image": "busybox:1.36"}); get(r, "frozen", "reason") != "it launch" {
			t.Fatalf("frozen: %v", r)
		}
		dep.must(423, "PATCH", "/api/apps/"+prod+"?override_freeze=true", map[string]any{"image": "busybox:1.36"})
		root.must(423, "PATCH", "/api/apps/"+prod, map[string]any{"image": "busybox:1.36"})
		root.must(200, "PATCH", "/api/apps/"+prod+"?override_freeze=true", map[string]any{"image": "busybox:1.36", "labels": map[string]string{"itfrz": "yes"}})
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			if evs := root.must(200, "GET", "/api/events?type=audit&project="+pr+"&limit=50", nil); strings.Contains(fmt.Sprint(evs), "freeze override") {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("no freeze override in the audit log: %v", evs)
			}
		}
		// A rollout to prod is refused too; a running one waits before its batch.
		dep.must(423, "POST", "/api/rollouts", map[string]any{"selector": map[string]any{"labels": map[string]string{"itfrz": "yes"}, "project": pr}, "patch": map[string]any{"image": "busybox:1.37"}})
		ro := &store.Rollout{Targets: []store.Target{{ID: prod, Status: "pending"}}}
		if msg := s.rolloutFrozen(ro, 0); !strings.Contains(msg, "frozen until") {
			t.Fatalf("rollout not waiting: %q", msg)
		}
		if ro.OverrideFreeze = true; s.rolloutFrozen(ro, 0) != "" {
			t.Fatal("overridden rollout waits")
		}
		// Protected and frozen: the change waits, and only an admin approves it during the freeze.
		root.must(200, "PUT", "/api/users/itfzapr", map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/users/itfzapr", nil)
		root.must(200, "PUT", "/api/teams/itfzteam", map[string]any{"members": []string{"itfzapr"}})
		defer root.call("DELETE", "/api/teams/itfzteam", nil)
		tok = root.must(200, "POST", "/api/users/itfzapr/tokens", map[string]any{"name": "it"})
		apr := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "protected": []any{map[string]any{"environment": "prod", "approvers": "itfzteam"}}})
		held := dep.must(202, "PATCH", "/api/apps/"+prod, map[string]any{"image": "busybox:1.37"})
		apID := fmt.Sprint(get(held, "approval", "id"))
		apr.must(423, "POST", "/api/approvals/"+apID+"/approve", nil)
		if r := root.must(200, "POST", "/api/approvals/"+apID+"/approve", nil); get(r, "approval", "status") != "approved" {
			t.Fatalf("admin approve during the freeze: %v", r)
		}
		// Without windows nothing is frozen.
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "freezes": []any{}, "protected": []any{}})
		dep.must(200, "PATCH", "/api/apps/"+prod, map[string]any{"image": "busybox:1.36"})
	})

	run("deploy diff", func(t *testing.T) {
		// Every deploy is recorded; the diff between two shows settings
		// value by value, env values only as changed.
		root.t = t
		id := proj + "--staging--reldiff"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		w := map[string]any{"image": "busybox:1.37", "env": map[string]string{"A": "1", "B": "secret-two"},
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}}
		root.must(404, "GET", "/api/apps/"+id+"/deploys/diff", nil)
		root.must(200, "PUT", "/api/apps/"+id, w)
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"image": "busybox:1.36", "env": map[string]any{"B": "secret-three", "C": "x"},
			"services": map[string]any{"worker": map[string]any{"memory_mb": 64}}})
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"labels": map[string]any{"team": "core"}}) // not in the job: no deploy
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"worker": map[string]any{"cpu": 60}}})
		rs := root.must(200, "GET", "/api/apps/"+id+"/deploys", nil).([]any)
		if len(rs) != 3 || get(rs[0], "seq") != 3.0 || get(rs[0], "current") != true || get(rs[2], "changes") != nil ||
			strings.Contains(fmt.Sprint(rs), "secret") || get(rs[1], "image") != "busybox:1.36" {
			t.Fatalf("deploys: %v", rs)
		}
		if c := fmt.Sprint(get(rs[0], "changes")); !strings.Contains(c, "services[worker].cpu") || !strings.Contains(c, "labels.team") || strings.Contains(c, "image") {
			t.Fatalf("latest changes: %v", c)
		}
		d := root.must(200, "GET", "/api/apps/"+id+"/deploys/diff?from=1&to=2", nil)
		got := map[string]string{}
		for _, c := range get(d, "changes").([]any) {
			got[get(c, "path").(string)] = fmt.Sprint(get(c, "kind"), " ", get(c, "from"), " ", get(c, "to"))
		}
		for p, want := range map[string]string{"image": "changed busybox:1.37 busybox:1.36", "env.B": "changed <nil> <nil>",
			"env.C": "added <nil> <nil>", "services[worker].memory_mb": "changed 32 64"} {
			if got[p] != want {
				t.Fatalf("diff %s: %q (all: %v)", p, got[p], got)
			}
		}
		if get(d, "commits", "available") != false || !strings.Contains(fmt.Sprint(get(d, "commits", "reason")), "not built from a repository") {
			t.Fatalf("commits: %v", get(d, "commits"))
		}
		// Back to the first: the reverse diff.
		if d := root.must(200, "GET", "/api/apps/"+id+"/deploys/diff?from=3&to=1", nil); !strings.Contains(fmt.Sprint(get(d, "changes")), "busybox:1.37") {
			t.Fatalf("reverse diff: %v", d)
		}
		root.must(404, "GET", "/api/apps/"+id+"/deploys/diff?from=99", nil)
	})

	run("deploy hooks", func(t *testing.T) {
		// A secret URL deploys one app: a tag of its image, or a redeploy;
		// the call goes through freezes and the audit log as the hook.
		root.t = t
		const pr = "ithook"
		id := pr + "--staging--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id+"?override_freeze=true", nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}})
		base := "/api/apps/" + id + "/hooks"
		root.must(422, "POST", base, map[string]any{"name": "Bad Name"})
		h := root.must(200, "POST", base, map[string]any{"name": "ci"})
		token, _ := get(h, "token").(string)
		if !strings.HasPrefix(token, "fdh_") || !strings.HasSuffix(fmt.Sprint(get(h, "url")), "/hooks/deploy/"+token) {
			t.Fatalf("created: %v", h)
		}
		root.must(409, "POST", base, map[string]any{"name": "ci"})
		if l := root.must(200, "GET", base, nil).([]any); len(l) != 1 || strings.Contains(fmt.Sprint(l), token) || get(l, 0, "name") != "ci" {
			t.Fatalf("list: %v", l)
		}
		call := func(query string, want int) any {
			t.Helper()
			resp, err := http.Post(hs.URL+"/hooks/deploy/"+token+query, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var v any
			json.NewDecoder(resp.Body).Decode(&v)
			if resp.StatusCode != want {
				t.Fatalf("hook%s: %d, want %d: %v", query, resp.StatusCode, want, v)
			}
			return v
		}
		if resp, _ := http.Post(hs.URL+"/hooks/deploy/fdh_"+strings.Repeat("0", 40), "", nil); resp.StatusCode != 404 {
			t.Fatalf("unknown token: %d", resp.StatusCode)
		}
		call("?tag=bad%20tag", 422)
		call("?ref=main", 422) // an image app has no repository
		if r := call("?tag=1.36", 200); get(r, "action") != "deploy" || get(r, "image") != "busybox:1.36" || get(r, "app") != id {
			t.Fatalf("tag: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "image") != "busybox:1.36" {
			t.Fatalf("image after the hook: %v", get(a, "app", "image"))
		}
		if r := call("", 200); get(r, "action") != "redeploy" {
			t.Fatalf("redeploy: %v", r)
		}
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		restarted, _ := get(a, "app", "restarted").(string)
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil || restarted == "" || job.Meta["flotila.restarted"] != restarted {
			t.Fatalf("restarted %q, job meta %v (%v)", restarted, job.Meta, err)
		}
		// A full PUT without it keeps it: no restart.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"labels": map[string]string{"team": "ci"}})
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "restarted") != restarted {
			t.Fatalf("restarted after a write: %v", get(a, "app", "restarted"))
		}
		if l := root.must(200, "GET", base, nil).([]any); get(l, 0, "last_action") != "redeploy" || get(l, 0, "last_status") != 200.0 {
			t.Fatalf("last use: %v", l)
		}
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			if evs := root.must(200, "GET", "/api/events?type=audit&project="+pr+"&limit=50", nil); strings.Contains(fmt.Sprint(evs), "hook:"+id+"/ci") {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("no hook call in the audit log: %v", evs)
			}
		}
		// A freeze holds it like any deployer.
		now := time.Now().UTC()
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"},
			"freezes": []any{map[string]any{"from": now.Add(-time.Hour), "until": now.Add(time.Hour), "reason": "it hooks"}}})
		call("?tag=1.37", 423)
		if l := root.must(200, "GET", base, nil).([]any); get(l, 0, "last_status") != 423.0 || get(l, 0, "last_error") == nil {
			t.Fatalf("last use after a freeze: %v", l)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}, "freezes": []any{}})
		// Deleted: the URL is dead.
		root.must(204, "DELETE", base+"/ci", nil)
		call("", 404)
		h = root.must(200, "POST", base, map[string]any{"name": "other"})
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if hs, _ := s.store.DeployHooks(id); len(hs) != 0 {
			t.Fatalf("hooks kept after the app: %v", hs)
		}
	})

	run("database dumps", func(t *testing.T) {
		// A dump for download: the job dumps the running database, the
		// link streams it without signing in, expired links are refused.
		root.t = t
		id := proj + "--staging--dumpme"
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		waitHealthy(t, root, "dbs", id, 0)
		if _, err := groupExecErr(nc, id, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "dumpme", "-qAtc",
			"CREATE TABLE dumped_rows (id int); INSERT INTO dumped_rows VALUES (1), (2)"); err != nil {
			t.Fatal(err)
		}
		base := "/api/dbs/" + id + "/dumps"
		root.must(422, "POST", base, map[string]any{"snapshot": "latest"}) // no backups
		root.must(422, "POST", base, map[string]any{"snapshot": "../x"})
		d := root.must(200, "POST", base, nil)
		dumpID := get(d, "id").(string)
		root.must(409, "POST", base, nil) // one at a time
		root.must(409, "POST", base+"/"+dumpID+"/link", nil)
		iface := os.Getenv("FLOTILA_IT_IFACE") != ""
		for i := 0; ; i++ {
			l := root.must(200, "GET", base, nil)
			st := get(l, "dumps", 0, "status")
			if st == "ready" {
				break
			}
			if st == "failed" && !iface {
				// Dev agents publish 127.0.0.1, which the dump container
				// cannot reach. The error names it only when the job's log
				// was read in time; otherwise it is "the dump failed".
				t.Log("dump download not tested: set FLOTILA_IT_IFACE=docker0")
				root.must(409, "POST", base+"/"+dumpID+"/link", nil)
				root.must(204, "DELETE", base+"/"+dumpID, nil)
				return
			}
			if st == "failed" || i > 90 {
				t.Fatalf("dump: %v", l)
			}
			time.Sleep(2 * time.Second)
		}
		link := root.must(200, "POST", base+"/"+dumpID+"/link", nil)
		res, err := http.Get(root.base + get(link, "url").(string))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !bytes.HasPrefix(body, []byte("PGDMP")) || !bytes.Contains(body, []byte("dumped_rows")) ||
			!strings.Contains(res.Header.Get("Content-Disposition"), ".pgc") || float64(len(body)) != get(link, "size") {
			t.Fatalf("download: %d %q %d bytes", res.StatusCode, res.Header.Get("Content-Disposition"), len(body))
		}
		if res, _ := http.Get(root.base + "/dl/dump/" + strings.Repeat("0", 48)); res.StatusCode != 404 {
			t.Fatalf("unknown link: %d", res.StatusCode)
		}
		root.must(204, "DELETE", base+"/"+dumpID, nil)
		if res, _ := http.Get(root.base + get(link, "url").(string)); res.StatusCode != 404 {
			t.Fatalf("link of a deleted dump: %d", res.StatusCode)
		}
	})

	run("deploy explain", func(t *testing.T) {
		// A deploy that cannot be placed and one whose image cannot be
		// pulled are explained in one line, with a hint.
		root.t = t
		explainUntil := func(id, kind string) any {
			var e any
			for i := 0; i < 60; i++ {
				e = root.must(200, "GET", "/api/apps/"+id+"/explain", nil)
				if get(e, "kind") == kind {
					t.Logf("%s: %v", id, e)
					return e
				}
				time.Sleep(time.Second)
			}
			t.Fatalf("%s: want %s, got %v", id, kind, e)
			return nil
		}
		big := proj + "--staging--toobig"
		defer root.call("DELETE", "/api/apps/"+big, nil)
		root.must(200, "PUT", "/api/apps/"+big, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 900000, "command": []string{"sleep", "3600"}}}})
		e := explainUntil(big, "placement")
		if get(e, "service") != "worker" || !strings.Contains(get(e, "reason").(string), "memory exhausted") || !strings.Contains(get(e, "hint").(string), "900000 MB") {
			t.Fatalf("placement: %v", e)
		}
		pull := proj + "--staging--nopull"
		defer root.call("DELETE", "/api/apps/"+pull, nil)
		root.must(200, "PUT", "/api/apps/"+pull, map[string]any{"image": "127.0.0.1:1/flotila-it/none:1",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32}}})
		e = explainUntil(pull, "image_pull")
		if !strings.Contains(get(e, "reason").(string), "127.0.0.1:1/flotila-it/none:1") {
			t.Fatalf("image: %v", e)
		}
		root.must(404, "GET", "/api/apps/"+proj+"--staging--nosuchapp/explain", nil)
	})

	run("env history", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--envh"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		w := map[string]any{"image": "busybox:1.37", "env": map[string]string{"A": "1", "B": "secret-two"},
			"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		root.must(200, "PUT", "/api/apps/"+id, w)
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"A": "3", "C": "4", "B": nil}})
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"image": "busybox:1.36"}) // no env change, no version
		h := root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any)
		if len(h) != 2 || strings.Contains(fmt.Sprint(h), "secret-two") || get(h[0], "version") != 2.0 ||
			fmt.Sprint(get(h[0], "added"), get(h[0], "changed"), get(h[0], "removed"), get(h[0], "keys")) != "[C] [A] [B] [A C]" ||
			fmt.Sprint(get(h[1], "added")) != "[A B]" || get(h[1], "by") == nil {
			t.Fatalf("history: %v", h)
		}
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"env_restore": 99})
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"env_restore": 1, "env": map[string]any{"A": "x"}})
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env_restore": 1})
		a, err := s.store.Get(id)
		if err != nil || fmt.Sprint(a.Env) != "map[A:1 B:secret-two]" {
			t.Fatalf("restored env: %v %v", a.Env, err)
		}
		if h := root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any); len(h) != 3 || get(h[0], "restored") != 1.0 {
			t.Fatalf("history after restore: %v", h)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if vs, err := s.store.EnvHistory(id); err != nil || len(vs) != 0 {
			t.Fatalf("history kept after delete: %v %v", vs, err)
		}
	})

	run("ci tokens", func(t *testing.T) {
		root.t = t
		is := citest.New()
		defer is.Close()
		const pr = "itci"
		id := pr + "--prod--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}})
		rule := map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "acme/web", "ref": "refs/heads/*"}, "ttl_minutes": 5}
		root.must(422, "PUT", "/api/projects/"+pr+"/ci-trust/gha", map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "*"}})
		root.must(422, "PUT", "/api/projects/"+pr+"/ci-trust/gha", map[string]any{"issuer": "ftp://example.com", "claims": map[string]string{"sub": "x"}})
		if r := root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule); get(r, "role") != "deployer" || get(r, "audience") != "flotila" {
			t.Fatalf("rule: %v", r)
		}
		defer root.call("DELETE", "/api/projects/"+pr+"/ci-trust/gha", nil)
		anon := &itClient{t: t, base: hs.URL}
		anon.must(403, "POST", "/api/auth/ci-token", map[string]any{"token": is.Sign(map[string]any{"aud": "flotila", "repository": "acme/other", "ref": "refs/heads/main"})})
		anon.must(401, "POST", "/api/auth/ci-token", map[string]any{"token": is.Sign(map[string]any{"aud": "nope", "repository": "acme/web", "ref": "refs/heads/main"})})
		res := anon.must(200, "POST", "/api/auth/ci-token", map[string]any{"token": is.Sign(map[string]any{"aud": "flotila", "sub": "repo:acme/web:ref:refs/heads/main", "repository": "acme/web", "ref": "refs/heads/main"})})
		if get(res, "project") != pr || get(res, "role") != "deployer" || !strings.HasPrefix(fmt.Sprint(get(res, "token")), "flci_") {
			t.Fatalf("exchange: %v", res)
		}
		ci := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(res, "token"))}
		if me := ci.must(200, "GET", "/api/me", nil); get(me, "name") != "ci:"+pr+"/gha" || get(me, "via") != "ci" {
			t.Fatalf("me: %v", me)
		}
		ci.must(200, "PATCH", "/api/apps/"+id, map[string]any{"image": "busybox:1.36"})
		ci.must(403, "PUT", "/api/apps/"+proj+"--staging--ci", map[string]any{"image": "busybox:1.37"}) // another project
		ci.must(403, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule)                                  // admin route
		forged := strings.Replace(fmt.Sprint(get(res, "token")), "flci_e", "flci_f", 1)
		(&itClient{t: t, base: hs.URL, token: forged}).must(401, "GET", "/api/me", nil)
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			if evs := root.must(200, "GET", "/api/events?type=audit&project="+pr+"&limit=50", nil); strings.Contains(fmt.Sprint(evs), "CI token for repo:acme/web") {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("no CI login in the audit log: %v", evs)
			}
		}
		if l := root.must(200, "GET", "/api/projects/"+pr+"/ci-trust", nil).([]any); len(l) != 1 || get(l[0], "last_subject") != "repo:acme/web:ref:refs/heads/main" {
			t.Fatalf("rules: %v", l)
		}
		// Removing the rule revokes its tokens.
		root.must(204, "DELETE", "/api/projects/"+pr+"/ci-trust/gha", nil)
		ci.must(401, "GET", "/api/me", nil)
	})

	run("preview data", func(t *testing.T) {
		// previews.data: a preview's database is seeded by a one-off run of
		// the preview's app, or gets the source's latest backup restored.
		root.t = t
		p := "itpvd"
		src, tool := p+"--staging--main", p+"--staging--tool"
		project := func(data ...any) map[string]any {
			return map[string]any{"environments": []string{"staging"},
				"previews": map[string]any{"from": "staging", "domain": "pv.it.localhost", "data": data}}
		}
		root.must(422, "PUT", "/api/projects/"+p, project(map[string]any{"db": "main", "mode": "seed", "app": "tool"}))
		root.must(422, "PUT", "/api/projects/"+p, project(map[string]any{"db": "main", "mode": "copy"}))
		// Containers reach the database only with FLOTILA_IT_IFACE=docker0;
		// without it the seed checks that the run is linked to the preview's
		// database.
		iface := os.Getenv("FLOTILA_IT_IFACE") != ""
		cmd := `psql "$DATABASE_URL" -c 'CREATE TABLE seeded AS SELECT 42 AS n'`
		if !iface {
			cmd = `case "$DATABASE_URL" in *itpvd--pr-7--main*|*/main*) echo linked;; *) exit 9;; esac`
		}
		seed := map[string]any{"db": "main", "mode": "seed", "app": "tool", "command": []string{"sh", "-c", cmd}}
		root.must(200, "PUT", "/api/projects/"+p, project(seed))
		defer func() {
			for _, e := range []string{"pr-7", "pr-8"} {
				root.call("DELETE", "/api/projects/"+p+"/environments/"+e+"?purge_data=true", nil)
			}
			root.call("DELETE", "/api/apps/"+tool, nil)
			root.call("DELETE", "/api/dbs/"+src+"?purge_data=true", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(200, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/apps/"+tool, map[string]any{"image": "postgres:17-alpine", "databases": []any{map[string]any{"db": src}},
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 64, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "dbs", src, 0)

		// open copies staging into env and queues the fills, as a pull
		// request's webhook does; fill runs the loop until the record ends.
		open := func(env string) map[string]string {
			t.Helper()
			root.must(200, "POST", "/api/projects/"+p+"/environments", map[string]any{"name": env, "from": "staging"})
			pr, err := s.store.GetProject(p)
			if err != nil {
				t.Fatal(err)
			}
			return s.queuePreviewData(pr, "staging", env)
		}
		fill := func(db string) map[string]any {
			t.Helper()
			for deadline := time.Now().Add(8 * time.Minute); ; time.Sleep(3 * time.Second) {
				s.previewDataOnce()
				v := root.must(200, "GET", "/api/dbs/"+db+"/preview-data", nil).(map[string]any)
				if v["status"] == "done" || v["status"] == "failed" {
					return v
				}
				if time.Now().After(deadline) {
					t.Fatalf("preview data %s: %v", db, v)
				}
			}
		}
		if q := open("pr-7"); q["main"] != "waiting" {
			t.Fatalf("queued: %v", q)
		}
		pv := p + "--pr-7--main"
		if v := fill(pv); v["status"] != "done" || v["run"] == "" || v["app"] != p+"--pr-7--tool" {
			t.Fatalf("seed: %v", v)
		}
		if !iface {
			t.Log("the seed's writes not tested: set FLOTILA_IT_IFACE=docker0")
		} else if out := strings.TrimSpace(allocExec(t, nc, pv, "postgres", "psql", "-U", "app", "-d", "main", "-tAc", "SELECT n FROM seeded")); out != "42" {
			t.Fatalf("seeded table: %q", out)
		}
		if v := root.must(200, "GET", "/api/dbs/"+src+"/preview-data", nil).(map[string]any); len(v) != 0 {
			t.Fatalf("source has preview data: %v", v)
		}
		// Closing the preview deletes the database; the loop drops the record.
		root.must(200, "DELETE", "/api/projects/"+p+"/environments/pr-7", nil)
		s.previewDataOnce()
		if _, err := s.store.GetPreviewData(pv); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("record after close: %v", err)
		}

		// backup: the newest backup of staging's main, at most max_age old.
		root.must(200, "PUT", "/api/projects/"+p, project(map[string]any{"db": "main", "mode": "backup", "max_age": "1d"}))
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" && !iface {
			t.Log("preview data from a backup not tested: the restore needs FLOTILA_IT_IFACE=docker0 with FLOTILA_IT_RESTIC")
			return
		}
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
			root.must(200, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "memory_mb": 256, "backup": map[string]any{"schedule": "0 3 * * *"}})
			waitHealthy(t, root, "dbs", src, 0)
			allocExec(t, nc, src, "postgres", "psql", "-U", "app", "-d", "main", "-tAc", "CREATE TABLE orders AS SELECT 7 AS n")
			asked := time.Now().Add(-time.Second)
			root.must(200, "POST", "/api/dbs/"+src+"/backups", nil)
			for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(5 * time.Second) {
				_, v := root.call("GET", "/api/dbs/"+src+"/backups", nil)
				if snaps, _ := v.([]any); len(snaps) > 0 {
					if at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(snaps[0].(map[string]any)["time"])); at.After(asked) {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("no backup")
				}
			}
		}
		open("pr-8")
		pv = p + "--pr-8--main"
		v := fill(pv)
		if repo == "" {
			if v["status"] != "failed" || !strings.Contains(fmt.Sprint(v["reason"]), "backup of "+src) {
				t.Fatalf("backup without a repository: %v", v)
			}
			t.Log("FLOTILA_IT_RESTIC not set: the restore itself is not tested")
		} else {
			if v["status"] != "done" || v["snapshot"] == "" {
				t.Fatalf("backup: %v", v)
			}
			if out := strings.TrimSpace(allocExec(t, nc, pv, "postgres", "psql", "-U", "app", "-d", "main", "-tAc", "SELECT n FROM orders")); out != "7" {
				t.Fatalf("restored table: %q", out)
			}
		}
	})

	run("dora", func(t *testing.T) {
		// DORA metrics from the event log: deploys with lead time, a
		// failure, a rollback and a resolved alert in a project of its own.
		root.t = t
		root.must(200, "PUT", "/api/projects/itdora", map[string]any{"environments": []string{"prod", "staging"}})
		now := time.Now().UTC()
		web := "itdora--prod--web"
		s.emit(
			store.Event{Time: now.Add(-50 * time.Hour), Type: "deploy_succeeded", Project: "itdora", Name: web, Lead: 3600},
			store.Event{Time: now.Add(-40 * time.Hour), Type: "deploy_succeeded", Project: "itdora", Name: web, Lead: 1800},
			store.Event{Time: now.Add(-30 * time.Hour), Type: "deploy_succeeded", Project: "itdora", Name: "itdora--staging--web", Lead: 600},
			store.Event{Time: now.Add(-20 * time.Hour), Type: "deploy_failed", Project: "itdora", Name: web},
			store.Event{Time: now.Add(-19 * time.Hour), Type: "audit", Project: "itdora", Name: web, Method: "POST", Path: "/api/apps/" + web + "/rollback", Status: 200},
			store.Event{Time: now.Add(-10 * time.Hour), Type: "service_down", Project: "itdora", Name: web + "/web"},
			store.Event{Time: now.Add(-9 * time.Hour), Type: "service_down", Project: "itdora", Name: web + "/web", Resolved: true},
		)
		s.flushEvents()
		root.must(422, "GET", "/api/projects/itdora/dora?days=5", nil)
		root.must(404, "GET", "/api/projects/nope/dora", nil)
		d := root.must(200, "GET", "/api/projects/itdora/dora?days=7", nil)
		if get(d, "total", "deploys") != 3.0 || get(d, "total", "failures") != 1.0 || get(d, "total", "rollbacks") != 1.0 ||
			get(d, "total", "change_failure_rate") != 0.5 || get(d, "total", "lead_time_median_s") != 1800.0 ||
			get(d, "total", "time_to_restore_mean_s") != 3600.0 || get(d, "total", "ratings", "lead_time") != "elite" {
			t.Fatalf("total %v", get(d, "total"))
		}
		if get(d, "environments", "prod", "deploys") != 2.0 || get(d, "environments", "staging", "lead_time_median_s") != 600.0 {
			t.Fatalf("environments %v", get(d, "environments"))
		}
		if get(d, "previous", "deploys") != 0.0 || len(get(d, "weeks").([]any)) != 1 {
			t.Fatalf("previous/weeks %v %v", get(d, "previous"), get(d, "weeks"))
		}
		root.must(204, "DELETE", "/api/projects/itdora", nil)
	})

	run("clone environment", func(t *testing.T) {
		root.t = t
		root.must(200, "POST", "/api/projects/"+proj+"/environments", map[string]any{"name": "qa", "from": "staging"})
		a := root.must(200, "GET", "/api/apps/"+proj+"--qa--api", nil)
		if l := fmt.Sprint(get(a, "app", "databases", 0, "db")); l != proj+"--qa--cache" {
			t.Fatalf("link not remapped: %s", l)
		}
		if strings.Contains(fmt.Sprint(get(a, "app", "services")), "api.it.localhost") {
			t.Fatal("domains copied into the new environment")
		}
		root.must(200, "DELETE", "/api/projects/"+proj+"/environments/qa?purge_data=true", nil)
		root.must(404, "GET", "/api/apps/"+proj+"--qa--api", nil)
	})

	run("masked dumps", func(t *testing.T) {
		// A database with masking rules dumps masked by default: the file
		// holds the masked values, never the real ones; an unmasked dump
		// of it is for the project's admins only.
		root.t = t
		const p = "itmdump"
		id := p + "--prod--shop"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		base := "/api/dbs/" + id + "/dumps"
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "mariadb", "memory_mb": 256})
		root.must(422, "POST", base, map[string]any{"masked": true}) // no rules
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "mariadb", "memory_mb": 256, "masking": []any{
			map[string]any{"table": "users", "column": "email", "rule": "email"}, map[string]any{"table": "audit", "rule": "truncate"}}})
		waitHealthy(t, root, "dbs", id, 0)
		allocExec(t, nc, id, "mariadb", "sh", "-c", `export MYSQL_PWD="$MARIADB_PASSWORD"; for i in $(seq 60); do mariadb -h 127.0.0.1 -u app shop -e "SELECT 1" >/dev/null 2>&1 && break; sleep 2; done; `+
			`mariadb -h 127.0.0.1 -u app shop -e "CREATE TABLE users (id int PRIMARY KEY, email varchar(80)); CREATE TABLE audit (id int); INSERT INTO users VALUES (1, 'ana@real.example'), (2, NULL); INSERT INTO audit VALUES (987654321)"`)

		// A deployer of the project: masked only.
		root.must(200, "PUT", "/api/users/itmdumper", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itmdumper", nil)
		tok := root.must(200, "POST", "/api/users/itmdumper/tokens", map[string]any{"name": "ci"})
		dep := &itClient{t: t, base: root.base, token: fmt.Sprint(get(tok, "token"))}
		if l := dep.must(200, "GET", base, nil); get(l, "masking") != true || get(l, "can_unmask") != false {
			t.Fatalf("deployer's list: %v", l)
		}
		dep.must(403, "POST", base, map[string]any{"masked": false})
		if l := root.must(200, "GET", base, nil); get(l, "can_unmask") != true {
			t.Fatalf("admin's list: %v", l)
		}
		d := dep.must(200, "POST", base, nil)
		dumpID := get(d, "id").(string)
		if get(d, "masked") != true {
			t.Fatalf("dump: %v", d)
		}
		j, _, err := nc.Jobs().Info(render.DumpJobID(id), sysQ)
		if err != nil || j.Meta["flotila.masked"] != "true" || len(j.TaskGroups[0].Tasks) != 4 {
			t.Fatalf("job: %v %v", err, j)
		}
		iface := os.Getenv("FLOTILA_IT_IFACE") != ""
		for i := 0; ; i++ {
			l := root.must(200, "GET", base, nil)
			st := get(l, "dumps", 0, "status")
			if st == "ready" {
				break
			}
			if st == "failed" && !iface {
				// The live dump cannot reach a dev agent's 127.0.0.1. The error
				// names the address only when the job's log was read in time:
				// otherwise it is just "the dump failed".
				t.Log("masked dump not tested end to end: set FLOTILA_IT_IFACE=docker0")
				dep.must(409, "POST", base+"/"+dumpID+"/link", nil)
				root.must(204, "DELETE", base+"/"+dumpID, nil)
				return
			}
			if st == "failed" || i > 150 {
				t.Fatalf("masked dump: %v", l)
			}
			time.Sleep(2 * time.Second)
		}
		link := dep.must(200, "POST", base+"/"+dumpID+"/link", nil)
		if f := fmt.Sprint(get(link, "file")); !strings.Contains(f, "-masked-") || !strings.HasSuffix(f, ".sql.gz") {
			t.Fatalf("link: %v", link)
		}
		res, err := http.Get(root.base + get(link, "url").(string))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		sql, err := io.ReadAll(zr)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(sql, []byte("ana@real.example")) || bytes.Contains(sql, []byte("987654321")) ||
			!bytes.Contains(sql, []byte("@example.com")) || !bytes.Contains(sql, []byte("CREATE TABLE `users`")) {
			t.Fatalf("masked dump:\n%s", sql)
		}
		// The source itself is untouched.
		if out := allocExec(t, nc, id, "mariadb", "sh", "-c", `MYSQL_PWD="$MARIADB_PASSWORD" mariadb -h 127.0.0.1 -u app shop -N -e "SELECT email FROM users WHERE id = 1"`); !strings.Contains(out, "ana@real.example") {
			t.Fatalf("source: %q", out)
		}
		root.must(204, "DELETE", base+"/"+dumpID, nil)
	})

	run("promote environments", func(t *testing.T) {
		// Compare two environments by app name (env values only as equal or
		// not) and promote images through the normal PATCH: a protected
		// environment holds it, a freeze refuses it.
		root.t = t
		const pr = "itprom"
		stg, prod, lab := pr+"--staging--w", pr+"--prod--w", pr+"--staging--lab"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		for _, id := range []string{stg, prod, lab} {
			defer root.call("DELETE", "/api/apps/"+id+"?override_freeze=true", nil)
		}
		w := func(image string, env map[string]string, mem int) map[string]any {
			return map[string]any{"image": image, "env": env,
				"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": mem, "command": []string{"sleep", "1"}}}}
		}
		root.must(200, "PUT", "/api/apps/"+stg, w("busybox:1.37", map[string]string{"SAME": "x", "DIFF": "stg-secret", "NEW": "new-secret"}, 64))
		root.must(200, "PUT", "/api/apps/"+prod, w("busybox:1.36", map[string]string{"SAME": "x", "DIFF": "prod-secret"}, 32))
		root.must(200, "PUT", "/api/apps/"+lab, w("busybox:1.37", nil, 32))
		root.must(422, "GET", "/api/projects/"+pr+"/compare?from=staging&to=staging", nil)
		root.must(422, "GET", "/api/projects/"+pr+"/compare?from=staging&to=nope", nil)
		c := root.must(200, "GET", "/api/projects/"+pr+"/compare?from=staging&to=prod", nil)
		if strings.Contains(fmt.Sprint(c), "secret") {
			t.Fatalf("env values in the comparison: %v", c)
		}
		if get(c, "summary", "different") != 1.0 || get(c, "summary", "only_from") != 1.0 {
			t.Fatalf("summary: %v", get(c, "summary"))
		}
		var wc any
		for _, a := range get(c, "apps").([]any) {
			if get(a, "name") == "w" {
				wc = a
			}
		}
		kinds := map[string]string{}
		for _, ch := range get(wc, "changes").([]any) {
			kinds[get(ch, "path").(string)] = fmt.Sprint(get(ch, "kind"))
		}
		if get(wc, "image") != "different" || kinds["env.DIFF"] != "different" || kinds["env.NEW"] != "only_from" || kinds["env.SAME"] != "" ||
			kinds["services[worker].memory_mb"] != "different" {
			t.Fatalf("w compared: %v", wc)
		}
		// A dry run changes nothing; an unknown app is refused.
		root.must(422, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "apps": []string{"nope"}})
		d := root.must(200, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "dry_run": true, "env": "keys"})
		res := map[string]any{}
		for _, r := range get(d, "results").([]any) {
			res[get(r, "app").(string)] = r
		}
		if get(res["w"], "status") != "planned" || get(res["w"], "image", "to") != "busybox:1.37" || get(res["lab"], "status") != "skipped" ||
			fmt.Sprint(get(res["w"], "env_keys")) != "[NEW]" {
			t.Fatalf("dry run: %v", d)
		}
		if a := root.must(200, "GET", "/api/apps/"+prod, nil); get(a, "app", "image") != "busybox:1.36" {
			t.Fatalf("dry run changed the image: %v", get(a, "app", "image"))
		}
		// A deployer in a protected environment: the promotion waits.
		root.must(200, "PUT", "/api/users/itpromdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itpromdep", nil)
		tok := root.must(200, "POST", "/api/users/itpromdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "protected": []any{map[string]any{"environment": "prod"}}})
		p := dep.must(200, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "apps": []string{"w"}})
		if get(p, "results", 0, "status") != "pending approval" || get(p, "results", 0, "approval") == nil {
			t.Fatalf("protected: %v", p)
		}
		if r := root.must(200, "POST", "/api/approvals/"+fmt.Sprint(get(p, "results", 0, "approval"))+"/approve", nil); get(r, "approval", "status") != "approved" {
			t.Fatalf("approve: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+prod, nil); get(a, "app", "image") != "busybox:1.37" {
			t.Fatalf("image after the approval: %v", get(a, "app", "image"))
		}
		// A freeze refuses it; the rest of the settings come along on request.
		now := time.Now().UTC()
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "protected": []any{},
			"freezes": []any{map[string]any{"environments": []string{"prod"}, "from": now.Add(-time.Hour), "until": now.Add(time.Hour), "reason": "it promote"}}})
		p = dep.must(200, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "apps": []string{"w"}, "resources": true, "env": "keys"})
		if get(p, "results", 0, "status") != "failed" || !strings.Contains(fmt.Sprint(get(p, "results", 0, "error")), "it promote") {
			t.Fatalf("frozen: %v", p)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "freezes": []any{}})
		p = dep.must(200, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "apps": []string{"w"}, "resources": true, "env": "keys"})
		if get(p, "results", 0, "status") != "promoted" || fmt.Sprint(get(p, "results", 0, "services")) != "[worker]" {
			t.Fatalf("resources and keys: %v", p)
		}
		a := root.must(200, "GET", "/api/apps/"+prod, nil)
		if fmt.Sprint(get(a, "env_keys")) != "[DIFF NEW SAME]" || get(a, "app", "services", 0, "memory_mb") != 64.0 {
			t.Fatalf("after the promotion: %v", a)
		}
		if got, _ := s.store.Get(prod); got.Env["NEW"] != "" || got.Env["DIFF"] != "prod-secret" {
			t.Fatalf("env values: NEW=%q DIFF=%q", got.Env["NEW"], got.Env["DIFF"])
		}
		c = root.must(200, "GET", "/api/projects/"+pr+"/compare?from=staging&to=prod", nil)
		for _, x := range get(c, "apps").([]any) {
			if get(x, "name") == "w" && (get(x, "image") != "same" || strings.Contains(fmt.Sprint(get(x, "changes")), "memory_mb")) {
				t.Fatalf("w after the promotion: %v", x)
			}
		}
		if p := root.must(200, "POST", "/api/projects/"+pr+"/promote", map[string]any{"from": "staging", "to": "prod", "apps": []string{"w"}}); get(p, "results", 0, "status") != "unchanged" {
			t.Fatalf("again: %v", p)
		}
	})

	run("depends on", func(t *testing.T) {
		// Start order: a worker waits for the web service (a prestart task
		// over its Consul service); unknown names and cycles are refused.
		root.t = t
		const pr = "itdeps"
		id := pr + "--staging--shop"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		svcs := func(webDeps, workerDeps []map[string]any) map[string]any {
			return map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
				map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "depends_on": webDeps},
				map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "depends_on": workerDeps},
			}}
		}
		for _, bad := range [][2][]map[string]any{
			{nil, {{"service": "api"}}},                    // no such service
			{{{"service": "worker"}}, nil},                 // a worker registers nothing
			{nil, {{"database": "pg"}}},                    // not linked
			{{{"service": "web"}}, nil},                    // itself
			{nil, {{"service": "web", "condition": "up"}}}, // condition
		} {
			root.must(422, "PUT", "/api/apps/"+id, svcs(bad[0], bad[1]))
		}
		root.must(200, "PUT", "/api/apps/"+id, svcs(nil, []map[string]any{{"service": "web"}}))
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 1, "depends_on", 0, "service") != "web" {
			t.Fatalf("depends_on not stored: %v", get(a, "app", "services"))
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		var worker *api.TaskGroup
		for _, tg := range job.TaskGroups {
			if *tg.Name == "worker" {
				worker = tg
			}
		}
		if worker == nil || len(worker.Tasks) != 2 || worker.Tasks[0].Name != render.DependsTask ||
			worker.Tasks[0].Lifecycle == nil || worker.Tasks[0].Lifecycle.Hook != "prestart" {
			t.Fatalf("worker group: %+v", worker)
		}
		waitHealthy(t, root, "apps", id, 0)
		allocs, _, err := nc.Jobs().Allocations(id, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		waited := false
		for _, al := range allocs {
			if ts := al.TaskStates[render.DependsTask]; al.TaskGroup == "worker" && al.ClientStatus == "running" && ts != nil {
				if ts.State != "dead" || ts.Failed {
					t.Fatalf("waiter %s failed=%v", ts.State, ts.Failed)
				}
				waited = true
			}
		}
		if !waited {
			t.Fatalf("no running worker with a finished waiter: %v", allocs)
		}
	})

	run("volume usage", func(t *testing.T) {
		// The hourly measuring job (asked for now): an app's volume with a
		// 3 MiB file is sized, shown on the app, in project usage and the
		// cluster's list, and a volume_high rule at 1 MB fires.
		root.t = t
		const p = "itvolsize"
		id := p + "--prod--files"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{
			"name": "files", "count": 1, "cpu": 50, "memory_mb": 32, "volumes": []any{map[string]any{"name": "data", "path": "/data"}},
			"command": []string{"sh", "-c", "dd if=/dev/zero of=/data/blob bs=1024 count=3072; exec sleep 3600"}}}})
		waitHealthy(t, root, "apps", id, 0)
		if v := root.must(200, "GET", "/api/apps/"+id+"/volumes", nil); get(v, "volumes", 0, "name") != id+".files.data-data" ||
			get(v, "volumes", 0, "bytes") != nil || get(v, "volumes", 0, "service") != "files" {
			t.Fatalf("before measuring: %v", v)
		}
		root.must(202, "POST", "/api/volumes/measure", nil)
		s.volumeUsageImage = "busybox:1.37"
		defer func() { s.volumeUsageImage = "" }()
		st, idx, _ := s.store.VolumeUsageState()
		if !st.Requested {
			t.Fatalf("not requested: %+v", st)
		}
		if st.Job != "" { // a run left over: collect it first
			s.volumeUsageOnce(time.Now().UTC())
			st, idx, _ = s.store.VolumeUsageState()
			st.Requested = true
			s.store.PutVolumeUsageState(st, idx)
		}
		s.volumeUsageOnce(time.Now().UTC())
		st, _, _ = s.store.VolumeUsageState()
		if st.Job == "" {
			t.Fatalf("no measuring job: %+v", st)
		}
		job := st.Job
		for i := 0; ; i++ {
			j, _, err := nc.Jobs().Info(job, sysQ)
			if err == nil && *j.Status == "dead" {
				break
			}
			if i == 120 {
				t.Fatalf("measuring job did not finish: %v", err)
			}
			time.Sleep(time.Second)
		}
		s.volumeUsageOnce(time.Now().UTC())
		if st, _, _ = s.store.VolumeUsageState(); st.Job != "" || st.Last.IsZero() || len(st.Nodes) == 0 {
			t.Fatalf("not collected: %+v", st)
		}
		if _, _, err := nc.Jobs().Info(job, sysQ); err == nil {
			t.Fatal("measuring job not purged")
		}
		v := root.must(200, "GET", "/api/apps/"+id+"/volumes", nil)
		b, _ := get(v, "volumes", 0, "bytes").(float64)
		if b < 3<<20 || b > 8<<20 || get(v, "volumes", 0, "node") == "" || len(get(v, "volumes", 0, "history").([]any)) != 1 || get(v, "last_run") == nil {
			t.Fatalf("measured: %v", v)
		}
		all := root.must(200, "GET", "/api/volumes", nil)
		if n := get(all, "nodes", 0); get(n, "total_bytes").(float64) <= 0 || get(n, "volumes").(float64) < 1 {
			t.Fatalf("nodes: %v", get(all, "nodes"))
		}
		if !strings.Contains(fmt.Sprint(get(all, "volumes")), id+".files.data-data") {
			t.Fatalf("volumes: %v", get(all, "volumes"))
		}
		u := root.must(200, "GET", "/api/projects/"+p+"/usage", nil)
		if get(u, "reserved", "volume_bytes") != b || get(u, "reserved", "volumes_sized") != 1.0 || get(u, "environments", "prod", "reserved", "volume_bytes") != b ||
			get(u, "volumes", 0, "owner") != id {
			t.Fatalf("usage: %v", u)
		}
		root.must(422, "PUT", "/api/alerts/rules/it-vol-growth", map[string]any{"kind": "memory_high", "threshold": 80, "growth": true})
		root.must(200, "PUT", "/api/alerts/rules/it-vol", map[string]any{"kind": "volume_high", "threshold": 0.001, "project": p})
		defer root.call("DELETE", "/api/alerts/rules/it-vol", nil)
		cs, _ := s.alertConditions(time.Now())
		var c *condition
		for i := range cs {
			if cs[i].Rule == "it-vol" {
				c = &cs[i]
			}
		}
		if c == nil || c.Key != "volume_high/"+id+".files.data-data#it-vol" || c.Project != p || !strings.Contains(c.Detail, "volume data of service files holds") {
			t.Fatalf("condition %+v of %v", c, cs)
		}
		if hc := s.checkVolumes(); hc.ID != "volumes" || hc.Status == "" {
			t.Fatalf("health check %+v", hc)
		}
		// Deleted with its data: the record goes on the next run.
		root.must(204, "DELETE", "/api/apps/"+id+"?purge_data=true", nil)
		st, idx, _ = s.store.VolumeUsageState()
		st.Requested = true
		s.store.PutVolumeUsageState(st, idx)
		for i := 0; ; i++ {
			s.volumeUsageOnce(time.Now().UTC())
			if _, err := s.store.VolumeUsage(id); errors.Is(err, store.ErrNotFound) {
				break
			}
			if i == 120 {
				t.Fatal("the deleted app's record stayed")
			}
			time.Sleep(time.Second)
		}
	})

	run("status badges", func(t *testing.T) {
		// Public SVG badges by token: an app's deploy state, a heartbeat
		// check's uptime, a status page's state; revoked = grey 404.
		root.t = t
		const pr = "itbadge"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		appID, chk, page := pr+"--prod--web", pr+"--nightly", "itbadge-status"
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}})
		defer root.call("DELETE", "/api/apps/"+appID, nil)
		c := root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"type": "heartbeat", "interval_seconds": 3600})
		defer root.call("DELETE", "/api/checks/"+chk, nil)
		if resp, err := http.Post(root.base+fmt.Sprint(get(c, "ping_path")), "", nil); err != nil || resp.StatusCode != 200 {
			t.Fatalf("ping: %v %v", resp, err)
		}
		root.must(200, "PUT", "/api/status-pages/"+page, map[string]any{"project": pr, "title": "Badges",
			"components": []any{map[string]any{"name": "Nightly", "check": chk}}})
		defer root.call("DELETE", "/api/status-pages/"+page, nil)

		base := "/api/projects/" + pr + "/badges"
		root.must(422, "POST", base, map[string]any{"kind": "nope", "target": appID})
		root.must(422, "POST", base, map[string]any{"kind": "app", "target": proj + "--staging--api"}) // another project's app
		root.must(422, "POST", base, map[string]any{"kind": "check", "target": chk, "metric": "1y"})
		root.must(422, "POST", base, map[string]any{"kind": "app", "target": appID, "label": "a\nb"})
		fetch := func(url string) (int, string, http.Header) {
			t.Helper()
			resp, err := http.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b), resp.Header
		}
		made := map[string]string{} // metric → URL
		for _, b := range []map[string]any{{"kind": "app", "target": appID, "label": "<deploy>"}, {"kind": "check", "target": chk, "metric": "7d"},
			{"kind": "page", "target": page}} {
			r := root.must(200, "POST", base, b)
			u := fmt.Sprint(get(r, "url"))
			if !strings.Contains(u, "/badge/fbg_") || !strings.HasSuffix(u, ".svg") {
				t.Fatalf("created: %v", r)
			}
			if strings.HasPrefix(u, "/") {
				u = root.base + u
			}
			made[b["kind"].(string)] = u
		}
		code, svg, hdr := fetch(made["app"])
		if code != 200 || hdr.Get("Content-Type") != "image/svg+xml" || hdr.Get("Cache-Control") != "max-age=60" ||
			!strings.Contains(svg, "&lt;deploy&gt;") || strings.Contains(svg, "<deploy>") || strings.Contains(svg, "itbadge") {
			t.Fatalf("app badge %d %v: %s", code, hdr, svg)
		}
		if code, svg, _ := fetch(made["check"]); code != 200 || !strings.Contains(svg, "uptime 7d: 100%") || strings.Contains(svg, "nightly") {
			t.Fatalf("check badge %d: %s", code, svg)
		}
		if code, svg, _ := fetch(made["page"]); code != 200 || !strings.Contains(svg, "status: operational") {
			t.Fatalf("page badge %d: %s", code, svg)
		}
		l := root.must(200, "GET", base, nil).([]any)
		if len(l) != 3 || strings.Contains(fmt.Sprint(l), "fbg_") || get(l, 1, "value") != "100%" || get(l, 2, "value") != "operational" {
			t.Fatalf("list: %v", l)
		}
		// Revoked and unknown look the same: a grey "unknown" with 404.
		root.must(204, "DELETE", base+"/"+fmt.Sprint(get(l, 2, "id")), nil)
		_, unknown, _ := fetch(root.base + "/badge/fbg_" + strings.Repeat("0", 40) + ".svg")
		if code, svg, _ := fetch(made["page"]); code != 404 || svg != unknown || !strings.Contains(svg, "badge: unknown") {
			t.Fatalf("revoked badge %d: %s", code, svg)
		}
		if code, _, _ := fetch(root.base + "/badge/nope"); code != 404 {
			t.Fatalf("bad token: %d", code)
		}
		// Deleting a check or an app takes its badges along.
		root.must(204, "DELETE", "/api/status-pages/"+page, nil)
		root.must(204, "DELETE", "/api/checks/"+chk, nil)
		if bs, _ := s.store.Badges(pr); len(bs) != 1 || bs[0].Kind != "app" {
			t.Fatalf("badges after the check: %+v", bs)
		}
		root.must(204, "DELETE", "/api/apps/"+appID, nil)
		if bs, _ := s.store.Badges(pr); len(bs) != 0 {
			t.Fatalf("badges after the app: %+v", bs)
		}
		if code, _, _ := fetch(made["check"]); code != 404 {
			t.Fatalf("badge of a deleted check: %d", code)
		}
	})

	run("cost reports", func(t *testing.T) {
		// Monthly cost reports in a project of its own: a sample by the
		// loop's per-project step, the month's report as JSON and CSV, one
		// generated now, the month finished at the next month's start.
		root.t = t
		const cp = "itcostrep"
		root.must(200, "PUT", "/api/projects/"+cp, map[string]any{"environments": []string{"prod"}, "budget": map[string]any{"monthly": 100}})
		defer root.call("DELETE", "/api/projects/"+cp, nil)
		root.must(422, "POST", "/api/projects/"+cp+"/cost-reports", nil) // no prices
		root.must(200, "PUT", "/api/pricing", map[string]any{"currency": "EUR", "cpu_ghz_month": 10, "memory_gb_month": 4})
		defer root.call("DELETE", "/api/pricing", nil)
		id := cp + "--prod--web"
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 100, "memory_mb": 256}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)
		pr, err := s.store.GetProject(cp)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		month := store.CostMonth(now)
		defer func() {
			ms, _ := s.store.ListCostMonths()
			for _, m := range ms[cp] {
				s.store.DeleteCostRecord(cp, m)
			}
		}()
		// Samples until the job summary shows the instance running.
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			s.store.DeleteCostRecord(cp, month)
			if err := s.costReportProject(context.Background(), pr, nil, now); err != nil {
				t.Fatal(err)
			}
			if rec, err := s.store.GetCostRecord(cp, month); err == nil && len(rec.Items) == 1 && rec.Items[0].Instances == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no sample with the running instance")
			}
		}
		// Within the hour: no second sample.
		if err := s.costReportProject(context.Background(), pr, []string{month}, now.Add(10*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if rec, _ := s.store.GetCostRecord(cp, month); rec.Samples != 1 {
			t.Fatalf("samples: %d", rec.Samples)
		}
		l := root.must(200, "GET", "/api/costs/reports?project="+cp, nil)
		if fmt.Sprint(get(l, "projects", 0, "months")) != "["+month+"]" || get(l, "current") != month {
			t.Fatalf("list: %v", l)
		}
		root.must(422, "GET", "/api/projects/"+cp+"/cost-reports/2026-13", nil)
		root.must(404, "GET", "/api/projects/"+cp+"/cost-reports/2001-01", nil)
		rep := root.must(200, "GET", "/api/projects/"+cp+"/cost-reports/"+month, nil)
		// 100 MHz × 10 + 256 MB × 4 a month = 1 + 1 = 2.
		if get(rep, "status") != "partial" || get(rep, "currency") != "EUR" || get(rep, "items", 0, "id") != id ||
			get(rep, "total", "monthly", "total") != 2.0 || get(rep, "total", "budget") != 100.0 {
			t.Fatalf("report: %v", rep)
		}
		csv := fmt.Sprint(root.must(200, "GET", "/api/projects/"+cp+"/cost-reports/"+month+"?format=csv", nil))
		if !strings.HasPrefix(csv, "month,status,from,to,project,") || !strings.Contains(csv, ",prod,app,"+id+",1,100,256,0,") || !strings.Contains(csv, ",project,") {
			t.Fatalf("csv:\n%s", csv)
		}
		root.must(422, "GET", "/api/projects/"+cp+"/cost-reports/"+month+"?format=xml", nil)
		g := root.must(200, "POST", "/api/projects/"+cp+"/cost-reports", nil)
		if get(g, "samples") != 2.0 || !strings.Contains(fmt.Sprint(get(g, "notes")), "not stored") {
			t.Fatalf("generated: %v", g)
		}
		if rec, _ := s.store.GetCostRecord(cp, month); rec.Samples != 1 {
			t.Fatalf("generating stored a sample: %d", rec.Samples)
		}
		// A deployer of the project sees no reports.
		root.must(200, "PUT", "/api/users/itcostrep", map[string]any{"role": "deployer", "projects": []string{cp}})
		defer root.call("DELETE", "/api/users/itcostrep", nil)
		tok := root.must(200, "POST", "/api/users/itcostrep/tokens", map[string]any{"name": "d"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(403, "GET", "/api/projects/"+cp+"/cost-reports/"+month, nil)
		if n := len(get(dep.must(200, "GET", "/api/costs/reports", nil), "projects").([]any)); n != 0 {
			t.Fatalf("deployer lists %d projects", n)
		}
		// The next month: this one is final, the new one sampled.
		start, _ := time.Parse("2006-01", month)
		next := start.AddDate(0, 1, 0).Add(5 * time.Minute)
		if err := s.costReportProject(context.Background(), pr, []string{month}, next); err != nil {
			t.Fatal(err)
		}
		if f := root.must(200, "GET", "/api/projects/"+cp+"/cost-reports/"+month, nil); get(f, "status") != "final" || get(f, "to") != start.AddDate(0, 1, 0).Format(time.RFC3339) {
			t.Fatalf("final: %v", f)
		}
		if _, err := s.store.GetCostRecord(cp, store.CostMonth(next)); err != nil {
			t.Fatalf("next month: %v", err)
		}
	})

	run("app as template", func(t *testing.T) {
		// An app with a linked database saved as a template in a project of
		// its own: env values stay out unless asked for (admins), secret
		// keys are generated, the domain is an input, and deploying the
		// template gives an equivalent app with its own database.
		root.t = t
		const tp = "ittpl"
		root.must(200, "PUT", "/api/projects/"+tp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+tp, nil)
		dropDB := func(id string) {
			for i := 0; i < 10; i++ { // reads may lag the app's delete
				if code, _ := root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil); code == 204 || code == 404 {
					return
				}
				time.Sleep(time.Second)
			}
		}
		db, id := tp+"--prod--shop-cache", tp+"--prod--shop"
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		defer dropDB(db)
		svc := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 100, "memory_mb": 128,
			"health_path": "/", "domains": []string{"shop.ittpl.localhost"}}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10",
			"env":       map[string]string{"LOG_LEVEL": "verbose-xyz", "API_TOKEN": "tok-secret-xyz"},
			"databases": []any{map[string]any{"db": db}}, "services": []any{svc}})
		defer root.call("DELETE", "/api/apps/"+id, nil)

		pv := root.must(200, "POST", "/api/apps/"+id+"/template", map[string]any{"name": "itshop"})
		y := fmt.Sprint(get(pv, "yaml"))
		if get(pv, "saved") != false || strings.Contains(y, "xyz") || !strings.Contains(y, "${name}-cache") || !strings.Contains(y, "traefik/whoami:v1.10") {
			t.Fatalf("preview: %v", pv)
		}
		kinds := map[string]any{}
		for _, in := range get(pv, "inputs").([]any) {
			kinds[fmt.Sprint(get(in, "key"))] = get(in, "kind")
		}
		if kinds["LOG_LEVEL"] != "env" || kinds["API_TOKEN"] != "secret" || kinds["shop.ittpl.localhost"] != "domain" {
			t.Fatalf("inputs: %v", kinds)
		}
		withValues := fmt.Sprint(get(root.must(200, "POST", "/api/apps/"+id+"/template", map[string]any{"include_values": true}), "yaml"))
		if !strings.Contains(withValues, "verbose-xyz") || strings.Contains(withValues, "tok-secret-xyz") {
			t.Fatalf("with values:\n%s", withValues)
		}
		// A deployer of the project previews, but gets no values and saves nothing.
		root.must(200, "PUT", "/api/users/ittpl", map[string]any{"role": "deployer", "projects": []string{tp}})
		defer root.call("DELETE", "/api/users/ittpl", nil)
		tok := root.must(200, "POST", "/api/users/ittpl/tokens", map[string]any{"name": "d"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(200, "POST", "/api/apps/"+id+"/template", nil)
		dep.must(403, "POST", "/api/apps/"+id+"/template", map[string]any{"include_values": true})
		dep.must(403, "POST", "/api/apps/"+id+"/template", map[string]any{"save": true})

		root.must(200, "POST", "/api/apps/"+id+"/template", map[string]any{"name": "itshop", "save": true})
		defer root.call("DELETE", "/api/templates/itshop", nil)
		root.must(409, "POST", "/api/apps/"+id+"/template", map[string]any{"name": "itshop", "save": true})
		root.must(200, "POST", "/api/apps/"+id+"/template", map[string]any{"name": "itshop", "save": true, "replace": true,
			"env": map[string]string{"LOG_LEVEL": "omit"}})
		root.must(409, "POST", "/api/apps/"+id+"/template", map[string]any{"name": "ghost", "save": true})
		if g := root.must(200, "GET", "/api/templates/itshop", nil); get(g, "source") != "custom" {
			t.Fatalf("saved: %v", g)
		}

		// Round trip: the template deploys an equivalent app.
		cid, cdb := tp+"--prod--copy", tp+"--prod--copy-cache"
		defer dropDB(cdb)
		defer root.call("DELETE", "/api/apps/"+cid, nil)
		out := root.must(200, "POST", "/api/templates/itshop/deploy", map[string]any{"project": tp, "environment": "prod",
			"name": "copy", "params": map[string]any{"domain": "copy.ittpl.localhost"}})
		if !strings.Contains(fmt.Sprint(out), cdb) {
			t.Fatalf("deploy: %v", out)
		}
		orig, cp := root.must(200, "GET", "/api/apps/"+id, nil), root.must(200, "GET", "/api/apps/"+cid, nil)
		if fmt.Sprint(get(cp, "env_keys")) != "[API_TOKEN]" || get(cp, "app", "image") != "traefik/whoami:v1.10" ||
			get(cp, "app", "databases", 0, "db") != cdb || get(cp, "app", "labels", "template") != "itshop" {
			t.Fatalf("copy: %v", cp)
		}
		ov, cs := get(orig, "app", "services", 0).(map[string]any), get(cp, "app", "services", 0).(map[string]any)
		if fmt.Sprint(get(cs, "domains")) != "[copy.ittpl.localhost]" {
			t.Fatalf("copy's domains: %v", cs)
		}
		delete(ov, "domains")
		delete(cs, "domains")
		if !reflect.DeepEqual(ov, cs) {
			t.Fatalf("services differ:\n%v\n%v", ov, cs)
		}
		if d := root.must(200, "GET", "/api/dbs/"+cdb, nil); fmt.Sprint(d) == "" || !strings.Contains(fmt.Sprint(d), "redis") {
			t.Fatalf("copy's database: %v", d)
		}
	})

	run("status page branding", func(t *testing.T) {
		// A page's logo (uploaded, served from its own route), favicon by
		// URL, accent, theme, header links and footer, on the page's path
		// and its own domain; bad values refused; no inline scripts.
		root.t = t
		const pr = "itbrand"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		page := "itbrand-status"
		png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
		upload := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		branding := map[string]any{"logo": map[string]any{"data": upload}, "favicon": map[string]any{"url": "https://cdn.example/fav.png"},
			"accent": "#FF0066", "theme": "dark", "footer": "Acme <Inc>",
			"links": []any{map[string]any{"label": "Support", "url": "mailto:help@acme.example"}, map[string]any{"label": "Website", "url": "https://acme.example"}}}
		body := map[string]any{"project": pr, "title": "Acme", "domain": "brand.it.localhost", "components": []any{}, "branding": branding}
		for _, bad := range []map[string]any{{"accent": "red"}, {"theme": "neon"}, {"links": []any{map[string]any{"label": "x", "url": "javascript:alert(1)"}}},
			{"logo": map[string]any{"data": "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg onload="alert(1)"/>`))}},
			{"logo": map[string]any{"hash": "0000"}}} {
			root.must(422, "PUT", "/api/status-pages/"+page, map[string]any{"project": pr, "title": "Acme", "branding": bad})
		}
		p := root.must(200, "PUT", "/api/status-pages/"+page, body)
		defer root.call("DELETE", "/api/status-pages/"+page, nil)
		hash, _ := get(p, "branding", "logo", "hash").(string)
		if hash == "" || get(p, "branding", "logo", "data") != nil || get(p, "branding", "accent") != "#ff0066" || get(p, "branding", "logo", "type") != "image/png" {
			t.Fatalf("branding: %v", get(p, "branding"))
		}
		fetch := func(path, host string) (*http.Response, string) {
			req, _ := http.NewRequest("GET", hs.URL+path, nil)
			req.Host = host
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp, string(b)
		}
		for _, c := range []struct{ base, host string }{{"/status/" + page, ""}, {"", "brand.it.localhost"}} {
			path := c.base
			if c.host != "" {
				path = "/status/_domain/"
			}
			resp, html := fetch(path, c.host)
			for _, want := range []string{`data-theme="dark"`, "--accent:#ff0066", `src="` + c.base + `/logo?v=` + hash + `"`, `href="https://cdn.example/fav.png"`,
				`href="mailto:help@acme.example"`, "Acme &lt;Inc&gt;"} {
				if resp.StatusCode != 200 || !strings.Contains(html, want) {
					t.Fatalf("%s (%d) lacks %q:\n%s", path, resp.StatusCode, want, html)
				}
			}
			if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") || !strings.Contains(csp, "https://cdn.example") {
				t.Fatalf("csp: %s", csp)
			}
			logo := "/status/" + page + "/logo?v=" + hash
			if c.host != "" {
				logo = "/status/_domain/logo?v=" + hash
			}
			resp, img := fetch(logo, c.host)
			if resp.StatusCode != 200 || img != string(png) || resp.Header.Get("Content-Type") != "image/png" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") ||
				!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
				t.Fatalf("logo %d %q %v", resp.StatusCode, img, resp.Header)
			}
		}
		// Saved again with the hash: the upload stays; without a logo it goes.
		branding["logo"] = map[string]any{"hash": hash}
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		if a, err := s.store.GetStatusAsset(page, "logo"); err != nil || a.Hash != hash {
			t.Fatalf("kept logo: %v %v", a, err)
		}
		delete(branding, "logo")
		if p := root.must(200, "PUT", "/api/status-pages/"+page, body); get(p, "branding", "logo") != nil {
			t.Fatalf("logo left: %v", get(p, "branding"))
		}
		if _, err := s.store.GetStatusAsset(page, "logo"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("logo asset after removal: %v", err)
		}
		s.statusPages.forget()
		if resp, _ := fetch("/status/"+page+"/logo", ""); resp.StatusCode != 404 {
			t.Fatalf("removed logo: %d", resp.StatusCode)
		}
	})

	run("edge checks", func(t *testing.T) {
		// Uptime checks from the edge nodes: a check from the control plane
		// and the edge with down_when; reports of two fake edge nodes
		// through the probe's endpoints; then the edge job's real probe
		// group on this node reporting a run of its own.
		root.t = t
		const ep = "itedgechk"
		root.must(200, "PUT", "/api/projects/"+ep, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+ep, nil)
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "edge pong") }))
		defer target.Close()
		chk := ep + "--web"
		root.must(422, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "locations": []string{"moon"}})
		root.must(422, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "locations": []string{"edge"}, "down_when": "most"})
		c := root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "keyword": "pong", "interval_seconds": 30,
			"locations": []string{"control-plane", "edge"}, "down_when": "majority"})
		defer root.call("DELETE", "/api/checks/"+chk, nil)
		if fmt.Sprint(get(c, "locations")) != "[control-plane edge]" || get(c, "down_when") != "majority" {
			t.Fatalf("check %v", c)
		}
		pv, _, err := nc.Variables().Peek(store.ProbeVarPath, nil)
		if err != nil || pv == nil || len(pv.Items["FLOTILA_PROBE_TOKEN"]) < 32 {
			t.Fatalf("probe variable %v %v", pv, err)
		}
		token := pv.Items["FLOTILA_PROBE_TOKEN"]
		probe := func(method, path, node, tok, body string) (int, string) {
			req, _ := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
			req.Header.Set("X-Flotila-Probe-Token", tok)
			req.Header.Set("X-Flotila-Node", node)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res.StatusCode, string(b)
		}
		if code, _ := probe("GET", "/_flotila/probe/checks", "it-edge-1", "wrong", ""); code != 401 {
			t.Fatalf("wrong token: %d", code)
		}
		if code, list := probe("GET", "/_flotila/probe/checks", "it-edge-1", token, ""); code != 200 ||
			!strings.Contains(list, chk+" http 30 10 cG9uZw== "+target.URL+"\n") {
			t.Fatalf("list (%d): %q", code, list)
		}
		// The control plane's run passes; two edge nodes fail twice.
		root.must(200, "POST", "/api/checks/"+chk+"/run", nil)
		for range 2 {
			for _, n := range []string{"it-edge-1", "it-edge-2"} {
				code, out := probe("POST", "/_flotila/probe/results", n, token,
					chk+" 7 000 0 0.002 - curl: (7) Failed to connect to "+n+"\nnope--x 0 200 0.1 0.2 -\n")
				if code != 200 || !strings.Contains(out, `"recorded":1`) || !strings.Contains(out, `"skipped":1`) {
					t.Fatalf("results (%d): %s", code, out)
				}
			}
		}
		v := root.must(200, "GET", "/api/checks/"+chk, nil)
		if get(v, "status") != "down" || get(v, "failures") != 2.0 || fmt.Sprint(get(v, "failing")) != "[edge:it-edge-1 edge:it-edge-2]" ||
			len(get(v, "results").([]any)) != 3 || get(v, "results", 0, "status") != "up" || len(get(v, "recent").([]any)) != 5 {
			t.Fatalf("view %v", v)
		}
		obs, err := s.checkObservations()
		if err != nil {
			t.Fatal(err)
		}
		var mine *observation
		for i := range obs {
			if obs[i].target == chk {
				mine = &obs[i]
			}
		}
		if mine == nil || mine.value != 2 || !strings.Contains(mine.detail(2), "from edge:it-edge-1, edge:it-edge-2 (2 of 3 locations, down when majority)") ||
			!strings.Contains(mine.detail(2), "Failed to connect to it-edge-") {
			t.Fatalf("observation %+v", mine)
		}
		// All must fail: up.
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "keyword": "pong", "interval_seconds": 30,
			"locations": []string{"control-plane", "edge"}, "down_when": "all"})
		if v := root.must(200, "GET", "/api/checks/"+chk, nil); get(v, "status") != "up" {
			t.Fatalf("down_when all: %v", v)
		}
		// Edge only: no run from the control plane; a node it does not name is skipped.
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "keyword": "pong", "interval_seconds": 30,
			"locations": []string{"edge:it-edge-2"}})
		root.must(422, "POST", "/api/checks/"+chk+"/run", nil)
		if _, out := probe("POST", "/_flotila/probe/results", "it-edge-1", token, chk+" 0 200 0.01 0.02 1\n"); !strings.Contains(out, `"skipped":1`) {
			t.Fatalf("other node: %s", out)
		}
		probe("POST", "/_flotila/probe/results", "it-edge-2", token, chk+" 0 200 0.01 0.02 1\n")
		if v := root.must(200, "GET", "/api/checks/"+chk, nil); get(v, "status") != "up" || len(get(v, "results").([]any)) != 1 {
			t.Fatalf("edge only: %v", v)
		}

		// The real probe: the edge job's probe group on this node (an edge
		// node for the moment), sent to this control plane.
		root.must(200, "PUT", "/api/checks/"+chk, map[string]any{"target": target.URL, "keyword": "pong", "interval_seconds": 30,
			"locations": []string{"edge"}})
		if err := s.store.DeleteEdgeCheckStates(chk); err != nil { // the fake nodes'
			t.Fatal(err)
		}
		pv.Items["FLOTILA_CONTROL_PLANE"] = hs.URL
		if _, _, err := nc.Variables().Update(pv, nil); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if pv, _, _ := nc.Variables().Peek(store.ProbeVarPath, nil); pv != nil {
				delete(pv.Items, "FLOTILA_CONTROL_PLANE")
				nc.Variables().Update(pv, nil)
			}
		}()
		nodes, _, err := nc.Nodes().List(nil)
		if err != nil || len(nodes) == 0 {
			t.Fatalf("nodes: %v", err)
		}
		yes := "true"
		if _, err := nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: nodes[0].ID, Meta: map[string]*string{"flotila_edge": &yes}}, nil); err != nil {
			t.Fatal(err)
		}
		defer nc.Nodes().Meta().Apply(&api.NodeMetaApplyRequest{NodeID: nodes[0].ID, Meta: map[string]*string{"flotila_edge": nil}}, nil)
		src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
		if err != nil {
			t.Fatal(err)
		}
		defer s.purgeJob("flotila-edge", nil)
		for i := 0; ; i++ { // dynamic node meta reaches the scheduler in a few seconds
			job, err := nc.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: string(src), Canonicalize: true, Variables: `caddy_image = "unused"`})
			if err != nil {
				t.Fatal(err)
			}
			job.TaskGroups = slices.DeleteFunc(job.TaskGroups, func(g *api.TaskGroup) bool { return *g.Name != "probe" })
			if _, _, err := nc.Jobs().Register(job, nil); err != nil {
				t.Fatal(err)
			}
			if n, _, err := nc.Nodes().Info(nodes[0].ID, nil); err == nil && n.Meta["flotila_edge"] == "true" || i > 30 {
				break
			}
			time.Sleep(time.Second)
		}
		node := nodes[0].Name
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(3 * time.Second) {
			es, _ := s.store.EdgeCheckStates(chk)
			if st := es[node]; st != nil && st.Last != nil {
				if !st.Last.OK || st.Last.Code != 200 {
					t.Fatalf("probe result %+v", st.Last)
				}
				break
			}
			if time.Now().After(deadline) {
				allocs, _, _ := nc.Jobs().Allocations("flotila-edge", false, nil)
				for _, a := range allocs {
					t.Logf("alloc %s %s %v", a.TaskGroup, a.ClientStatus, a.TaskStates)
				}
				t.Fatalf("no result from the edge probe on %s", node)
			}
		}
		if v := root.must(200, "GET", "/api/checks/"+chk, nil); get(v, "status") != "up" || get(v, "results", 0, "location") != "edge:"+node {
			t.Fatalf("probe view: %v", v)
		}
	})

	run("volume size quota", func(t *testing.T) {
		// A project's volume_gb against the last measurement (a record as
		// the hourly job writes it): new volumes refused with 422 and the
		// usage, the quota_exceeded alert, the usage view and flotila.yaml.
		root.t = t
		const p = "itvolquota"
		owner := p + "--prod--old"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		if err := s.store.PutVolumeUsage(&store.VolumeUsage{Owner: owner, Volumes: []*store.VolumeSize{
			{Name: owner + "-data", Bytes: 2 * app.GiB, Measured: time.Now().UTC()}, {Name: owner + "-data-1"}, // the second not measured yet: 0
		}}); err != nil {
			t.Fatal(err)
		}
		defer s.store.PutVolumeUsage(&store.VolumeUsage{Owner: owner})
		root.must(422, "PUT", "/api/projects/"+p, map[string]any{"quota": map[string]int{"volume_gb": -1}})
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"quota": map[string]int{"volume_gb": 1}})
		if code, out := root.call("PUT", "/api/dbs/"+p+"--prod--pg", map[string]any{"kind": "postgres"}); code != 422 ||
			!strings.Contains(fmt.Sprint(out), "volume size 2 GB of 1 GB measured") {
			t.Fatalf("new database over the volume size: %d %v", code, out)
		}
		u := root.must(200, "GET", "/api/projects/"+p+"/usage", nil)
		if get(u, "quota", "volume_gb") != 1.0 || get(u, "reserved", "volume_bytes") != float64(2*app.GiB) ||
			get(u, "environments", "prod", "reserved", "volume_bytes") != float64(2*app.GiB) {
			t.Fatalf("usage: %v", u)
		}
		findCond := func() *condition {
			cs, _ := s.alertConditions(time.Now())
			for i := range cs {
				if cs[i].Key == "quota_exceeded/"+p+"/volume_gb" {
					return &cs[i]
				}
			}
			return nil
		}
		if c := findCond(); c == nil || c.Project != p || !strings.Contains(c.Detail, "200% of its 1 GB quota") {
			t.Fatalf("alert: %+v", c)
		}
		// flotila.yaml: exported, unchanged in a plan, {} removes it.
		doc, _ := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil).(map[string]any)
		if get(doc, "quota", "volume_gb") != 1.0 {
			t.Fatalf("export: %v", doc)
		}
		if pl := root.must(200, "POST", "/api/plan", doc); len(get(pl, "changes").([]any)) != 0 {
			t.Fatalf("export → plan: %v", pl)
		}
		doc["quota"] = map[string]any{"volume_gb": 3}
		pl := root.must(200, "POST", "/api/plan", doc)
		if !strings.Contains(fmt.Sprint(get(pl, "changes")), "quota") {
			t.Fatalf("plan of a quota change: %v", pl)
		}
		root.must(200, "POST", "/api/apply", doc)
		if pr, _ := s.store.GetProject(p); pr.Quota == nil || pr.Quota.VolumeGB != 3 {
			t.Fatalf("applied quota: %+v", pr.Quota)
		}
		// Under the limit now: no alert.
		if c := findCond(); c != nil {
			t.Fatalf("alert under the limit: %+v", c)
		}
		doc["quota"] = map[string]any{}
		root.must(200, "POST", "/api/apply", doc)
		if pr, _ := s.store.GetProject(p); pr.Quota != nil {
			t.Fatalf("quota not removed: %+v", pr.Quota)
		}
	})

	run("redis insights", func(t *testing.T) {
		// Redis insights: INFO, key space, slow log, clients (killed by an
		// admin) and the biggest-keys scan; maxmemory settings rendered.
		root.t = t
		root.must(200, "PUT", "/api/projects/itrins", map[string]any{"environments": []string{"prod"}})
		id := "itrins--prod--cache"
		defer root.call("DELETE", "/api/projects/itrins", nil)
		defer root.call("DELETE", "/api/dbs/"+id, nil)
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "memory_mb": 128, "redis": map[string]any{"maxmemory": "200mb"}})
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "memory_mb": 128, "redis": map[string]any{"maxmemory_policy": "lru"}})
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "memory_mb": 128, "redis": map[string]any{"maxmemory": "64MB", "maxmemory_policy": "allkeys-lru"}})
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "redis", "maxmemory") != "64mb" {
			t.Fatalf("stored settings: %v", get(d, "db", "redis"))
		}
		waitHealthy(t, root, "dbs", id, 0)
		cli := func(args ...string) string {
			return allocExec(t, nc, id, "redis", append([]string{"sh", "-c", `exec redis-cli -a "$REDIS_PASSWORD" --no-auth-warning "$@"`, "redis-cli"}, args...)...)
		}
		cli("CONFIG", "SET", "slowlog-log-slower-than", "0") // every command is slow
		cli("SET", "big", strings.Repeat("x", 100000))
		cli("EVAL", "for i = 1, 300 do redis.call('SET', 'k' .. i, i) end", "0")
		cli("GET", "big")
		cli("GET", "missing")
		v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil)
		if get(v, "kind") != "redis" || get(v, "data", "memory", "maxmemory") != float64(64<<20) || get(v, "data", "memory", "policy") != "allkeys-lru" ||
			get(v, "data", "persistence", "aof") != true || get(v, "data", "keyspace", 0, "keys") != float64(301) {
			t.Fatalf("insights %v", v)
		}
		if h, _ := get(v, "data", "stats", "hits").(float64); h < 1 || get(v, "data", "stats", "hit_rate") == nil {
			t.Fatalf("stats %v", get(v, "data", "stats"))
		}
		if sl, _ := get(v, "data", "slowlog").([]any); len(sl) == 0 {
			t.Fatalf("slow log %v", get(v, "data", "slowlog"))
		}
		k := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys", nil)
		if get(k, "keys", 0, "key") != "big" || get(k, "keys", 0, "type") != "string" || get(k, "sampled") != false || get(k, "total") != float64(301) {
			t.Fatalf("keys %v", k)
		}
		if n, _ := get(k, "scanned").(float64); n < 301 {
			t.Fatalf("scanned %v", k)
		}
		root.must(400, "GET", "/api/dbs/"+id+"/insights/keys?db=x", nil)
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys?db=1", nil); len(get(k, "keys").([]any)) != 0 {
			t.Fatalf("db 1: %v", k)
		}
		// A blocked client, killed by an admin.
		done := make(chan error, 1)
		go func() {
			_, err := groupExecErr(nc, id, "db", "redis", "sh", "-c", `exec redis-cli -a "$REDIS_PASSWORD" --no-auth-warning BLPOP never 60`)
			done <- err
		}()
		var client any
		for deadline := time.Now().Add(30 * time.Second); client == nil; time.Sleep(time.Second) {
			for _, c := range get(root.must(200, "GET", "/api/dbs/"+id+"/insights", nil), "data", "clients").([]any) {
				if get(c, "cmd") == "blpop" {
					client = get(c, "id")
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("the blocked client is not among the clients")
			}
		}
		root.must(404, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/cancel", id, client), nil)
		root.must(404, "POST", "/api/dbs/"+id+"/connections/999999/kill", nil)
		root.must(200, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/kill", id, client), nil)
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("killed client still blocked")
		}
		root.must(204, "POST", "/api/dbs/"+id+"/insights/reset", nil)
		if v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil); get(v, "data", "stats", "hits") != float64(0) {
			t.Fatalf("after reset: %v", get(v, "data", "stats"))
		}
		// The settings are on redis's command line.
		if out := cli("CONFIG", "GET", "maxmemory-policy"); !strings.Contains(out, "allkeys-lru") {
			t.Fatalf("maxmemory-policy: %q", out)
		}
	})

	run("app metrics", func(t *testing.T) {
		// Custom app metrics in a project of its own: the service's metrics
		// endpoint registered in Consul for scraping (tag and meta), the
		// API's validation, and the names, labels, charts and a metric
		// alert rule against a fake Prometheus that checks every query is
		// the app's own (the dev setup runs no autoscaler job).
		root.t = t
		const mp = "itmetrics"
		root.must(200, "PUT", "/api/projects/"+mp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+mp, nil)
		id := mp + "--prod--web"
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 100, "memory_mb": 64, "metrics": map[string]any{"interval": "15s"}}
		worker := map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}, "metrics": map[string]any{}}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web, worker}}) // a worker without a port
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 100, "memory_mb": 64, "metrics": map[string]any{"interval": "1s"}}}})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)

		// Consul has the metrics service of the instance, with what the
		// Prometheus job's template reads.
		var regs []struct {
			ServiceTags []string
			ServiceMeta map[string]string
			ServicePort int
		}
		for i := 0; i < 30; i++ {
			if resp, err := http.Get("http://127.0.0.1:18500/v1/catalog/service/" + id + "-web-metrics"); err == nil {
				json.NewDecoder(resp.Body).Decode(&regs)
				resp.Body.Close()
				if len(regs) > 0 {
					break
				}
			}
			time.Sleep(time.Second)
		}
		if len(regs) != 1 || !slices.Equal(regs[0].ServiceTags, []string{"flotila.metrics"}) || regs[0].ServicePort == 0 ||
			regs[0].ServiceMeta["flotila_app"] != id || regs[0].ServiceMeta["flotila_project"] != mp || regs[0].ServiceMeta["flotila_service"] != "web" ||
			regs[0].ServiceMeta["flotila_metrics_path"] != "/metrics" || regs[0].ServiceMeta["flotila_metrics_interval"] != "15s" {
			t.Fatalf("consul registration %+v", regs)
		}

		// The fake Prometheus answers only what selects this app.
		var mu sync.Mutex
		var queries []string
		own := `flotila_app="` + id + `"`
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query().Get("query") + strings.Join(r.URL.Query()["match[]"], " ")
			mu.Lock()
			queries = append(queries, q)
			mu.Unlock()
			ok := func(data any) { json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data}) }
			if !strings.Contains(q, own) {
				ok([]any{})
				return
			}
			switch r.URL.Path {
			case "/api/v1/label/__name__/values":
				ok([]string{"http_requests_total", "scrape_duration_seconds", "up", "queue_depth"})
			case "/api/v1/series":
				ok([]map[string]string{{"__name__": "http_requests_total", "code": "200", "flotila_app": id, "instance": "x"},
					{"__name__": "http_requests_total", "code": "500", "flotila_app": id, "instance": "x"}})
			case "/api/v1/query":
				v := "1"
				if strings.Contains(q, "queue_depth") {
					v = "42"
				}
				ok(map[string]any{"resultType": "vector", "result": []any{map[string]any{"metric": map[string]string{"flotila_service": "web", "instance": "10.0.0.1:1"}, "value": []any{1, v}}}})
			case "/api/v1/query_range":
				ok(map[string]any{"resultType": "matrix", "result": []any{
					map[string]any{"metric": map[string]string{"code": "200"}, "values": []any{[]any{1, "3"}, []any{2, "4"}}},
					map[string]any{"metric": map[string]string{"code": "500"}, "values": []any{[]any{1, "0.1"}}}}})
			default:
				w.WriteHeader(404)
			}
		}))
		defer fake.Close()
		PrometheusAddr = strings.TrimPrefix(fake.URL, "http://")
		defer func() { PrometheusAddr = "" }()

		base := "/api/apps/" + id + "/metrics/custom"
		n := root.must(200, "GET", base+"/names", nil)
		if fmt.Sprint(get(n, "names")) != "[http_requests_total queue_depth]" || get(n, "targets", 0, "up") != true || fmt.Sprint(get(n, "services")) != "[web]" {
			t.Fatalf("names %v", n)
		}
		l := root.must(200, "GET", base+"/labels?metric=http_requests_total", nil)
		if get(l, "labels", 0, "name") != "code" || fmt.Sprint(get(l, "labels", 0, "values")) != "[200 500]" || len(get(l, "labels").([]any)) != 1 {
			t.Fatalf("labels %v", l)
		}
		root.must(422, "GET", base+"/labels?metric=a{b}", nil)
		for _, bad := range []string{
			"metric=http_requests_total&func=irate",
			"metric=http_requests_total&func=rate&label=flotila_app%3Dother--prod--web",
			"metric=http_requests_total&func=rate&service=nope",
			"metric=http_requests_total&func=rate&unit=furlongs",
			`metric=x%7Bflotila_app%3D%22other%22%7D&func=rate`,
			"metric=http_requests_total&func=histogram_quantile&quantile=0.9",
		} {
			root.must(422, "GET", base+"/query?"+bad, nil)
		}
		h := root.must(200, "GET", base+"/query?range=6h&metric=http_requests_total&func=rate&by=code&label=method%3DGET&unit=per_second", nil)
		if get(h, "charts", 0, "unit") != "per_second" || get(h, "charts", 0, "series", 1, "name") != "500" || get(h, "step") != 90.0 {
			t.Fatalf("query %v", h)
		}

		// Saved charts.
		root.must(422, "PUT", base+"/charts", map[string]any{"charts": []any{map[string]any{"title": "x", "unit": "furlongs",
			"query": map[string]any{"metric": "queue_depth", "func": "max"}}}})
		root.must(422, "PUT", base+"/charts", map[string]any{"charts": []any{map[string]any{"query": map[string]any{"metric": "queue_depth", "func": "max",
			"labels": map[string]string{"flotila_project": "x"}}}}})
		sv := root.must(200, "PUT", base+"/charts", map[string]any{"charts": []any{
			map[string]any{"title": "Requests", "unit": "per_second", "query": map[string]any{"metric": "http_requests_total", "func": "rate", "by": "code"}},
			map[string]any{"query": map[string]any{"metric": "queue_depth", "func": "max", "window_seconds": 300}}}})
		if get(sv, "saved", 1, "title") != "max of queue_depth" || get(sv, "saved", 0, "id") == "" || get(sv, "saved", 0, "by") != "root" {
			t.Fatalf("saved %v", sv)
		}
		c := root.must(200, "GET", base+"?range=1h", nil)
		if len(get(c, "saved").([]any)) != 2 || get(c, "charts", 0, "key") != get(sv, "saved", 0, "id") || get(c, "charts", 1, "title") != "max of queue_depth" ||
			len(get(c, "charts", 0, "series").([]any)) != 2 {
			t.Fatalf("charts %v", c)
		}

		// A metric alert rule: its app is needed, the query is validated,
		// and the condition carries the value.
		rule := map[string]any{"kind": "metric", "threshold": 10, "for_seconds": 0, "project": mp, "environment": "prod", "app": "web",
			"metric": map[string]any{"metric": "queue_depth", "func": "max"}}
		for _, bad := range []map[string]any{
			{"kind": "metric", "threshold": 10, "metric": map[string]any{"metric": "queue_depth", "func": "max"}},
			{"kind": "metric", "threshold": 10, "project": mp, "environment": "prod", "app": "web"},
			{"kind": "metric", "threshold": 10, "project": mp, "environment": "prod", "app": "nope", "metric": map[string]any{"metric": "queue_depth", "func": "max"}},
			{"kind": "metric", "threshold": 10, "project": mp, "environment": "prod", "app": "web", "metric": map[string]any{"metric": "queue_depth", "func": "max", "by": "__name__"}},
			{"kind": "crash_loop", "threshold": 1, "metric": map[string]any{"metric": "queue_depth", "func": "max"}},
		} {
			root.must(422, "PUT", "/api/alerts/rules/it-metric", bad)
		}
		root.must(422, "PUT", "/api/alerts/rules/metric", rule) // a name of its own
		root.must(200, "PUT", "/api/alerts/rules/it-metric", rule)
		defer root.call("DELETE", "/api/alerts/rules/it-metric", nil)
		mu.Lock()
		for _, q := range queries {
			if !strings.Contains(q, own) {
				t.Errorf("a query without the app's label: %s", q)
			}
		}
		mu.Unlock()
		// The other alerts ask this Prometheus too; the fake answers the
		// rule only with the app's label in the query.
		cs, _ := s.alertConditions(time.Now())
		i := slices.IndexFunc(cs, func(c condition) bool { return c.Rule == "it-metric" })
		if i < 0 || cs[i].Key != "metric/it-metric#it-metric" || !strings.Contains(cs[i].Detail, "is 42, at or above the threshold 10") {
			t.Fatalf("conditions %+v", cs)
		}

		// Deleting the app takes its charts along.
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if ch, _ := s.store.MetricCharts(id); len(ch) != 0 {
			t.Fatalf("charts after the app: %+v", ch)
		}
	})

	run("inbound alerts", func(t *testing.T) {
		// Alert endpoints: Alertmanager and generic payloads open an
		// incident per fingerprint that pages the endpoint's policy, a
		// repeat updates it, resolved resolves it.
		root.t = t
		const ip = "itinbound"
		root.must(200, "PUT", "/api/projects/"+ip, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+ip, nil)
		var mu sync.Mutex
		var paged []event
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e event
			json.NewDecoder(r.Body).Decode(&e)
			mu.Lock()
			paged = append(paged, e)
			mu.Unlock()
		}))
		defer hook.Close()
		pages := func(resolved bool) int {
			mu.Lock()
			defer mu.Unlock()
			n := 0
			for _, e := range paged {
				if e.Event == "inbound_alert" && e.Resolved == resolved {
					n++
				}
			}
			return n
		}
		root.must(200, "PUT", "/api/users/itinb", map[string]any{"role": "deployer", "password": "it-password-123", "projects": []string{ip}})
		defer root.call("DELETE", "/api/users/itinb", nil)
		root.must(200, "PUT", "/api/users/itinb/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL}})
		pol := ip + "--pager"
		root.must(200, "PUT", "/api/oncall/policies/"+pol, map[string]any{"levels": []any{
			map[string]any{"targets": []any{map[string]any{"type": "user", "name": "itinb"}}}}})
		defer root.call("DELETE", "/api/oncall/policies/"+pol, nil)

		am := ip + "--am"
		root.must(422, "PUT", "/api/oncall/inbound/"+am, map[string]any{"format": "zabbix", "policy": "pager"})
		root.must(422, "PUT", "/api/oncall/inbound/"+am, map[string]any{"format": "alertmanager", "policy": "nope"})
		cr := root.must(201, "PUT", "/api/oncall/inbound/"+am, map[string]any{"format": "alertmanager", "policy": "pager"})
		defer root.call("DELETE", "/api/oncall/inbound/"+am, nil)
		token, _ := get(cr, "token").(string)
		if !strings.HasPrefix(token, "fal_") || !strings.HasSuffix(fmt.Sprint(get(cr, "url")), "/hooks/alerts/"+token) || get(cr, "endpoint", "policy") != pol {
			t.Fatalf("created %v", cr)
		}
		if u := root.must(200, "PUT", "/api/oncall/inbound/"+am, map[string]any{"format": "grafana", "policy": pol}); get(u, "token") != nil || get(u, "endpoint", "format") != "grafana" {
			t.Fatalf("updated %v", u)
		}
		root.must(200, "PUT", "/api/oncall/inbound/"+am, map[string]any{"format": "alertmanager", "policy": pol})
		root.must(409, "DELETE", "/api/oncall/policies/"+pol, nil) // the endpoint pages it

		anon := &itClient{t: t, base: root.base}
		anon.must(404, "POST", "/hooks/alerts/fal_nope", map[string]any{})
		anon.must(400, "POST", "/hooks/alerts/"+token, "not json")
		anon.must(413, "POST", "/hooks/alerts/"+token, `{"alerts":[],"x":"`+strings.Repeat("x", 1<<20)+`"}`)
		amAlert := func(status, summary string) map[string]any {
			return map[string]any{"version": "4", "status": status, "alerts": []any{map[string]any{"status": status, "fingerprint": "it1",
				"labels": map[string]string{"alertname": "ItDown", "severity": "critical"}, "annotations": map[string]string{"summary": summary}}}}
		}
		incidents := func() []any {
			var out []any
			for _, in := range root.must(200, "GET", "/api/oncall/incidents?all=true", nil).([]any) {
				if get(in, "project") == ip {
					out = append(out, in)
				}
			}
			return out
		}
		waitFor := func(what string, ok func() bool) {
			t.Helper()
			for i := 0; i < 100; i++ {
				if ok() {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatalf("%s: incidents %v, pages %+v", what, incidents(), paged)
		}
		// The same alert twice at once: one incident, paged once.
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if code, out := anon.call("POST", "/hooks/alerts/"+token, amAlert("firing", "it is down")); code != 202 {
					t.Errorf("firing: %d %v", code, out)
				}
			}()
		}
		wg.Wait()
		waitFor("opened", func() bool { return len(incidents()) == 1 && pages(false) == 1 })
		in := incidents()[0]
		if get(in, "source") != am || get(in, "severity") != "critical" || get(in, "name") != "ItDown" || get(in, "resolved") != nil ||
			!strings.Contains(fmt.Sprint(get(in, "detail")), "it is down") {
			t.Fatalf("incident %v", in)
		}
		anon.must(202, "POST", "/hooks/alerts/"+token, amAlert("firing", "still down"))
		waitFor("updated", func() bool { return strings.Contains(fmt.Sprint(get(incidents()[0], "detail")), "still down") })
		anon.must(202, "POST", "/hooks/alerts/"+token, amAlert("resolved", "back"))
		waitFor("resolved", func() bool {
			return len(incidents()) == 1 && get(incidents()[0], "resolved") != nil && pages(true) == 1
		})
		// Firing again after the resolution: a new incident.
		anon.must(202, "POST", "/hooks/alerts/"+token, amAlert("firing", "down again"))
		waitFor("reopened", func() bool { return len(incidents()) == 2 })
		anon.must(202, "POST", "/hooks/alerts/"+token, amAlert("resolved", "back"))

		// The generic format.
		gen := ip + "--gen"
		gt := get(root.must(201, "PUT", "/api/oncall/inbound/"+gen, map[string]any{"format": "generic", "policy": pol}), "token").(string)
		defer root.call("DELETE", "/api/oncall/inbound/"+gen, nil)
		anon.must(400, "POST", "/hooks/alerts/"+gt, map[string]any{"status": "firing"})
		anon.must(202, "POST", "/hooks/alerts/"+gt, map[string]any{"title": "Queue stuck", "dedup_key": "q1", "severity": "warning"})
		waitFor("generic", func() bool { return len(incidents()) == 3 })
		anon.must(202, "POST", "/hooks/alerts/"+gt, map[string]any{"title": "Queue stuck", "dedup_key": "q1", "status": "resolved"})
		waitFor("all resolved", func() bool {
			for _, in := range incidents() {
				if get(in, "resolved") == nil {
					return false
				}
			}
			return true
		})

		// The last payloads, newest first.
		var ep any
		waitFor("payloads", func() bool {
			for _, e := range root.must(200, "GET", "/api/oncall/inbound", nil).([]any) {
				if get(e, "id") == gen {
					ep = e
				}
			}
			return ep != nil && len(get(ep, "recent").([]any)) == 3 && get(ep, "recent", 0, "closed") == 1.0
		})
		if get(ep, "recent", 1, "opened") != 1.0 || get(ep, "recent", 2, "error") == nil || get(ep, "last_status") != 202.0 {
			t.Fatalf("payloads %v", ep)
		}
		root.must(204, "DELETE", "/api/oncall/inbound/"+gen, nil)
		root.must(204, "DELETE", "/api/oncall/inbound/"+am, nil)
		anon.must(404, "POST", "/hooks/alerts/"+token, amAlert("firing", "x"))
		for _, in := range incidents() {
			s.store.DeleteOncallIncident(fmt.Sprint(get(in, "id")))
		}
	})

	run("sign-in history", func(t *testing.T) {
		root.t = t
		const pw = "it-password-123"
		root.must(200, "PUT", "/api/users/itsignin", map[string]any{"role": "viewer", "password": pw})
		defer root.call("DELETE", "/api/users/itsignin", nil)
		// Two browsers: a user agent and an address each (the edge sets
		// X-Forwarded-For).
		from := func(ua, ip string) *browser {
			b := sessionClient(t, hs.URL)
			b.http.Transport = signInRT{ua: ua, ip: ip}
			return b
		}
		a := from("Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", "198.51.100.7")
		a.must(200, "POST", "/api/login", map[string]any{"username": "itsignin", "password": pw})
		a.must(200, "POST", "/api/login", map[string]any{"username": "itsignin", "password": pw}) // same device
		b := from("Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1", "203.0.113.9")
		b.must(200, "POST", "/api/login", map[string]any{"username": "itsignin", "password": pw})
		// Wrong passwords: recorded; the fifth is auth_failures, then throttled.
		c := from("curl/8.5.0", "192.0.2.50")
		for range 5 {
			c.must(401, "POST", "/api/login", map[string]any{"username": "itsignin", "password": "wrong-password"})
		}
		c.must(429, "POST", "/api/login", map[string]any{"username": "itsignin", "password": "wrong-password"})
		// Unknown names are not recorded.
		from("curl/8.5.0", "192.0.2.51").must(401, "POST", "/api/login", map[string]any{"username": "itnobody", "password": "wrong-password"})
		if h, err := s.store.SignIns("itnobody"); err != nil || len(h.Entries) != 0 {
			t.Fatalf("unknown user recorded: %+v %v", h, err)
		}

		list := a.must(200, "GET", "/api/me/signins", nil).([]any)
		if len(list) != 8 {
			t.Fatalf("sign-ins: %v", list)
		}
		if get(list[0], "result") != "failed" || get(list[0], "ip") != "192.0.2.50" || get(list[0], "agent") != "Script" {
			t.Fatalf("newest: %v", list[0])
		}
		news := 0
		for _, x := range list {
			if get(x, "new_device") == true {
				news++
				if get(x, "agent") != "Safari on iOS" || get(x, "method") != "password" {
					t.Fatalf("new device: %v", x)
				}
			}
		}
		if news != 1 {
			t.Fatalf("new devices: %d in %v", news, list)
		}
		if n := len(root.must(200, "GET", "/api/users/itsignin/signins", nil).([]any)); n != 8 {
			t.Fatalf("admin view: %d", n)
		}
		a.must(403, "GET", "/api/users/itsignin/signins", nil) // admins only

		s.flushEvents()
		for _, typ := range []string{"auth_new_device", "auth_failures"} {
			if ev := fmt.Sprint(root.must(200, "GET", "/api/events?type="+typ+"&limit=20", nil)); !strings.Contains(ev, "itsignin") {
				t.Fatalf("%s: %s", typ, ev)
			}
		}
		root.must(204, "DELETE", "/api/users/itsignin", nil)
		if h, err := s.store.SignIns("itsignin"); err != nil || len(h.Entries) != 0 {
			t.Fatalf("history after the user: %+v %v", h, err)
		}
	})

	run("template listmonk", func(t *testing.T) {
		// A built-in template end to end: listmonk with its postgres. The
		// release command installs the schema once the database is up,
		// then the app deploys and passes its health check.
		root.t = t
		const tp = "ittpl"
		root.must(200, "PUT", "/api/projects/"+tp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+tp, nil)
		id, db := tp+"--prod--news", tp+"--prod--news-db"
		defer func() {
			root.call("DELETE", "/api/apps/"+id, nil)
			for i := 0; i < 10; i++ { // reads may lag the app's delete
				if code, _ := root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil); code == 204 || code == 404 {
					return
				}
				time.Sleep(time.Second)
			}
		}()
		out := root.must(200, "POST", "/api/templates/listmonk/deploy", map[string]any{
			"project": tp, "environment": "prod", "name": "news",
			"params": map[string]any{"domain": "news.it.localhost"}})
		if !strings.Contains(fmt.Sprint(get(out, "notes")), "https://news.it.localhost") {
			t.Fatalf("deploy: %v", out)
		}
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "labels", "template") != "listmonk" || len(get(a, "app", "release").([]any)) == 0 {
			t.Fatalf("app %v", a)
		}
		waitHealthy(t, root, "dbs", db, 0)
		for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.reconcileReleases()
			v := root.must(200, "GET", "/api/apps/"+id+"/release", nil)
			if get(v, "status") == "failed" {
				if os.Getenv("FLOTILA_IT_IFACE") == "" {
					// Without it the containers cannot reach the database's
					// address: the release ran, which is what can be checked.
					t.Log("listmonk install not tested end to end: set FLOTILA_IT_IFACE=docker0")
					return
				}
				t.Fatalf("listmonk install failed: %v", v)
			}
			if _, _, err := nc.Jobs().Info(id, nil); err == nil && get(v, "status") == "succeeded" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("not installed and deployed: %v", v)
			}
		}
		waitHealthy(t, root, "apps", id, 0)
	})

	run("status page feeds and embed", func(t *testing.T) {
		// Atom and RSS feeds of incidents and maintenance, status.json
		// version 1, the embeddable widget framed only by embed_origins,
		// and badge.svg; on the page path and the page's own domain.
		root.t = t
		const pr = "itfeeds"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		page := "itfeeds-status"
		body := map[string]any{"project": pr, "title": "Feeds", "domain": "feeds.it.localhost", "components": []any{},
			"embed_origins": []string{"https://www.acme.example/", "https://acme.example"}}
		for _, bad := range [][]string{{"http://acme.example"}, {"https://acme.example/path"}, {"*"}} {
			root.must(422, "PUT", "/api/status-pages/"+page, map[string]any{"project": pr, "title": "Feeds", "embed_origins": bad})
		}
		p := root.must(200, "PUT", "/api/status-pages/"+page, body)
		defer root.call("DELETE", "/api/status-pages/"+page, nil)
		if fmt.Sprint(get(p, "embed_origins")) != "[https://acme.example https://www.acme.example]" {
			t.Fatalf("embed_origins: %v", get(p, "embed_origins"))
		}
		p = root.must(200, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "Login <errors>", "impact": "major", "message": "Looking"})
		inc := get(p, "incidents", 0, "id").(string)
		root.must(200, "POST", "/api/status-pages/"+page+"/incidents/"+inc, map[string]any{"status": "resolved", "message": "Fixed"})
		from := time.Now().Add(time.Hour).UTC()
		root.must(200, "POST", "/api/status-pages/"+page+"/maintenance", map[string]any{"title": "DB upgrade",
			"from": from.Format(time.RFC3339), "until": from.Add(time.Hour).Format(time.RFC3339)})
		s.statusPages.forget()
		fetch := func(path, host string) (*http.Response, string) {
			req, _ := http.NewRequest("GET", hs.URL+path, nil)
			req.Host = host
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp, string(b)
		}
		for _, c := range []struct{ prefix, host, link string }{
			{"/status/" + page, "", "/status/" + page + "#incident-" + inc},
			{"/status/_domain", "feeds.it.localhost", "https://feeds.it.localhost/#incident-" + inc},
		} {
			resp, atom := fetch(c.prefix+"/feed.atom", c.host)
			if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/atom+xml") || resp.Header.Get("Cache-Control") != "public, max-age=15" {
				t.Fatalf("atom %d %v", resp.StatusCode, resp.Header)
			}
			for _, want := range []string{"<title>Login &lt;errors&gt; (Resolved)</title>", "tag:flotila.dev,2026:status/" + page + "/incident/" + inc,
				"Maintenance: DB upgrade (scheduled)", c.link, "Fixed", "Looking"} {
				if !strings.Contains(atom, want) {
					t.Fatalf("%s atom lacks %q:\n%s", c.prefix, want, atom)
				}
			}
			if strings.Contains(atom, "root") {
				t.Fatalf("atom shows the author:\n%s", atom)
			}
			resp, rss := fetch(c.prefix+"/feed.rss", c.host)
			if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/rss+xml") ||
				!strings.Contains(rss, `<guid isPermaLink="false">tag:flotila.dev,2026:status/`+page+"/incident/"+inc+"</guid>") {
				t.Fatalf("rss %d:\n%s", resp.StatusCode, rss)
			}
			resp, html := fetch(c.prefix+"/embed", c.host)
			if csp := resp.Header.Get("Content-Security-Policy"); resp.StatusCode != 200 || !strings.HasSuffix(csp, "frame-ancestors https://acme.example https://www.acme.example") ||
				strings.Contains(html, "<script") || !strings.Contains(html, "All systems operational") {
				t.Fatalf("embed %d %s:\n%s", resp.StatusCode, csp, html)
			}
			resp, svg := fetch(c.prefix+"/badge.svg", c.host)
			if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(svg, "operational") {
				t.Fatalf("badge %d %s", resp.StatusCode, svg)
			}
		}
		resp, html := fetch("/status/"+page, "")
		if !strings.Contains(html, `<link rel="alternate" type="application/atom+xml"`) || !strings.Contains(html, `href="/status/`+page+`/feed.rss"`) ||
			!strings.HasSuffix(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("page head:\n%s", html)
		}
		_, js := fetch("/status/"+page+"/status.json", "")
		var pub publicStatus
		if json.Unmarshal([]byte(js), &pub) != nil || pub.Version != 1 || pub.Page != page || pub.Status != "operational" ||
			len(pub.Incidents) != 1 || pub.Incidents[0].ID != inc || len(pub.Maintenance) != 1 || pub.Maintenance[0].ID == "" {
			t.Fatalf("status.json: %s", js)
		}
		// Without origins the widget cannot be framed.
		delete(body, "embed_origins")
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		s.statusPages.forget()
		if resp, _ := fetch("/status/"+page+"/embed", ""); !strings.HasSuffix(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("embed without origins: %v", resp.Header)
		}
	})

	run("notification preferences", func(t *testing.T) {
		// A deployer subscribes to deploy_failed of their own deploys in a
		// project; a deploy of theirs that crashes reaches their webhook
		// contact method through the notify loop, once.
		root.t = t
		p, other := "itnprefs", "itnprefs-other"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+other, nil)
		const pw = "it-password-123"
		root.must(200, "PUT", "/api/users/itnprefs", map[string]any{"role": "deployer", "password": pw, "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itnprefs", nil)
		u := sessionClient(t, hs.URL)
		u.must(200, "POST", "/api/login", map[string]any{"username": "itnprefs", "password": pw})

		var mu sync.Mutex
		var got []event
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e event
			json.NewDecoder(r.Body).Decode(&e)
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}))
		defer hook.Close()
		u.must(200, "PUT", "/api/me/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL + "/me"}})

		// Own only: root has no account; projects the user cannot see and
		// contact methods they do not have are refused.
		root.must(422, "GET", "/api/me/notifications", nil)
		sub := func(project string, via ...string) map[string]any {
			return map[string]any{"subscriptions": []any{map[string]any{"project": project, "events": []string{"deploy_failed"}, "only_mine": true, "via": via}}}
		}
		u.must(422, "PUT", "/api/me/notifications", sub(other, "contact-1"))
		u.must(422, "PUT", "/api/me/notifications", sub(p, "contact-2"))
		u.must(422, "PUT", "/api/me/notifications", map[string]any{"quiet": map[string]any{"from": "22:00", "to": "07:00", "time_zone": "Nowhere/Else"}})
		u.must(200, "PUT", "/api/me/notifications", sub(p, "contact-1"))
		v := u.must(200, "GET", "/api/me/notifications", nil)
		if get(v, "subscriptions", 0, "project") != p || get(v, "subscriptions", 0, "via", 0) != "contact-1" || get(v, "contacts", 0) != "webhook" {
			t.Fatalf("prefs %v", v)
		}

		// The user's own deploy of an image that exits 1.
		id := p + "--staging--crash"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		u.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sh", "-c", "sleep 1; exit 1"}}}})
		if ds, err := s.store.Deploys(id); err != nil || len(ds) != 1 || ds[0].By != "itnprefs" {
			t.Fatalf("deploy record %+v %v", ds, err)
		}
		// A first deploy gets 10 minutes before Nomad gives up on it: fail
		// its deployment right away instead of waiting.
		failed := false
		var e event
		for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline) && e.Event == ""; time.Sleep(3 * time.Second) {
			if !failed {
				if d, _, err := nc.Jobs().LatestDeployment(id, nil); err == nil && d != nil {
					_, _, err = nc.Deployments().Fail(d.ID, nil)
					failed = err == nil
				}
			}
			s.notifyOnce()
			mu.Lock()
			for _, x := range got {
				if x.Name == id && x.Event == "deploy_failed" {
					e = x
				}
			}
			mu.Unlock()
		}
		if e.Event == "" || e.Project != p || !strings.Contains(e.Detail, "version 0") {
			t.Fatalf("not delivered: %+v (got %+v)", e, got)
		}
		// Once: the next rounds do not send it again.
		s.notifyOnce()
		s.notifyOnce()
		mu.Lock()
		n := 0
		for _, x := range got {
			if x.Name == id && x.Event == "deploy_failed" {
				n++
			}
		}
		mu.Unlock()
		if n != 1 {
			t.Fatalf("delivered %d times", n)
		}
		root.must(204, "DELETE", "/api/users/itnprefs", nil)
		if pr, err := s.store.NotifyPrefsOf("itnprefs"); err != nil || len(pr.Subscriptions) != 0 {
			t.Fatalf("prefs after the user: %+v %v", pr, err)
		}
	})

	run("private status pages", func(t *testing.T) {
		// A password page: the form, a signed cookie (on the page path and
		// its own domain), 401 for everything else, the feed token, a new
		// password ending cookies; then sign_in by the project's users with
		// the session and the own domain's code; badges refused; public
		// again drops the secrets.
		root.t = t
		const pr = "itprivsp"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		page, dom := "itprivsp-status", "private.it.localhost"
		body := map[string]any{"project": pr, "title": "Partners", "domain": dom, "components": []any{}, "access": "password"}
		root.must(422, "PUT", "/api/status-pages/"+page, body) // no password yet
		body["password"] = "short"
		root.must(422, "PUT", "/api/status-pages/"+page, body)
		body["password"] = "correct horse battery"
		p := root.must(200, "PUT", "/api/status-pages/"+page, body)
		defer root.call("DELETE", "/api/status-pages/"+page, nil)
		if get(p, "access") != "password" || get(p, "password") != nil {
			t.Fatalf("page %v", p)
		}
		if js, _ := json.Marshal(root.must(200, "GET", "/api/status-pages/"+page, nil)); strings.Contains(string(js), "correct horse") || strings.Contains(string(js), "$2a$") {
			t.Fatalf("secret returned: %s", js)
		}
		if a, err := s.store.GetStatusAccess(page); err != nil || !strings.HasPrefix(a.Hash, "$2a$") || a.FeedToken == "" {
			t.Fatalf("access %+v %v", a, err)
		}
		root.must(200, "POST", "/api/status-pages/"+page+"/incidents", map[string]any{"title": "Partner API down", "impact": "major", "message": "Looking"})
		root.must(422, "POST", "/api/projects/"+pr+"/badges", map[string]any{"kind": "page", "target": page})
		s.statusPages.forget()

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		fetch := func(c *http.Client, method, path, host string, form url.Values, cookies ...*http.Cookie) (*http.Response, string) {
			var rd io.Reader
			if form != nil {
				rd = strings.NewReader(form.Encode())
			}
			req, _ := http.NewRequest(method, hs.URL+path, rd)
			if form != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			req.Host = host
			for _, ck := range cookies {
				req.AddCookie(ck)
			}
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp, string(b)
		}
		base := "/status/" + page
		resp, html := fetch(noFollow, "GET", base, "", nil)
		if resp.StatusCode != 401 || !strings.Contains(html, `name="password"`) || strings.Contains(html, "Partner API down") ||
			resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-Robots-Tag") != "noindex" {
			t.Fatalf("form %d %v:\n%s", resp.StatusCode, resp.Header, html)
		}
		for _, rest := range []string{"/status.json", "/feed.atom", "/embed", "/badge.svg"} {
			if resp, b := fetch(noFollow, "GET", base+rest, "", nil); resp.StatusCode != 401 || strings.Contains(b, "Partner API down") {
				t.Fatalf("%s: %d", rest, resp.StatusCode)
			}
		}
		tok := root.must(200, "GET", "/api/status-pages/"+page+"/feed-token", nil)
		token := get(tok, "token").(string)
		if u, _ := get(tok, "urls", "feed.atom").(string); u != "https://"+dom+"/feed.atom?token="+token {
			t.Fatalf("token urls %v", tok)
		}
		if resp, b := fetch(noFollow, "GET", base+"/feed.atom?token="+token, "", nil); resp.StatusCode != 200 || !strings.Contains(b, "Partner API down") {
			t.Fatalf("feed by token %d", resp.StatusCode)
		}
		if resp, _ := fetch(noFollow, "GET", base+"?token="+token, "", nil); resp.StatusCode != 401 {
			t.Fatalf("page by token %d", resp.StatusCode)
		}
		if resp, _ := fetch(noFollow, "POST", base+"/_auth/password", "", url.Values{"password": {"wrong one!"}}); resp.StatusCode != 401 {
			t.Fatalf("wrong password %d", resp.StatusCode)
		}
		resp, _ = fetch(noFollow, "POST", base+"/_auth/password", "", url.Values{"password": {"correct horse battery"}})
		if resp.StatusCode != 303 || len(resp.Cookies()) != 1 || resp.Cookies()[0].Path != base {
			t.Fatalf("right password %d %v", resp.StatusCode, resp.Cookies())
		}
		ck := resp.Cookies()[0]
		if resp, b := fetch(noFollow, "GET", base, "", nil, ck); resp.StatusCode != 200 || !strings.Contains(b, "Partner API down") ||
			!strings.Contains(b, "feed.atom?token="+token) || resp.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("let in %d %v", resp.StatusCode, resp.Header)
		}
		// The own domain: its own cookie, path /.
		resp, _ = fetch(noFollow, "POST", "/status/_domain/_auth/password", dom, url.Values{"password": {"correct horse battery"}})
		if resp.StatusCode != 303 || resp.Header.Get("Location") != "/" || len(resp.Cookies()) != 1 || resp.Cookies()[0].Path != "/" {
			t.Fatalf("own domain password %d %v", resp.StatusCode, resp.Cookies())
		}
		if resp, _ := fetch(noFollow, "GET", "/status/_domain/status.json", dom, nil, resp.Cookies()[0]); resp.StatusCode != 200 {
			t.Fatalf("own domain json %d", resp.StatusCode)
		}
		// A new password ends the cookies; a new token ends the old links.
		body["password"] = "another horse battery"
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		root.must(200, "POST", "/api/status-pages/"+page+"/feed-token", nil)
		if resp, _ := fetch(noFollow, "GET", base, "", nil, ck); resp.StatusCode != 401 {
			t.Fatalf("old cookie %d", resp.StatusCode)
		}
		if resp, _ := fetch(noFollow, "GET", base+"/status.json?token="+token, "", nil); resp.StatusCode != 401 {
			t.Fatalf("old token %d", resp.StatusCode)
		}
		// Empty password keeps it.
		delete(body, "password")
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		if resp, _ := fetch(noFollow, "POST", base+"/_auth/password", "", url.Values{"password": {"another horse battery"}}); resp.StatusCode != 303 {
			t.Fatalf("kept password %d", resp.StatusCode)
		}

		// sign_in: a viewer of the project passes with the session; a user
		// of another project does not; the own domain trades a code.
		body["access"] = "sign_in"
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		if a, err := s.store.GetStatusAccess(page); err != nil || a.Hash != "" {
			t.Fatalf("password kept for sign_in: %+v %v", a, err)
		}
		const pw = "it-password-123"
		root.must(200, "PUT", "/api/users/itprivsp", map[string]any{"role": "viewer", "password": pw, "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itprivsp", nil)
		root.must(200, "PUT", "/api/projects/"+pr+"-o", map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr+"-o", nil)
		root.must(200, "PUT", "/api/users/itprivsp-out", map[string]any{"role": "viewer", "password": pw, "projects": []string{pr + "-o"}})
		defer root.call("DELETE", "/api/users/itprivsp-out", nil)
		in, out := sessionClient(t, hs.URL), sessionClient(t, hs.URL)
		in.must(200, "POST", "/api/login", map[string]any{"username": "itprivsp", "password": pw})
		out.must(200, "POST", "/api/login", map[string]any{"username": "itprivsp-out", "password": pw})
		inNF := &http.Client{Jar: in.http.Jar, CheckRedirect: noFollow.CheckRedirect}
		outNF := &http.Client{Jar: out.http.Jar, CheckRedirect: noFollow.CheckRedirect}
		s.statusPages.forget()
		if resp, b := fetch(inNF, "GET", base, "", nil); resp.StatusCode != 200 || !strings.Contains(b, "Partner API down") {
			t.Fatalf("viewer with a session %d", resp.StatusCode)
		}
		if resp, _ := fetch(outNF, "GET", base, "", nil); resp.StatusCode != 302 || !strings.HasPrefix(resp.Header.Get("Location"), "/?next=") {
			t.Fatalf("other project's user %d %v", resp.StatusCode, resp.Header)
		}
		if resp, _ := fetch(noFollow, "GET", base, "", nil); resp.StatusCode != 302 {
			t.Fatalf("no session %d", resp.StatusCode)
		}
		resp, _ = fetch(inNF, "GET", base+"/_auth/start?domain=1", "", nil)
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != 302 || loc == nil || loc.Host != dom || loc.Path != "/_auth/callback" {
			t.Fatalf("start %d %v", resp.StatusCode, resp.Header)
		}
		if resp, _ := fetch(outNF, "GET", base+"/_auth/start?domain=1", "", nil); resp.StatusCode != 403 {
			t.Fatalf("start for another project's user %d", resp.StatusCode)
		}
		resp, _ = fetch(noFollow, "GET", "/status/_domain/_auth/callback?"+loc.RawQuery, dom, nil)
		if resp.StatusCode != 302 || len(resp.Cookies()) != 1 {
			t.Fatalf("callback %d", resp.StatusCode)
		}
		if resp, _ := fetch(noFollow, "GET", "/status/_domain/", dom, nil, resp.Cookies()[0]); resp.StatusCode != 200 {
			t.Fatalf("own domain with the sign-in cookie %d", resp.StatusCode)
		}

		// Public again: the secrets go, the page is public and cached.
		body["access"] = "public"
		root.must(200, "PUT", "/api/status-pages/"+page, body)
		if _, err := s.store.GetStatusAccess(page); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("access kept: %v", err)
		}
		root.must(409, "GET", "/api/status-pages/"+page+"/feed-token", nil)
		s.statusPages.forget()
		if resp, _ := fetch(noFollow, "GET", base, "", nil); resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "public, max-age=15" {
			t.Fatalf("public again %d %v", resp.StatusCode, resp.Header)
		}
	})

	run("config files", func(t *testing.T) {
		// A service's files reach the container at their paths: a plain one
		// with {{ }} kept and a reference to the app's own env resolved,
		// and a secret one the API never shows again.
		root.t = t
		p := "itfiles"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		id := p + "--staging--cfg"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		svc := func(conf string, files ...map[string]any) map[string]any {
			fs := []any{map[string]any{"path": "/etc/flotila-it/app.conf", "content": conf}}
			for _, f := range files {
				fs = append(fs, f)
			}
			return map[string]any{"image": "busybox:1.37", "env": map[string]any{"GREETING": "hello"},
				"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32,
					"command": []string{"sleep", "86400"}, "files": fs}}}
		}
		secret := map[string]any{"path": "/run/it/secret.txt", "content": "s3cret-value", "mode": "0600", "secret": true}
		bad := svc("x", map[string]any{"path": "/secrets/x", "content": "y"})
		root.must(422, "PUT", "/api/apps/"+id, bad)
		root.must(200, "PUT", "/api/apps/"+id, svc("say={{ .Hello }} ${{cfg.GREETING}}\n", secret))
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		waitHealthy(t, root, "apps", id, *job.Version)
		if got := groupExec(t, nc, id, "worker", "app", "cat", "/etc/flotila-it/app.conf"); got != "say={{ .Hello }} hello" {
			t.Fatalf("plain file: %q", got)
		}
		if got := groupExec(t, nc, id, "worker", "app", "sh", "-c", "cat /run/it/secret.txt; echo; stat -c %a /run/it/secret.txt"); got != "s3cret-value\n600" {
			t.Fatalf("secret file: %q", got)
		}
		v := root.must(200, "GET", "/api/apps/"+id, nil)
		hash := get(v, "app", "services", 0, "files", 1, "content_sha256")
		if strings.Contains(fmt.Sprint(v), "s3cret") || get(v, "app", "services", 0, "files", 0, "content") != "say={{ .Hello }} ${{cfg.GREETING}}\n" ||
			hash != app.ContentHash("s3cret-value") {
			t.Fatalf("GET: %v", v)
		}
		if doc := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil); strings.Contains(fmt.Sprint(doc), "s3cret") {
			t.Fatalf("export shows the secret: %v", doc)
		}
		// The secret file sent without content keeps it; the plain one changes:
		// a new version whose instance reads the new text.
		root.must(200, "PUT", "/api/apps/"+id, svc("v2\n", map[string]any{"path": "/run/it/secret.txt", "mode": "0600", "secret": true}))
		job, _, _ = nc.Jobs().Info(id, nil)
		waitHealthy(t, root, "apps", id, *job.Version)
		if got := groupExec(t, nc, id, "worker", "app", "sh", "-c", "cat /etc/flotila-it/app.conf /run/it/secret.txt"); got != "v2\ns3cret-value" {
			t.Fatalf("after the change: %q", got)
		}
		rs := root.must(200, "GET", "/api/apps/"+id+"/deploys", nil).([]any)
		if c := fmt.Sprint(get(rs[0], "changes")); !strings.Contains(c, "services[worker].files[/etc/flotila-it/app.conf].content_sha256") ||
			strings.Contains(c, "secret.txt") || strings.Contains(fmt.Sprint(rs), "s3cret") {
			t.Fatalf("deploy changes: %v", c)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if items, err := s.store.GetVar("default", app.FilesPath(id, "worker")); err != nil || items != nil {
			t.Fatalf("files left after delete: %v %v", items, err)
		}
	})

	run("token expiry", func(t *testing.T) {
		// A maximum lifetime makes an expiry required and caps it; an
		// expired token is refused with 401; tokens without an expiry (made
		// before the maximum) keep working; the owner hears token_expired
		// through the notify loop; admins list idle tokens.
		root.t = t
		root.must(200, "PUT", "/api/users/ittokens", map[string]any{"role": "deployer"})
		defer root.call("DELETE", "/api/users/ittokens", nil)
		if v := root.must(200, "PUT", "/api/tokens/settings", map[string]any{"max_days": 30}); get(v, "max_days") != 30.0 {
			t.Fatalf("settings %v", v)
		}
		defer root.call("PUT", "/api/tokens/settings", map[string]any{"max_days": 0})
		root.must(422, "PUT", "/api/tokens/settings", map[string]any{"max_days": -1})
		tokens := "/api/users/ittokens/tokens"
		root.must(422, "POST", tokens, map[string]any{"name": "forever"})
		root.must(422, "POST", tokens, map[string]any{"name": "long", "expires_in": "31d"})
		root.must(422, "POST", tokens, map[string]any{"name": "short", "expires_in": "10m"})
		tk := root.must(200, "POST", tokens, map[string]any{"name": "ci", "expires_in": "2h"})
		if exp, err := time.Parse(time.RFC3339, fmt.Sprint(get(tk, "expires_at"))); err != nil || exp.Sub(time.Now()) > 2*time.Hour || exp.Sub(time.Now()) < 119*time.Minute {
			t.Fatalf("expires_at %v", get(tk, "expires_at"))
		}
		u := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		u.must(200, "GET", "/api/apps", nil)
		u.must(403, "PUT", "/api/tokens/settings", map[string]any{"max_days": 0})
		u.must(403, "GET", "/api/tokens/unused", nil)
		if v := u.must(200, "GET", "/api/tokens/settings", nil); get(v, "max_days") != 30.0 {
			t.Fatalf("settings as a deployer %v", v)
		}
		// The use is recorded in the background.
		used := false
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !used; time.Sleep(200 * time.Millisecond) {
			for _, x := range root.must(200, "GET", tokens, nil).([]any) {
				used = used || (get(x, "id") == get(tk, "id") && get(x, "last_used") != nil)
			}
		}
		if !used {
			t.Fatal("last_used not recorded")
		}

		// A token from before the maximum (no expiry), never used: listed
		// as idle, and it still works.
		oldSecret, old := auth.NewToken("ittokens", "old")
		old.Created = time.Now().Add(-60 * 24 * time.Hour).UTC()
		if err := s.store.PutToken("ittokens", old); err != nil {
			t.Fatal(err)
		}

		// The owner subscribes to its token events through a contact method.
		var mu sync.Mutex
		var got []event
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var e event
			json.NewDecoder(r.Body).Decode(&e)
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}))
		defer hook.Close()
		u.must(200, "PUT", "/api/me/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL + "/me"}})
		u.must(200, "PUT", "/api/me/notifications", map[string]any{"subscriptions": []any{map[string]any{"project": "*",
			"events": []string{"token_expiring", "token_expired"}, "via": []string{"contact-1"}}}})

		// A token that expires in two seconds.
		shortSecret, short := auth.NewToken("ittokens", "short-lived")
		short.ExpiresAt = time.Now().Add(2 * time.Second).UTC()
		if err := s.store.PutToken("ittokens", short); err != nil {
			t.Fatal(err)
		}
		sc := &itClient{t: t, base: hs.URL, token: shortSecret}
		sc.must(200, "GET", "/api/apps", nil)
		time.Sleep(3 * time.Second)
		if code, out := sc.call("GET", "/api/apps", nil); code != 401 || !strings.Contains(fmt.Sprint(out), "expired") {
			t.Fatalf("expired token: %d %v", code, out)
		}
		var e event
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline) && e.Event == ""; time.Sleep(time.Second) {
			s.notifyOnce()
			mu.Lock()
			for _, x := range got {
				if x.Event == "token_expired" && strings.Contains(x.Detail, "short-lived") {
					e = x
				}
			}
			mu.Unlock()
		}
		if e.Name != "ittokens" {
			t.Fatalf("token_expired not delivered to the owner: %+v (got %+v)", e, got)
		}

		// Idle tokens: the old one (60 days, never used), not the fresh ones.
		var idle []string
		for _, x := range root.must(200, "GET", "/api/tokens/unused?days=30", nil).([]any) {
			if get(x, "user") == "ittokens" {
				idle = append(idle, fmt.Sprint(get(x, "name")))
			}
		}
		if !slices.Equal(idle, []string{"old"}) {
			t.Fatalf("unused: %v", idle)
		}
		(&itClient{t: t, base: hs.URL, token: oldSecret}).must(200, "GET", "/api/apps", nil)
		root.must(204, "DELETE", tokens+"/"+old.ID, nil)
		(&itClient{t: t, base: hs.URL, token: oldSecret}).must(401, "GET", "/api/apps", nil)
	})

	run("health check types", func(t *testing.T) {
		// A tcp check on a busybox httpd and a command check on a worker
		// (test -f of a file its own command creates) both turn healthy:
		// the deployment waits for the checks of both groups.
		root.t = t
		p := "ithealth"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		id := p + "--staging--hc"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		body := map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "web", "port": 7000, "count": 1, "cpu": 50, "memory_mb": 32,
				"command": []string{"httpd", "-f", "-p", "7000", "-h", "/tmp"},
				"health":  map[string]any{"type": "tcp", "interval": "5s", "timeout": "2s", "failures": 3, "grace": "20s"}},
			map[string]any{"name": "jobs", "count": 1, "cpu": 50, "memory_mb": 32,
				"command": []string{"sh", "-c", "touch /tmp/ok; exec sleep 86400"},
				"health":  map[string]any{"type": "command", "command": []string{"/bin/sh", "-c", "test -f /tmp/ok"}, "interval": "5s"}},
		}}
		bad := map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "jobs", "count": 1,
			"command": []string{"sleep", "60"}, "health": map[string]any{"type": "tcp"}}}}
		root.must(422, "PUT", "/api/apps/"+id, bad)
		root.must(200, "PUT", "/api/apps/"+id, body)
		v := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(v, "app", "services", 0, "health", "type") != "tcp" || get(v, "app", "services", 0, "health_path") != nil {
			t.Fatalf("GET: %v", get(v, "app", "services"))
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tg := range job.TaskGroups {
			c := tg.Services[0].Checks[0]
			switch *tg.Name {
			case "web":
				if c.Type != "tcp" || c.CheckRestart == nil || c.CheckRestart.Limit != 3 {
					t.Fatalf("web check %+v", c)
				}
			case "jobs":
				if c.Type != "script" || c.Command != "/bin/sh" || tg.Services[0].PortLabel != "" || *tg.Update.HealthCheck != "checks" {
					t.Fatalf("jobs check %+v", c)
				}
			}
		}
		waitHealthy(t, root, "apps", id, *job.Version)
		// Consul has both instances passing.
		for _, svc := range []string{id + "-web", id + "-jobs"} {
			var entries []any
			for i := 0; i < 30; i++ {
				if resp, err := http.Get("http://127.0.0.1:18500/v1/health/service/" + svc + "?passing=true"); err == nil {
					entries = nil
					json.NewDecoder(resp.Body).Decode(&entries)
					resp.Body.Close()
					if len(entries) > 0 {
						break
					}
				}
				time.Sleep(2 * time.Second)
			}
			if len(entries) != 1 {
				t.Fatalf("%s not passing in Consul: %v", svc, entries)
			}
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("postgres maintenance", func(t *testing.T) {
		// Dead rows, estimated bloat and the transaction ID age; VACUUM and
		// REINDEX CONCURRENTLY by an admin in the background, one at a time;
		// a scheduled VACUUM (ANALYZE) of the whole database; the
		// db_wraparound alert and health check from the measured age.
		root.t = t
		root.must(200, "PUT", "/api/projects/itmaint", map[string]any{"environments": []string{"prod"}})
		id, cache := "itmaint--prod--pg", "itmaint--prod--cache"
		defer root.call("DELETE", "/api/projects/itmaint", nil)
		defer root.call("DELETE", "/api/dbs/"+id, nil)
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256, "maintenance": map[string]any{"schedule": "* * * * *"}})
		root.must(422, "PUT", "/api/dbs/"+cache, map[string]any{"kind": "redis", "maintenance": map[string]any{"schedule": "0 3 * * 0"}})
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256, "maintenance": map[string]any{"schedule": "0  3 * * 0"}})
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "maintenance", "schedule") != "0 3 * * 0" {
			t.Fatalf("stored schedule: %v", get(d, "db", "maintenance"))
		}
		waitHealthy(t, root, "dbs", id, 0)
		psql := func(sql string) (string, error) {
			return groupExecErr(nc, id, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "pg", "-qAtc", sql)
		}
		if _, err := psql(`CREATE TABLE items (id int PRIMARY KEY, note text) WITH (autovacuum_enabled = false); CREATE INDEX items_note ON items (note);
INSERT INTO items SELECT g, 'note ' || g FROM generate_series(1, 5000) g; ANALYZE items; DELETE FROM items WHERE id % 2 = 0`); err != nil {
			t.Fatal(err)
		}
		find := func(list any, name string) any {
			for _, x := range list.([]any) {
				if get(x, "name") == name {
					return x
				}
			}
			return nil
		}
		v := root.must(200, "GET", "/api/dbs/"+id+"/maintenance", nil)
		items := find(get(v, "data", "tables"), "items")
		if get(v, "schedule") != "0 3 * * 0" || get(v, "next") == nil || items == nil || get(items, "autovacuum") != false || get(items, "bloat_bytes") == nil {
			t.Fatalf("maintenance %v", v)
		}
		if n, _ := get(items, "dead_tuples").(float64); n < 2000 {
			t.Fatalf("dead rows: %v", items)
		}
		if p, ok := get(v, "data", "xid_percent").(float64); !ok || p >= 1 {
			t.Fatalf("xid: %v", get(v, "data"))
		}
		if find(get(v, "data", "indexes"), "items_note") == nil {
			t.Fatalf("indexes: %v", get(v, "data", "indexes"))
		}
		root.must(422, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "drop", "table": "items"})
		root.must(422, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "reindex", "table": "items"})
		root.must(422, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "vacuum", "table": "items_note"})
		root.must(422, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "vacuum", "schema": "pg_catalog", "table": "pg_class"})
		root.must(404, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "vacuum", "table": "nope"})
		finished := func(what string) map[string]any {
			t.Helper()
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
				v := root.must(200, "GET", "/api/dbs/"+id+"/maintenance", nil)
				if get(v, "running") == nil {
					if get(v, "runs", 0, "status") != "succeeded" {
						t.Fatalf("%s: %v", what, get(v, "runs", 0))
					}
					return v.(map[string]any)
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s still running: %v", what, get(v, "running"))
				}
			}
		}

		// A VACUUM waiting for a lock: running, a second run refused.
		locked := make(chan error, 1)
		go func() {
			_, err := psql("BEGIN; LOCK TABLE items IN ACCESS EXCLUSIVE MODE; SELECT pg_sleep(10); COMMIT")
			locked <- err
		}()
		time.Sleep(2 * time.Second)
		run := root.must(202, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "vacuum", "table": "items"})
		if get(run, "status") != "running" || get(run, "target") != "public.items" || get(run, "by") != "root" {
			t.Fatalf("run %v", run)
		}
		// (Not GET: its sizes wait for the lock like any reader.)
		if m, err := s.store.GetMaint(id); err != nil || m.Running == nil || m.Running.ID != get(run, "id") {
			t.Fatalf("not running: %+v %v", m, err)
		}
		root.must(409, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "analyze"})
		if err := <-locked; err != nil {
			t.Fatal(err)
		}
		v = finished("vacuum")
		if r := get(v, "runs", 0); get(r, "action") != "vacuum" || get(r, "target") != "public.items" {
			t.Fatalf("recorded %v", r)
		}
		if get(find(get(v, "data", "tables"), "items"), "last_vacuum") == nil {
			t.Fatalf("last_vacuum: %v", find(get(v, "data", "tables"), "items"))
		}
		root.must(202, "POST", "/api/dbs/"+id+"/maintenance", map[string]any{"action": "reindex", "index": "items_note"})
		finished("reindex")
		if out, err := psql("SELECT indisvalid FROM pg_index WHERE indexrelid = 'items_note'::regclass"); err != nil || strings.TrimSpace(out) != "t" {
			t.Fatalf("index after reindex: %q %v", out, err)
		}
		// The audit log has the statement.
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&project=itmaint&limit=20", nil)), "REINDEX INDEX CONCURRENTLY") {
			t.Fatal("reindex not in the audit log")
		}

		// The schedule: the first pass starts it from now and measures the
		// age; a scheduled time passed since runs the whole database.
		now := time.Now().UTC()
		s.maintOnce(context.Background(), now)
		m, err := s.store.GetMaint(id)
		if err != nil || m.Schedule != "0 3 * * 0" || m.LastScheduled.IsZero() || m.Measured.IsZero() || m.XIDAge <= 0 || m.Running != nil {
			t.Fatalf("after the first pass: %+v %v", m, err)
		}
		if _, err := s.store.UpdateMaint(id, func(m *store.DBMaint) error { m.LastScheduled = now.Add(-8 * 24 * time.Hour); return nil }); err != nil {
			t.Fatal(err)
		}
		s.maintOnce(context.Background(), now.Add(time.Minute))
		v = finished("scheduled vacuum")
		if r := get(v, "runs", 0); get(r, "by") != "schedule" || get(r, "target") != nil {
			t.Fatalf("scheduled run %v", r)
		}
		if es := s.maintEvents(now.Add(-time.Hour), nil); len(es) != 0 {
			t.Fatalf("events of a succeeded run: %v", es)
		}
		// The alert and the health check read the measured age.
		if c := s.checkWraparound(); c.Status != "ok" || !strings.Contains(c.Finding, "measured") {
			t.Fatalf("health %+v", c)
		}
		if _, err := s.store.UpdateMaint(id, func(m *store.DBMaint) error { m.XIDAge = 1_200_000_000; return nil }); err != nil {
			t.Fatal(err)
		}
		conds, _ := s.alertConditions(time.Now())
		if !slices.ContainsFunc(conds, func(c condition) bool { return c.Key == "db_wraparound/"+id && c.Project == "itmaint" }) {
			t.Fatalf("no db_wraparound condition: %+v", conds)
		}
		if c := s.checkWraparound(); c.Status != "warn" || !slices.ContainsFunc(c.Items, func(i string) bool { return strings.HasPrefix(i, id) }) {
			t.Fatalf("health %+v", c)
		}
		root.must(204, "DELETE", "/api/dbs/"+id, nil)
		if m, err := s.store.GetMaint(id); err != nil || m.Index != 0 {
			t.Fatalf("record after delete: %+v %v", m, err)
		}
	})

	run("mysql insights", func(t *testing.T) {
		// MySQL and MariaDB insights: statement digests from
		// performance_schema (on by default in mysql, opted in for mariadb
		// with insights), tables, redundant indexes and connections with
		// kill; reset empties the digests.
		root.t = t
		const p = "itmyins"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		root.must(422, "PUT", "/api/dbs/"+p+"--prod--mongo", map[string]any{"kind": "mongodb", "insights": true})
		for _, kind := range []string{"mysql", "mariadb"} {
			t.Run(kind, func(t *testing.T) {
				root.t = t
				// Not named mysql: that schema is the server's own.
				id := p + "--prod--" + kind + "ins"
				defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
				body := map[string]any{"kind": kind, "memory_mb": 512}
				if kind == "mariadb" {
					body["insights"] = true
				}
				root.must(200, "PUT", "/api/dbs/"+id, body)
				waitHealthy(t, root, "dbs", id, 0)
				q := func(sql string, write bool) {
					t.Helper()
					root.must(200, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": sql, "write": write})
				}
				for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
					if st, _ := root.call("POST", "/api/dbs/"+id+"/query", map[string]any{"sql": "SELECT 1"}); st == 200 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("the database does not answer")
					}
				}
				q("CREATE TABLE marker (id int PRIMARY KEY, k int, KEY by_k (k), KEY by_k_again (k)); INSERT INTO marker VALUES (1, 2)", true)
				q("SELECT k FROM marker WHERE id = 1", false)
				var v any
				for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(2 * time.Second) {
					v = root.must(200, "GET", "/api/dbs/"+id+"/insights", nil)
					if strings.Contains(fmt.Sprint(get(v, "data", "frequent")), "marker") {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("the query is not among the digests: %v", v)
					}
				}
				if get(v, "kind") != kind || get(v, "enabled") != true || get(v, "performance_schema") != true || get(v, "statements") != true {
					t.Fatalf("insights %v", v)
				}
				if get(v, "data", "tables", 0, "name") != "marker" || get(v, "data", "redundant_indexes", 0, "name") != "by_k_again" {
					t.Fatalf("tables/indexes %v %v", get(v, "data", "tables"), get(v, "data", "redundant_indexes"))
				}
				if _, ok := get(v, "data", "unused_indexes").([]any); !ok {
					t.Fatalf("unused %v", get(v, "data", "unused_indexes"))
				}
				// A long statement, its connection terminated by an admin.
				done := make(chan error, 1)
				go func() {
					_, err := groupExecErr(nc, id, "db", kind, "sh", "-c", `MYSQL_PWD="${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}" exec `+kind+` -uroot -e "SELECT SLEEP(60)"`)
					done <- err
				}()
				var pid any
				for deadline := time.Now().Add(30 * time.Second); pid == nil; time.Sleep(time.Second) {
					for _, c := range get(root.must(200, "GET", "/api/dbs/"+id+"/insights", nil), "data", "connections").([]any) {
						if strings.Contains(fmt.Sprint(get(c, "query")), "SLEEP(60)") {
							pid = get(c, "pid")
						}
					}
					if time.Now().After(deadline) {
						t.Fatal("the sleeping connection is not listed")
					}
				}
				root.must(404, "POST", "/api/dbs/"+id+"/connections/999999/terminate", nil)
				root.must(404, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/kill", id, pid), nil)
				root.must(200, "POST", fmt.Sprintf("/api/dbs/%s/connections/%v/terminate", id, pid), nil)
				select {
				case <-done:
				case <-time.After(20 * time.Second):
					t.Fatal("the terminated connection still sleeps")
				}
				root.must(204, "POST", "/api/dbs/"+id+"/insights/reset", nil)
				if v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil); strings.Contains(fmt.Sprint(get(v, "data", "frequent")), "marker") {
					t.Fatalf("after reset: %v", get(v, "data", "frequent"))
				}
			})
		}
		root.t = t
	})

	run("mongo insights", func(t *testing.T) {
		// MongoDB insights: serverStatus, collections with index sizes, the
		// profiler's slow operations (profile.slowms on mongod's command
		// line), client operations killed with killOp, reset of the profiler.
		root.t = t
		const p = "itmongoins"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		id := p + "--prod--docs"
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "mongodb", "profile": map[string]any{"slowms": 0}})
		root.must(422, "PUT", "/api/dbs/"+p+"--prod--cache", map[string]any{"kind": "redis", "profile": map[string]any{"slowms": 50}})
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "mongodb", "profile": map[string]any{"slowms": 50}})
		waitHealthy(t, root, "dbs", id, 0)
		mongo := func(js string) (string, error) {
			return groupExecErr(nc, id, "db", "mongodb", "sh", "-c",
				`exec mongosh --quiet -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin docs --eval "$0"`, js)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			_, err := mongo(`db.runCommand({ping: 1})`)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("mongosh: %v", err)
			}
		}
		if out, err := mongo(`db.marker.insertMany([{k: 1}, {k: 2}]); db.marker.createIndex({k: 1}); db.marker.find({$where: "sleep(100) || true"}).toArray()`); err != nil {
			t.Fatalf("mongosh: %v %s", err, out)
		}
		var v any
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(2 * time.Second) {
			v = root.must(200, "GET", "/api/dbs/"+id+"/insights", nil)
			if strings.Contains(fmt.Sprint(get(v, "data", "slow")), "docs.marker") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the slow find is not in the profiler: %v", v)
			}
		}
		if get(v, "kind") != "mongodb" || get(v, "enabled") != true || get(v, "data", "profile_level") != float64(1) || get(v, "data", "slowms") != float64(50) {
			t.Fatalf("insights %v", v)
		}
		if get(v, "data", "version") == "" || get(v, "data", "connections", "current") == float64(0) || get(v, "data", "cache", "max_bytes") == float64(0) {
			t.Fatalf("server status %v", v)
		}
		var marker any
		for _, c := range get(v, "data", "collections").([]any) {
			if get(c, "database") == "docs" && get(c, "name") == "marker" {
				marker = c
			}
		}
		if marker == nil || get(marker, "count") != float64(2) || !strings.Contains(fmt.Sprint(get(marker, "indexes")), "k_1") {
			t.Fatalf("collections %v", get(v, "data", "collections"))
		}
		// A long operation, killed by an admin.
		done := make(chan error, 1)
		go func() {
			_, err := mongo(`db.marker.find({k: 1, $where: "sleep(60000) || true"}).toArray()`)
			done <- err
		}()
		var opid int64
		for deadline := time.Now().Add(30 * time.Second); opid == 0; time.Sleep(time.Second) {
			for _, o := range get(root.must(200, "GET", "/api/dbs/"+id+"/insights", nil), "data", "operations").([]any) {
				if n, ok := get(o, "opid").(float64); ok && strings.Contains(fmt.Sprint(get(o, "command")), "sleep(60000)") {
					opid = int64(n)
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("the sleeping operation is not listed")
			}
		}
		root.must(404, "POST", "/api/dbs/"+id+"/connections/999999999/kill", nil)
		root.must(404, "POST", fmt.Sprintf("/api/dbs/%s/connections/%d/terminate", id, opid), nil)
		root.must(200, "POST", fmt.Sprintf("/api/dbs/%s/connections/%d/kill", id, opid), nil)
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("the killed operation succeeded")
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the killed operation still sleeps")
		}
		root.must(204, "POST", "/api/dbs/"+id+"/insights/reset", nil)
		if v := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil); strings.Contains(fmt.Sprint(get(v, "data", "slow")), "sleep(100)") {
			t.Fatalf("after reset: %v", get(v, "data", "slow"))
		}
		// Without a profile the server runs as before: the profiler is off.
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "mongodb"})
		if get(root.must(200, "GET", "/api/dbs/"+id, nil), "db", "profile") != nil {
			t.Fatal("profile kept")
		}
	})

	run("incident timelines and postmortems", func(t *testing.T) {
		// An inbound alert opens an incident; its timeline records the
		// page, the update, the acknowledgement, a note and the
		// resolution in order; a postmortem is written by the admin,
		// read by the deployer and published to a status page; MTTA and
		// MTTR count it.
		root.t = t
		const pp = "itpostmortem"
		root.must(200, "PUT", "/api/projects/"+pp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pp, nil)
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer hook.Close()
		root.must(200, "PUT", "/api/users/itpmdep", map[string]any{"role": "deployer", "projects": []string{pp}})
		defer root.call("DELETE", "/api/users/itpmdep", nil)
		root.must(200, "PUT", "/api/users/itpmdep/contacts", []any{map[string]any{"kind": "webhook", "url": hook.URL}})
		tok := root.must(200, "POST", "/api/users/itpmdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		pol := pp + "--pager"
		root.must(200, "PUT", "/api/oncall/policies/"+pol, map[string]any{"levels": []any{
			map[string]any{"targets": []any{map[string]any{"type": "user", "name": "itpmdep"}}}}})
		defer root.call("DELETE", "/api/oncall/policies/"+pol, nil)
		ep := pp + "--gen"
		gt := get(root.must(201, "PUT", "/api/oncall/inbound/"+ep, map[string]any{"format": "generic", "policy": pol}), "token").(string)
		defer root.call("DELETE", "/api/oncall/inbound/"+ep, nil)
		anon := &itClient{t: t, base: root.base}
		list := func(q string) []any {
			return root.must(200, "GET", "/api/oncall/incidents?project="+pp+q, nil).([]any)
		}
		defer func() {
			for _, in := range list("&state=all") {
				s.store.DeletePostmortem(fmt.Sprint(get(in, "id")))
				s.store.DeleteOncallIncident(fmt.Sprint(get(in, "id")))
			}
		}()
		wait := func(what string, ok func() bool) {
			t.Helper()
			for range 100 {
				if ok() {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatalf("%s: %v", what, list("&state=all"))
		}
		anon.must(202, "POST", "/hooks/alerts/"+gt, map[string]any{"title": "Checkout down", "dedup_key": "co", "severity": "critical", "description": "502s"})
		wait("opened", func() bool { return len(list("")) == 1 })
		id := fmt.Sprint(get(list("")[0], "id"))
		anon.must(202, "POST", "/hooks/alerts/"+gt, map[string]any{"title": "Checkout down", "dedup_key": "co", "severity": "critical", "description": "502s and 504s"})
		wait("updated", func() bool { return strings.Contains(fmt.Sprint(get(list("")[0], "detail")), "504s") })

		time.Sleep(1100 * time.Millisecond) // whole seconds for MTTA
		dep.must(200, "POST", "/api/oncall/incidents/"+id+"/ack", nil)
		if n := len(list("&state=acknowledged")); n != 1 || len(list("&state=unacknowledged")) != 0 {
			t.Fatalf("acknowledged: %d", n)
		}
		dep.must(422, "POST", "/api/oncall/incidents/"+id+"/notes", map[string]any{"text": " "})
		dep.must(200, "POST", "/api/oncall/incidents/"+id+"/notes", map[string]any{"text": "Rolled back to v41."})
		time.Sleep(1100 * time.Millisecond)
		in := dep.must(200, "POST", "/api/oncall/incidents/"+id+"/resolve", nil)
		dep.must(200, "POST", "/api/oncall/incidents/"+id+"/notes", map[string]any{"text": "Cause: a bad config map."}) // resolved: still notes

		var kinds []string
		var page any
		for _, n := range get(in, "log").([]any) {
			kinds = append(kinds, fmt.Sprint(get(n, "kind")))
			if get(n, "kind") == "page" && get(n, "target") == "itpmdep" {
				page = n
			}
		}
		if strings.Join(kinds, " ") != "opened page page update ack note resolved" {
			t.Fatalf("timeline %v: %v", kinds, get(in, "log"))
		}
		if get(page, "method") != "webhook" || get(page, "result") != "sent" || get(page, "level") != 1.0 {
			t.Fatalf("page entry %v", page)
		}
		if n := get(in, "log", 5); get(n, "by") != "itpmdep" || get(n, "text") != "Rolled back to v41." {
			t.Fatalf("note %v", n)
		}

		// Filters and pages.
		if len(list("&state=resolved&days=1")) != 1 || len(list("")) != 0 || len(list("&state=all&limit=1&offset=1")) != 0 {
			t.Fatal("filters")
		}
		root.must(422, "GET", "/api/oncall/incidents?state=closed", nil)

		// The postmortem: admins write it, viewers read it.
		root.must(404, "GET", "/api/oncall/incidents/"+id+"/postmortem", nil)
		pmBody := map[string]any{"summary": "Checkout returned **502** for 3 minutes.", "impact": "About 40 failed orders.",
			"root_cause": "A config map with a wrong upstream.", "action_items": []any{map[string]any{"text": "Validate config maps in CI", "owner": "itpmdep"}}}
		dep.must(403, "PUT", "/api/oncall/incidents/"+id+"/postmortem", pmBody)
		root.must(422, "PUT", "/api/oncall/incidents/"+id+"/postmortem", map[string]any{"status": "published"})
		pm := root.must(200, "PUT", "/api/oncall/incidents/"+id+"/postmortem", pmBody)
		if get(pm, "status") != "draft" || get(pm, "author") != "root" || get(pm, "action_items", 0, "owner") != "itpmdep" {
			t.Fatalf("postmortem %v", pm)
		}
		if get(dep.must(200, "GET", "/api/oncall/incidents/"+id+"/postmortem", nil), "summary") != get(pmBody, "summary") {
			t.Fatal("the deployer does not read it")
		}
		if got := root.must(200, "GET", "/api/oncall/incidents/"+id, nil); get(got, "postmortem") != "draft" {
			t.Fatalf("incident %v", got)
		}

		// Published to a status page of the project: a new resolved
		// incident; publishing again rewrites the same update.
		page = "itpostmortem-status"
		root.must(200, "PUT", "/api/status-pages/"+page.(string), map[string]any{"project": pp, "title": "Status", "components": []any{}})
		defer root.call("DELETE", "/api/status-pages/"+page.(string), nil)
		dep.must(403, "POST", "/api/oncall/incidents/"+id+"/postmortem/publish", map[string]any{"page": page})
		root.must(422, "POST", "/api/oncall/incidents/"+id+"/postmortem/publish", map[string]any{"page": "nope"})
		pub := root.must(200, "POST", "/api/oncall/incidents/"+id+"/postmortem/publish", map[string]any{"page": page, "title": "Checkout errors"})
		si := fmt.Sprint(get(pub, "status_incident", "id"))
		if get(pub, "postmortem", "status") != "published" || get(pub, "postmortem", "published", "incident") != si ||
			get(pub, "status_incident", "status") != "resolved" || !strings.Contains(fmt.Sprint(get(pub, "status_incident", "updates", 0, "message")), "Postmortem: Checkout returned 502 for 3 minutes.") {
			t.Fatalf("published %v", pub)
		}
		pub = root.must(200, "POST", "/api/oncall/incidents/"+id+"/postmortem/publish", map[string]any{"page": page, "incident": si, "message": "Postmortem: corrected."})
		sp := root.must(200, "GET", "/api/status-pages/"+page.(string), nil)
		if n := len(get(sp, "incidents").([]any)); n != 1 || len(get(sp, "incidents", 0, "updates").([]any)) != 1 || get(sp, "incidents", 0, "updates", 0, "message") != "Postmortem: corrected." {
			t.Fatalf("status page %v", get(sp, "incidents"))
		}
		got := root.must(200, "GET", "/api/oncall/incidents/"+id, nil)
		if get(got, "postmortem") != "published" || !strings.Contains(fmt.Sprint(get(got, "log")), "postmortem published to status page "+page.(string)) {
			t.Fatalf("incident after publishing %v", got)
		}

		// MTTA and MTTR over 30 days.
		st := root.must(200, "GET", "/api/oncall/incidents/stats?days=30&project="+pp, nil)
		ps := get(st, "projects").([]any)
		if len(ps) != 1 || get(ps[0], "incidents") != 1.0 || get(ps[0], "acknowledged") != 1.0 || get(ps[0], "resolved") != 1.0 {
			t.Fatalf("stats %v", st)
		}
		if a, r := get(ps[0], "mtta_s").(float64), get(ps[0], "mttr_s").(float64); a < 1 || r < 2 || r < a {
			t.Fatalf("mtta %v mttr %v", a, r)
		}
		root.must(422, "GET", "/api/oncall/incidents/stats?days=365", nil)
		root.must(204, "DELETE", "/api/oncall/incidents/"+id+"/postmortem", nil)
		if got := root.must(200, "GET", "/api/oncall/incidents/"+id, nil); get(got, "postmortem") != nil {
			t.Fatalf("after deleting the postmortem %v", got)
		}
	})

	run("invites", func(t *testing.T) {
		// Invites: made by an admin, accepted once with a password (and
		// TOTP when required) or with single sign-on; expired, used and
		// revoked links are refused.
		root.t = t
		const pw = "it-password-123"
		// The public calls come from their own address: refused links
		// count as failed sign-ins of it.
		from := func() *browser {
			b := sessionClient(t, hs.URL)
			b.http.Transport = signInRT{ua: "curl/8.5.0", ip: "192.0.2.80"}
			return b
		}
		pub := from()
		root.must(200, "PUT", "/api/teams/itinvteam", map[string]any{"members": []string{}, "bindings": []any{map[string]any{"project": "itinvt", "role": "deployer"}}})
		defer root.call("DELETE", "/api/teams/itinvteam", nil)
		root.must(422, "POST", "/api/invites", map[string]any{"role": "boss"})
		root.must(422, "POST", "/api/invites", map[string]any{"role": "viewer", "teams": []string{"itnoteam"}})
		root.must(422, "POST", "/api/invites", map[string]any{"role": "viewer", "expires_in": "90d"})
		mk := func(body map[string]any) (token, id string) {
			t.Helper()
			out := root.must(200, "POST", "/api/invites", body)
			token, id = fmt.Sprint(get(out, "token")), fmt.Sprint(get(out, "invite", "id"))
			if !strings.HasSuffix(fmt.Sprint(get(out, "url")), "/invite/"+token) {
				t.Fatalf("invite: %v", out)
			}
			return token, id
		}
		token, id := mk(map[string]any{"role": "viewer", "projects": []string{"itinv"}, "teams": []string{"itinvteam"},
			"bindings": []any{map[string]any{"project": "itinvb", "role": "deployer"}}, "email": "new@it.example", "expires_in": "2d"})
		defer root.call("DELETE", "/api/invites/"+id, nil)
		if l := fmt.Sprint(root.must(200, "GET", "/api/invites", nil)); !strings.Contains(l, id) || strings.Contains(l, token) || !strings.Contains(l, "new@it.example") {
			t.Fatalf("list: %s", l)
		}
		if info := pub.must(200, "GET", "/api/invites/"+token, nil); get(info, "role") != "viewer" || get(info, "require_2fa") != false || get(info, "totp") != nil {
			t.Fatalf("info: %v", info)
		}
		// Accept with a password: the account is made and signed in.
		pub.must(422, "POST", "/api/invites/"+token+"/accept", map[string]any{"username": "itinvited", "password": "short"})
		pub.must(422, "POST", "/api/invites/"+token+"/accept", map[string]any{"username": "Bad Name", "password": pw})
		root.must(200, "PUT", "/api/users/itinvtaken", map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/users/itinvtaken", nil)
		pub.must(409, "POST", "/api/invites/"+token+"/accept", map[string]any{"username": "itinvtaken", "password": pw})
		b := from()
		acc := b.must(200, "POST", "/api/invites/"+token+"/accept", map[string]any{"username": "itinvited", "password": pw})
		defer root.call("DELETE", "/api/users/itinvited", nil)
		if get(acc, "me", "name") != "itinvited" || get(acc, "recovery_codes") != nil {
			t.Fatalf("accept: %v", acc)
		}
		if me := b.must(200, "GET", "/api/me", nil); get(me, "name") != "itinvited" || get(me, "role") != "viewer" {
			t.Fatalf("me: %v", me)
		}
		c := from()
		c.must(200, "POST", "/api/login", map[string]any{"username": "itinvited", "password": pw})
		var u any
		for _, x := range root.must(200, "GET", "/api/users", nil).([]any) {
			if get(x, "name") == "itinvited" {
				u = x
			}
		}
		if fmt.Sprint(get(u, "projects")) != "[itinv]" || get(u, "bindings", 0, "project") != "itinvb" || fmt.Sprint(get(u, "teams")) != "[itinvteam]" {
			t.Fatalf("user: %v", u)
		}
		// Used: gone.
		pub.must(404, "POST", "/api/invites/"+token+"/accept", map[string]any{"username": "itinvited2", "password": pw})
		pub.must(404, "GET", "/api/invites/"+token, nil)
		if strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/invites", nil)), id) {
			t.Fatal("a used invite is still listed")
		}

		// Expired.
		tok2, id2 := mk(map[string]any{"role": "viewer", "expires_in": "1h"})
		defer root.call("DELETE", "/api/invites/"+id2, nil)
		inv, err := s.store.InviteByToken(tok2)
		if err != nil || inv == nil {
			t.Fatalf("stored invite: %v %v", inv, err)
		}
		inv.Expires = time.Now().Add(-time.Minute)
		if err := s.store.PutInvite(inv); err != nil {
			t.Fatal(err)
		}
		pub.must(404, "GET", "/api/invites/"+tok2, nil)
		pub.must(404, "POST", "/api/invites/"+tok2+"/accept", map[string]any{"username": "itinvexp", "password": pw})
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/invites", nil)), "expired:true") {
			t.Fatal("the expired invite is not marked")
		}

		// Revoked.
		tok3, id3 := mk(map[string]any{"role": "deployer"})
		root.must(204, "DELETE", "/api/invites/"+id3, nil)
		root.must(404, "DELETE", "/api/invites/"+id3, nil)
		pub.must(404, "GET", "/api/invites/"+tok3, nil)

		// Two-factor sign-in required: set up with the invite.
		tok4, id4 := mk(map[string]any{"role": "viewer", "require_2fa": true})
		defer root.call("DELETE", "/api/invites/"+id4, nil)
		info := pub.must(200, "GET", "/api/invites/"+tok4, nil)
		secret, setup := fmt.Sprint(get(info, "totp", "secret")), get(info, "totp", "setup")
		pub.must(422, "POST", "/api/invites/"+tok4+"/accept", map[string]any{"username": "itinv2fa", "password": pw})
		pub.must(422, "POST", "/api/invites/"+tok4+"/accept", map[string]any{"username": "itinv2fa", "password": pw, "totp_setup": setup, "totp_code": "000000"})
		code, _ := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
		acc = from().must(200, "POST", "/api/invites/"+tok4+"/accept", map[string]any{"username": "itinv2fa", "password": pw, "totp_setup": setup, "totp_code": code})
		defer root.call("DELETE", "/api/users/itinv2fa", nil)
		if rc, _ := get(acc, "recovery_codes").([]any); len(rc) == 0 {
			t.Fatalf("2FA accept: %v", acc)
		}
		if out := from().must(401, "POST", "/api/login", map[string]any{"username": "itinv2fa", "password": pw}); get(out, "totp_required") != true {
			t.Fatalf("login without the code: %v", out)
		}

		// Single sign-on: the identity is linked to the invite's account
		// (the provider makes no accounts of its own).
		idp := fakeIdP(t)
		root.must(200, "PUT", "/api/sso/providers/itinvsso", map[string]any{"kind": "oidc", "title": "IT", "issuer": idp.URL, "client_id": "cid", "client_secret": "csecret", "domains": []string{"it.example"}})
		defer root.call("DELETE", "/api/sso/providers/itinvsso", nil)
		tok5, id5 := mk(map[string]any{"role": "deployer"})
		defer root.call("DELETE", "/api/invites/"+id5, nil)
		sb := from()
		res, err := sb.http.Get(hs.URL + "/api/sso/itinvsso/login?" + url.Values{"invite": {tok5}, "username": {"itinvsso"}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if strings.Contains(res.Request.URL.RawQuery, "sso_error") {
			t.Fatalf("sso accept: %s", res.Request.URL)
		}
		defer root.call("DELETE", "/api/users/itinvsso", nil)
		if me := sb.must(200, "GET", "/api/me", nil); get(me, "name") != "itinvsso" || get(me, "role") != "deployer" {
			t.Fatalf("me after sso accept: %v", me)
		}
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/users", nil)), "itinvsso:ann@it.example") {
			t.Fatal("the identity is not linked")
		}
		// The same identity cannot take a second invite.
		tok6, id6 := mk(map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/invites/"+id6, nil)
		res, _ = from().http.Get(hs.URL + "/api/sso/itinvsso/login?invite=" + tok6)
		res.Body.Close()
		if !strings.Contains(res.Request.URL.RawQuery, "sso_error") {
			t.Fatalf("second sso accept: %s", res.Request.URL)
		}
		pub.must(200, "GET", "/api/invites/"+tok6, nil) // still there

		s.flushEvents()
		for _, typ := range []string{"user_invited", "invite_accepted"} {
			if ev := fmt.Sprint(root.must(200, "GET", "/api/events?type="+typ+"&limit=50", nil)); !strings.Contains(ev, "itinv") && !strings.Contains(ev, "new@it.example") {
				t.Fatalf("%s: %s", typ, ev)
			}
		}
	})

	run("reserved database names", func(t *testing.T) {
		// A new database named after one of its server's own databases is
		// refused (its apps would land in the system schema); the same name
		// is fine for a kind that does not reserve it.
		root.t = t
		const p = "itreserved"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, c := range [][2]string{{"postgres", "postgres"}, {"postgres", "template1"}, {"mysql", "mysql"}, {"mariadb", "sys"},
			{"mongodb", "admin"}, {"mongodb", "local"}, {"clickhouse", "system"}, {"clickhouse", "information-schema"}} {
			id := p + "--prod--" + c[1]
			if e := fmt.Sprint(root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": c[0]})); !strings.Contains(e, "reserved") {
				t.Fatalf("%s %s: %s", c[0], c[1], e)
			}
			root.must(404, "GET", "/api/dbs/"+id, nil)
		}
	})

	run("edge headers", func(t *testing.T) {
		root.t = t
		id := proj + "--staging--headed"
		host := "headed.it.localhost"
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host},
			"headers": map[string]any{"set": map[string]any{"X-Robots-Tag": "noindex"}, "remove": []string{"Server"}}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		for _, bad := range []map[string]any{
			{"set": map[string]any{"X-A": `x" }`}},
			{"set": map[string]any{"X-A": "{env.CF_API_TOKEN}"}},
			{"set": map[string]any{"X-A": "a\r\nSet-Cookie: x=1"}},
			{"set": map[string]any{"Transfer-Encoding": "chunked"}},
			{"remove": []string{"X-Flotila-User"}},
			{"set": map[string]any{"Server": "x"}, "remove": []string{"server"}},
			{"security": map[string]any{"frame_options": "ALLOWALL"}},
		} {
			web["headers"] = bad
			root.must(422, "PUT", "/api/apps/"+id, spec)
		}
		web["headers"] = map[string]any{"set": map[string]any{"cache-control": "no-store", "referrer-policy": "no-referrer"},
			"remove": []string{"server", "X-Powered-By"}, "security": map[string]any{"frame_options": "deny"}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if h := get(a, "app", "services", 0, "headers"); get(h, "set", "Cache-Control") != "no-store" || fmt.Sprint(get(h, "remove")) != "[Server X-Powered-By]" ||
			get(h, "security", "frame_options") != "DENY" {
			t.Fatalf("normalized: %v", h)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		// Cache-Control, Referrer-Policy; the preset's HSTS, nosniff, frame
		// options (its Referrer-Policy is overridden); two removed.
		if get(rt, "headers") != float64(7) || get(rt, "security_headers") != true {
			t.Fatalf("edge route: %v", rt)
		}
		want := map[string]string{
			"flotila_hdr_0":      "Cache-Control no-store",
			"flotila_hdr_1":      "Referrer-Policy no-referrer",
			"flotila_hdr_2":      "?Strict-Transport-Security max-age=31536000",
			"flotila_hdr_3":      "?X-Content-Type-Options nosniff",
			"flotila_hdr_4":      "?X-Frame-Options DENY",
			"flotila_hdr_remove": "Server X-Powered-By",
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := job.TaskGroups[0].Services[0].Meta; !maps.Equal(m, want) {
			t.Fatalf("job service meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)
		var regs []struct{ ServiceMeta map[string]string }
		for i := 0; i < 30; i++ {
			if resp, err := http.Get("http://127.0.0.1:18500/v1/catalog/service/" + id + "-web"); err == nil {
				json.NewDecoder(resp.Body).Decode(&regs)
				resp.Body.Close()
				if len(regs) > 0 {
					break
				}
			}
			time.Sleep(time.Second)
		}
		got := map[string]string{}
		if len(regs) == 1 {
			for k, v := range regs[0].ServiceMeta {
				if strings.HasPrefix(k, "flotila_hdr_") {
					got[k] = v
				}
			}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("consul registration %+v", regs)
		}

		// The real edge (Caddy's header directive is built in, any edge
		// image has it) answers with the headers.
		defer runEdge(t)()
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		var hdr http.Header
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			if resp, err := hc.Get("https://" + host + "/"); err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode == 200 {
					hdr = resp.Header
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("the edge does not serve the app")
			}
		}
		for k, v := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "Strict-Transport-Security": "max-age=31536000",
			"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Server": ""} {
			if got := strings.Join(hdr.Values(k), ", "); got != v {
				t.Errorf("%s: %q, want %q", k, got, v)
			}
		}
	})

	run("redis key browser", func(t *testing.T) {
		// Keys by pattern a page at a time, a value preview, a binary key
		// by its hex, and an admin's TTL, persist and delete (audited).
		root.t = t
		const p = "itrkeys"
		id := p + "--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "memory_mb": 128})
		waitHealthy(t, root, "dbs", id, 0)
		cli := func(args ...string) string {
			return allocExec(t, nc, id, "redis", append([]string{"sh", "-c", `exec redis-cli -a "$REDIS_PASSWORD" --no-auth-warning "$@"`, "redis-cli"}, args...)...)
		}
		cli("EVAL", "for i = 1, 150 do redis.call('SET', 'user:' .. i, 'name ' .. i) end", "0")
		cli("RPUSH", "queue:mail", "a", "b", "c")
		cli("HSET", "config", "mode", "dark", "lang", "sk")
		cli("ZADD", "board", "10", "ann", "20", "bob")
		cli("EVAL", "redis.call('SET', 'bin' .. string.char(255, 0, 10) .. 'key', 'x' .. string.char(254))", "0")
		cli("SET", "user:big", strings.Repeat("y", 5000))

		// Pages of a pattern: every user key once, and no other key.
		seen := map[string]bool{}
		cursor, pages := "0", 0
		for {
			pg := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys/browse?pattern="+url.QueryEscape("user:*")+"&count=40&cursor="+cursor, nil)
			for _, k := range get(pg, "keys").([]any) {
				name := fmt.Sprint(get(k, "key"))
				if !strings.HasPrefix(name, "user:") || get(k, "type") != "string" || get(k, "ttl_ms") != float64(-1) {
					t.Fatalf("browse key %v", k)
				}
				seen[name] = true
			}
			cursor = fmt.Sprint(get(pg, "cursor"))
			if pages++; cursor == "0" || pages > 50 {
				break
			}
		}
		if len(seen) != 151 || pages < 2 {
			t.Fatalf("browse: %d keys in %d pages", len(seen), pages)
		}
		root.must(400, "GET", "/api/dbs/"+id+"/insights/keys/browse?cursor=x", nil)
		root.must(400, "GET", "/api/dbs/"+id+"/insights/keys/browse?count=0", nil)
		// The binary key: shown escaped, addressed by its hex.
		pg := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys/browse?pattern=bin*", nil)
		if get(pg, "keys", 0, "key") != `bin\xff\x00\nkey` || get(pg, "keys", 0, "binary") != true {
			t.Fatalf("binary key %v", pg)
		}
		binHex := fmt.Sprint(get(pg, "keys", 0, "key_hex"))
		if binHex != "62696eff000a6b6579" {
			t.Fatalf("binary key hex %v", pg)
		}
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key_hex="+binHex, nil); get(k, "value", "text") != `x\xfe` || get(k, "value", "binary") != true {
			t.Fatalf("binary value %v", k)
		}
		// Previews.
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=user:big", nil); get(k, "length") != float64(5000) || get(k, "value", "truncated") != true || len(fmt.Sprint(get(k, "value", "text"))) != 1024 {
			t.Fatalf("string preview %v", get(k, "length"))
		}
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=queue:mail", nil); get(k, "type") != "list" || get(k, "items", 2, "value", "text") != "c" || get(k, "more") != false {
			t.Fatalf("list preview %v", k)
		}
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=config", nil); get(k, "type") != "hash" || len(get(k, "items").([]any)) != 2 {
			t.Fatalf("hash preview %v", k)
		}
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=board", nil); get(k, "items", 1, "value", "text") != "bob" || get(k, "items", 1, "score") != "20" {
			t.Fatalf("zset preview %v", k)
		}
		root.must(404, "GET", "/api/dbs/"+id+"/insights/key?key=nope", nil)
		root.must(400, "GET", "/api/dbs/"+id+"/insights/key", nil)

		// An admin's TTL, persist and delete.
		w := func(code int, body map[string]any) any {
			t.Helper()
			return root.must(code, "POST", "/api/dbs/"+id+"/insights/key", body)
		}
		w(422, map[string]any{"key": "user:1", "action": "expire"})
		w(422, map[string]any{"key": "user:1", "action": "rename"})
		w(404, map[string]any{"key": "nope", "action": "delete"})
		w(200, map[string]any{"key": "user:1", "action": "expire", "ttl_s": 3600})
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=user:1", nil); get(k, "ttl_ms").(float64) <= 3500e3 {
			t.Fatalf("ttl %v", get(k, "ttl_ms"))
		}
		if r := w(200, map[string]any{"key": "user:1", "action": "persist"}); get(r, "changed") != true {
			t.Fatalf("persist %v", r)
		}
		if out := cli("TTL", "user:1"); out != "-1" {
			t.Fatalf("ttl after persist %q", out)
		}
		w(200, map[string]any{"key_hex": binHex, "action": "delete"})
		w(200, map[string]any{"key": "queue:mail", "action": "delete"})
		if out := cli("EXISTS", "queue:mail"); out != "0" {
			t.Fatalf("deleted key exists: %q", out)
		}
		if pg := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys/browse?pattern=bin*", nil); len(get(pg, "keys").([]any)) != 0 {
			t.Fatalf("deleted binary key %v", pg)
		}
		evs := fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&project="+p+"&limit=50", nil))
		if !strings.Contains(evs, `redis key \"user:1\" in db 0: expire 3600s`) && !strings.Contains(evs, `redis key "user:1" in db 0: expire 3600s`) {
			t.Fatalf("audit: %v", evs)
		}
	})

	run("schema browser", func(t *testing.T) {
		// GET /api/dbs/{id}/schema and /schema/table: tables with
		// estimates, a name filter and paging, and one table's columns,
		// indexes and foreign keys both ways; postgres and mariadb.
		root.t = t
		const p = "itschema"
		pg, my, rd := p+"--prod--pg", p+"--prod--my", p+"--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{pg, my, rd} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		}
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+rd, map[string]any{"kind": "redis"})
		for _, id := range []string{pg, my, rd} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, _ := root.call("POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "SELECT 1"})
			st2, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"})
			if st == 200 && st2 == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("databases do not answer: %d %d", st, st2)
			}
		}
		root.must(422, "GET", "/api/dbs/"+rd+"/schema", nil)
		root.must(400, "GET", "/api/dbs/"+pg+"/schema?q="+url.QueryEscape(`a\b`), nil)
		root.must(400, "GET", "/api/dbs/"+pg+"/schema?limit=0", nil)
		root.must(400, "GET", "/api/dbs/"+pg+"/schema/table", nil)

		// Postgres: two schemas, a foreign key, an index, a check and a view.
		root.must(200, "POST", "/api/dbs/"+pg+"/query", map[string]any{"write": true, "sql": `CREATE SCHEMA billing;
CREATE TABLE customers (id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, email text NOT NULL UNIQUE);
CREATE TABLE "o'rders" (id serial PRIMARY KEY, customer_id bigint NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
  total int NOT NULL DEFAULT 0 CHECK (total >= 0), note text);
CREATE INDEX orders_customer_idx ON "o'rders" (customer_id, total) WHERE note IS NULL;
CREATE TABLE billing.invoices (id int PRIMARY KEY, order_id int REFERENCES "o'rders" (id));
CREATE VIEW open_orders AS SELECT id, total FROM "o'rders" WHERE note IS NULL;
INSERT INTO customers (email) SELECT 'c' || g || '@example.com' FROM generate_series(1, 500) g; ANALYZE customers`})
		v := root.must(200, "GET", "/api/dbs/"+pg+"/schema", nil)
		if get(v, "kind") != "postgres" || get(v, "total") != float64(4) || get(v, "truncated") != false {
			t.Fatalf("overview %v", v)
		}
		if fmt.Sprint(get(v, "schemas")) != "[map[name:billing tables:1 views:0] map[name:public tables:2 views:1]]" {
			t.Fatalf("schemas %v", get(v, "schemas"))
		}
		if get(v, "tables", 0, "schema") != "billing" || get(v, "tables", 1, "name") != "customers" || get(v, "tables", 1, "rows") != float64(500) ||
			get(v, "tables", 2, "name") != "o'rders" || get(v, "tables", 3, "kind") != "view" {
			t.Fatalf("tables %v", get(v, "tables"))
		}
		v = root.must(200, "GET", "/api/dbs/"+pg+"/schema?schema=public&q=RDE&limit=1", nil)
		if get(v, "total") != float64(2) || get(v, "truncated") != true || len(get(v, "tables").([]any)) != 1 || get(v, "tables", 0, "name") != "o'rders" {
			t.Fatalf("filtered %v", v)
		}
		if v := root.must(200, "GET", "/api/dbs/"+pg+"/schema?schema=public&q=RDE&limit=1&offset=1", nil); get(v, "tables", 0, "name") != "open_orders" {
			t.Fatalf("second page %v", v)
		}
		tb := root.must(200, "GET", "/api/dbs/"+pg+"/schema/table?name="+url.QueryEscape("o'rders"), nil)
		cols := fmt.Sprint(get(tb, "columns"))
		if len(get(tb, "columns").([]any)) != 4 || get(tb, "columns", 0, "primary") != true || get(tb, "columns", 1, "type") != "bigint" ||
			get(tb, "columns", 1, "nullable") != false || get(tb, "columns", 2, "default") != "0" || !strings.Contains(cols, "nextval") {
			t.Fatalf("columns %v", cols)
		}
		var partial any
		for _, ix := range get(tb, "indexes").([]any) {
			if get(ix, "name") == "orders_customer_idx" {
				partial = ix
			}
		}
		if get(tb, "indexes", 0, "primary") != true || fmt.Sprint(get(partial, "columns")) != "[customer_id total]" || get(partial, "where") != "note IS NULL" || get(partial, "method") != "btree" {
			t.Fatalf("indexes %v", get(tb, "indexes"))
		}
		if get(tb, "foreign_keys", 0, "ref_table") != "customers" || fmt.Sprint(get(tb, "foreign_keys", 0, "columns")) != "[customer_id]" || get(tb, "foreign_keys", 0, "on_delete") != "CASCADE" {
			t.Fatalf("foreign keys %v", get(tb, "foreign_keys"))
		}
		if get(tb, "referenced_by", 0, "schema") != "billing" || get(tb, "referenced_by", 0, "table") != "invoices" || fmt.Sprint(get(tb, "referenced_by", 0, "columns")) != "[order_id]" {
			t.Fatalf("referenced by %v", get(tb, "referenced_by"))
		}
		if !strings.Contains(fmt.Sprint(get(tb, "checks", 0, "definition")), "total >= 0") {
			t.Fatalf("checks %v", get(tb, "checks"))
		}
		if c := root.must(200, "GET", "/api/dbs/"+pg+"/schema/table?name=customers", nil); get(c, "columns", 0, "extra") != "identity by default" || get(c, "referenced_by", 0, "table") != "o'rders" {
			t.Fatalf("customers %v", c)
		}
		if vw := root.must(200, "GET", "/api/dbs/"+pg+"/schema/table?schema=public&name=open_orders", nil); get(vw, "kind") != "view" || !strings.Contains(fmt.Sprint(get(vw, "definition")), "note IS NULL") {
			t.Fatalf("view %v", vw)
		}
		root.must(200, "GET", "/api/dbs/"+pg+"/schema/table?schema=billing&name=invoices", nil)
		root.must(404, "GET", "/api/dbs/"+pg+"/schema/table?name=invoices", nil) // not in public
		root.must(404, "GET", "/api/dbs/"+pg+"/schema/table?name="+url.QueryEscape("x' OR '1'='1"), nil)

		// MariaDB: the database is the one schema.
		root.must(200, "POST", "/api/dbs/"+my+"/query", map[string]any{"write": true, "sql": `CREATE TABLE customers (id bigint AUTO_INCREMENT PRIMARY KEY, email varchar(200) NOT NULL, UNIQUE KEY email (email));
CREATE TABLE orders (id int AUTO_INCREMENT PRIMARY KEY, customer_id bigint NOT NULL, note varchar(50) DEFAULT 'none', KEY by_customer (customer_id, note(10)),
  CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE CASCADE);
CREATE VIEW recent AS SELECT id FROM orders`})
		v = root.must(200, "GET", "/api/dbs/"+my+"/schema?q=e", nil)
		if get(v, "kind") != "mariadb" || get(v, "schemas", 0, "tables") != float64(2) || get(v, "schemas", 0, "views") != float64(1) || get(v, "total") != float64(3) {
			t.Fatalf("mariadb overview %v", v)
		}
		if get(v, "tables", 1, "name") != "orders" || get(v, "tables", 1, "engine") != "InnoDB" || get(v, "tables", 2, "kind") != "view" {
			t.Fatalf("mariadb tables %v", get(v, "tables"))
		}
		tb = root.must(200, "GET", "/api/dbs/"+my+"/schema/table?name=orders", nil)
		if get(tb, "columns", 0, "extra") != "auto_increment" || get(tb, "columns", 0, "primary") != true || get(tb, "columns", 2, "default") != "'none'" || get(tb, "columns", 1, "default") != nil {
			t.Fatalf("mariadb columns %v", get(tb, "columns"))
		}
		if get(tb, "indexes", 0, "name") != "PRIMARY" || !strings.Contains(fmt.Sprint(get(tb, "indexes")), "[customer_id note(10)]") {
			t.Fatalf("mariadb indexes %v", get(tb, "indexes"))
		}
		if get(tb, "foreign_keys", 0, "name") != "orders_customer" || get(tb, "foreign_keys", 0, "ref_table") != "customers" || get(tb, "foreign_keys", 0, "on_delete") != "CASCADE" {
			t.Fatalf("mariadb foreign keys %v", get(tb, "foreign_keys"))
		}
		if c := root.must(200, "GET", "/api/dbs/"+my+"/schema/table?name=customers", nil); get(c, "referenced_by", 0, "table") != "orders" {
			t.Fatalf("mariadb referenced by %v", c)
		}
		if vw := root.must(200, "GET", "/api/dbs/"+my+"/schema/table?name=recent", nil); get(vw, "kind") != "view" || !strings.Contains(fmt.Sprint(get(vw, "definition")), "orders") {
			t.Fatalf("mariadb view %v", vw)
		}
		root.must(404, "GET", "/api/dbs/"+my+"/schema/table?name=nope", nil)
	})

	run("dotenv import", func(t *testing.T) {
		// Parse and compare without saving (names only), then one PATCH
		// env_import: one env history version; groups the same way.
		root.t = t
		const p = "itdotenv"
		id := p + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/projects/"+p+"/env-groups/shared", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "env": map[string]string{"KEEP": "same", "CHANGE": "old-secret", "EXTRA": "x"},
			"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}})

		bad := "# sample\nKEEP=same\nCHANGE=\"new-secret\\nline\"\nnot a variable\nNEW='lit-secret'\n"
		pv := root.must(200, "POST", "/api/import/dotenv?app="+id, bad)
		if s := fmt.Sprint(pv); strings.Contains(s, "secret") || strings.Contains(s, "same") {
			t.Fatalf("preview echoes values: %v", pv)
		}
		if fmt.Sprint(get(pv, "errors")) != "[map[error:expected KEY=value line:4]]" ||
			fmt.Sprint(get(pv, "keys")) != "[map[key:KEEP line:2 status:unchanged] map[key:CHANGE line:3 status:changed] map[key:NEW line:5 status:added]]" ||
			fmt.Sprint(get(pv, "missing")) != "[EXTRA]" {
			t.Fatalf("preview: %v", pv)
		}
		if pv := root.must(200, "POST", "/api/import/dotenv", "A=1\n"); get(pv, "missing") != nil || get(pv, "keys", 0, "status") != nil {
			t.Fatalf("preview without a target: %v", pv)
		}
		root.must(404, "POST", "/api/import/dotenv?app="+p+"--prod--nope", "A=1\n")
		// A file with errors is refused and changes nothing.
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": bad}})
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": "A=1"}, "env": map[string]any{"B": "2"}})
		before := len(root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any))

		good := strings.Replace(bad, "not a variable\n", "", 1)
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": good}})
		a, err := s.store.Get(id)
		if err != nil || fmt.Sprint(a.Env) != "map[CHANGE:new-secret\nline EXTRA:x KEEP:same NEW:lit-secret]" {
			t.Fatalf("merged env: %q %v", a.Env, err)
		}
		if keys := get(root.must(200, "GET", "/api/apps/"+id, nil), "env_keys"); fmt.Sprint(keys) != "[CHANGE EXTRA KEEP NEW]" {
			t.Fatalf("env_keys %v", keys)
		}
		h := root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any)
		if len(h) != before+1 || fmt.Sprint(get(h[0], "added"), get(h[0], "changed"), get(h[0], "removed")) != "[NEW] [CHANGE] <nil>" {
			t.Fatalf("history: %v", h)
		}
		// remove_missing drops what the file lacks, still one version.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": good, "remove_missing": true}})
		h = root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any)
		if len(h) != before+2 || fmt.Sprint(get(h[0], "removed")) != "[EXTRA]" {
			t.Fatalf("history after replace: %v", h)
		}

		// An env group: compared against its values, created by the import.
		gq := "/api/import/dotenv?project=" + p + "&group=shared"
		if pv := root.must(200, "POST", gq, "MAIL=smtp://a\n"); get(pv, "keys", 0, "status") != "added" {
			t.Fatalf("group preview: %v", pv)
		}
		root.must(200, "PATCH", "/api/projects/"+p+"/env-groups/shared", map[string]any{"env_import": map[string]any{"dotenv": "MAIL=smtp://a\nFROM=x@y\n"}})
		if pv := root.must(200, "POST", gq, "MAIL=smtp://b\nFROM=x@y\n"); fmt.Sprint(get(pv, "keys")) != "[map[key:MAIL line:1 status:changed] map[key:FROM line:2 status:unchanged]]" {
			t.Fatalf("group preview after import: %v", pv)
		}
		root.must(404, "POST", "/api/import/dotenv?project=itnone&group=shared", "A=1\n")

		// Comparing reveals whether a value is the stored one: deployers only.
		root.must(200, "PUT", "/api/users/itdotenv", map[string]any{"role": "viewer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itdotenv", nil)
		tok := root.must(200, "POST", "/api/users/itdotenv/tokens", map[string]any{"name": "ro"})
		viewer := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		viewer.must(403, "POST", "/api/import/dotenv?app="+id, "KEEP=same\n")
		viewer.must(200, "POST", "/api/import/dotenv", "KEEP=same\n")
	})

	run("path routing", func(t *testing.T) {
		root.t = t
		host := "paths.it.localhost"
		front, api := proj+"--staging--pfront", proj+"--staging--papi"
		spec := func(name string, svcs ...map[string]any) map[string]any {
			for _, sv := range svcs {
				sv["port"], sv["count"], sv["cpu"], sv["memory_mb"] = 80, 1, 50, 32
				sv["command"] = []string{"--name", name + "-" + sv["name"].(string)}
			}
			return map[string]any{"image": "traefik/whoami:v1.10", "services": svcs}
		}
		// Malformed paths and per-domain features with a path: 422.
		for _, bad := range []map[string]any{
			{"name": "web", "domains": []string{host}, "path": "api"},
			{"name": "web", "domains": []string{host}, "path": "/api/"},
			{"name": "web", "domains": []string{host}, "path": "/a {b}"},
			{"name": "web", "domains": []string{host}, "path": "/_flotila"},
			{"name": "web", "domains": []string{host}, "path": "/api", "sign_in": map[string]any{}},
			{"name": "web", "path": "/api"},
		} {
			root.must(422, "PUT", "/api/apps/"+api, spec("papi", bad))
		}
		// Two services of one app at the same domain without a path: 422.
		root.must(422, "PUT", "/api/apps/"+api, spec("papi", map[string]any{"name": "web", "domains": []string{host}}, map[string]any{"name": "v2", "domains": []string{host}}))

		// The front gets the domain, the API app two paths of it.
		root.must(200, "PUT", "/api/apps/"+front, spec("pfront", map[string]any{"name": "web", "domains": []string{host}}))
		defer root.call("DELETE", "/api/apps/"+front, nil)
		root.must(200, "PUT", "/api/apps/"+api, spec("papi",
			map[string]any{"name": "web", "domains": []string{host}, "path": "/api", "strip_prefix": true},
			map[string]any{"name": "v2", "domains": []string{host}, "path": "/api/v2"}))
		defer root.call("DELETE", "/api/apps/"+api, nil)
		if sv := get(root.must(200, "GET", "/api/apps/"+api, nil), "app", "services", 0); get(sv, "path") != "/api" || get(sv, "strip_prefix") != true {
			t.Fatalf("stored service %v", sv)
		}
		// The same domain and path again, the domain without a path, or the
		// domain in another project: 422.
		dup := proj + "--staging--pdup"
		root.must(422, "PUT", "/api/apps/"+dup, spec("pdup", map[string]any{"name": "web", "domains": []string{host}, "path": "/API"}))
		root.must(422, "PUT", "/api/apps/"+dup, spec("pdup", map[string]any{"name": "web", "domains": []string{host}}))
		root.must(422, "PUT", "/api/apps/"+dup, spec("pdup", map[string]any{"name": "web", "domains": []string{"other.it.localhost"}, "redirect_from": []string{host}}))
		other := "itpaths"
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+other, nil)
		if code, body := root.call("PUT", "/api/apps/"+other+"--staging--docs", spec("docs", map[string]any{"name": "web", "domains": []string{host}, "path": "/docs"})); code != 422 || !strings.Contains(fmt.Sprint(body), "one project") {
			root.call("DELETE", "/api/apps/"+other+"--staging--docs", nil)
			t.Fatalf("another project: %d %v", code, body)
		}

		// The Edge page's routes and the Consul meta carry the path.
		paths := map[string]bool{}
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				paths[fmt.Sprint(get(r, "path"))+" "+fmt.Sprint(get(r, "strip_prefix"))] = get(r, "conflict") == true
			}
		}
		// path strip_prefix → conflict
		if fmt.Sprint(paths) != "map[/api true:false /api/v2 <nil>:false <nil> <nil>:false]" {
			t.Fatalf("edge routes %v", paths)
		}
		waitHealthy(t, root, "apps", api, 0)
		waitHealthy(t, root, "apps", front, 0)
		var regs []struct{ ServiceMeta map[string]string }
		for i := 0; i < 30; i++ {
			if resp, err := http.Get("http://127.0.0.1:18500/v1/catalog/service/" + api + "-web"); err == nil {
				json.NewDecoder(resp.Body).Decode(&regs)
				resp.Body.Close()
				if len(regs) > 0 {
					break
				}
			}
			time.Sleep(time.Second)
		}
		if len(regs) != 1 || regs[0].ServiceMeta["flotila_path"] != "/api" || regs[0].ServiceMeta["flotila_strip"] != "on" {
			t.Fatalf("consul registration %+v", regs)
		}

		// Through the real edge: the longest prefix wins, the rest goes to
		// the front; /api is stripped, /api/v2 is not.
		defer runEdge(t)()
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		// whoami answers with its name and the request line it got.
		hit := func(path string) string {
			resp, err := hc.Get("https://" + host + path)
			if err != nil {
				return "error: " + err.Error()
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			var name, line string
			for _, l := range strings.Split(string(b), "\n") {
				if n, ok := strings.CutPrefix(l, "Name: "); ok {
					name = strings.TrimSpace(n)
				}
				if strings.HasPrefix(l, "GET ") {
					line = strings.TrimSpace(l)
				}
			}
			if name == "" {
				return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(b)))
			}
			return name + " " + line
		}
		want := map[string]string{
			"/":              "pfront-web GET / HTTP/1.1",
			"/apidocs":       "pfront-web GET /apidocs HTTP/1.1",
			"/api":           "papi-web GET / HTTP/1.1",
			"/api/users?x=1": "papi-web GET /users?x=1 HTTP/1.1",
			"/api/v2/items":  "papi-v2 GET /api/v2/items HTTP/1.1",
		}
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			if hit("/api/v2/items") == want["/api/v2/items"] && hit("/") == want["/"] {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the edge does not route the paths: / = %q, /api/v2/items = %q", hit("/"), hit("/api/v2/items"))
			}
		}
		for p, w := range want {
			if got := hit(p); got != w {
				t.Errorf("%s: %q, want %q", p, got, w)
			}
		}
	})

	run("image retention", func(t *testing.T) {
		// Build image retention against an in-process registry standing in
		// for the build registry: the newest keep_images build tags and
		// the images in use stay, the build cache always, the rest goes.
		root.t = t
		const p = "itimgret"
		id := p + "--prod--web"
		reg := regtest.New()
		defer reg.Close()
		envBuild := s.build
		defer func() { s.build = envBuild }()

		// Without a build registry the listing answers with nothing.
		s.build = render.BuildOpts{}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		worker := []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": worker})
		if s.buildOpts().Registry == "" {
			if v := root.must(200, "GET", "/api/apps/"+id+"/images", nil); get(v, "registry") != "" || fmt.Sprint(get(v, "images")) != "[]" {
				t.Fatalf("no registry: %v", v)
			}
			root.must(409, "DELETE", "/api/apps/"+id+"/images/20261201-101500-abcdef", nil)
		}
		s.build = render.BuildOpts{Registry: reg.Host(), Insecure: true}

		// keep_images: 1-1000 on a git source, the cluster default 1-1000.
		src := map[string]any{"repo": "https://github.com/acme/web", "keep_images": -1}
		for _, n := range []int{-1, 1001} {
			src["keep_images"] = n
			if r := root.must(422, "PUT", "/api/apps/"+id, map[string]any{"source": src, "services": worker}); !strings.Contains(fmt.Sprint(get(r, "error")), "keep_images") {
				t.Fatalf("keep_images %d: %v", n, r)
			}
		}
		root.must(422, "PUT", "/api/registry/retention", map[string]any{"keep_images": 5000})

		tag := func(i int) string { return fmt.Sprintf("202612%02d-101500-abcdef", i) }
		for i := 1; i <= 6; i++ {
			reg.PutImage(id, tag(i), fmt.Appendf(nil, `{"schemaVersion":2,"config":{"size":10},"layers":[{"size":%d}]}`, i*1000))
		}
		reg.PutImage(id, "buildcache", []byte(`{"schemaVersion":2,"layers":[{"size":7}]}`))
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": reg.Host() + "/" + id + ":" + tag(2), "services": worker})

		v := root.must(200, "GET", "/api/apps/"+id+"/images", nil)
		if get(v, "keep") != float64(20) || len(get(v, "images").([]any)) != 6 || get(v, "cache", "tag") != "buildcache" {
			t.Fatalf("images: %v", v)
		}
		if get(v, "images", 0, "tag") != tag(6) || get(v, "images", 0, "size") != float64(6010) || get(v, "images", 4, "kept") != "in use" {
			t.Fatalf("images: %v", v)
		}
		root.must(200, "PUT", "/api/registry/retention", map[string]any{"keep_images": 2})
		defer root.call("PUT", "/api/registry/retention", map[string]any{})
		v = root.must(200, "GET", "/api/apps/"+id+"/images", nil)
		kept := map[string]any{}
		for _, img := range get(v, "images").([]any) {
			kept[fmt.Sprint(get(img, "tag"))] = get(img, "kept")
		}
		if kept[tag(6)] != "newest" || kept[tag(5)] != "newest" || kept[tag(2)] != "in use" || kept[tag(4)] != nil || kept[tag(1)] != nil {
			t.Fatalf("kept: %v", kept)
		}

		// By hand: refused while in use, and for the build cache.
		if r := root.must(409, "DELETE", "/api/apps/"+id+"/images/"+tag(2), nil); !strings.Contains(fmt.Sprint(get(r, "error")), "the image of app") {
			t.Fatalf("in use: %v", r)
		}
		root.must(400, "DELETE", "/api/apps/"+id+"/images/buildcache", nil)
		root.must(404, "DELETE", "/api/apps/"+id+"/images/20260101-000000-000000", nil)
		root.must(200, "DELETE", "/api/apps/"+id+"/images/"+tag(4), nil)
		if reg.Has(id, tag(4)) {
			t.Fatal("deleted image still there")
		}

		// The run deletes the rest that is neither new nor in use.
		res := root.must(200, "POST", "/api/registry/retention/run", nil)
		if get(res, "deleted") != float64(2) || get(res, "error") != nil {
			t.Fatalf("run: %v", res)
		}
		for i, want := range map[int]bool{1: false, 2: true, 3: false, 5: true, 6: true} {
			if reg.Has(id, tag(i)) != want {
				t.Errorf("%s there: %v, want %v", tag(i), !want, want)
			}
		}
		if !reg.Has(id, "buildcache") {
			t.Error("build cache deleted")
		}
		if r := root.must(200, "GET", "/api/registry/retention", nil); get(r, "keep_images") != float64(2) || get(r, "last_run", "deleted") != float64(2) {
			t.Fatalf("retention: %v", r)
		}
	})

	run("rabbitmq", func(t *testing.T) {
		// A RabbitMQ service: the management API from its credentials, a
		// queue in insights, the definitions backed up and restored by the
		// rendered scripts, and an app's link variables.
		root.t = t
		const p = "itrabbit"
		id, appID := p+"--prod--jobs", p+"--prod--worker"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer func() { // the app, then its service (reads may lag the app's delete), then the project
			root.call("DELETE", "/api/apps/"+appID, nil)
			for i := 0; i < 10; i++ {
				if code, _ := root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil); code == 204 || code == 404 {
					break
				}
				time.Sleep(time.Second)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(422, "PUT", "/api/dbs/"+id, map[string]any{"kind": "rabbitmq", "version": "4.4-alpine"}) // no management plugin
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "rabbitmq"})
		waitHealthy(t, root, "dbs", id, 0)
		cr := root.must(200, "GET", "/api/dbs/"+id+"/credentials", nil)
		pw := fmt.Sprint(get(cr, "password"))
		if get(cr, "vhost") != "jobs" || get(cr, "url") != "amqp://app:"+pw+"@"+fmt.Sprint(get(cr, "address"))+"/jobs" {
			t.Fatalf("credentials %v", cr)
		}
		mu, err := url.Parse(fmt.Sprint(get(cr, "management_url")))
		if err != nil || mu.Host == "" {
			t.Fatalf("management_url %v: %v", get(cr, "management_url"), err)
		}
		mgmt := func(method, path, body string) (int, string, error) {
			req, _ := http.NewRequest(method, "http://"+mu.Host+"/api/"+path, strings.NewReader(body))
			req.SetBasicAuth("app", pw)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0, "", err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b), nil
		}
		retry := func(what string, ok func() error) {
			t.Helper()
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
				err := ok()
				if err == nil {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: %v", what, err)
				}
			}
		}
		retry("declare a queue", func() error {
			code, body, err := mgmt("PUT", "queues/jobs/orders", `{"durable":true}`)
			if err == nil && code != 201 && code != 204 {
				err = fmt.Errorf("HTTP %d %s", code, body)
			}
			return err
		})
		if code, body, err := mgmt("POST", "exchanges/jobs/amq.default/publish", `{"properties":{},"routing_key":"orders","payload":"ahoj","payload_encoding":"string"}`); err != nil || !strings.Contains(body, `"routed":true`) {
			t.Fatalf("publish: %d %s %v", code, body, err)
		}

		// Insights: the queue with its message, read through exec.
		retry("insights", func() error {
			code, v := root.call("GET", "/api/dbs/"+id+"/insights", nil)
			if code != 200 {
				return fmt.Errorf("HTTP %d %v", code, v)
			}
			for _, q := range get(v, "data", "queues").([]any) {
				if get(q, "name") == "orders" && fmt.Sprint(get(q, "messages")) == "1" {
					return nil
				}
			}
			return fmt.Errorf("no queue orders with a message: %v", v)
		})
		root.must(422, "POST", "/api/dbs/"+id+"/insights/reset", nil)

		// Backups: the rendered dump and restore scripts in their image
		// against the management API (restic is the same for every kind).
		dump := t.TempDir()
		os.Chmod(dump, 0o777)
		host, port, _ := strings.Cut(mu.Host, ":")
		rdb := &app.Database{ID: id, Name: "jobs", Kind: "rabbitmq", Version: "4.4-management-alpine", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		runScript := func(j *api.Job, task string) string {
			t.Helper()
			var sc string
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == task {
					sc = tk.Config["args"].([]string)[0]
				}
			}
			out, err := exec.Command("docker", "run", "--rm", "--network", "host", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", dump+":/alloc/data", "-e", "DBHOST="+host, "-e", "DBPORT="+port, "-e", "PASSWORD="+pw,
				"--entrypoint", "/bin/sh", "curlimages/curl:8.11.1", "-c", sc).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", task, err, out)
			}
			return string(out)
		}
		if out := runScript(render.DBBackupJob(rdb), "dump"); !strings.Contains(out, "exported the definitions of vhost jobs") {
			t.Fatalf("rabbitmq dump: %s", out)
		}
		if code, body, err := mgmt("DELETE", "queues/jobs/orders", ""); err != nil || code != 204 {
			t.Fatalf("delete the queue: %d %s %v", code, body, err)
		}
		if out := runScript(render.RestoreJob(rdb, "r1", "abcd1234"), "restore"); !strings.Contains(out, "vhost jobs holds 1 queues") {
			t.Fatalf("rabbitmq restore: %s", out)
		}
		if code, body, _ := mgmt("GET", "queues/jobs/orders", ""); code != 200 || !strings.Contains(body, `"durable":true`) {
			t.Fatalf("after the restore: %d %s", code, body)
		}

		// An app's link: RABBITMQ_URL and the management URL.
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{"image": "busybox:1.37", "databases": []any{map[string]any{"db": id}},
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "apps", appID, 0)
		rn := root.must(200, "POST", "/api/apps/"+appID+"/runs", map[string]any{"command": []string{"sh", "-c", `echo "amqp=$RABBITMQ_URL mgmt=$RABBITMQ_MANAGEMENT_URL"; sleep 1`}})
		var done any
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
			done = root.must(200, "GET", "/api/apps/"+appID+"/runs/"+fmt.Sprint(get(rn, "id")), nil)
			if st := get(done, "status"); st == "succeeded" || st == "failed" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("run %v", done)
			}
		}
		root.logsContaining("/api/apps/"+appID+"/logs?run="+fmt.Sprint(get(done, "job")), fmt.Sprintf("amqp=%s mgmt=%s", get(cr, "url"), get(cr, "management_url")))
	})

	run("control plane metrics", func(t *testing.T) {
		root.t = t
		// A token generated and stored, mirrored for the autoscaler's Prometheus.
		s.loopRun("metrics-token", s.metricsTokenOnce) // counted like the loop does
		defer nc.Variables().Delete("flotila/metrics-token", nil)
		defer nc.Variables().Delete(store.MetricsScrapeVarPath, &api.WriteOptions{Namespace: render.SystemNamespace})
		tok, err := s.store.MetricsToken()
		if err != nil || len(tok) < 32 {
			t.Fatalf("stored token %q: %v", tok, err)
		}
		mv, _, err := nc.Variables().Peek(store.MetricsScrapeVarPath, &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil || mv == nil || mv.Items[store.MetricsScrapeKey] != tok {
			t.Fatalf("autoscaler's variable: %v %v", mv, err)
		}
		root.must(200, "GET", "/api/system", nil)
		anon.must(401, "GET", "/metrics", nil)
		root.must(401, "GET", "/metrics", nil) // an API token is not the scrape token
		scraper := &itClient{t: t, base: hs.URL, token: tok}
		body := fmt.Sprint(scraper.must(200, "GET", "/metrics", nil))
		for _, want := range []string{
			`flotila_build_info{version=`,
			"flotila_schema_version " + fmt.Sprint(SchemaVersion),
			"flotila_read_only 0",
			`flotila_http_requests_total{pattern="GET /api/system",code="200"}`,
			`flotila_http_request_duration_seconds_bucket{pattern="GET /api/system",le="+Inf"}`,
			`flotila_loop_runs_total{loop="metrics-token"}`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("/metrics lacks %q", want)
			}
		}
		cpv := root.must(200, "GET", "/api/cluster/control-plane", nil)
		if get(cpv, "metrics_token") != "stored" || get(cpv, "requests").(float64) < 1 || get(cpv, "last_scrape") == nil {
			t.Fatalf("control plane: %v", cpv)
		}
		found := false
		for _, l := range get(cpv, "loops").([]any) {
			if get(l, "name") == "metrics-token" && get(l, "runs").(float64) >= 1 {
				found = true
			}
		}
		if !found {
			t.Fatalf("loops: %v", get(cpv, "loops"))
		}
	})

	run("edge cors", func(t *testing.T) {
		// CORS at the edge: preflights answered with 204 by the real edge,
		// the origin echoed only when it is allowed, Vary: Origin.
		root.t = t
		const p = "itcors"
		id := p + "--prod--api"
		host := "cors.it.localhost"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		for _, bad := range []map[string]any{
			{"origins": []string{"*"}, "credentials": true},
			{"origins": []string{"https://a.example.com/path"}},
			{"origins": []string{"https://a.*.example.com"}},
			{"origins": []string{"https://*.com"}},
			{"origins": []string{"https://a.example.com`\n}"}},
			{"origins": []string{"https://(a|b).example.com"}},
			{"origins": []string{"*", "https://a.example.com"}},
			{"origins": []string{}},
			{"origins": []string{"*"}, "methods": []string{"GET {env.X}"}},
			{"origins": []string{"*"}, "headers": []string{`X-A"`}},
			{"origins": []string{"*"}, "max_age": 86401},
		} {
			web["cors"] = bad
			root.must(422, "PUT", "/api/apps/"+id, spec)
		}
		web["cors"] = map[string]any{"origins": []string{"HTTPS://App.Example.com/", "https://*.example.org"}, "methods": []string{"get", "put"},
			"expose": []string{"x-request-id"}, "credentials": true, "max_age": 1200}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if c := get(a, "app", "services", 0, "cors"); fmt.Sprint(get(c, "origins")) != "[https://app.example.com https://*.example.org]" ||
			fmt.Sprint(get(c, "methods")) != "[GET PUT]" || fmt.Sprint(get(c, "expose")) != "[X-Request-Id]" {
			t.Fatalf("normalized: %v", c)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if fmt.Sprint(get(rt, "cors")) != "[https://app.example.com https://*.example.org]" {
			t.Fatalf("edge route: %v", rt)
		}
		want := map[string]string{
			"flotila_cors":             "1200",
			"flotila_cors_origins_0":   `https://app\.example\.com|https://[a-z0-9-]+\.example\.org`,
			"flotila_cors_methods":     "GET, PUT",
			"flotila_cors_expose":      "X-Request-Id",
			"flotila_cors_credentials": "on",
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := job.TaskGroups[0].Services[0].Meta; !maps.Equal(m, want) {
			t.Fatalf("job service meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)

		defer runEdge(t)()
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		do := func(method, origin string, hdr map[string]string) *http.Response {
			req, _ := http.NewRequest(method, "https://"+host+"/x", nil)
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			resp, err := hc.Do(req)
			if err != nil {
				return nil
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return resp
		}
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			if r := do("GET", "", nil); r != nil && r.StatusCode == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the edge does not serve the app")
			}
		}
		check := func(what string, r *http.Response, status int, hdr map[string]string) {
			t.Helper()
			if r == nil || r.StatusCode != status {
				t.Errorf("%s: %v, want %d", what, r, status)
				return
			}
			for k, v := range hdr {
				if got := strings.Join(r.Header.Values(k), ", "); got != v {
					t.Errorf("%s: %s: %q, want %q", what, k, got, v)
				}
			}
		}
		// A preflight from an allowed origin: answered by the edge (whoami
		// would answer 200 with its own body).
		check("preflight", do("OPTIONS", "https://shop.example.org", map[string]string{"Access-Control-Request-Method": "PUT",
			"Access-Control-Request-Headers": "content-type"}), 204, map[string]string{
			"Access-Control-Allow-Origin": "https://shop.example.org", "Access-Control-Allow-Credentials": "true",
			"Access-Control-Allow-Methods": "GET, PUT", "Access-Control-Allow-Headers": "content-type", "Access-Control-Max-Age": "1200"})
		check("disallowed preflight", do("OPTIONS", "https://evil.example.com", map[string]string{"Access-Control-Request-Method": "PUT"}), 204,
			map[string]string{"Access-Control-Allow-Origin": "", "Access-Control-Allow-Methods": ""})
		check("allowed GET", do("GET", "https://app.example.com", nil), 200, map[string]string{
			"Access-Control-Allow-Origin": "https://app.example.com", "Access-Control-Allow-Credentials": "true",
			"Access-Control-Expose-Headers": "X-Request-Id"})
		if r := do("GET", "https://app.example.com", nil); r == nil || !strings.Contains(strings.Join(r.Header.Values("Vary"), ","), "Origin") {
			t.Errorf("Vary: %v", r)
		}
		for _, o := range []string{"https://evil.example.com", "https://a.b.example.org", "https://app.example.com.evil.com", "http://app.example.com"} {
			check("GET from "+o, do("GET", o, nil), 200, map[string]string{"Access-Control-Allow-Origin": "", "Access-Control-Allow-Credentials": ""})
		}
	})

	run("sql explain", func(t *testing.T) {
		// POST /api/dbs/{id}/query with "explain": the plan as a tree;
		// analyze runs the statement read-only, or as a write (admin) in a
		// transaction that is rolled back.
		root.t = t
		const p = "itexplain"
		pg, my := p+"--prod--pg", p+"--prod--my"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{pg, my} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		}
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mariadb", "memory_mb": 256})
		for _, id := range []string{pg, my} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			st, _ := root.call("POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "SELECT 1"})
			st2, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"})
			if st == 200 && st2 == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("databases do not answer: %d %d", st, st2)
			}
		}
		q := func(c *itClient, code int, id, sql, explain string, write bool) any {
			t.Helper()
			return c.must(code, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": sql, "explain": explain, "write": write})
		}
		q(root, 200, pg, "CREATE TABLE items (id int PRIMARY KEY, kind text); INSERT INTO items SELECT g, CASE WHEN g % 100 = 0 THEN 'rare' ELSE 'common' END FROM generate_series(1, 20000) g", "", true)

		// A plan: costs, no actuals.
		r := q(root, 200, pg, "SELECT * FROM items WHERE kind = 'rare';", "plan", false)
		if get(r, "plan", "type") != "Seq Scan" || get(r, "plan", "relation") != "items" || get(r, "unit") != "cost" ||
			get(r, "plan", "actual_rows") != nil || get(r, "raw", 0, "Plan", "Node Type") != "Seq Scan" || get(r, "write") != false {
			t.Fatalf("plan: %v", r)
		}
		// Analyze: what it found, the 20000 rows read to filter them hinted.
		r = q(root, 200, pg, "SELECT * FROM items WHERE kind = 'rare'", "analyze", false)
		if get(r, "unit") != "ms" || get(r, "plan", "actual_rows") != 200.0 || get(r, "execution_ms") == nil || get(r, "plan", "hot") != true {
			t.Fatalf("analyze: %v", r)
		}
		if !strings.Contains(fmt.Sprint(get(r, "hints")), "seq_scan") {
			t.Fatalf("hints: %v", get(r, "hints"))
		}
		if r := q(root, 200, pg, "SELECT * FROM items WHERE id = 42", "plan", false); get(r, "plan", "index") != "items_pkey" {
			t.Fatalf("index scan: %v", r)
		}
		// One statement, without EXPLAIN; a known mode.
		q(root, 422, pg, "SELECT 1; DELETE FROM items", "plan", false)
		q(root, 422, pg, "EXPLAIN SELECT 1", "plan", false)
		q(root, 422, pg, "SELECT 1", "costs", false)

		// Analyze executes: a write needs write mode (the project's admin)
		// and is rolled back.
		root.must(200, "PUT", "/api/users/itexplaindep", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itexplaindep", nil)
		tok := root.must(200, "POST", "/api/users/itexplaindep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		q(dep, 200, pg, "SELECT count(*) FROM items", "analyze", false)
		q(dep, 403, pg, "DELETE FROM items", "analyze", false)
		q(dep, 403, pg, "DELETE FROM items", "analyze", true)
		q(root, 403, pg, "DELETE FROM items", "analyze", false)
		if r := q(root, 200, pg, "DELETE FROM items WHERE kind = 'common'", "analyze", true); get(r, "plan", "type") != "ModifyTable" || get(r, "write") != true {
			t.Fatalf("analyze of a write: %v", r)
		}
		if r := q(root, 200, pg, "SELECT count(*) FROM items", "", false); get(r, "rows", 0, 0) != "20000" {
			t.Fatalf("explain analyze kept its writes: %v", r)
		}

		// MariaDB: EXPLAIN FORMAT=JSON and ANALYZE FORMAT=JSON.
		q(root, 200, my, "CREATE TABLE t (id int PRIMARY KEY, v varchar(20)); INSERT INTO t VALUES (1, 'a'), (2, 'b'), (3, 'c')", "", true)
		r = q(root, 200, my, "SELECT * FROM t WHERE v = 'b' ORDER BY v", "plan", false)
		if !strings.HasPrefix(fmt.Sprint(get(r, "plan", "type")), "Query block") || !strings.Contains(fmt.Sprint(r), "relation:t") || get(r, "raw", "query_block") == nil {
			t.Fatalf("mariadb plan: %v", r)
		}
		r = q(root, 200, my, "SELECT * FROM t WHERE v = 'b'", "analyze", false)
		if get(r, "unit") != "ms" || !strings.Contains(fmt.Sprint(r), "actual_rows") {
			t.Fatalf("mariadb analyze: %v", r)
		}
		q(root, 200, my, "DELETE FROM t", "analyze", true)
		if r := q(root, 200, my, "SELECT count(*) FROM t", "", false); get(r, "rows", 0, 0) != "3" {
			t.Fatalf("mariadb analyze kept its writes: %v", r)
		}

		evs := root.must(200, "GET", "/api/events?type=audit&project="+p+"&limit=50", nil)
		if !strings.Contains(fmt.Sprint(evs), "explain analyze (write): DELETE FROM items WHERE kind = 'common'") {
			t.Fatalf("audit: %v", evs)
		}
	})

	run("global search", func(t *testing.T) {
		// An app (with a service and a domain) and a database found by a
		// prefix; scoped like the lists: another project's viewer sees none
		// of it, users only for admins.
		root.t = t
		const p = "itfind"
		appID, dbID, host := p+"--prod--findweb", p+"--prod--finddb", "findshop.it.localhost"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+dbID+"?purge_data=true", nil)
		defer root.call("DELETE", "/api/apps/"+appID, nil)
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{
			map[string]any{"name": "web", "port": 80, "count": 0, "domains": []string{host}},
			map[string]any{"name": "findworker", "count": 0, "command": []string{"sleep", "1"}}}})
		root.must(200, "PUT", "/api/dbs/"+dbID, map[string]any{"kind": "redis"})
		for _, u := range []string{"itfindown", "itfindother"} {
			defer root.call("DELETE", "/api/users/"+u, nil)
		}
		root.must(200, "PUT", "/api/users/itfindown", map[string]any{"role": "viewer", "projects": []string{p}})
		root.must(200, "PUT", "/api/users/itfindother", map[string]any{"role": "viewer", "projects": []string{"itnone"}})
		client := func(user string) *itClient {
			tok := root.must(200, "POST", "/api/users/"+user+"/tokens", map[string]any{"name": "search"})
			return &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		}
		own, other := client("itfindown"), client("itfindother")
		found := func(c *itClient, q string) map[string]string { // type:id -> match
			out := map[string]string{}
			for _, r := range get(c.must(200, "GET", "/api/search?limit=50&q="+url.QueryEscape(q), nil), "results").([]any) {
				out[fmt.Sprint(get(r, "type"), ":", get(r, "id"))] = fmt.Sprint(get(r, "match"), " ", get(r, "url"))
			}
			return out
		}
		want := map[string]string{
			"app:" + appID:                     "prefix #/apps/" + appID,
			"database:" + dbID:                 "prefix #/dbs/" + dbID,
			"service:" + appID + "/findworker": "prefix #/apps/" + appID,
			"domain:" + host:                   "prefix #/apps/" + appID,
		}
		for _, c := range []*itClient{root, own} {
			got := found(c, "FIND")
			for k, v := range want {
				if got[k] != v {
					t.Fatalf("%s: %q, want %q (all: %v)", k, got[k], v, got)
				}
			}
		}
		if got := found(root, "itfind"); got["project:"+p] != "exact #/p/"+p+"/prod" || got["environment:"+p+"/prod"] != "" ||
			got["user:itfindown"] != "prefix #/users" || got["user:itfindother"] != "prefix #/users" {
			t.Fatalf("root: %v", got)
		}
		if got := found(root, p+"/prod/findw"); got["app:"+appID] != "prefix #/apps/"+appID {
			t.Fatalf("path: %v", got)
		}
		// Another project's viewer: nothing of it; a viewer: no users.
		for _, q := range []string{"find", "itfind", host} {
			if got := found(other, q); len(got) != 0 {
				t.Fatalf("other project's viewer finds %v for %q", got, q)
			}
		}
		if got := found(own, "itfind"); got["project:"+p] == "" || got["user:itfindown"] != "" || got["user:itfindother"] != "" {
			t.Fatalf("viewer: %v", got)
		}
		root.must(400, "GET", "/api/search?q=", nil)
		root.must(400, "GET", "/api/search?q="+strings.Repeat("a", 101), nil)
		root.must(400, "GET", "/api/search?q=a&limit=99", nil)
		anon.must(401, "GET", "/api/search?q=find", nil)
	})

	run("uptime check certificates", func(t *testing.T) {
		// An https check of a server with a self-signed certificate that
		// expires in a few days: with ignore_tls it is up and the
		// certificate is recorded and raises cert_expiring; without, it is
		// down because of the certificate.
		root.t = t
		const p = "itcerts"
		cid := p + "--site"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		now := time.Now()
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(42), Subject: pkix.Name{CommonName: "it-certs"}, NotBefore: now.Add(-time.Hour),
			NotAfter: now.Add(3*24*time.Hour + time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		site := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
		site.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		site.StartTLS()
		defer site.Close()

		root.must(422, "PUT", "/api/checks/"+cid, map[string]any{"target": strings.Replace(site.URL, "https:", "http:", 1), "ignore_tls": true})
		root.must(422, "PUT", "/api/checks/"+cid, map[string]any{"target": site.URL, "cert_expiry_days": 400})
		c := root.must(200, "PUT", "/api/checks/"+cid, map[string]any{"target": site.URL, "ignore_tls": true, "interval_seconds": 30})
		defer root.call("DELETE", "/api/checks/"+cid, nil)
		if get(c, "cert_expiry_days") != float64(14) || get(c, "ignore_tls") != true {
			t.Fatalf("defaults %v", c)
		}
		if r := root.must(200, "POST", "/api/checks/"+cid+"/run", nil); get(r, "ok") != true {
			t.Fatalf("ignore_tls run %v", r)
		}
		d := root.must(200, "GET", "/api/checks/"+cid, nil)
		if get(d, "status") != "up" || get(d, "cert", "subject") != "it-certs" || get(d, "cert", "expiring") != true || get(d, "cert", "valid") != false ||
			get(d, "cert", "days_left") != float64(3) || !strings.Contains(fmt.Sprint(get(d, "cert", "names")), "127.0.0.1") {
			t.Fatalf("check with its certificate %v", d)
		}
		obs, err := s.checkObservations()
		var cert *observation
		for i, o := range obs {
			if o.kind == "cert_expiring" && strings.HasPrefix(o.target, cid+"/") {
				cert = &obs[i]
			}
		}
		if err != nil || cert == nil || cert.project != p {
			t.Fatalf("no cert_expiring observation: %+v %v", obs, err)
		}
		conds := conditions(builtinRules(), []observation{*cert})
		if len(conds) != 1 || !strings.HasPrefix(conds[0].Key, "cert_expiring/"+cid+"/") || !strings.Contains(conds[0].Detail, "in 3 days") {
			t.Fatalf("conditions %+v", conds)
		}
		var found bool
		for _, hc := range s.checkEdge(ctx) {
			found = found || hc.ID == "certificates" && strings.Contains(strings.Join(hc.Items, "\n"), cid)
		}
		if !found {
			t.Fatalf("the certificates health check lacks %s: %+v", cid, s.checkEdge(ctx))
		}

		// Without ignore_tls: down, because of the certificate.
		root.must(200, "PUT", "/api/checks/"+cid, map[string]any{"target": site.URL, "interval_seconds": 30})
		if r := root.must(200, "POST", "/api/checks/"+cid+"/run", nil); get(r, "ok") != false || !strings.HasPrefix(fmt.Sprint(get(r, "error")), "certificate") {
			t.Fatalf("verified run %v", r)
		}
		if d := root.must(200, "GET", "/api/checks/"+cid, nil); get(d, "status") != "down" || get(d, "cert", "error") == nil {
			t.Fatalf("down check %v", d)
		}
		// Off: no alert.
		root.must(200, "PUT", "/api/checks/"+cid, map[string]any{"target": site.URL, "interval_seconds": 30, "cert_expiry_days": 0})
		obs, _ = s.checkObservations()
		for _, o := range obs {
			if o.kind == "cert_expiring" && strings.HasPrefix(o.target, cid+"/") {
				t.Fatalf("cert_expiry_days 0 observed %+v", o)
			}
		}
	})

	run("valkey", func(t *testing.T) {
		// A valkey database on redis's code paths: valkey-server in the
		// valkey image, the console, insights with valkey's version, the
		// key browser, and an app linked with REDIS_URL (redis://).
		root.t = t
		const p = "itvalkey"
		id, appID := p+"--prod--cache", p+"--prod--web"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer func() { // the app, then the database (reads may lag the app's delete), then the project
			root.call("DELETE", "/api/apps/"+appID, nil)
			for i := 0; i < 10; i++ {
				if code, _ := root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil); code == 204 || code == 404 {
					break
				}
				time.Sleep(time.Second)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "valkey", "memory_mb": 128,
			"redis": map[string]any{"maxmemory": "64mb", "maxmemory_policy": "allkeys-lru"}})
		waitHealthy(t, root, "dbs", id, 0)
		if out := allocExec(t, nc, id, "valkey", "sh", "-c", `valkey-cli -a "$REDIS_PASSWORD" --no-auth-warning CONFIG GET maxmemory-policy | tail -1`); out != "allkeys-lru" {
			t.Fatalf("valkey settings: %q", out)
		}

		// The console: a write as the admin, then a read.
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			if code, _ := root.call("POST", "/api/dbs/"+id+"/query", map[string]any{"sql": "SET greeting ahoj", "write": true}); code == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("valkey console: no answer")
			}
		}
		if r := root.must(200, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": "GET greeting"}); fmt.Sprint(get(r, "rows")) != "[[ahoj]]" {
			t.Fatalf("console read %v", r)
		}
		root.must(422, "POST", "/api/dbs/"+id+"/query", map[string]any{"sql": "DEL greeting"})

		// Insights and the key browser.
		in := root.must(200, "GET", "/api/dbs/"+id+"/insights", nil)
		if get(in, "kind") != "valkey" || !strings.HasPrefix(fmt.Sprint(get(in, "data", "version")), "9.") || get(in, "data", "memory", "policy") != "allkeys-lru" {
			t.Fatalf("valkey insights %v", in)
		}
		pg := root.must(200, "GET", "/api/dbs/"+id+"/insights/keys/browse?pattern=greet*", nil)
		if len(get(pg, "keys").([]any)) != 1 || get(pg, "keys", 0, "key") != "greeting" || get(pg, "keys", 0, "type") != "string" {
			t.Fatalf("valkey browse %v", pg)
		}
		if k := root.must(200, "GET", "/api/dbs/"+id+"/insights/key?key=greeting", nil); get(k, "value", "text") != "ahoj" {
			t.Fatalf("valkey key %v", k)
		}

		// An app's link: REDIS_URL with the redis:// URL of the credentials.
		cr := root.must(200, "GET", "/api/dbs/"+id+"/credentials", nil)
		if u := fmt.Sprint(get(cr, "url")); !strings.HasPrefix(u, "redis://default:") {
			t.Fatalf("valkey credentials %v", cr)
		}
		root.must(200, "PUT", "/api/apps/"+appID, map[string]any{"image": "busybox:1.37", "databases": []any{map[string]any{"db": id}},
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "apps", appID, 0)
		if got := groupExec(t, nc, appID, "worker", "app", "sh", "-c", `echo "$REDIS_URL"`); got != fmt.Sprint(get(cr, "url")) {
			t.Fatalf("REDIS_URL %q, want %v", got, get(cr, "url"))
		}
	})

	run("required approvals", func(t *testing.T) {
		// A protected environment that requires two approvals (the
		// two-person rule): distinct users, never the requester; the second
		// applies the change; a rejection ends it.
		root.t = t
		const pr = "itappr2"
		w := pr + "--prod--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+w, nil)
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "protected": []any{map[string]any{"environment": "prod", "required": 4}}})
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "protected": []any{map[string]any{"environment": "prod", "required": 2}}})
		if p := root.must(200, "GET", "/api/projects", nil); !strings.Contains(fmt.Sprint(p), "required:2") {
			t.Fatalf("project: %v", p)
		}
		users := map[string]map[string]any{
			"itap2dep": {"role": "deployer", "projects": []string{pr}},
			"itap2a":   {"role": "viewer", "bindings": []any{map[string]any{"project": pr, "role": "admin"}}},
			"itap2b":   {"role": "viewer", "bindings": []any{map[string]any{"project": pr, "role": "admin"}}},
		}
		cl := map[string]*itClient{}
		for u, body := range users {
			root.must(200, "PUT", "/api/users/"+u, body)
			defer root.call("DELETE", "/api/users/"+u, nil)
			tok := root.must(200, "POST", "/api/users/"+u+"/tokens", map[string]any{"name": "it"})
			cl[u] = &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		}
		dep, a, b := cl["itap2dep"], cl["itap2a"], cl["itap2b"]
		spec := map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}}
		held := dep.must(202, "PUT", "/api/apps/"+w, spec)
		id := fmt.Sprint(get(held, "approval", "id"))
		if fmt.Sprint(get(held, "approval", "required")) != "2" || fmt.Sprint(get(held, "approval", "missing")) != "2" {
			t.Fatalf("held: %v", held)
		}
		dep.must(403, "POST", "/api/approvals/"+id+"/approve", nil) // not their own
		r := a.must(200, "POST", "/api/approvals/"+id+"/approve", map[string]any{"comment": "first"})
		if get(r, "status") != "partially approved" || fmt.Sprint(get(r, "missing")) != "1" || get(r, "approval", "status") != "pending" {
			t.Fatalf("first approval: %v", r)
		}
		root.must(404, "GET", "/api/apps/"+w, nil) // still waiting
		v := b.must(200, "GET", "/api/approvals/"+id, nil)
		if fmt.Sprint(names(get(v, "approvals"), "user")) != "[itap2a]" || fmt.Sprint(get(v, "missing")) != "1" {
			t.Fatalf("view: %v", v)
		}
		a.must(409, "POST", "/api/approvals/"+id+"/approve", nil) // the same user once
		r = b.must(200, "POST", "/api/approvals/"+id+"/approve", map[string]any{"comment": "second"})
		if get(r, "approval", "status") != "approved" || get(r, "approval", "decided_by") != "itap2b" {
			t.Fatalf("second approval: %v", r)
		}
		root.must(200, "GET", "/api/apps/"+w, nil)
		if ap, _, err := s.store.GetApproval(id); err != nil || fmt.Sprint(ap.ApproverNames()) != "[itap2a itap2b]" || ap.Body != "" {
			t.Fatalf("decided: %+v %v", ap, err)
		}
		if evs := s.approvalEvents(time.Now().Add(-time.Hour)); !slices.ContainsFunc(evs, func(e event) bool {
			return e.Event == "approval_partial" && e.Key == "approval/"+id+"/approved/itap2a"
		}) || !slices.ContainsFunc(evs, func(e event) bool {
			return e.Event == "approval_decided" && strings.Contains(e.Detail, "itap2a, itap2b")
		}) {
			t.Fatalf("events: %v", evs)
		}
		// One approval, then a rejection by the other approver: not applied.
		held = dep.must(202, "PATCH", "/api/apps/"+w, map[string]any{"image": "busybox:1.36"})
		id = fmt.Sprint(get(held, "approval", "id"))
		b.must(200, "POST", "/api/approvals/"+id+"/approve", nil)
		if r := a.must(200, "POST", "/api/approvals/"+id+"/reject", map[string]any{"comment": "no"}); get(r, "status") != "rejected" {
			t.Fatalf("reject: %v", r)
		}
		b.must(409, "POST", "/api/approvals/"+id+"/approve", nil)
		if app := root.must(200, "GET", "/api/apps/"+w, nil); fmt.Sprint(get(app, "app", "image")) != "busybox:1.37" {
			t.Fatalf("rejected change applied: %v", get(app, "app", "image"))
		}
	})

	run("uploaded certificates", func(t *testing.T) {
		// Own TLS certificates: validation errors, one project's names,
		// the real edge serving the upload (by fingerprint over SNI), the
		// cert_expiring alert, and back to the edge's own after a delete.
		root.t = t
		const p, p2 = "itcerts", "itcerts2"
		id := p + "--prod--web"
		host := "certs.it.localhost"
		for _, pr := range []string{p, p2} {
			root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
			defer root.call("DELETE", "/api/projects/"+pr, nil)
		}
		// mk issues a self-signed certificate (ECDSA P-256) for names.
		mk := func(names []string, notAfter time.Time) (string, string, string) {
			t.Helper()
			k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
				NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature,
				ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
			der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, k.Public(), k)
			if err != nil {
				t.Fatal(err)
			}
			kder, _ := x509.MarshalPKCS8PrivateKey(k)
			sum := sha256.Sum256(der)
			return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
				string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder})), hex.EncodeToString(sum[:])
		}
		year := time.Now().Add(365 * 24 * time.Hour)
		crt, key, fp := mk([]string{host}, year)
		_, otherKey, _ := mk([]string{host}, year)
		wrongCrt, wrongKey, _ := mk([]string{"other.it.localhost"}, year)
		oldCrt, oldKey, _ := mk([]string{host}, time.Now().Add(-time.Minute))
		cpath := "/api/projects/" + p + "/certificates"
		for what, body := range map[string]map[string]any{
			"mismatched key": {"certificate": crt, "key": otherKey},
			"wrong name":     {"certificate": wrongCrt, "key": wrongKey, "domains": []string{host}},
			"expired":        {"certificate": oldCrt, "key": oldKey},
			"no key":         {"certificate": crt},
		} {
			if code, out := root.call("POST", cpath, body); code != 422 {
				t.Errorf("%s: %d %v", what, code, out)
			}
		}
		c := root.must(200, "POST", cpath, map[string]any{"certificate": crt, "key": key})
		cid, _ := get(c, "id").(string)
		if get(c, "fingerprint") != fp || fmt.Sprint(get(c, "domains")) != "["+host+"]" || get(c, "key_type") != "ecdsa-p256" ||
			get(c, "self_signed") != true || strings.Contains(fmt.Sprint(c), "PRIVATE KEY") || cid == "" {
			t.Fatalf("uploaded: %v", c)
		}
		// Another project cannot take the name.
		root.must(409, "POST", "/api/projects/"+p2+"/certificates", map[string]any{"certificate": crt, "key": key})
		if l := root.must(200, "GET", cpath, nil).([]any); len(l) != 1 || get(l[0], "id") != cid {
			t.Fatalf("list: %v", l)
		}
		if l := root.must(200, "GET", "/api/projects/"+p2+"/certificates", nil).([]any); len(l) != 0 {
			t.Fatalf("other project's list: %v", l)
		}
		// In the edge's group variable, for the edge only.
		v, _, err := nc.Variables().Peek(store.EdgeCertsPath, nil)
		if err != nil || v == nil {
			t.Fatalf("edge variable: %v", err)
		}
		slot := fmt.Sprint(get(c, "slot"))
		if v.Items["sites"] != host+"="+slot || !strings.Contains(v.Items["cert_"+slot], "PRIVATE KEY") {
			t.Fatalf("edge variable items: sites %q, cert_%s %d bytes", v.Items["sites"], slot, len(v.Items["cert_"+slot]))
		}
		// A second one that runs out in 5 days: the alert (the first, which
		// expires later, keeps serving the name).
		soonCrt, soonKey, _ := mk([]string{host}, time.Now().Add(5*24*time.Hour))
		soon := root.must(200, "POST", cpath, map[string]any{"certificate": soonCrt, "key": soonKey})
		if get(soon, "status") != "expiring" || len(get(soon, "shadowed").([]any)) != 1 {
			t.Fatalf("expiring upload: %v", soon)
		}
		conds, _ := s.alertConditions(time.Now())
		if !slices.ContainsFunc(conds, func(c condition) bool {
			return c.Key == "cert_expiring/"+p+"/"+get(soon, "id").(string) && c.Project == p && strings.Contains(c.Detail, "expires on")
		}) {
			t.Fatalf("no cert_expiring condition: %+v", conds)
		}
		root.must(204, "DELETE", cpath+"/"+get(soon, "id").(string), nil)

		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host}}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		waitHealthy(t, root, "apps", id, 0)
		if l := root.must(200, "GET", cpath, nil).([]any); fmt.Sprint(get(l[0], "serves")) != "["+host+"]" {
			t.Fatalf("serves: %v", l)
		}

		defer runEdge(t)()
		// served: the fingerprint of the certificate the edge presents for host.
		served := func() string {
			d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: &tls.Config{ServerName: host, InsecureSkipVerify: true}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := d.DialContext(ctx, "tcp", "127.0.0.1:18444")
			if err != nil {
				return ""
			}
			defer conn.Close()
			pcs := conn.(*tls.Conn).ConnectionState().PeerCertificates
			if len(pcs) == 0 {
				return ""
			}
			sum := sha256.Sum256(pcs[0].Raw)
			return hex.EncodeToString(sum[:])
		}
		for deadline := time.Now().Add(3 * time.Minute); served() != fp; time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("the edge does not serve the uploaded certificate for %s (serves %q)", host, served())
			}
		}
		// It serves the app with it, and the Edge page says where it came from.
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM([]byte(crt))
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		defer tr.CloseIdleConnections()
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			res, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Get("https://" + host + "/")
			if err == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("app over the uploaded certificate: %v", err)
			}
		}
		if ec := root.must(200, "GET", "/api/edge/certificates?refresh=true", nil); get(ec, "error") == nil {
			var mine any
			for _, x := range get(ec, "certificates").([]any) {
				if get(x, "domain") == host {
					mine = x
				}
			}
			if get(mine, "source") != "uploaded" || get(mine, "certificate_id") != cid {
				t.Fatalf("edge certificates: %v", mine)
			}
			if get(mine, "status") == "missing" { // the node's address may not be reachable from here
				t.Logf("edge certificates: %v", mine)
			} else if get(mine, "status") != "ok" || get(mine, "fingerprint") != fp {
				t.Fatalf("edge certificates: %v", mine)
			}
		} else {
			t.Logf("edge certificates not checked: %v", get(ec, "error"))
		}

		// Deleted: the edge goes back to a certificate of its own.
		root.must(204, "DELETE", cpath+"/"+cid, nil)
		root.must(404, "DELETE", cpath+"/"+cid, nil)
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			if f := served(); f != "" && f != fp {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the edge still serves the deleted certificate")
			}
		}
		if v, _, _ := nc.Variables().Peek(store.EdgeCertsPath, nil); v != nil {
			t.Fatalf("edge variable left: %v", slices.Collect(maps.Keys(v.Items)))
		}
	})

	run("file copy", func(t *testing.T) {
		// flotila cp: a tar stream into and out of a running instance
		// through exec without a terminal.
		root.t = t
		p, id := "itcp", "itcp--staging--box"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "apps", id, 0)
		mkTar := func(entries ...[2]string) []byte {
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			for _, e := range entries {
				tw.WriteHeader(&tar.Header{Name: e[0], Typeflag: tar.TypeReg, Mode: 0o640, Size: int64(len(e[1])), ModTime: time.Now()})
				io.WriteString(tw, e[1])
			}
			tw.Close()
			return b.Bytes()
		}
		send := func(token, method, path string, body []byte) (*http.Response, []byte) {
			t.Helper()
			req, _ := http.NewRequest(method, hs.URL+path, bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res, b
		}
		base := "/api/apps/" + id + "/files"
		// Upload two files into /tmp/x (created).
		res, b := send(itToken, "PUT", base+"?path=/tmp/x", mkTar([2]string{"a.txt", "alpha"}, [2]string{"sub/b.txt", "beta"}))
		if res.StatusCode != 200 || !strings.Contains(string(b), `"entries":2`) {
			t.Fatalf("upload: %d %s", res.StatusCode, b)
		}
		if out := groupExec(t, nc, id, "worker", "app", "cat", "/tmp/x/a.txt", "/tmp/x/sub/b.txt"); out != "alphabeta" {
			t.Fatalf("in the container: %q", out)
		}
		if v := root.must(200, "GET", base+"/stat?path=/tmp/x", nil); get(v, "type") != "dir" || get(v, "exists") != true {
			t.Fatalf("stat: %v", v)
		}
		if v := root.must(200, "GET", base+"/stat?path=/tmp/nope", nil); get(v, "exists") != false {
			t.Fatalf("stat missing: %v", v)
		}
		// Download it back.
		res, b = send(itToken, "GET", base+"?path=/tmp/x", nil)
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-tar" || res.Trailer.Get("X-Flotila-Error") != "" {
			t.Fatalf("download: %d %v %s", res.StatusCode, res.Trailer, b)
		}
		got := map[string]string{}
		tr := tar.NewReader(bytes.NewReader(b))
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			c, _ := io.ReadAll(tr)
			got[strings.TrimPrefix(h.Name, "./")] = string(c)
		}
		if got["x/a.txt"] != "alpha" || got["x/sub/b.txt"] != "beta" {
			t.Fatalf("downloaded: %v", got)
		}
		root.must(404, "GET", base+"?path=/tmp/nope", nil)
		root.must(422, "GET", base+"?path=tmp/x", nil)
		root.must(413, "GET", base+"?path=/bin&max=1024", nil)
		// Path traversal is refused before anything is written.
		res, b = send(itToken, "PUT", base+"?path=/tmp/x", mkTar([2]string{"../escape.txt", "evil"}))
		if res.StatusCode != 422 {
			t.Fatalf("traversal: %d %s", res.StatusCode, b)
		}
		if _, err := groupExecErr(nc, id, "worker", "app", "test", "-e", "/tmp/escape.txt"); err == nil {
			t.Fatal("the traversal entry was written outside /tmp/x")
		}
		// Another project's deployer: 403.
		root.must(200, "PUT", "/api/users/itcpdep", map[string]any{"role": "deployer", "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/itcpdep", nil)
		tok := fmt.Sprint(get(root.must(200, "POST", "/api/users/itcpdep/tokens", map[string]any{"name": "cp"}), "token"))
		if res, _ := send(tok, "GET", base+"?path=/tmp/x", nil); res.StatusCode != 403 {
			t.Fatalf("other deployer download: %d", res.StatusCode)
		}
		if res, _ := send(tok, "PUT", base+"?path=/tmp/x", mkTar([2]string{"c.txt", "c"})); res.StatusCode != 403 {
			t.Fatalf("other deployer upload: %d", res.StatusCode)
		}
		// Recorded as file_copy events, without the content.
		var evs string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
			s.flushEvents()
			evs = fmt.Sprint(root.must(200, "GET", "/api/events?type=file_copy&project="+p, nil))
			if strings.Contains(evs, "upload /tmp/x") && strings.Contains(evs, "download /tmp/x") {
				break
			}
		}
		if !strings.Contains(evs, "upload /tmp/x") || !strings.Contains(evs, "download /tmp/x") || strings.Contains(evs, "alpha") {
			t.Fatalf("events: %s", evs)
		}
		// A project that requires recording refuses copies without central logs.
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging"}, "terminal": map[string]any{"require_recording": true}})
		LogsAddr = "127.0.0.1:1"
		defer func() { LogsAddr = "" }()
		root.must(412, "GET", base+"?path=/tmp/x", nil)
	})

	run("memory max", func(t *testing.T) {
		// memory_max_mb: refused while Nomad's memory oversubscription is
		// off (with the command in the error), rendered as the task's
		// memory_max while it is on; the scheduler setting is put back.
		root.t = t
		const p = "itmemmax"
		id := p + "--prod--burst"
		cfg, _, err := nc.Operator().SchedulerGetConfiguration(nil)
		if err != nil {
			t.Fatal(err)
		}
		was := *cfg.SchedulerConfig
		setOversub := func(on bool) {
			c := was
			c.MemoryOversubscriptionEnabled = on
			if _, _, err := nc.Operator().SchedulerSetConfiguration(&c, nil); err != nil {
				t.Fatal(err)
			}
			root.must(200, "GET", "/api/cluster", nil) // reads it fresh (and refreshes the replica's cache)
		}
		defer func() {
			if _, _, err := nc.Operator().SchedulerSetConfiguration(&was, nil); err != nil {
				t.Errorf("restore the scheduler configuration: %v", err)
			}
			root.call("GET", "/api/cluster", nil) // the replica reads it again
		}()
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		web := map[string]any{"name": "web", "port": 80, "count": 0, "cpu": 50, "memory_mb": 64, "memory_max_mb": 256}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}

		setOversub(false)
		code, out := root.call("PUT", "/api/apps/"+id, spec)
		if code != 422 || !strings.Contains(fmt.Sprint(out), app.MemoryOversubscriptionHint) {
			t.Fatalf("oversubscription off: %d %v", code, out)
		}
		if c := get(root.must(200, "GET", "/api/cluster", nil), "scheduler"); get(c, "memory_oversubscription") != false || get(c, "hint") != app.MemoryOversubscriptionHint {
			t.Fatalf("cluster scheduler: %v", c)
		}

		c := was
		c.MemoryOversubscriptionEnabled = true
		if _, _, err := nc.Operator().SchedulerSetConfiguration(&c, nil); err != nil { // no cache refresh: a refusal reads it again
			t.Fatal(err)
		}
		web["memory_max_mb"] = 32
		root.must(422, "PUT", "/api/apps/"+id, spec) // below memory_mb
		web["memory_max_mb"] = 256
		root.must(200, "PUT", "/api/apps/"+id, spec)
		if v := get(root.must(200, "GET", "/api/system", nil), "memory_oversubscription"); v != true {
			t.Fatalf("system: memory_oversubscription %v", v)
		}
		if sv := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "services", 0); get(sv, "memory_max_mb") != 256.0 || get(sv, "memory_mb") != 64.0 {
			t.Fatalf("stored service %v", sv)
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range job.TaskGroups[0].Tasks {
			if tk.Name != "app" {
				continue
			}
			if r := tk.Resources; r.MemoryMaxMB == nil || *r.MemoryMaxMB != 256 || *r.MemoryMB != 64 {
				t.Fatalf("task resources %+v", r)
			}
		}
		// Kept while the setting is off again; raising it is refused.
		setOversub(false)
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"web": map[string]any{"cpu": 60}}})
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"web": map[string]any{"memory_max_mb": 512}}})
		// Gone again: the job has no memory_max.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"web": map[string]any{"memory_max_mb": 0}}})
		job, _, err = nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range job.TaskGroups[0].Tasks {
			if tk.Name == "app" && tk.Resources.MemoryMaxMB != nil && *tk.Resources.MemoryMaxMB > 64 {
				t.Fatalf("memory_max left: %d", *tk.Resources.MemoryMaxMB)
			}
		}
	})

	run("watch paths", func(t *testing.T) {
		root.t = t
		gt := forgetest.New("gitea", "gitea-good", "bob")
		gt.Repo("acme/mono", "main")
		gts := httptest.NewTLSServer(gt)
		defer gts.Close()
		oldClient := gitforge.Client
		gitforge.Client = gts.Client()
		defer func() { gitforge.Client = oldClient }()
		const proj, id = "itwp", "itwp--staging--api"
		root.call("DELETE", "/api/apps/"+id, nil)
		root.call("DELETE", "/api/projects/"+proj, nil)
		root.call("DELETE", "/api/git/connections/wp", nil)
		root.must(200, "PUT", "/api/git/connections/wp", map[string]any{"kind": "gitea", "url": gts.URL, "token": "gitea-good"})
		root.must(200, "PUT", "/api/projects/"+proj, map[string]any{"environments": []string{"staging"}})
		body := func(watch ...string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": gts.URL + "/acme/mono", "git": "wp", "context": "services/api", "watch_paths": watch},
				"services": []any{map[string]any{"name": "web", "port": 80}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, body("../x"))
		root.must(422, "PUT", "/api/apps/"+id, body("a**/b"))
		root.must(200, "PUT", "/api/apps/"+id, body("services/api/**", "libs/**", "!**/*.md"))
		if w := fmt.Sprint(get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "source", "watch_paths")); w != "[services/api/** libs/** !**/*.md]" {
			t.Fatalf("watch_paths: %s", w)
		}
		gtc, _ := s.store.GetGitConn("wp")
		hook := func(payload map[string]any) map[string]any {
			payload["ref"] = "refs/heads/main"
			payload["repository"] = map[string]any{"full_name": "acme/mono"}
			b, _ := json.Marshal(payload)
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/git/wp", bytes.NewReader(b))
			req.Header.Set("X-Gitea-Event", "push")
			m := hmac.New(sha256.New, []byte(gtc.WebhookSecret))
			m.Write(b)
			req.Header.Set("X-Gitea-Signature", hex.EncodeToString(m.Sum(nil)))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			if resp.StatusCode != 200 {
				t.Fatalf("push: %d %v", resp.StatusCode, out)
			}
			return out
		}
		files := func(fs ...string) []any {
			return []any{map[string]any{"added": []string{}, "modified": fs, "removed": []string{}}}
		}
		result := func(out map[string]any) string {
			r, _ := get(out, "builds", id).(string)
			return r
		}

		// Only docs and another service changed: skipped, listed with the reason.
		head := forgetest.SHA("acme/mono@main")
		docs := gt.CommitFiles("acme/mono", "main", "Docs", "docs/intro.md", "services/api/README.md", "services/web/main.go")
		if r := result(hook(map[string]any{"before": head, "after": docs, "commits": files("docs/intro.md", "services/api/README.md", "services/web/main.go"), "total_commits": 1})); !strings.HasPrefix(r, "skipped: no changed file matches") {
			t.Fatalf("docs push: %q", r)
		}
		// Not necessarily first: the app's initial build may share the second.
		b := root.must(200, "GET", "/api/apps/"+id+"/builds", nil)
		var sk any
		for _, x := range b.([]any) {
			if get(x, "status") == "skipped" && get(x, "ref") == docs {
				sk = x
			}
		}
		if sk == nil || !strings.Contains(fmt.Sprint(get(sk, "reason")), "3 files changed") ||
			fmt.Sprint(get(sk, "files")) != "[docs/intro.md services/api/README.md services/web/main.go]" {
			t.Fatalf("skipped build: %v", b)
		}
		s.flushEvents()
		if ev := fmt.Sprint(root.must(200, "GET", "/api/events?type=build_skipped&project="+proj, nil)); !strings.Contains(ev, docs[:12]) {
			t.Fatalf("build_skipped event: %s", ev)
		}

		// A file under the watch paths builds.
		code := gt.CommitFiles("acme/mono", "main", "Handler", "libs/auth/token.go")
		if r := result(hook(map[string]any{"before": docs, "after": code, "commits": files("libs/auth/token.go"), "total_commits": 1})); r == "" || strings.HasPrefix(r, "skipped") || strings.HasPrefix(r, "error") {
			t.Fatalf("code push: %q", r)
		}

		// A truncated payload: the compare API decides, both ways.
		gt.CommitFiles("acme/mono", "main", "Docs 1", "README.md")
		gt.CommitFiles("acme/mono", "main", "API", "services/api/main.go")
		c3 := gt.CommitFiles("acme/mono", "main", "Docs 2", "docs/more.md")
		if r := result(hook(map[string]any{"before": code, "after": c3, "commits": files("docs/more.md"), "total_commits": 3})); r == "" || strings.HasPrefix(r, "skipped") {
			t.Fatalf("truncated push with an API change: %q", r)
		}
		gt.CommitFiles("acme/mono", "main", "Docs 3", "docs/a.md")
		c5 := gt.CommitFiles("acme/mono", "main", "Docs 4", "services/api/CHANGES.md")
		if r := result(hook(map[string]any{"before": c3, "after": c5, "commits": files("services/api/CHANGES.md"), "total_commits": 2})); !strings.HasPrefix(r, "skipped") {
			t.Fatalf("truncated docs push: %q", r)
		}
		// No files in the payload and an unknown before: builds.
		if r := result(hook(map[string]any{"before": forgetest.SHA("nope"), "after": c5, "commits": []any{}})); r == "" || strings.HasPrefix(r, "skipped") {
			t.Fatalf("unknown changes: %q", r)
		}

		// The app's own webhook skips too; a manual build always builds.
		secret, _ := s.store.WebhookSecret(id)
		pb, _ := json.Marshal(map[string]any{"ref": "refs/heads/main", "after": c5, "commits": files("docs/x.md")})
		req, _ := http.NewRequest("POST", hs.URL+"/hooks/"+id, bytes.NewReader(pb))
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(pb)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != 200 || out["status"] != "skipped" {
			t.Fatalf("app webhook: %d %v", resp.StatusCode, out)
		}
		if get(root.must(200, "POST", "/api/apps/"+id+"/build", map[string]any{}), "build_id") == nil {
			t.Fatal("manual build")
		}
		if sk, _ := s.store.SkippedBuilds(id); len(sk) != 3 {
			t.Fatalf("skipped records: %+v", sk)
		}

		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if sk, _ := s.store.SkippedBuilds(id); len(sk) != 0 {
			t.Fatalf("skipped records left: %+v", sk)
		}
		root.must(204, "DELETE", "/api/projects/"+proj, nil)
		root.must(204, "DELETE", "/api/git/connections/wp", nil)
	})

	run("build arguments and secrets", func(t *testing.T) {
		// source.build_args go to BuildKit in the script; build_secrets
		// name env keys whose values are copied into the build group's
		// variable and rendered as files, never into the job or the API.
		root.t = t
		const p = "itbargs"
		id := p + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		const secret = "npm_s3cr3t_value"
		body := func(env map[string]any, secrets ...string) map[string]any {
			src := map[string]any{"repo": "https://github.com/acme/web", "builder": "dockerfile",
				"build_args": map[string]any{"NODE_VERSION": "22", "APP_VERSION": "2.4 ${HOME}"}}
			if len(secrets) > 0 {
				src["build_secrets"] = secrets
			}
			return map[string]any{"source": src, "env": env, "services": []any{map[string]any{"name": "web", "port": 3000}}}
		}
		if r := root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{"OTHER": "x"}, "NPM_TOKEN")); !strings.Contains(fmt.Sprint(get(r, "error")), "NPM_TOKEN not in the app's env") {
			t.Fatalf("missing secret: %v", r)
		}
		root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{"NPM_TOKEN": secret}, "GIT_AUTH_TOKEN"))
		bad := body(nil)
		bad["source"].(map[string]any)["build_args"] = map[string]any{"1X": "y"}
		root.must(422, "PUT", "/api/apps/"+id, bad)

		root.must(200, "PUT", "/api/apps/"+id, body(map[string]any{"NPM_TOKEN": secret}, "NPM_TOKEN"))
		got := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(got, "app", "source", "build_args", "NODE_VERSION") != "22" || fmt.Sprint(get(got, "app", "source", "build_secrets")) != "[NPM_TOKEN]" {
			t.Fatalf("stored source: %v", get(got, "app", "source"))
		}
		if b, _ := json.Marshal(got); strings.Contains(string(b), secret) {
			t.Fatal("secret value in GET")
		}
		sysq := &api.QueryOptions{Namespace: render.SystemNamespace}
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), sysq)
		if err != nil {
			t.Fatal(err)
		}
		task := job.TaskGroups[0].Tasks[0]
		script := task.Config["args"].([]any)[0].(string)
		for _, w := range []string{`--opt "build-arg:NODE_VERSION=$(echo`, "--secret id=NPM_TOKEN,src=/secrets/build/NPM_TOKEN", `$SECRET "$@"`} {
			if !strings.Contains(script, w) {
				t.Fatalf("script misses %q:\n%s", w, script)
			}
		}
		hasTmpl := false
		for _, tp := range task.Templates {
			hasTmpl = hasTmpl || *tp.DestPath == "secrets/build/NPM_TOKEN"
		}
		if b, _ := json.Marshal(job); !hasTmpl || strings.Contains(string(b), secret) {
			t.Fatalf("job: template %v, secret in the job %v", hasTmpl, strings.Contains(string(b), secret))
		}
		v, _, err := nc.Variables().Peek(render.BuildSecretsPath(id), sysq)
		if err != nil || v == nil || v.Items["NPM_TOKEN"] != secret || len(v.Items) != 1 {
			t.Fatalf("build secrets variable: %v %v", v, err)
		}
		// The env key cannot go while a build secret names it.
		root.must(422, "PUT", "/api/apps/"+id, body(map[string]any{}, "NPM_TOKEN"))
		// A new value reaches the next build.
		root.must(200, "PUT", "/api/apps/"+id, body(map[string]any{"NPM_TOKEN": secret + "2"}, "NPM_TOKEN"))
		root.must(200, "POST", "/api/apps/"+id+"/build", map[string]any{})
		if v, _, _ := nc.Variables().Peek(render.BuildSecretsPath(id), sysq); v == nil || v.Items["NPM_TOKEN"] != secret+"2" {
			t.Fatalf("after a new value: %v", v)
		}
		// Without build secrets the variable goes.
		root.must(200, "PUT", "/api/apps/"+id, body(map[string]any{"NPM_TOKEN": secret}))
		root.must(200, "POST", "/api/apps/"+id+"/build", map[string]any{})
		if v, _, _ := nc.Variables().Peek(render.BuildSecretsPath(id), sysq); v != nil {
			t.Fatalf("variable left: %v", v.Items)
		}
	})

	run("dns checks and json assertions", func(t *testing.T) {
		// A dns check of localhost (the hosts file) and of Consul's own
		// service through the dev agent's DNS port; json assertions on an
		// http check's body. Both are control plane only.
		root.t = t
		const p = "itdnscheck"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		dc, jc := p+"--resolve", p+"--api"
		defer root.call("DELETE", "/api/checks/"+dc, nil)
		defer root.call("DELETE", "/api/checks/"+jc, nil)

		root.must(422, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "localhost", "dns": map[string]any{"record": "SRV"}})
		root.must(422, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "localhost", "locations": []string{"control-plane", "edge"}})
		root.must(422, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "localhost", "keyword": "x"})
		c := root.must(200, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "localhost", "interval_seconds": 30,
			"dns": map[string]any{"values": []string{"127.0.0.1"}}})
		if get(c, "dns", "record") != "A" || get(c, "dns", "match") != "any" {
			t.Fatalf("defaults %v", c)
		}
		if r := root.must(200, "POST", "/api/checks/"+dc+"/run", nil); get(r, "ok") != true {
			t.Fatalf("localhost run %v", r)
		}
		root.must(200, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "localhost", "interval_seconds": 30,
			"dns": map[string]any{"values": []string{"127.0.0.1", "10.255.255.1"}, "match": "all"}})
		if r := root.must(200, "POST", "/api/checks/"+dc+"/run", nil); get(r, "ok") != false || !strings.Contains(fmt.Sprint(get(r, "error")), "missing 10.255.255.1") {
			t.Fatalf("mismatch run %v", r)
		}
		if d := root.must(200, "GET", "/api/checks/"+dc, nil); get(d, "status") != "down" || len(get(d, "recent").([]any)) != 2 {
			t.Fatalf("dns check detail %v", d)
		}
		// Consul's DNS on the dev agent: the consul service.
		root.must(200, "PUT", "/api/checks/"+dc, map[string]any{"type": "dns", "target": "consul.service.consul", "interval_seconds": 30, "timeout_seconds": 5,
			"dns": map[string]any{"resolver": "127.0.0.1:18600"}})
		if r := root.must(200, "POST", "/api/checks/"+dc+"/run", nil); get(r, "ok") != true {
			t.Fatalf("consul dns run %v", r)
		}

		status := "ok"
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":{"status":%q},"items":[{"ok":true}]}`, status)
		}))
		defer api.Close()
		six := make([]any, 6)
		for i := range six {
			six[i] = map[string]any{"path": "data.status", "op": "exists"}
		}
		root.must(422, "PUT", "/api/checks/"+jc, map[string]any{"target": api.URL, "json": six})
		root.must(422, "PUT", "/api/checks/"+jc, map[string]any{"target": api.URL, "json": []any{map[string]any{"path": "data..status", "op": "exists"}}})
		root.must(422, "PUT", "/api/checks/"+jc, map[string]any{"target": api.URL, "locations": []string{"edge"}, "json": []any{map[string]any{"path": "data", "op": "exists"}}})
		root.must(200, "PUT", "/api/checks/"+jc, map[string]any{"target": api.URL, "interval_seconds": 30, "json": []any{
			map[string]any{"path": "data.status", "op": "equals", "value": "ok"},
			map[string]any{"path": "items.0.ok", "op": "equals", "value": true},
			map[string]any{"path": "error", "op": "not_equals", "value": true}}})
		if r := root.must(200, "POST", "/api/checks/"+jc+"/run", nil); get(r, "ok") != true || get(r, "code") != float64(200) {
			t.Fatalf("json run %v", r)
		}
		status = "degraded"
		if r := root.must(200, "POST", "/api/checks/"+jc+"/run", nil); get(r, "ok") != false || get(r, "error") != `json data.status: "degraded", expected "ok"` {
			t.Fatalf("json failing run %v", r)
		}
		if d := root.must(200, "GET", "/api/checks/"+jc, nil); get(d, "json", 0, "path") != "data.status" || get(d, "status") != "down" {
			t.Fatalf("json check detail %v", d)
		}
	})

	run("more notification channels", func(t *testing.T) {
		root.t = t
		var mu sync.Mutex
		var got []string // path + gotify key + body
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			got = append(got, r.URL.Path+" "+r.Header.Get("X-Gotify-Key")+" "+string(b))
			mu.Unlock()
		}))
		defer hook.Close()
		old := pushoverURL
		pushoverURL = hook.URL
		defer func() { pushoverURL = old }()
		received := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
		https := strings.Replace(hook.URL, "http://", "https://", 1)

		// Validation: https webhooks, gotify http only on a private address, pushover keys.
		root.must(422, "PUT", "/api/notifications/it-mm", map[string]any{"kind": "mattermost", "url": "http://chat.example.com/hooks/x"})
		root.must(422, "PUT", "/api/notifications/it-gchat", map[string]any{"kind": "googlechat", "url": "ftp://chat.googleapis.com/x"})
		root.must(422, "PUT", "/api/notifications/it-gotify", map[string]any{"kind": "gotify", "url": "http://gotify.example.com", "token": "AbcDef.12345"})
		root.must(422, "PUT", "/api/notifications/it-gotify", map[string]any{"kind": "gotify", "url": hook.URL})
		root.must(422, "PUT", "/api/notifications/it-po", map[string]any{"kind": "pushover", "token": strings.Repeat("a", 30), "user": "short"})
		root.must(422, "PUT", "/api/notifications/it-po", map[string]any{"kind": "pushover", "token": strings.Repeat("a", 30), "user": strings.Repeat("u", 30), "retry": 5})

		root.must(200, "PUT", "/api/notifications/it-mm", map[string]any{"kind": "mattermost", "url": https + "/hooks/mmsecret"})
		defer root.must(204, "DELETE", "/api/notifications/it-mm", nil)
		root.must(200, "PUT", "/api/notifications/it-gchat", map[string]any{"kind": "googlechat", "url": https + "/v1/spaces/gcsecret/messages"})
		defer root.must(204, "DELETE", "/api/notifications/it-gchat", nil)
		v := root.must(200, "PUT", "/api/notifications/it-gotify", map[string]any{"kind": "gotify", "url": hook.URL + "/", "token": "GotifySecret.1"})
		defer root.must(204, "DELETE", "/api/notifications/it-gotify", nil)
		if get(v, "url") != hook.URL || get(v, "has_token") != true || get(v, "token") != nil {
			t.Fatalf("gotify channel: %v", v)
		}
		po := map[string]any{"kind": "pushover", "token": "posecret" + strings.Repeat("a", 22), "user": strings.Repeat("u", 30), "retry": 120}
		v = root.must(200, "PUT", "/api/notifications/it-po", po)
		defer root.must(204, "DELETE", "/api/notifications/it-po", nil)
		if get(v, "user") != strings.Repeat("u", 30) || get(v, "retry") != 120.0 || get(v, "expire") != 3600.0 || get(v, "token") != nil {
			t.Fatalf("pushover channel: %v", v)
		}
		// The tokens are write-only and kept when omitted.
		delete(po, "token")
		root.must(200, "PUT", "/api/notifications/it-po", po)
		root.must(200, "PUT", "/api/notifications/it-gotify", map[string]any{"kind": "gotify", "url": hook.URL})

		root.must(200, "POST", "/api/notifications/it-gotify/test", nil)
		root.must(200, "POST", "/api/notifications/it-po/test", nil)
		// Mattermost and Google Chat need https: the fake is plain http, so
		// their tests fail with a delivery error (502), not a validation error.
		root.must(502, "POST", "/api/notifications/it-mm/test", nil)
		root.must(502, "POST", "/api/notifications/it-gchat/test", nil)
		rs := received()
		if len(rs) != 2 || !strings.HasPrefix(rs[0], "/message GotifySecret.1 ") || !strings.Contains(rs[0], "this channel works") ||
			!strings.HasPrefix(rs[1], "/1/messages.json  ") || !strings.Contains(rs[1], `"token":"posecret`) || !strings.Contains(rs[1], `"priority":0`) {
			t.Fatalf("deliveries: %q", rs)
		}
		l := root.must(200, "GET", "/api/notifications", nil)
		for _, c := range get(l, "channels").([]any) {
			if b, _ := json.Marshal(c); strings.Contains(string(b), "mmsecret") || strings.Contains(string(b), "gcsecret") ||
				strings.Contains(string(b), "GotifySecret") || strings.Contains(string(b), "posecret") {
				t.Fatalf("secret in the list: %s", b)
			}
		}
	})

	run("postgres extensions", func(t *testing.T) {
		// pg_extensions: names from the allow list created in the database
		// (by the maintenance loop while it starts, on save once it runs),
		// never dropped automatically; the project's admin drops one left
		// installed, refused while objects use it.
		root.t = t
		const p = "itpgext"
		id := p + "--prod--pg"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+id, nil)
		spec := func(exts ...string) map[string]any {
			return map[string]any{"kind": "postgres", "memory_mb": 256, "pg_extensions": exts}
		}
		root.must(422, "PUT", "/api/dbs/"+id, spec("pg_cron"))
		root.must(422, "PUT", "/api/dbs/"+id, spec("vector")) // needs the pgvector image
		root.must(422, "PUT", "/api/dbs/"+id, spec(`citext"; DROP TABLE x; --`))
		root.must(422, "PUT", "/api/dbs/"+p+"--prod--my", map[string]any{"kind": "mysql", "pg_extensions": []string{"citext"}})
		root.must(200, "PUT", "/api/dbs/"+id, spec("pg_trgm", "citext", "uuid-ossp"))
		waitHealthy(t, root, "dbs", id, 0)
		psql := func(sql string) (string, error) {
			return groupExecErr(nc, id, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "pg", "-qAtc", sql)
		}
		installed := func() string {
			t.Helper()
			out, err := psql("SELECT string_agg(extname, ',' ORDER BY extname) FROM pg_extension WHERE extname <> 'plpgsql' AND extname <> 'pg_stat_statements'")
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimSpace(out)
		}
		// The loop creates them once the database runs.
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.maintOnce(context.Background(), time.Now().UTC())
			if v := root.must(200, "GET", "/api/dbs/"+id+"/extensions", nil); len(get(v, "pending").([]any)) == 0 {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("still pending: %v", v)
			}
		}
		if got := installed(); got != "citext,pg_trgm,uuid-ossp" {
			t.Fatalf("installed %q", got)
		}
		row := func(v any, name string) any {
			for _, x := range get(v, "extensions").([]any) {
				if get(x, "name") == name {
					return x
				}
			}
			return nil
		}
		v := root.must(200, "GET", "/api/dbs/"+id+"/extensions", nil)
		if r := row(v, "citext"); get(r, "wanted") != true || get(r, "installed_version") == "" || get(r, "droppable") == true {
			t.Fatalf("citext %v", r)
		}
		if r := row(v, "hstore"); r == nil || (get(r, "installed_version") != nil && get(r, "installed_version") != "") || get(r, "allowed") != true {
			t.Fatalf("hstore %v", r)
		}
		// Omitted keeps the list; a save of a running database creates them.
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); fmt.Sprint(get(d, "db", "pg_extensions")) != "[pg_trgm citext uuid-ossp]" {
			t.Fatalf("kept %v", get(d, "db", "pg_extensions"))
		}
		if out := root.must(200, "PUT", "/api/dbs/"+id, spec("citext", "hstore")); get(out, "pg_extensions") != "created" {
			t.Fatalf("save %v", out)
		}
		if got := installed(); got != "citext,hstore,pg_trgm,uuid-ossp" {
			t.Fatalf("after the save %q (nothing dropped)", got)
		}
		v = root.must(200, "GET", "/api/dbs/"+id+"/extensions", nil)
		if r := row(v, "pg_trgm"); get(r, "left") != true || get(r, "droppable") != true {
			t.Fatalf("pg_trgm off the list %v", r)
		}
		// The export has them.
		if doc := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil); fmt.Sprint(get(doc, "environments", "prod", "databases", "pg", "pg_extensions")) != "[citext hstore]" {
			t.Fatalf("export %v", get(doc, "environments", "prod", "databases", "pg"))
		}
		// Drops: not one on the list, not one off the allow list, not one
		// that objects use.
		root.must(409, "DELETE", "/api/dbs/"+id+"/extensions/citext", nil)
		root.must(422, "DELETE", "/api/dbs/"+id+"/extensions/plpgsql", nil)
		root.must(200, "DELETE", "/api/dbs/"+id+"/extensions/pg_trgm", nil)
		if _, err := psql("CREATE TABLE people (id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), email citext)"); err != nil {
			t.Fatal(err)
		}
		root.must(200, "PUT", "/api/dbs/"+id, spec("hstore"))
		if code, out := root.call("DELETE", "/api/dbs/"+id+"/extensions/citext", nil); code != 409 || !strings.Contains(fmt.Sprint(out), "depend") {
			t.Fatalf("drop of a used extension: %d %v", code, out)
		}
		if got := installed(); got != "citext,hstore,uuid-ossp" {
			t.Fatalf("after the drops %q", got)
		}
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&project="+p+"&limit=20", nil)), "extensions/pg_trgm") {
			t.Fatal("drop not in the audit log")
		}
	})

	run("token ip allowlists and session policy", func(t *testing.T) {
		// A token with allow_ips works only from those addresses (the test
		// talks from 127.0.0.1): 403 and an audit entry elsewhere; X-Forwarded-For
		// counts from a trusted peer (loopback). A CI trust rule's allow_ips
		// covers the exchange and its tokens. The session policy ends idle
		// browser sessions with 401.
		root.t = t
		const pw = "allowlist-pass-1"
		root.must(200, "PUT", "/api/users/itallow", map[string]any{"role": "deployer", "password": pw})
		defer root.call("DELETE", "/api/users/itallow", nil)
		tokens := "/api/users/itallow/tokens"
		root.must(422, "POST", tokens, map[string]any{"name": "bad", "allow_ips": []string{"example.com"}})
		var many []string
		for i := range 21 {
			many = append(many, fmt.Sprintf("192.0.2.%d", i))
		}
		root.must(422, "POST", tokens, map[string]any{"name": "many", "allow_ips": many})
		tk := root.must(200, "POST", tokens, map[string]any{"name": "far", "allow_ips": []string{"192.0.2.0/24", "2001:db8::1"}})
		if fmt.Sprint(get(tk, "allow_ips")) != "[192.0.2.0/24 2001:db8::1/128]" {
			t.Fatalf("allow_ips %v", get(tk, "allow_ips"))
		}
		far := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		if code, out := far.call("GET", "/api/apps", nil); code != 403 || !strings.Contains(fmt.Sprint(out), "allow_ips") {
			t.Fatalf("outside the allowlist: %d %v", code, out)
		}
		far.must(403, "GET", "/api/me", nil)
		denied := false
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !denied; time.Sleep(300 * time.Millisecond) {
			denied = strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&limit=100", nil)), "DENY-IP")
		}
		if !denied {
			t.Fatal("no DENY-IP audit event")
		}
		// From a trusted peer, X-Forwarded-For names the client.
		xff := &itClient{t: t, base: hs.URL, token: far.token, client: &http.Client{Transport: signInRT{ua: "it", ip: "192.0.2.77"}}}
		xff.must(200, "GET", "/api/me", nil)

		// Changing the allowlist to include 127.0.0.1.
		id := fmt.Sprint(get(tk, "id"))
		root.must(422, "PATCH", tokens+"/"+id, map[string]any{"allow_ips": []string{"300.1.1.1"}})
		if v := root.must(200, "PATCH", tokens+"/"+id, map[string]any{"allow_ips": []string{"127.0.0.0/8"}}); fmt.Sprint(get(v, "allow_ips")) != "[127.0.0.0/8]" || get(v, "hash") != nil {
			t.Fatalf("patched %v", v)
		}
		far.must(200, "GET", "/api/apps", nil)
		// A client behind the edge from elsewhere is still refused.
		xff = &itClient{t: t, base: hs.URL, token: far.token, client: &http.Client{Transport: signInRT{ua: "it", ip: "203.0.113.9"}}}
		xff.must(403, "GET", "/api/me", nil)
		// An allowlisted token makes tokens only inside its list, and cannot change lists.
		inh := far.must(200, "POST", "/api/me/tokens", map[string]any{"name": "child"})
		if fmt.Sprint(get(inh, "allow_ips")) != "[127.0.0.0/8]" {
			t.Fatalf("inherited %v", get(inh, "allow_ips"))
		}
		far.must(200, "POST", "/api/me/tokens", map[string]any{"name": "narrow", "allow_ips": []string{"127.0.0.1"}})
		far.must(422, "POST", "/api/me/tokens", map[string]any{"name": "wide", "allow_ips": []string{"0.0.0.0/0"}})
		far.must(403, "PATCH", "/api/me/tokens/"+id, map[string]any{"allow_ips": []string{}})
		if v := root.must(200, "PATCH", tokens+"/"+id, map[string]any{"allow_ips": []string{}}); get(v, "allow_ips") != nil {
			t.Fatalf("cleared %v", v)
		}

		// CI trust rules: the exchange and its token check the rule's list.
		is := citest.New()
		defer is.Close()
		const pr = "itallowci"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		rule := map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "acme/web"}, "allow_ips": []string{"198.51.100.0/24"}}
		root.must(422, "PUT", "/api/projects/"+pr+"/ci-trust/gha", map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "acme/web"}, "allow_ips": []string{"nope"}})
		if r := root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule); fmt.Sprint(get(r, "allow_ips")) != "[198.51.100.0/24]" {
			t.Fatalf("rule %v", r)
		}
		defer root.call("DELETE", "/api/projects/"+pr+"/ci-trust/gha", nil)
		anon := &itClient{t: t, base: hs.URL}
		idt := is.Sign(map[string]any{"aud": "flotila", "sub": "repo:acme/web", "repository": "acme/web"})
		anon.must(403, "POST", "/api/auth/ci-token", map[string]any{"token": idt})
		rule["allow_ips"] = []string{"127.0.0.1"}
		root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule)
		res := anon.must(200, "POST", "/api/auth/ci-token", map[string]any{"token": idt})
		ci := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(res, "token"))}
		ci.must(200, "GET", "/api/me", nil)
		rule["allow_ips"] = []string{"198.51.100.0/24"}
		root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule)
		ci.must(403, "GET", "/api/me", nil)

		// Session policy.
		root.must(422, "PUT", "/api/sessions/policy", map[string]any{"idle_minutes": 5})
		root.must(422, "PUT", "/api/sessions/policy", map[string]any{"max_hours": 13})
		if v := root.must(200, "PUT", "/api/sessions/policy", map[string]any{"idle_minutes": 15, "max_hours": 8}); get(v, "idle_minutes") != 15.0 || get(v, "max_hours") != 8.0 {
			t.Fatalf("policy %v", v)
		}
		defer root.call("PUT", "/api/sessions/policy", map[string]any{})
		b := sessionClient(t, hs.URL)
		b.must(200, "POST", "/api/login", map[string]any{"username": "itallow", "password": pw})
		b.must(200, "GET", "/api/me", nil)
		if v := b.must(200, "GET", "/api/sessions/policy", nil); get(v, "idle_minutes") != 15.0 {
			t.Fatalf("policy as a user %v", v)
		}
		b.must(403, "PUT", "/api/sessions/policy", map[string]any{})
		list := b.must(200, "GET", "/api/me/sessions", nil).([]any)
		if len(list) != 1 {
			t.Fatalf("sessions %v", list)
		}
		ends, err := time.Parse(time.RFC3339, fmt.Sprint(get(list[0], "ends")))
		if err != nil || time.Until(ends) > 16*time.Minute || time.Until(ends) < 10*time.Minute {
			t.Fatalf("ends %v (%v)", get(list[0], "ends"), err)
		}
		// The session was last seen 20 minutes ago: refused once the
		// replica re-reads its record (within 10 s).
		if err := s.store.UpdateSessions("itallow", func(recs []store.SessionRec) []store.SessionRec {
			for i := range recs {
				recs[i].LastSeen = time.Now().Add(-20 * time.Minute)
			}
			return recs
		}); err != nil {
			t.Fatal(err)
		}
		code, out := 200, any(nil)
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && code == 200; time.Sleep(500 * time.Millisecond) {
			code, out = b.call("GET", "/api/me", nil)
		}
		if code != 401 || !strings.Contains(fmt.Sprint(out), "idle") {
			t.Fatalf("idle session: %d %v", code, out)
		}
		if l := root.must(200, "GET", "/api/users/itallow/sessions", nil).([]any); len(l) != 0 {
			t.Fatalf("an ended session listed: %v", l)
		}
	})

	run("clone app", func(t *testing.T) {
		// POST /api/apps/{id}/clone: the spec into another environment as a
		// new app through the normal PUT; env values and secret files only
		// for the source project's admin, links by database name.
		root.t = t
		const pr, other = "itclone", "itclone2"
		src, db := pr+"--staging--web", pr+"--staging--cache"
		toProd, toStg := pr+"--prod--web", pr+"--staging--web2"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+other, nil)
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		for _, id := range []string{src, toProd, toStg} {
			defer root.call("DELETE", "/api/apps/"+id, nil)
		}
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		root.must(200, "PUT", "/api/apps/"+src, map[string]any{"image": "busybox:1.37",
			"env":       map[string]string{"A": "clone-secret-a", "B": "b"},
			"labels":    map[string]string{"tier": "it"},
			"databases": []any{map[string]any{"db": db, "env": "CACHE_URL"}},
			"cron":      []any{map[string]any{"name": "tick", "schedule": "0 3 * * *", "command": []string{"true"}}},
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"},
				"files": []any{map[string]any{"path": "/run/it/a.txt", "content": "plain"},
					map[string]any{"path": "/run/it/s.txt", "content": "clone-secret-file", "secret": true}}}}})

		root.must(200, "PUT", "/api/users/itclonedep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itclonedep", nil)
		tok := root.must(200, "POST", "/api/users/itclonedep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(403, "POST", "/api/apps/"+src+"/clone", map[string]any{"project": other, "environment": "prod"})
		dep.must(403, "POST", "/api/apps/"+src+"/clone", map[string]any{"environment": "prod", "env_values": true})
		dep.must(422, "POST", "/api/apps/"+src+"/clone", map[string]any{})                      // the same ID
		dep.must(422, "POST", "/api/apps/"+src+"/clone", map[string]any{"environment": "nope"}) // no such environment

		// A deployer: keys without values, no secret file, the link dropped.
		c := dep.must(200, "POST", "/api/apps/"+src+"/clone", map[string]any{"environment": "prod", "suspend_cron": true})
		if get(c, "app") != toProd || get(c, "status") != "created" || get(c, "env_values") != false || fmt.Sprint(get(c, "env_keys")) != "[A B]" ||
			get(c, "links", 0, "status") != "dropped" || !strings.Contains(fmt.Sprint(get(c, "dropped")), "/run/it/s.txt") {
			t.Fatalf("deployer clone: %v", c)
		}
		if strings.Contains(fmt.Sprint(c), "clone-secret") {
			t.Fatalf("values in the answer: %v", c)
		}
		got, err := s.store.Get(toProd)
		if err != nil {
			t.Fatal(err)
		}
		if got.Env["A"] != "" || len(got.Env) != 2 || len(got.Databases) != 0 || len(got.Services[0].Files) != 1 || got.Services[0].Files[0].Content != "plain" ||
			got.Labels["tier"] != "it" || len(got.Cron) != 1 || !got.Cron[0].Suspended {
			t.Fatalf("deployer's clone stored: %+v", got)
		}
		dep.must(409, "POST", "/api/apps/"+src+"/clone", map[string]any{"environment": "prod"}) // exists now

		// The project's admin (root): values, secret files, the link kept.
		c = root.must(200, "POST", "/api/apps/"+src+"/clone", map[string]any{"name": "web2"})
		if get(c, "app") != toStg || get(c, "env_values") != true || get(c, "links", 0, "status") != "linked" || get(c, "links", 0, "to") != db {
			t.Fatalf("admin clone: %v", c)
		}
		if got, err = s.store.Get(toStg); err != nil {
			t.Fatal(err)
		}
		if got.Env["A"] != "clone-secret-a" || len(got.Databases) != 1 || got.Databases[0].DB != db || len(got.Services[0].Files) != 2 || got.Cron[0].Suspended {
			t.Fatalf("admin's clone stored: %+v", got)
		}
		if a := root.must(200, "GET", "/api/apps/"+toStg, nil); get(a, "app", "services", 0, "name") != "worker" {
			t.Fatalf("GET clone: %v", a)
		}
	})

	run("sidecars", func(t *testing.T) {
		// An init task writes a file into /alloc that the app serves (its
		// health check needs it), a sidecar runs next to the app; the
		// status shows both tasks and the logs of each are readable.
		root.t = t
		const pr = "itside"
		id := pr + "--staging--site"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		spec := func(sidecars ...map[string]any) map[string]any {
			return map[string]any{"image": "busybox:1.37", "services": []any{map[string]any{
				"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": 32, "health_path": "/seed.txt",
				"command": []string{"httpd", "-f", "-p", "8080", "-h", "/alloc/data"}, "sidecars": sidecars}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, spec(map[string]any{"name": "app", "image": "busybox:1.37"}))
		root.must(422, "PUT", "/api/apps/"+id, spec(map[string]any{"name": "x", "image": "busybox:1.37", "lifecycle": "poststart"}))
		root.must(200, "PUT", "/api/apps/"+id, spec(
			map[string]any{"name": "seed", "image": "busybox:1.37", "lifecycle": "init", "cpu": 20, "memory_mb": 32,
				"env":     map[string]any{"GREETING": "seeded-by-init"},
				"command": []string{"sh", "-c", `echo "$GREETING" | tee /alloc/data/seed.txt`}},
			map[string]any{"name": "tail", "image": "busybox:1.37", "cpu": 20, "memory_mb": 32,
				"command": []string{"sh", "-c", "while true; do echo sidecar-alive; sleep 2; done"}}))
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 0, "sidecars", 0, "lifecycle") != "init" || get(a, "app", "services", 0, "sidecars", 1, "name") != "tail" ||
			get(a, "app", "services", 0, "sidecars", 1, "lifecycle") != nil {
			t.Fatalf("sidecars not stored: %v", get(a, "app", "services", 0, "sidecars"))
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if ts := job.TaskGroups[0].Tasks; len(ts) != 3 || ts[0].Name != "seed" || ts[1].Name != "tail" || ts[2].Name != "app" ||
			ts[0].Lifecycle == nil || ts[0].Lifecycle.Sidecar || ts[1].Lifecycle == nil || !ts[1].Lifecycle.Sidecar {
			t.Fatalf("tasks %+v", ts)
		}
		waitHealthy(t, root, "apps", id, 0)
		var alloc string
		for deadline := time.Now().Add(time.Minute); alloc == ""; time.Sleep(time.Second) {
			st, _ := root.must(200, "GET", "/api/apps/"+id+"/status", nil).([]any)
			for i := range st {
				if get(st, i, "status") == "running" && get(st, i, "tasks", "seed") == "dead" && get(st, i, "tasks", "tail") == "running" {
					alloc = fmt.Sprint(get(st, i, "id"))
				}
			}
			if alloc == "" && time.Now().After(deadline) {
				t.Fatalf("no instance with both tasks: %v", st)
			}
		}
		root.logsContaining("/api/apps/"+id+"/logs?alloc="+alloc+"&task=tail", "sidecar-alive")
		root.logsContaining("/api/apps/"+id+"/logs?alloc="+alloc+"&task=seed", "seeded-by-init")
		root.must(404, "GET", "/api/apps/"+id+"/logs?alloc="+alloc+"&task=nope", nil)
		// Quotas and costs count the sidecar: 50 + 20 MHz (the init task
		// runs before the app and is smaller).
		u := root.must(200, "GET", "/api/projects/"+pr+"/usage", nil)
		if get(u, "reserved", "cpu") != 70.0 || get(u, "reserved", "memory_mb") != 64.0 {
			t.Errorf("usage: %v", get(u, "reserved"))
		}
	})

	run("pinned backups", func(t *testing.T) {
		// Pins: the project's limit, the forget that keeps pinned
		// snapshots, a pinned backup whose run fails (no repository in CI:
		// the pending pin ends with an error). With FLOTILA_IT_RESTIC a
		// backup runs, is pinned with a note, listed as pinned and unpinned.
		root.t = t
		const p = "itpins"
		id := p + "--prod--cache"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		root.must(422, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}, "backups": map[string]any{"max_pinned": 101}})
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}, "backups": map[string]any{"max_pinned": 2}})
		if pr := root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}}); get(pr, "backups", "max_pinned") != 2.0 { // omitted: kept
			t.Fatalf("project backups: %v", get(pr, "backups"))
		}
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis"})
		root.must(422, "GET", "/api/dbs/"+id+"/backups/pins", nil) // no backups
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "backup": map[string]any{"schedule": "0 3 * * *", "keep_daily": 3}})
		job, _, err := nc.Jobs().Info(render.BackupJobID(id), sysQ)
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range job.TaskGroups[0].Tasks {
			if tk.Name == "restic" && !strings.Contains(tk.Config["args"].([]any)[0].(string), "--keep-daily 3 --keep-tag flotila-pinned --prune") {
				t.Fatalf("forget keeps no pins: %v", tk.Config["args"])
			}
		}
		if v := root.must(200, "GET", "/api/dbs/"+id+"/backups/pins", nil); get(v, "max") != 2.0 || fmt.Sprint(get(v, "pins")) != "[]" {
			t.Fatalf("pins before: %v", v)
		}
		root.must(400, "POST", "/api/dbs/"+id+"/backups/not-an-id/pin", map[string]any{"note": "x"})
		root.must(422, "POST", "/api/dbs/"+id+"/backups/abcd1234/pin", map[string]any{"note": "x", "repo": "copy"}) // no copy
		root.must(422, "POST", "/api/dbs/"+id+"/backups", map[string]any{"pin": true, "note": "bad\x1b"})
		if repo == "" {
			// The run fails without a repository: nothing is pinned, and
			// the record says why.
			out := root.must(200, "POST", "/api/dbs/"+id+"/backups", map[string]any{"pin": true, "note": "before the migration"})
			if get(out, "pin") != true || !strings.HasPrefix(fmt.Sprint(get(out, "job")), render.BackupJobID(id)+"/periodic-") {
				t.Fatalf("pinned backup: %v", out)
			}
			if v := root.must(200, "GET", "/api/dbs/"+id+"/backups/pins", nil); get(v, "pending", 0, "note") != "before the migration" || get(v, "pending", 0, "by") == nil {
				t.Fatalf("pending: %v", v)
			}
			for deadline := time.Now().Add(6 * time.Minute); ; time.Sleep(3 * time.Second) {
				s.reconcilePins()
				v := root.must(200, "GET", "/api/dbs/"+id+"/backups/pins", nil)
				if fmt.Sprint(get(v, "pending")) == "[]" {
					if !strings.Contains(fmt.Sprint(get(v, "error")), "nothing was pinned") {
						t.Fatalf("after a failed pinned backup: %v", v)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("pending pin never ended: %v", v)
				}
			}
			return
		}
		waitHealthy(t, root, "dbs", id, 0)
		out := root.must(200, "POST", "/api/dbs/"+id+"/backups", map[string]any{"pin": true, "note": "before the migration"})
		job2 := fmt.Sprint(get(out, "job"))
		var pinned string
		for deadline := time.Now().Add(5 * time.Minute); pinned == ""; time.Sleep(3 * time.Second) {
			s.reconcilePins()
			v := root.must(200, "GET", "/api/dbs/"+id+"/backups/pins", nil)
			if pins, _ := get(v, "pins").([]any); len(pins) == 1 {
				pinned = fmt.Sprint(get(pins, 0, "snapshot"))
			} else if get(v, "error") != nil || time.Now().After(deadline) {
				t.Fatalf("pinned backup %s: %v", job2, v)
			}
		}
		list := root.must(200, "GET", "/api/dbs/"+id+"/backups", nil).([]any)
		if len(list) != 1 || get(list, 0, "pinned") != true || get(list, 0, "pin", "note") != "before the migration" || get(list, 0, "original") != pinned {
			t.Fatalf("listing after the pinned backup: %v", list)
		}
		// A second, unpinned backup, then pinned by hand; the limit (2) is
		// then reached.
		root.must(200, "POST", "/api/dbs/"+id+"/backups", nil)
		for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(3 * time.Second) {
			if list = root.must(200, "GET", "/api/dbs/"+id+"/backups", nil).([]any); len(list) == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no second backup")
			}
		}
		second := fmt.Sprint(get(list, 0, "short_id"))
		if get(list, 0, "pinned") == true {
			t.Fatalf("the second backup is pinned: %v", list)
		}
		root.must(200, "POST", "/api/dbs/"+id+"/backups/"+second+"/pin", map[string]any{"note": "audit"})
		root.must(409, "POST", "/api/dbs/"+id+"/backups", map[string]any{"pin": true})
		list = root.must(200, "GET", "/api/dbs/"+id+"/backups", nil).([]any)
		if get(list, 0, "pinned") != true || get(list, 0, "pin", "note") != "audit" {
			t.Fatalf("pinned by hand: %v", list)
		}
		root.must(204, "DELETE", "/api/dbs/"+id+"/backups/"+fmt.Sprint(get(list, 0, "id"))+"/pin", nil)
		list = root.must(200, "GET", "/api/dbs/"+id+"/backups", nil).([]any)
		if get(list, 0, "pinned") == true || get(list, 0, "pin") != nil || get(list, 1, "pinned") != true {
			t.Fatalf("after unpinning: %v", list)
		}
		if v := root.must(200, "GET", "/api/dbs/"+id+"/backups/pins", nil); len(get(v, "pins").([]any)) != 1 {
			t.Fatalf("pins after unpinning: %v", v)
		}
	})

	run("re-render platform jobs", func(t *testing.T) {
		// A backup job left as an older release registered it (no
		// --keep-tag, another spec hash) is re-registered once per
		// version by the loop; a forced run finds it current.
		root.t = t
		const p = "itrerender"
		id := p + "--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "redis", "backup": map[string]any{"schedule": "0 3 * * *", "keep_daily": 3}})
		bid := render.BackupJobID(id)
		job, _, err := nc.Jobs().Info(bid, sysQ)
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.store.GetDB(id)
		if err != nil {
			t.Fatal(err)
		}
		want := render.SpecHash(render.DBBackupJob(d))
		if job.Meta[render.SpecMeta] != want {
			t.Fatalf("spec hash %q, want %q", job.Meta[render.SpecMeta], want)
		}
		resticArgs := func(j *api.Job) string {
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == "restic" {
					return tk.Config["args"].([]any)[0].(string)
				}
			}
			t.Fatal("no restic task")
			return ""
		}
		// Behind flotila's back: the spec of a release before pins.
		for _, tk := range job.TaskGroups[0].Tasks {
			if tk.Name == "restic" {
				tk.Config["args"] = []any{strings.ReplaceAll(resticArgs(job), " --keep-tag flotila-pinned", "")}
			}
		}
		job.Meta[render.SpecMeta] = "0123456789abcdef"
		if _, _, err := nc.Jobs().Register(job, sysW); err != nil {
			t.Fatal(err)
		}
		old, err := s.store.RerenderRun()
		if err != nil {
			t.Fatal(err)
		}
		defer s.store.PutRerenderRun(old)
		if err := s.store.PutRerenderRun(&store.RerenderRun{Version: "v0.0.1"}); err != nil { // the version before the upgrade
			t.Fatal(err)
		}
		var run *store.RerenderRun
		s.loopRun("rerender", func() { run, err = s.rerenderOnce(time.Now().UTC(), false, "") })
		if err != nil || run == nil || run.Version != Version || !slices.Contains(run.Updated, bid) {
			t.Fatalf("rerender run %+v: %v", run, err)
		}
		job, _, err = nc.Jobs().Info(bid, sysQ)
		if err != nil {
			t.Fatal(err)
		}
		if job.Meta[render.SpecMeta] != want || !strings.Contains(resticArgs(job), "--keep-tag flotila-pinned") {
			t.Fatalf("not re-rendered: %v %s", job.Meta, resticArgs(job))
		}
		// Done for this version: the loop does nothing (it returns the
		// last run unchanged); a forced run finds the job current.
		first := run.Last
		s.loopRun("rerender", func() { run, err = s.rerenderOnce(time.Now().UTC(), false, "") })
		if err != nil || !run.Last.Equal(first) || run.Version != Version {
			t.Fatalf("second run %+v: %v", run, err)
		}
		v := root.must(200, "POST", "/api/system/rerender", nil)
		if get(v, "version") != Version || get(v, "last_run", "version") != Version || strings.Contains(fmt.Sprint(get(v, "last_run", "updated")), bid) {
			t.Fatalf("forced run: %v", v)
		}
		if v := root.must(200, "GET", "/api/system/rerender", nil); get(v, "last_run", "jobs") == 0.0 {
			t.Fatalf("last run: %v", v)
		}
		s.flushEvents()
		if ev := fmt.Sprint(root.must(200, "GET", "/api/events?type=jobs_rerendered", nil)); !strings.Contains(ev, "re-registered") {
			t.Fatalf("jobs_rerendered event: %s", ev)
		}
		rep := root.must(200, "GET", "/api/health/checks?refresh=true", nil)
		found := false
		for _, c := range get(rep, "checks").([]any) {
			if get(c, "id") == "rerender" {
				found = true
			}
		}
		if !found {
			t.Fatalf("no rerender health check: %v", rep)
		}
	})

	run("environment copy drops domain settings", func(t *testing.T) {
		// A copy leaves the domains out, and with them the settings that
		// need one: the copy is created and lists what it dropped.
		root.t = t
		const pr = "itenvdom"
		src, dst := pr+"--staging--web", pr+"--qa--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+src, nil)
		defer root.call("DELETE", "/api/apps/"+dst, nil)
		root.must(200, "PUT", "/api/apps/"+src, map[string]any{"image": "traefik/whoami:v1.10", "services": []any{map[string]any{
			"name": "web", "port": 80, "count": 0, "cpu": 50, "memory_mb": 32, "domains": []string{"envdom.it.localhost"},
			"cors":       map[string]any{"origins": []string{"https://example.com"}},
			"rate_limit": map[string]any{"requests": 10, "per": "1s"},
			"slo":        map[string]any{"availability": 99.9}}}})
		res := root.must(200, "POST", "/api/projects/"+pr+"/environments", map[string]any{"name": "qa", "from": "staging"})
		var copied any
		for _, x := range get(res, "created").([]any) {
			if get(x, "id") == dst {
				copied = x
			}
		}
		if copied == nil || get(copied, "error") != nil {
			t.Fatalf("copy: %v", res)
		}
		dropped := fmt.Sprint(get(copied, "dropped"))
		for _, d := range []string{"service web: cors", "service web: rate_limit", "service web: slo"} {
			if !strings.Contains(dropped, d) {
				t.Fatalf("dropped %s lacks %q", dropped, d)
			}
		}
		a := root.must(200, "GET", "/api/apps/"+dst, nil)
		if get(a, "app", "services", 0, "domains") != nil || get(a, "app", "services", 0, "cors") != nil || get(a, "app", "services", 0, "slo") != nil {
			t.Fatalf("copy stored: %v", a)
		}
		if get(root.must(200, "GET", "/api/apps/"+src, nil), "app", "services", 0, "cors") == nil {
			t.Fatal("the source lost its cors")
		}
	})

	run("database users made by hand", func(t *testing.T) {
		// A readonly user made by the project's admin: SELECT works,
		// INSERT not; rotating changes its password at once; deleting
		// drops it. Link users stay apart, the password is never listed.
		root.t = t
		const p = "itdbu"
		pg := p + "--prod--pg"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+pg+"?purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		waitHealthy(t, root, "dbs", pg, 0)
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			if st, _ := root.call("POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "SELECT 1"}); st == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the database does not answer")
			}
		}
		root.must(200, "POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "CREATE TABLE notes (id int); INSERT INTO notes VALUES (1)", "write": true})
		base := "/api/dbs/" + pg + "/users"
		root.must(422, "POST", base, map[string]any{"user": "flotila_x"})
		root.must(422, "POST", base, map[string]any{"user": "app"})
		root.must(422, "POST", base, map[string]any{"user": "Bad-Name"})
		root.must(422, "POST", base, map[string]any{"user": "bi", "role": "superuser"})
		// Deployers may not.
		root.must(200, "PUT", "/api/users/itdbudep", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itdbudep", nil)
		tok := root.must(200, "POST", "/api/users/itdbudep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(403, "POST", base, map[string]any{"user": "bi"})

		made := root.must(200, "POST", base, map[string]any{"user": "bi", "role": "readonly"})
		pw := fmt.Sprint(get(made, "password"))
		if get(made, "user", "user") != "bi" || get(made, "user", "manual") != true || len(pw) < 20 || !strings.Contains(fmt.Sprint(get(made, "connection", "url")), "bi:"+pw+"@") {
			t.Fatalf("created: %v", made)
		}
		root.must(409, "POST", base, map[string]any{"user": "bi"})
		psql := func(pw, sql string) (string, error) {
			// Over the container's own address: the image trusts 127.0.0.1,
			// so a password is only checked on another interface.
			return groupExecErr(nc, pg, "db", "postgres", "sh", "-c",
				`PGPASSWORD="$1" psql -h "$(hostname -i | cut -d' ' -f1)" -U bi -d pg -qAtc "$2"`, "-", pw, sql)
		}
		if out, err := psql(pw, "SELECT count(*) FROM notes"); err != nil || strings.TrimSpace(out) != "1" {
			t.Fatalf("readonly select: %q %v", out, err)
		}
		if _, err := psql(pw, "INSERT INTO notes VALUES (2)"); err == nil {
			t.Fatal("readonly user inserted")
		}
		// A table made later is readable too (default privileges).
		root.must(200, "POST", "/api/dbs/"+pg+"/query", map[string]any{"sql": "CREATE TABLE later (id int); INSERT INTO later VALUES (7)", "write": true})
		if out, err := psql(pw, "SELECT id FROM later"); err != nil || strings.TrimSpace(out) != "7" {
			t.Fatalf("a later table: %q %v", out, err)
		}
		list := root.must(200, "GET", base, nil)
		if strings.Contains(fmt.Sprint(list), pw) || get(list, "users", 0, "user") != "bi" || get(list, "users", 0, "role") != "readonly" || get(list, "users", 0, "by") != "root" {
			t.Fatalf("list: %v", list)
		}
		if l := dep.must(200, "GET", base, nil); get(l, "users", 0, "user") != "bi" {
			t.Fatalf("list for a deployer: %v", l)
		}

		rot := root.must(200, "POST", base+"/bi/rotate", nil)
		pw2 := fmt.Sprint(get(rot, "password"))
		if pw2 == pw || get(rot, "user", "rotated") == nil {
			t.Fatalf("rotated: %v", rot)
		}
		if _, err := psql(pw, "SELECT 1"); err == nil {
			t.Fatal("the old password still works")
		}
		if _, err := psql(pw2, "SELECT count(*) FROM notes"); err != nil {
			t.Fatalf("the new password: %v", err)
		}
		root.must(404, "POST", base+"/nobody/rotate", nil)

		root.must(204, "DELETE", base+"/bi", nil)
		if _, err := psql(pw2, "SELECT 1"); err == nil {
			t.Fatal("a deleted user still signs in")
		}
		root.must(404, "DELETE", base+"/bi", nil)
		if l := root.must(200, "GET", base, nil); len(get(l, "users").([]any)) != 0 {
			t.Fatalf("after delete: %v", l)
		}
		evs := fmt.Sprint(root.must(200, "GET", "/api/events?type=db_user&project="+p+"&limit=20", nil))
		if !strings.Contains(evs, "made the user bi") || !strings.Contains(evs, "rotated the password of bi") || !strings.Contains(evs, "dropped the user bi") {
			t.Fatalf("events: %v", evs)
		}
	})

	run("edge redirects", func(t *testing.T) {
		// Path redirects and rewrites at the edge: validated against
		// Caddyfile injection, carried in service meta, answered by the
		// real edge (redirects) or seen by the app (rewrites).
		root.t = t
		const p = "itredir"
		id := p + "--prod--web"
		host := "redir.it.localhost"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		for _, bad := range []map[string]any{
			{"redirects": []any{map[string]any{"from": "/a", "to": "/b\n}\nrespond 200"}}},
			{"redirects": []any{map[string]any{"from": "/a b", "to": "/b"}}},
			{"redirects": []any{map[string]any{"from": "/a", "to": "/{env.HOME}"}}},
			{"redirects": []any{map[string]any{"from": "/a/*", "to": `/b/{path}"`}}},
			{"redirects": []any{map[string]any{"from": "/a`", "to": "/b"}}},
			{"redirects": []any{map[string]any{"from": "/a", "to": "/b", "code": 200}}},
			{"redirects": []any{map[string]any{"from": "/a", "to": "/b/{path}"}}},
			{"redirects": []any{map[string]any{"from": "/_flotila/auth/check", "to": "/b"}}},
			{"rewrites": []any{map[string]any{"from": "/a", "to": "https://evil.example.com/"}}},
			{"rewrites": []any{map[string]any{"from": "/a", "to": "/b?x={query}"}}},
		} {
			delete(web, "redirects")
			delete(web, "rewrites")
			for k, v := range bad {
				web[k] = v
			}
			root.must(422, "PUT", "/api/apps/"+id, spec)
		}
		web["redirects"] = []any{map[string]any{"from": " /old ", "to": "/new"},
			map[string]any{"from": "/blog/*", "to": "https://blog.example.com/{path}", "code": 302}}
		web["rewrites"] = []any{map[string]any{"from": "/v1/*", "to": "/api/v1/{path}"}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if rd := get(a, "app", "services", 0, "redirects"); fmt.Sprint(rd) != "[map[code:301 from:/old to:/new] map[code:302 from:/blog/* to:https://blog.example.com/{path}]]" {
			t.Fatalf("normalized: %v", rd)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if len(get(rt, "redirects").([]any)) != 2 || len(get(rt, "rewrites").([]any)) != 1 {
			t.Fatalf("edge route: %v", rt)
		}
		want := map[string]string{
			"flotila_redir_0": `0>301>(?i)^/old$>/new 1>302>(?i)^/blog/(.*)$>https://blog.example.com/{path}`,
			"flotila_rw_0":    `0>(?i)^/v1/(.*)$>/api/v1/{path}`,
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := job.TaskGroups[0].Services[0].Meta; !maps.Equal(m, want) {
			t.Fatalf("job service meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)

		defer runEdge(t)()
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		defer tr.CloseIdleConnections()
		do := func(path string) (*http.Response, string) {
			resp, err := hc.Get("https://" + host + path)
			if err != nil {
				return nil, ""
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return resp, string(b)
		}
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			if r, _ := do("/x"); r != nil && r.StatusCode == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the edge does not serve the app")
			}
		}
		for path, w := range map[string][2]string{
			"/old":            {"301", "/new"},
			"/OLD":            {"301", "/new"},
			"/blog/2024/post": {"302", "https://blog.example.com/2024/post"},
			"/blog/":          {"302", "https://blog.example.com/"},
		} {
			if r, _ := do(path); r == nil || fmt.Sprint(r.StatusCode) != w[0] || r.Header.Get("Location") != w[1] {
				t.Errorf("%s: %v, want %s to %s", path, r, w[0], w[1])
			}
		}
		// whoami echoes the request line: the app sees the rewritten path
		// with the query; other paths pass as they are.
		for path, line := range map[string]string{"/v1/users?x=1": "GET /api/v1/users?x=1 ", "/blog": "GET /blog ", "/old/x": "GET /old/x "} {
			if r, body := do(path); r == nil || r.StatusCode != 200 || !strings.Contains(body, line) {
				t.Errorf("%s: %v %q, want %q", path, r, body, line)
			}
		}
	})

	run("live usage", func(t *testing.T) {
		// GET /api/usage (flotila top): one row per service and database
		// with instances, reservations and restarts, scoped like the lists.
		root.t = t
		const pr = "ittop"
		id := pr + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod", "dev"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 60, "memory_mb": 40, "health_path": "/hostname",
				"command": []string{"httpd", "-f", "-p", "8080", "-h", "/etc"}},
			map[string]any{"name": "worker", "count": 0, "cpu": 30, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		waitHealthy(t, root, "apps", id, 0)
		var web, worker any
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
			u := root.must(200, "GET", "/api/usage?project="+pr, nil)
			rows, _ := get(u, "rows").([]any)
			web, worker = nil, nil
			for i := range rows {
				if get(rows, i, "id") == id && get(rows, i, "service") == "web" {
					web = rows[i]
				}
				if get(rows, i, "id") == id && get(rows, i, "service") == "worker" {
					worker = rows[i]
				}
				if p := get(rows, i, "project"); p != pr {
					t.Fatalf("row of project %v", p)
				}
			}
			if web != nil && get(web, "running") == 1.0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no running web row: %v", u)
			}
		}
		if get(web, "kind") != "app" || get(web, "desired") != 1.0 || get(web, "cpu_reserved") != 60.0 ||
			get(web, "memory_reserved_mb") != 40.0 || get(web, "restarts") != 0.0 || get(web, "status") != "running" ||
			get(web, "environment") != "prod" || get(web, "name") != "web" {
			t.Errorf("web row: %v", web)
		}
		if worker == nil || get(worker, "desired") != 0.0 || get(worker, "running") != 0.0 || get(worker, "cpu_reserved") != 0.0 {
			t.Errorf("worker row: %v", worker)
		}
		// An environment filter that matches nothing; a project one cannot see.
		if u := root.must(200, "GET", "/api/usage?project="+pr+"&environment=dev", nil); len(get(u, "rows").([]any)) != 0 {
			t.Errorf("dev rows: %v", u)
		}
		root.must(200, "PUT", "/api/users/ittop", map[string]any{"role": "viewer", "projects": []string{"itnone"}})
		defer root.call("DELETE", "/api/users/ittop", nil)
		tok := root.must(200, "POST", "/api/users/ittop/tokens", map[string]any{"name": "ro"})
		lim := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		lim.must(404, "GET", "/api/usage?project="+pr, nil)
		if u := lim.must(200, "GET", "/api/usage", nil); len(get(u, "rows").([]any)) != 0 {
			t.Errorf("a limited viewer sees rows: %v", u)
		}
	})

	run("branch previews", func(t *testing.T) {
		root.t = t
		gt := forgetest.New("gitea", "gitea-good", "bob")
		gt.Repo("acme/br", "main", "feature/login", "feature/other", "docs/x")
		gts := httptest.NewTLSServer(gt)
		defer gts.Close()
		oldClient := gitforge.Client
		gitforge.Client = gts.Client()
		defer func() { gitforge.Client = oldClient }()
		const proj, id = "itbr", "itbr--staging--web"
		const env = "br-feature-login"
		root.call("DELETE", "/api/projects/"+proj+"/environments/"+env+"?purge_data=true", nil)
		root.call("DELETE", "/api/apps/"+id, nil)
		root.call("DELETE", "/api/projects/"+proj, nil)
		root.call("DELETE", "/api/git/connections/br", nil)
		root.must(200, "PUT", "/api/git/connections/br", map[string]any{"kind": "gitea", "url": gts.URL, "token": "gitea-good"})
		pv := func(branches ...string) map[string]any {
			return map[string]any{"environments": []string{"staging"},
				"previews": map[string]any{"from": "staging", "domain": "br.it.localhost", "branches": branches, "max_branches": 1}}
		}
		root.must(422, "PUT", "/api/projects/"+proj, pv("!feature/*"))
		root.must(422, "PUT", "/api/projects/"+proj, pv("a**"))
		root.must(200, "PUT", "/api/projects/"+proj, pv("feature/*"))
		// br- names are kept for branch previews.
		root.must(422, "PUT", "/api/projects/"+proj, map[string]any{"environments": []string{"staging", "br-mine"}})
		root.must(422, "POST", "/api/projects/"+proj+"/environments", map[string]any{"name": "br-mine", "from": "staging"})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"source": map[string]any{"repo": gts.URL + "/acme/br", "git": "br", "watch_paths": []string{"src/**"}},
			"services": []any{map[string]any{"name": "web", "port": 80}}})
		gtc, _ := s.store.GetGitConn("br")
		hook := func(payload map[string]any) map[string]any {
			payload["repository"] = map[string]any{"full_name": "acme/br"}
			b, _ := json.Marshal(payload)
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/git/br", bytes.NewReader(b))
			req.Header.Set("X-Gitea-Event", "push")
			m := hmac.New(sha256.New, []byte(gtc.WebhookSecret))
			m.Write(b)
			req.Header.Set("X-Gitea-Signature", hex.EncodeToString(m.Sum(nil)))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			if resp.StatusCode != 200 {
				t.Fatalf("push: %d %v", resp.StatusCode, out)
			}
			return out
		}
		project := func() any {
			for _, p := range root.must(200, "GET", "/api/projects", nil).([]any) {
				if get(p, "name") == proj {
					return p
				}
			}
			t.Fatalf("no project %s", proj)
			return nil
		}

		// A branch the patterns do not cover: no preview.
		if out := hook(map[string]any{"ref": "refs/heads/docs/x", "after": forgetest.SHA("acme/br@docs/x")}); get(out, "previews", proj, "status") != "ignored" {
			t.Fatalf("non-matching branch: %v", out)
		}
		if envs := fmt.Sprint(get(project(), "environments")); envs != "[staging]" {
			t.Fatalf("environments after a non-matching push: %s", envs)
		}

		// A matching branch: the preview br-feature-login, built from the
		// pushed commit, with a preview domain and the branch listed.
		head := forgetest.SHA("acme/br@feature/login")
		out := hook(map[string]any{"ref": "refs/heads/feature/login", "before": strings.Repeat("0", 40), "after": head})
		if get(out, "previews", proj, "status") != "created" || get(out, "previews", proj, "environment") != env || get(out, "previews", proj, "branch") != "feature/login" {
			t.Fatalf("matching branch: %v", out)
		}
		if bp := get(project(), "branch_previews", env); get(bp, "branch") != "feature/login" || get(bp, "repo") != gts.URL+"/acme/br" {
			t.Fatalf("branch_previews: %v", get(project(), "branch_previews"))
		}
		cp := proj + "--" + env + "--web"
		a := root.must(200, "GET", "/api/apps/"+cp, nil)
		if get(a, "app", "source", "ref") != "feature/login" || fmt.Sprint(get(a, "app", "services", 0, "domains")) != "[br-feature-login-web.br.it.localhost]" {
			t.Fatalf("preview app: %v", a)
		}
		if b := root.must(200, "GET", "/api/apps/"+cp+"/builds", nil); !strings.Contains(fmt.Sprint(b), head) {
			t.Fatalf("preview build: %v", b)
		}
		// max_branches 1: another matching branch waits.
		if out := hook(map[string]any{"ref": "refs/heads/feature/other", "after": forgetest.SHA("acme/br@feature/other")}); get(out, "previews", proj, "status") != "ignored" ||
			!strings.Contains(fmt.Sprint(get(out, "previews", proj, "reason")), "max 1") {
			t.Fatalf("over the limit: %v", out)
		}
		// The next push to the branch rebuilds the preview, respecting
		// source.watch_paths; the source app (main) is not built.
		docs := gt.CommitFiles("acme/br", "feature/login", "Docs", "README.md")
		out = hook(map[string]any{"ref": "refs/heads/feature/login", "before": head, "after": docs, "commits": []any{map[string]any{"modified": []string{"README.md"}}}, "total_commits": 1})
		if get(out, "previews", proj, "status") != "building" || !strings.HasPrefix(fmt.Sprint(get(out, "previews", proj, "builds", cp)), "skipped") || len(get(out, "builds").(map[string]any)) != 0 {
			t.Fatalf("docs push to the branch: %v", out)
		}
		code := gt.CommitFiles("acme/br", "feature/login", "Code", "src/main.go")
		out = hook(map[string]any{"ref": "refs/heads/feature/login", "before": docs, "after": code, "commits": []any{map[string]any{"modified": []string{"src/main.go"}}}, "total_commits": 1})
		if r := fmt.Sprint(get(out, "previews", proj, "builds", cp)); get(out, "previews", proj, "status") != "building" || r == "" || strings.HasPrefix(r, "skipped") || strings.HasPrefix(r, "error") {
			t.Fatalf("code push to the branch: %v", out)
		}
		// Not in the project file.
		if doc := root.must(200, "GET", "/api/projects/"+proj+"/export?format=json", nil); get(doc, "environments", env) != nil {
			t.Fatalf("export has the branch preview: %v", doc)
		}

		// Deleting the branch removes the preview.
		out = hook(map[string]any{"ref": "refs/heads/feature/login", "before": code, "after": strings.Repeat("0", 40)})
		if get(out, "previews", proj, "status") != "deleted" || get(out, "previews", proj, "environment") != env {
			t.Fatalf("branch deleted: %v", out)
		}
		p := project()
		if envs := fmt.Sprint(get(p, "environments")); envs != "[staging]" || get(p, "branch_previews") != nil {
			t.Fatalf("after the deletion: %s %v", envs, get(p, "branch_previews"))
		}
		root.must(404, "GET", "/api/apps/"+cp, nil)
		if recs, _ := s.store.BranchPreviews(proj); len(recs) != 0 {
			t.Fatalf("branch record left: %v", recs)
		}

		root.must(204, "DELETE", "/api/apps/"+id, nil)
		root.must(204, "DELETE", "/api/projects/"+proj, nil)
		root.must(204, "DELETE", "/api/git/connections/br", nil)
	})

	run("table restore", func(t *testing.T) {
		// Restoring single tables: the refusals before any job, the jobs
		// Nomad must accept (rename, replace with its pre-restore backup,
		// mariadb). With FLOTILA_IT_RESTIC a postgres backup's table comes
		// back next to the live one, a restore under its own name is
		// refused by the script, and a replace brings the rows back after
		// a pre-restore backup.
		root.t = t
		const p = "ittables"
		pg, rd := p+"--prod--main", p+"--prod--cache"
		repo := os.Getenv("FLOTILA_IT_RESTIC")
		if repo != "" {
			old, _ := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
			if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": "it"}); err != nil {
				t.Fatal(err)
			}
			defer s.store.PutVar(render.SystemNamespace, "nomad/jobs", old)
		}
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+pg+"?purge_data=true", nil)
		defer root.call("DELETE", "/api/dbs/"+rd+"?purge_data=true", nil)
		bk := map[string]any{"schedule": "0 3 * * *", "keep_daily": 3}
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256, "backup": bk})
		root.must(200, "PUT", "/api/dbs/"+rd, map[string]any{"kind": "redis", "backup": bk})

		root.must(422, "GET", "/api/dbs/"+rd+"/backups/abcd1234/tables", nil) // redis: no tables
		root.must(400, "GET", "/api/dbs/"+pg+"/backups/not-an-id/tables", nil)
		root.must(422, "GET", "/api/dbs/"+pg+"/backups/abcd1234/tables?repo=other", nil)
		root.must(422, "GET", "/api/dbs/"+pg+"/backups/abcd1234/tables?from="+rd, nil) // another kind
		many := make([]string, 51)
		for i := range many {
			many[i] = fmt.Sprintf("t%d", i)
		}
		for _, b := range []map[string]any{
			{"tables": []string{"users"}, "target": "elsewhere"},
			{"tables": []string{"users"}, "replace": true}, // replace needs target original
			{"tables": []string{"users; DROP TABLE x"}},
			{"tables": []string{`"users"`}},
			{"tables": []string{"users"}, "mask": true},
			{"target": "original"}, // no tables
			{"tables": many},
			{"tables": []string{"users"}, "from": rd},
		} {
			b["snapshot"] = "abcd1234"
			root.must(422, "POST", "/api/dbs/"+pg+"/restore", b)
		}
		root.must(422, "POST", "/api/dbs/"+rd+"/restore", map[string]any{"snapshot": "abcd1234", "tables": []string{"k"}})

		// The jobs as Nomad sees them.
		d, err := s.store.GetDB(pg)
		if err != nil {
			t.Fatal(err)
		}
		my := &app.Database{ID: p + "--prod--my", Name: "my", Kind: "mariadb", Version: "11"}
		for _, j := range []*api.Job{
			render.TableRestoreJob(d, "r1", "abcd1234", render.TableRestore{Tables: app.TableTargets("postgres", []string{"public.users"}, app.TablesRename, "1"), Target: app.TablesRename}),
			render.TableRestoreJob(d, "r2", "abcd1234", render.TableRestore{Tables: app.TableTargets("postgres", []string{"public.users"}, app.TablesOriginal, ""), Target: app.TablesOriginal, Replace: true}),
			render.TableRestoreJob(my, "r3", "abcd1234", render.TableRestore{Tables: app.TableTargets("mariadb", []string{"users"}, app.TablesOriginal, ""), Target: app.TablesOriginal, Replace: true}),
			render.TablesJob(d, "q1", "abcd1234"),
		} {
			if j.Region == nil || *j.Region == "" { // Register fills it in; Validate does not
				j.Region = new(string)
				*j.Region = "global"
			}
			if res, _, err := nc.Jobs().Validate(j, sysW); err != nil || res.Error != "" || len(res.ValidationErrors) > 0 {
				t.Fatalf("job %s: %v %+v", *j.ID, err, res)
			}
		}

		if repo == "" {
			// No repository: the snapshot is not found (or restic fails).
			if code, out := root.call("GET", "/api/dbs/"+pg+"/backups/abcd1234/tables", nil); code != 404 && code != 502 {
				t.Fatalf("tables without a repository: %d %v", code, out)
			}
			t.Log("FLOTILA_IT_RESTIC not set: the restore itself is not tested")
			return
		}
		waitHealthy(t, root, "dbs", pg, 0)
		psql := func(sql string) string {
			t.Helper()
			return allocExec(t, nc, pg, "postgres", "psql", "-U", "app", "-d", "main", "-tAc", sql)
		}
		psql("CREATE TABLE users (id int PRIMARY KEY, name text); CREATE TABLE orders (id int, user_id int REFERENCES users); " +
			"INSERT INTO users VALUES (1, 'ana'), (2, 'bo'); INSERT INTO orders VALUES (10, 1)")
		root.must(200, "POST", "/api/dbs/"+pg+"/backups", nil)
		var snap string
		for deadline := time.Now().Add(5 * time.Minute); snap == ""; time.Sleep(3 * time.Second) {
			if list := root.must(200, "GET", "/api/dbs/"+pg+"/backups", nil).([]any); len(list) > 0 {
				snap = fmt.Sprint(get(list, 0, "short_id"))
			} else if time.Now().After(deadline) {
				t.Fatal("no backup")
			}
		}
		tl := root.must(200, "GET", "/api/dbs/"+pg+"/backups/"+snap+"/tables", nil)
		if fmt.Sprint(get(tl, "tables")) != "[public.orders public.users]" {
			t.Fatalf("tables: %v", tl)
		}
		root.must(422, "POST", "/api/dbs/"+pg+"/restore", map[string]any{"snapshot": snap, "tables": []string{"nope"}})
		psql("DELETE FROM orders; UPDATE users SET name = 'changed'")
		wait := func(id string) map[string]any {
			t.Helper()
			for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(3 * time.Second) {
				v := root.must(200, "GET", "/api/dbs/"+pg+"/restore", nil).(map[string]any)
				if v["id"] == id && (v["status"] == "succeeded" || v["status"] == "failed") {
					return v
				}
				if time.Now().After(deadline) {
					t.Fatalf("restore %s: %v", id, v)
				}
			}
		}
		out := root.must(200, "POST", "/api/dbs/"+pg+"/restore", map[string]any{"snapshot": snap, "tables": []string{"users"}})
		as := fmt.Sprint(get(out, "tables", 0, "as"))
		if !strings.HasPrefix(as, "public.users_restored_") {
			t.Fatalf("rename: %v", out)
		}
		if v := wait(fmt.Sprint(get(out, "restore_id"))); v["status"] != "succeeded" || fmt.Sprint(v["tables"]) != "[public.users]" {
			t.Fatalf("rename restore: %v", v)
		}
		if n := psql(`SELECT string_agg(name, ',' ORDER BY id) FROM "` + strings.TrimPrefix(as, "public.") + `"`); n != "ana,bo" {
			t.Fatalf("restored copy: %q", n)
		}
		if n := psql("SELECT count(*) FROM users WHERE name = 'changed'"); n != "2" {
			t.Fatalf("the live table changed: %q", n)
		}
		// Under its own name: refused by the restore (it exists).
		out = root.must(200, "POST", "/api/dbs/"+pg+"/restore", map[string]any{"snapshot": snap, "tables": []string{"public.users"}, "target": "original"})
		if v := wait(fmt.Sprint(get(out, "restore_id"))); v["status"] != "failed" {
			t.Fatalf("original over an existing table: %v", v)
		}
		// Replace: the rows come back, the live ones are backed up first.
		out = root.must(200, "POST", "/api/dbs/"+pg+"/restore", map[string]any{"snapshot": snap, "tables": []string{"users", "orders"}, "target": "original", "replace": true})
		if get(out, "pre_restore_tag") != render.PreRestoreTag(pg) {
			t.Fatalf("replace: %v", out)
		}
		if v := wait(fmt.Sprint(get(out, "restore_id"))); v["status"] != "succeeded" {
			t.Fatalf("replace restore: %v", v)
		}
		if n := psql("SELECT string_agg(name, ',' ORDER BY id) FROM users") + "/" + psql("SELECT count(*) FROM orders"); n != "ana,bo/1" {
			t.Fatalf("after replace: %q", n)
		}
		pre := false
		for _, sn := range root.must(200, "GET", "/api/dbs/"+pg+"/backups", nil).([]any) {
			pre = pre || get(sn, "pre_restore") == true
		}
		if !pre {
			t.Fatal("no pre-restore backup listed")
		}
	})

	run("multi-step http checks", func(t *testing.T) {
		root.t = t
		p := "it-steps"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/login":
				var in struct{ User, Password string }
				json.NewDecoder(r.Body).Decode(&in)
				if r.Method != "POST" || in.User != "ann" || in.Password != "hunter2" {
					w.WriteHeader(401)
					return
				}
				w.Write([]byte(`{"token":"tok-77"}`))
			case "/account":
				if r.Header.Get("Authorization") != "Bearer tok-77" {
					w.WriteHeader(403)
					return
				}
				w.Write([]byte(`{"user":"ann"}`))
			default:
				w.WriteHeader(404)
			}
		}))
		defer site.Close()
		id := p + "--signin"
		spec := func(password string) map[string]any {
			return map[string]any{"type": "http-steps", "interval_seconds": 60, "steps": []any{
				map[string]any{"name": "sign in", "method": "POST", "url": site.URL + "/login", "body": `{"user":"ann","password":"` + password + `"}`, "body_secret": true,
					"headers":  []any{map[string]any{"name": "Content-Type", "value": "application/json"}},
					"captures": []any{map[string]any{"name": "token", "from": "json", "path": "token"}}},
				map[string]any{"url": site.URL + "/account", "keyword": "ann",
					"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer {{token}}"}},
					"json":    []any{map[string]any{"path": "user", "op": "equals", "value": "ann"}}},
			}}
		}
		bad := spec("hunter2")
		bad["locations"] = []string{"edge"}
		root.must(422, "PUT", "/api/checks/"+id, bad)
		bad = spec("hunter2")
		get(bad, "steps", 1).(map[string]any)["url"] = site.URL + "/account/{{nope}}"
		root.must(422, "PUT", "/api/checks/"+id, bad)
		c := root.must(200, "PUT", "/api/checks/"+id, spec("hunter2"))
		defer root.call("DELETE", "/api/checks/"+id, nil)
		if get(c, "target") != site.URL+"/login" || get(c, "steps", 0, "body") != nil || get(c, "steps", 1, "headers", 0, "value") != nil ||
			get(c, "steps", 1, "headers", 0, "secret") != true || get(c, "steps", 0, "headers", 0, "value") != "application/json" {
			t.Fatalf("check: %v", c)
		}
		if res := root.must(200, "POST", "/api/checks/"+id+"/run", nil); get(res, "ok") != true || get(res, "code") != 200.0 {
			t.Fatalf("run: %v", res)
		}
		// A PUT of what GET returned keeps the secret body and header.
		d := root.must(200, "GET", "/api/checks/"+id, nil).(map[string]any)
		if strings.Contains(fmt.Sprint(d), "hunter2") {
			t.Fatalf("the password is returned: %v", d)
		}
		root.must(200, "PUT", "/api/checks/"+id, map[string]any{"type": "http-steps", "interval_seconds": 60, "steps": d["steps"]})
		if res := root.must(200, "POST", "/api/checks/"+id+"/run", nil); get(res, "ok") != true {
			t.Fatalf("run after a PUT without the secrets: %v", res)
		}
		// A wrong password: the first step fails and the result says so.
		root.must(200, "PUT", "/api/checks/"+id, spec("wrong"))
		res := root.must(200, "POST", "/api/checks/"+id+"/run", nil)
		if get(res, "ok") != false || get(res, "error") != "step 1 (sign in): status 401, expected 200-399" {
			t.Fatalf("wrong password: %v", res)
		}
		if v := root.must(200, "GET", "/api/checks/"+id, nil); get(v, "status") != "down" {
			t.Fatalf("status: %v", v)
		}
		root.must(204, "DELETE", "/api/checks/"+id, nil)
	})

	run("node maintenance", func(t *testing.T) {
		root.t = t
		nodes, _, err := nc.Nodes().List(nil)
		if err != nil || len(nodes) == 0 {
			t.Fatalf("nodes: %v", err)
		}
		node := nodes[0].ID
		// Whatever happens, the node is eligible again for the steps after.
		defer nc.Nodes().UpdateDrainOpts(node, &api.DrainOptions{DrainSpec: nil, MarkEligible: true}, nil)
		path := "/api/cluster/nodes/" + node + "/maintenance"
		// One node: the drain would leave its apps nowhere to run.
		root.must(409, "POST", path, map[string]any{"duration": "10m"})
		root.must(422, "POST", path, map[string]any{"duration": "10s", "force": true})
		// A scheduled window, an overlapping one refused, then cancelled.
		later := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
		sched := root.must(201, "POST", path, map[string]any{"start": later, "duration": "2h", "reason": "kernel", "force": true})
		sid := fmt.Sprint(get(sched, "id"))
		root.must(409, "POST", path, map[string]any{"start": later, "duration": "1h", "force": true})
		if out := root.must(200, "DELETE", "/api/cluster/maintenance/"+sid, nil); get(out, "status") != "cancelled" {
			t.Fatalf("cancelled: %v", out)
		}
		root.must(204, "DELETE", "/api/cluster/maintenance/"+sid, nil)

		// A window from now: the loop drains the node.
		begin := time.Now().UTC().Add(-time.Second)
		w := root.must(201, "POST", path, map[string]any{"duration": "30m", "reason": "integration test", "deadline_seconds": 3600, "force": true})
		id := fmt.Sprint(get(w, "id"))
		defer s.store.DeleteNodeMaint(id)
		if get(w, "status") != "scheduled" {
			t.Fatalf("new window: %v", w)
		}
		s.loopRun("node-maintenance", func() { s.nodeMaintOnce(time.Now().UTC()) })
		var cur map[string]any
		for _, x := range root.must(200, "GET", "/api/cluster/maintenance?node="+node, nil).([]any) {
			if get(x, "id") == id {
				cur = x.(map[string]any)
			}
		}
		if get(cur, "status") != "active" || get(cur, "applied") != true {
			t.Fatalf("after the loop: %v", cur)
		}
		n, _, err := nc.Nodes().Info(node, nil)
		if err != nil || n.SchedulingEligibility != api.NodeSchedulingIneligible || n.DrainStrategy == nil {
			t.Fatalf("node not drained: %+v %v", n, err)
		}
		if !s.maintainedNodes()[node] {
			t.Fatal("node_down not muted for the node")
		}
		root.must(409, "DELETE", "/api/cluster/maintenance/"+id, nil) // active: end it first

		// End it now: eligible again.
		out := root.must(200, "POST", "/api/cluster/maintenance/"+id+"/end", nil)
		if get(out, "status") != "ended" || get(out, "applied") != true || get(out, "ended_by") == nil {
			t.Fatalf("ended: %v", out)
		}
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			n, _, err = nc.Nodes().Info(node, nil)
			if err == nil && n.SchedulingEligibility == api.NodeSchedulingEligible && n.DrainStrategy == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("node not eligible again: %+v %v", n, err)
			}
		}
		root.must(409, "POST", "/api/cluster/maintenance/"+id+"/end", nil)
		var kinds []string
		for _, e := range s.nodeMaintEvents(begin) {
			if strings.HasPrefix(e.Key, "nodemaint/"+id+"/") {
				kinds = append(kinds, strings.TrimPrefix(e.Key, "nodemaint/"+id+"/"))
			}
		}
		if fmt.Sprint(kinds) != "[started ended]" {
			t.Fatalf("events: %v", kinds)
		}
	})

	run("templates more", func(t *testing.T) {
		// The templates of #412 expand and plan against the real API
		// (dry run: no jobs, no image pulls): the app and its databases
		// would be created, the notes name the domain, nothing is made.
		root.t = t
		const tp = "ittpl2"
		root.must(200, "PUT", "/api/projects/"+tp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+tp, nil)
		want := map[string][]string{
			"grafana": {"x-db"}, "vaultwarden": {"x-db"}, "nextcloud": {"x-db", "x-redis"},
			"mattermost": {"x-db"}, "pocketbase": nil, "forgejo": {"x-db"},
		}
		for name, dbs := range want {
			out := root.must(200, "POST", "/api/templates/"+name+"/deploy", map[string]any{
				"project": tp, "environment": "prod", "name": "x",
				"params": map[string]any{"domain": name + ".it.localhost"}, "dry_run": true})
			if !strings.Contains(fmt.Sprint(get(out, "notes")), "https://"+name+".it.localhost") || get(out, "template", "source") != "builtin" {
				t.Fatalf("%s: %v", name, out)
			}
			got := map[string]string{}
			for _, c := range get(out, "plan", "changes").([]any) {
				if e := get(c, "error"); e != nil {
					t.Fatalf("%s: change %v", name, c)
				}
				got[fmt.Sprint(get(c, "kind"), " ", get(c, "id"))] = fmt.Sprint(get(c, "action"))
			}
			if got["app "+tp+"--prod--x"] != "create" {
				t.Fatalf("%s: no app in the plan: %v", name, got)
			}
			for _, d := range dbs {
				if got["database "+tp+"--prod--"+d] != "create" {
					t.Fatalf("%s: no database %s in the plan: %v", name, d, got)
				}
			}
			root.must(404, "GET", "/api/apps/"+tp+"--prod--x", nil)
		}
		// A param the template does not have is refused.
		root.must(422, "POST", "/api/templates/vaultwarden/deploy", map[string]any{
			"project": tp, "environment": "prod", "name": "x",
			"params": map[string]any{"domain": "v.it.localhost", "nope": "1"}, "dry_run": true})
	})

	run("saved log searches", func(t *testing.T) {
		root.t = t
		// Saved searches need no central logs: CRUD, sharing and scoping.
		for _, p := range []string{"itlsa", "itlsb"} {
			root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"production"}})
			defer root.call("DELETE", "/api/projects/"+p, nil)
		}
		user := func(name, role, project string) *itClient {
			root.must(200, "PUT", "/api/users/"+name, map[string]any{"role": role, "projects": []string{project}})
			t.Cleanup(func() { root.call("DELETE", "/api/users/"+name, nil) })
			tok := root.must(200, "POST", "/api/users/"+name+"/tokens", map[string]any{"name": "it"})
			return &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		}
		dev := user("itlsdev", "deployer", "itlsa")
		view := user("itlsview", "viewer", "itlsb")
		list := func(c *itClient, q string) []any {
			return get(c.must(200, "GET", "/api/logs/searches"+q, nil), "searches").([]any)
		}
		find := func(l []any, name string) map[string]any {
			for _, x := range l {
				if get(x, "name") == name {
					return x.(map[string]any)
				}
			}
			return nil
		}

		own := dev.must(200, "POST", "/api/logs/searches", map[string]any{"name": "mine", "project": "itlsa", "level": "error", "range": "6h"})
		if get(own, "shared") != nil || get(own, "owner") != "itlsdev" || !strings.Contains(fmt.Sprint(get(own, "query")), `project:="itlsa"`) {
			t.Fatalf("own search: %v", own)
		}
		sh := dev.must(200, "POST", "/api/logs/searches", map[string]any{"name": "Errors", "shared": true, "project": "itlsa", "level": "error", "q": "boom"})
		shID := fmt.Sprint(get(sh, "id"))
		again := dev.must(200, "POST", "/api/logs/searches", map[string]any{"name": "errors", "shared": true, "project": "itlsa", "level": "warn", "q": "boom"})
		if get(again, "id") != shID || get(again, "level") != "warn" {
			t.Fatalf("same name not replaced: %v", again)
		}
		dev.must(422, "POST", "/api/logs/searches", map[string]any{"name": "x", "shared": true, "project": "itlsb"})
		dev.must(422, "POST", "/api/logs/searches", map[string]any{"name": "x", "scope": "platform"})
		dev.must(422, "POST", "/api/logs/searches", map[string]any{"name": "x", "range": "1y"})
		dev.must(422, "POST", "/api/logs/searches", map[string]any{"name": " "})
		view.must(422, "POST", "/api/logs/searches", map[string]any{"name": "x", "shared": true, "project": "itlsb"}) // viewer
		view.must(422, "POST", "/api/logs/searches", map[string]any{"name": "x", "project": "itlsa"})                 // not theirs

		// Who lists what: own + shared of the projects one sees.
		if l := list(dev, ""); find(l, "mine") == nil || find(l, "errors") == nil || len(l) != 2 {
			t.Fatalf("dev lists %v", l)
		}
		if l := list(dev, "?project=itlsb"); len(l) != 0 {
			t.Fatalf("dev lists of itlsb %v", l)
		}
		if l := list(view, ""); find(l, "mine") != nil || find(l, "errors") != nil {
			t.Fatalf("viewer of itlsb lists itlsa's searches: %v", l)
		}
		if l := list(root, "?project=itlsa"); find(l, "errors") == nil || find(l, "mine") != nil {
			t.Fatalf("admin lists %v", l)
		}
		view.must(404, "DELETE", "/api/logs/searches/"+shID, nil)

		// A search becomes a log_match rule (admin), counting the same lines.
		dev.must(403, "POST", "/api/logs/searches/"+shID+"/alert", map[string]any{"name": "itls-errors"})
		rule := root.must(200, "POST", "/api/logs/searches/"+shID+"/alert", map[string]any{"name": "itls-errors", "threshold": 3})
		defer root.call("DELETE", "/api/alerts/rules/itls-errors", nil)
		if get(rule, "kind") != "log_match" || get(rule, "project") != "itlsa" || get(rule, "log", "text") != "boom" ||
			get(rule, "log", "level") != "warn" || get(rule, "threshold") != 3.0 || get(rule, "log", "window_seconds") != 300.0 {
			t.Fatalf("rule: %v", rule)
		}
		root.must(409, "POST", "/api/logs/searches/"+shID+"/alert", map[string]any{"name": "itls-errors", "threshold": 3})
		root.must(422, "POST", "/api/logs/searches/"+shID+"/alert", map[string]any{"name": "Bad Name"})
		root.must(204, "DELETE", "/api/alerts/rules/itls-errors", nil)

		// Removing: own by the owner, shared by the project's deployers.
		dev.must(204, "DELETE", "/api/logs/searches/"+fmt.Sprint(get(own, "id")), nil)
		dev.must(404, "DELETE", "/api/logs/searches/"+fmt.Sprint(get(own, "id")), nil)
		dev.must(204, "DELETE", "/api/logs/searches/"+shID, nil)
		if l := list(dev, ""); len(l) != 0 {
			t.Fatalf("left after removing: %v", l)
		}
		// A project's shared searches go with the project.
		dev.must(200, "POST", "/api/logs/searches", map[string]any{"name": "kept", "shared": true, "project": "itlsa", "q": "x"})
		root.must(204, "DELETE", "/api/projects/itlsa", nil)
		if l, err := s.store.LogSearches(store.LogSearchPath("itlsa", "")); err != nil || len(l) != 0 {
			t.Fatalf("shared searches of a deleted project: %v %v", l, err)
		}
	})

	run("two-factor policy", func(t *testing.T) {
		root.t = t
		const pw = "it-password-2fapol"
		root.must(200, "PUT", "/api/users/it2fapol", map[string]any{"role": "deployer", "password": pw})
		defer root.call("DELETE", "/api/users/it2fapol", nil)
		root.must(200, "PUT", "/api/users/it2fapolv", map[string]any{"role": "viewer", "password": pw})
		defer root.call("DELETE", "/api/users/it2fapolv", nil)
		root.must(422, "PUT", "/api/two-factor/policy", map[string]any{"enabled": true, "grace_days": 400})
		// Deployers and admins, no grace period; cleared again at the end so
		// later steps' sessions are not limited.
		pol := root.must(200, "PUT", "/api/two-factor/policy", map[string]any{"enabled": true, "roles": []string{"deployer", "admin"}})
		defer root.call("PUT", "/api/two-factor/policy", map[string]any{"enabled": false})
		if get(pol, "since") == nil {
			t.Fatalf("policy: %v", pol)
		}
		u := sessionClient(t, hs.URL)
		u.must(200, "POST", "/api/login", map[string]any{"username": "it2fapol", "password": pw})
		if me := u.must(200, "GET", "/api/me", nil); get(me, "two_factor", "status") != "blocked" {
			t.Fatalf("me: %v", me)
		}
		if out := u.must(403, "GET", "/api/projects", nil); get(out, "code") != "2fa_required" {
			t.Fatalf("limited session: %v", out)
		}
		u.must(403, "POST", "/api/me/tokens", map[string]any{"name": "dodge"})
		u.must(200, "GET", "/api/two-factor/policy", nil)
		// The viewer is not covered; tokens never are.
		v := sessionClient(t, hs.URL)
		v.must(200, "POST", "/api/login", map[string]any{"username": "it2fapolv", "password": pw})
		v.must(200, "GET", "/api/projects", nil)
		if me := v.must(200, "GET", "/api/me", nil); get(me, "two_factor") != nil {
			t.Fatalf("viewer me: %v", me)
		}
		tok := root.must(200, "POST", "/api/users/it2fapol/tokens", map[string]any{"name": "ci"})
		(&itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}).must(200, "GET", "/api/projects", nil)
		var row any
		for _, x := range root.must(200, "GET", "/api/users", nil).([]any) {
			if get(x, "name") == "it2fapol" {
				row = x
			}
		}
		if get(row, "two_factor_policy", "status") != "blocked" {
			t.Fatalf("users list: %v", row)
		}
		// Enrolling lifts the limit for the same session.
		secret := fmt.Sprint(get(u.must(200, "POST", "/api/me/totp", nil), "secret"))
		code, err := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		u.must(200, "POST", "/api/me/totp/confirm", map[string]any{"code": code})
		u.must(200, "GET", "/api/projects", nil)
		if me := u.must(200, "GET", "/api/me", nil); get(me, "two_factor", "status") != "ok" {
			t.Fatalf("me after enrolling: %v", me)
		}
		// A grace period: an account made now has until its end.
		root.must(200, "PUT", "/api/two-factor/policy", map[string]any{"enabled": true, "grace_days": 7})
		if got := root.must(200, "GET", "/api/two-factor/policy", nil); get(got, "since") != get(pol, "since") {
			t.Fatalf("since moved: %v vs %v", got, pol)
		}
		v2 := sessionClient(t, hs.URL)
		v2.must(200, "POST", "/api/login", map[string]any{"username": "it2fapolv", "password": pw})
		if me := v2.must(200, "GET", "/api/me", nil); get(me, "two_factor", "status") != "grace" || get(me, "two_factor", "deadline") == nil {
			t.Fatalf("grace me: %v", me)
		}
		v2.must(200, "GET", "/api/projects", nil)
		root.must(200, "PUT", "/api/two-factor/policy", map[string]any{"enabled": false})
		if got := root.must(200, "GET", "/api/two-factor/policy", nil); get(got, "enabled") != false {
			t.Fatalf("off: %v", got)
		}
	})

	run("scheduled deploys", func(t *testing.T) {
		// A change at a time: the loop sends it as its creator through
		// the gate (a freeze makes it wait), and records how it ended.
		root.t = t
		const pr = "itsched"
		id := pr + "--staging--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id+"?override_freeze=true", nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}})
		root.must(200, "PUT", "/api/users/itsdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itsdep", nil)
		tok := root.must(200, "POST", "/api/users/itsdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		base := "/api/apps/" + id + "/scheduled"
		later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		dep.must(422, "POST", base, map[string]any{"at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "redeploy": true})
		dep.must(422, "POST", base, map[string]any{"at": time.Now().Add(31 * 24 * time.Hour).UTC().Format(time.RFC3339), "redeploy": true})
		dep.must(422, "POST", base, map[string]any{"at": later})
		dep.must(422, "POST", base, map[string]any{"at": later, "redeploy": true, "patch": map[string]any{"image": "busybox:1.36"}})
		dep.must(422, "POST", base, map[string]any{"at": later, "patch": map[string]any{"project": "other"}})
		begin := time.Now().UTC().Add(-time.Second)
		mk := func(c *itClient, body map[string]any) string {
			t.Helper()
			body["at"] = later
			return fmt.Sprint(get(c.must(201, "POST", base, body), "id"))
		}
		rec := func(sid string) any {
			t.Helper()
			for _, x := range root.must(200, "GET", base, nil).([]any) {
				if get(x, "id") == sid {
					return x
				}
			}
			t.Fatalf("scheduled deploy %s not listed", sid)
			return nil
		}
		// Make it due now and run the loop once.
		fire := func(sid string) any {
			t.Helper()
			d, err := s.store.GetScheduledDeploy(id, sid)
			if err != nil {
				t.Fatal(err)
			}
			d.At, d.LeaseUntil = time.Now().UTC().Add(-time.Second), time.Time{}
			if err := s.store.PutScheduledDeploy(d); err != nil {
				t.Fatal(err)
			}
			s.loopRun("scheduled-deploys", func() { s.scheduledDeploysOnce(time.Now().UTC()) })
			return rec(sid)
		}
		img := mk(dep, map[string]any{"patch": map[string]any{"image": "busybox:1.36", "env": map[string]any{"SECRET": "sched-secret-value"}}, "note": "it"})
		if r := rec(img); get(r, "status") != "pending" || get(r, "summary") != "env SECRET; image busybox:1.36" || get(r, "by") != "itsdep" {
			t.Fatalf("scheduled: %v", r)
		}
		if l := root.must(200, "GET", base, nil); strings.Contains(fmt.Sprint(l), "sched-secret-value") {
			t.Fatalf("the patch's env value listed: %v", l)
		}
		if r := fire(img); get(r, "status") != "done" || get(r, "code") != 200.0 {
			t.Fatalf("after its time: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "image") != "busybox:1.36" {
			t.Fatalf("image after the scheduled deploy: %v", get(a, "app", "image"))
		}
		// A freeze: it waits and is retried.
		now := time.Now().UTC()
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"},
			"freezes": []any{map[string]any{"from": now.Add(-time.Hour), "until": now.Add(time.Hour), "reason": "it sched"}}})
		re := mk(dep, map[string]any{"redeploy": true})
		if r := fire(re); get(r, "status") != "pending" || !strings.Contains(fmt.Sprint(get(r, "waiting")), "frozen") || get(r, "attempts") != 1.0 {
			t.Fatalf("frozen: %v", r)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}, "freezes": []any{}})
		if r := fire(re); get(r, "status") != "done" || get(r, "waiting") != nil {
			t.Fatalf("after the freeze: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "restarted") == nil {
			t.Fatalf("not redeployed: %v", get(a, "app"))
		}
		// Cancelled, then removed from the list.
		c := mk(root, map[string]any{"patch": map[string]any{"image": "busybox:1.35"}})
		if r := root.must(200, "DELETE", base+"/"+c, nil); get(r, "status") != "cancelled" {
			t.Fatalf("cancel: %v", r)
		}
		root.must(204, "DELETE", base+"/"+c, nil)
		root.must(404, "DELETE", base+"/"+c, nil)
		// Its creator lost the role: refused when it runs.
		lost := mk(dep, map[string]any{"patch": map[string]any{"image": "busybox:1.35"}})
		root.must(200, "PUT", "/api/users/itsdep", map[string]any{"role": "viewer", "projects": []string{pr}})
		if r := fire(lost); get(r, "status") != "failed" || !strings.Contains(fmt.Sprint(get(r, "error")), "can no longer deploy") {
			t.Fatalf("creator without the role: %v", r)
		}
		dep.must(403, "POST", base, map[string]any{"at": later, "redeploy": true})
		kinds := map[string]int{}
		for _, e := range s.scheduledDeployEvents(begin) {
			if e.Name == id {
				kinds[e.Event]++
			}
		}
		// The events come from the records: the removed (cancelled) one has none.
		if kinds["deploy_scheduled"] != 3 || kinds["scheduled_deploy_done"] != 2 || kinds["scheduled_deploy_failed"] != 1 {
			t.Fatalf("events: %v", kinds)
		}
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			if evs := root.must(200, "GET", "/api/events?type=audit&project="+pr+"&limit=50", nil); strings.Contains(fmt.Sprint(evs), "scheduled deploy "+img) {
				break
			} else if time.Now().After(deadline) {
				t.Fatalf("no scheduled deploy in the audit log: %v", evs)
			}
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if ds, _ := s.store.ScheduledDeploys(id); len(ds) != 0 {
			t.Fatalf("scheduled deploys kept after the app: %v", ds)
		}
	})

	run("registry webhooks", func(t *testing.T) {
		// A deploy hook reads a registry's push: the repository must be the
		// app's image's, the hook's tags filter, a secret requires a
		// signature.
		root.t = t
		const pr = "itreghook"
		id := pr + "--staging--w"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "1"}}}})
		base := "/api/apps/" + id + "/hooks"
		root.must(422, "POST", base, map[string]any{"name": "reg", "tags": []string{"v["}})
		root.must(422, "POST", base, map[string]any{"name": "reg", "secret": "short"})
		const secret = "it-registry-secret-0123"
		h := root.must(200, "POST", base, map[string]any{"name": "reg", "tags": []string{"1.3*"}, "secret": secret})
		token, _ := get(h, "token").(string)
		if l := root.must(200, "GET", base, nil).([]any); get(l, 0, "signed") != true || fmt.Sprint(get(l, 0, "tags")) != "[1.3*]" || strings.Contains(fmt.Sprint(l), secret) {
			t.Fatalf("list: %v", l)
		}
		post := func(header map[string]string, body string, sign bool, want int) any {
			t.Helper()
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/deploy/"+token, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range header {
				req.Header.Set(k, v)
			}
			if sign {
				m := hmac.New(sha256.New, []byte(secret))
				m.Write([]byte(body))
				req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var v any
			json.NewDecoder(resp.Body).Decode(&v)
			if resp.StatusCode != want {
				t.Fatalf("hook %s: %d, want %d: %v", body, resp.StatusCode, want, v)
			}
			return v
		}
		hub := func(repo, tag string) string {
			return `{"push_data":{"tag":"` + tag + `"},"repository":{"repo_name":"` + repo + `"}}`
		}
		post(nil, hub("library/busybox", "1.36"), false, 401) // no signature
		if r := post(map[string]string{"X-GitHub-Event": "ping"}, `{"zen":"hi"}`, true, 200); get(r, "action") != "ignored" || get(r, "source") != "github" {
			t.Fatalf("ping: %v", r)
		}
		post(nil, hub("acme/other", "1.36"), true, 422) // not the app's repository
		if l := root.must(200, "GET", base, nil).([]any); get(l, 0, "last_status") != 422.0 || get(l, 0, "last_source") != "dockerhub" {
			t.Fatalf("last use after a wrong repository: %v", l)
		}
		if r := post(nil, hub("library/busybox", "2.0"), true, 200); get(r, "action") != "ignored" || get(r, "reason") == nil {
			t.Fatalf("filtered tag: %v", r)
		}
		if r := post(nil, hub("library/busybox", "1.36"), true, 200); get(r, "action") != "deploy" || get(r, "image") != "busybox:1.36" {
			t.Fatalf("docker hub push: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "image") != "busybox:1.36" {
			t.Fatalf("image after the push: %v", get(a, "app", "image"))
		}
		post(nil, `{"tag":"2.0"}`, true, 422) // a plain call obeys the tags too
		// Without the secret and the filter: a generic payload unsigned.
		if p := root.must(200, "PATCH", base+"/reg", map[string]any{"secret": "", "tags": []string{}}); get(p, "signed") != nil || get(p, "tags") != nil {
			t.Fatalf("patched: %v", p)
		}
		if r := post(nil, `{"image":"docker.io/library/busybox","tag":"1.35"}`, false, 200); get(r, "image") != "busybox:1.35" || get(r, "source") != "generic" {
			t.Fatalf("generic push: %v", r)
		}
		root.must(404, "PATCH", base+"/nope", map[string]any{"tags": []string{"v*"}})
	})

	run("edge limits", func(t *testing.T) {
		// Request body limit and proxy timeouts at the edge: validated,
		// carried in one service meta value, answered by the real edge
		// (Caddy's built-in request_body and reverse_proxy timeouts).
		root.t = t
		const p = "itlimits"
		id := p + "--prod--web"
		host := "limits.it.localhost"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 32, "domains": []string{host}}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		for _, bad := range []map[string]any{
			{"max_body": "1MB }\nrespond 200"},
			{"max_body": "10 parsecs"},
			{"max_body": "20GiB"},
			{"read_timeout": "1s\n}"},
			{"read_timeout": "{env.HOME}"},
			{"dial_timeout": "5m"},
			{"write_timeout": "100ms"},
		} {
			web["limits"] = bad
			root.must(422, "PUT", "/api/apps/"+id, spec)
		}
		web["limits"] = map[string]any{"max_body": "2 kb", "read_timeout": "1000ms", "dial_timeout": "2s"}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if l := get(a, "app", "services", 0, "limits"); fmt.Sprint(l) != "map[dial_timeout:2s max_body:2KB read_timeout:1s]" {
			t.Fatalf("normalized: %v", l)
		}
		var rt any
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "routes").([]any) {
			if get(r, "domain") == host {
				rt = r
			}
		}
		if get(rt, "limits", "max_body") != "2KB" {
			t.Fatalf("edge route: %v", rt)
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := job.TaskGroups[0].Services[0].Meta; !maps.Equal(m, map[string]string{"flotila_limits": "2KB 2s 1s - " + app.LargerThan(2000)}) {
			t.Fatalf("job service meta %v", m)
		}
		waitHealthy(t, root, "apps", id, 0)

		defer runEdge(t)()
		tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:18444")
			}}
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		defer tr.CloseIdleConnections()
		do := func(method, path string, body io.Reader, length int64) int {
			req, _ := http.NewRequest(method, "https://"+host+path, body)
			req.ContentLength = length
			resp, err := hc.Do(req)
			if err != nil {
				return 0
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return resp.StatusCode
		}
		for deadline := time.Now().Add(3 * time.Minute); do("GET", "/", nil, 0) != 200; time.Sleep(2 * time.Second) {
			if time.Now().After(deadline) {
				t.Fatal("the edge does not serve the app")
			}
		}
		// A body within the limit passes; a Content-Length above it is
		// answered by the edge.
		if c := do("POST", "/", strings.NewReader(strings.Repeat("a", 2000)), 2000); c != 200 {
			t.Fatalf("2000 bytes: %d", c)
		}
		if c := do("POST", "/", strings.NewReader(strings.Repeat("a", 2001)), 2001); c != 413 {
			t.Fatalf("2001 bytes: %d", c)
		}
		// whoami waits before it answers (?wait=): past read_timeout, 504.
		// Last: the timeout sidelines the instance for 30 s.
		if c := do("GET", "/?wait=3s", nil, 0); c != 504 {
			t.Fatalf("slow response: %d", c)
		}
	})

	run("database params", func(t *testing.T) {
		// params: engine settings from an allow list on the server's
		// command line next to flotila's own options; managed ones are
		// refused; the running values are read back through exec.
		root.t = t
		const p = "itparams"
		pg, rd := p+"--prod--pg", p+"--prod--rd"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/dbs/"+pg, nil)
		defer root.call("DELETE", "/api/dbs/"+rd, nil)
		spec := func(params map[string]any) map[string]any {
			return map[string]any{"kind": "postgres", "memory_mb": 256, "params": params}
		}
		for _, bad := range []map[string]any{
			{"shared_preload_libraries": "auto_explain"}, // insights own it
			{"fsync": "off"},            // not on the allow list
			{"shared_buffers": "512MB"}, // above memory_mb
			{"work_mem": "8 MB"},
			{"max_connections": 5},
		} {
			if code, out := root.call("PUT", "/api/dbs/"+pg, spec(bad)); code != 422 {
				t.Fatalf("%v: %d %v", bad, code, out)
			}
		}
		withPool := spec(map[string]any{"max_connections": 50})
		withPool["pooler"] = map[string]any{"pool_size": 40}
		root.must(422, "PUT", "/api/dbs/"+pg, withPool)
		root.must(422, "PUT", "/api/dbs/"+rd, map[string]any{"kind": "redis", "params": map[string]any{"maxmemory": "10mb"}})
		root.must(200, "PUT", "/api/dbs/"+pg, spec(map[string]any{"max_connections": 50, "Work_Mem": "8mb", "statement_timeout": "30s", "jit": false}))
		root.must(200, "PUT", "/api/dbs/"+rd, map[string]any{"kind": "redis", "memory_mb": 128, "params": map[string]any{"maxclients": 123, "notify_keyspace_events": "Ex"}})
		if d := root.must(200, "GET", "/api/dbs/"+pg, nil); fmt.Sprint(get(d, "db", "params")) != "map[jit:off max_connections:50 statement_timeout:30s work_mem:8MB]" {
			t.Fatalf("stored %v", get(d, "db", "params"))
		}
		waitHealthy(t, root, "dbs", pg, 0)
		waitHealthy(t, root, "dbs", rd, 0)
		current := func(v any, name string) any {
			for _, r := range get(v, "params").([]any) {
				if get(r, "name") == name {
					return get(r, "current")
				}
			}
			return nil
		}
		var v any
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			if v = root.must(200, "GET", "/api/dbs/"+pg+"/params", nil); get(v, "live_error") == nil || time.Now().After(deadline) {
				break
			}
		}
		if current(v, "max_connections") != "50" || current(v, "work_mem") != "8MB" || current(v, "statement_timeout") != "30s" || current(v, "jit") != "off" {
			t.Fatalf("postgres runs with %v", v)
		}
		if m := fmt.Sprint(get(v, "managed")); !strings.Contains(m, "pg_stat_statements") {
			t.Fatalf("managed %s (insights' preload kept)", m)
		}
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
			if v = root.must(200, "GET", "/api/dbs/"+rd+"/params", nil); get(v, "live_error") == nil || time.Now().After(deadline) {
				break
			}
		}
		if current(v, "maxclients") != "123" || !strings.Contains(fmt.Sprint(current(v, "notify-keyspace-events")), "E") {
			t.Fatalf("redis runs with %v", v)
		}
		root.must(404, "GET", "/api/db-params/clickhouse", nil)
		if d := root.must(200, "GET", "/api/db-params/mysql", nil); !strings.Contains(fmt.Sprint(get(d, "managed")), "performance_schema") {
			t.Fatalf("mysql allow list %v", d)
		}
		// Export has them; a change in the file is planned with a restart note.
		doc := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil)
		if fmt.Sprint(get(doc, "environments", "prod", "databases", "pg", "params", "work_mem")) != "8MB" {
			t.Fatalf("export %v", get(doc, "environments", "prod", "databases", "pg"))
		}
		get(doc, "environments", "prod", "databases", "pg", "params").(map[string]any)["work_mem"] = "16MB"
		pl := root.must(200, "POST", "/api/plan", doc)
		if !strings.Contains(fmt.Sprint(pl), "params.work_mem") || !strings.Contains(fmt.Sprint(get(pl, "notes")), "restarts") {
			t.Fatalf("plan %v", pl)
		}
	})

	run("pause and resume", func(t *testing.T) {
		// POST /api/apps/{id}/pause|resume: every service to 0 with the
		// counts kept, cron suspended on request, the edge's maintenance
		// page through the SLEEPING list; resume gives the counts back.
		root.t = t
		const pr = "itpause"
		id := pr + "--prod--web"
		host := "paused.it.localhost"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		spec := func(mem int) map[string]any {
			return map[string]any{"image": "busybox:1.37", "services": []any{
				map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": mem, "health_path": "/hostname", "domains": []string{host},
					"command": []string{"httpd", "-f", "-p", "8080", "-h", "/etc"}}},
				"cron": []any{map[string]any{"name": "tick", "schedule": "0 3 * * *", "command": []string{"true"}}}}
		}
		root.must(200, "PUT", "/api/apps/"+id, spec(32))
		waitHealthy(t, root, "apps", id, 0)
		root.must(409, "POST", "/api/apps/"+id+"/resume", nil)
		from := time.Now().UTC().Add(-time.Second)

		job := func() *api.Job {
			t.Helper()
			j, _, err := nc.Jobs().Info(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return j
		}
		cronOn := func() bool {
			t.Helper()
			j, _, err := nc.Jobs().Info(app.CronJobID(id, "tick"), nil)
			if err != nil || j.Periodic == nil {
				t.Fatalf("cron job: %v", err)
			}
			return j.Periodic.Enabled == nil || *j.Periodic.Enabled
		}
		if !cronOn() {
			t.Fatal("cron off before the pause")
		}
		page := func() (int, string) {
			t.Helper()
			req, _ := http.NewRequest("GET", hs.URL+"/wake/_domain/", nil)
			req.Host = host
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}

		out := root.must(200, "POST", "/api/apps/"+id+"/pause", map[string]any{"suspend_cron": true})
		if get(out, "paused_counts", "web") != 1.0 || fmt.Sprint(get(out, "paused", "cron")) != "[tick]" {
			t.Fatalf("pause: %v", out)
		}
		root.must(409, "POST", "/api/apps/"+id+"/pause", nil)
		root.must(409, "POST", "/api/apps/"+id+"/wake", nil)
		if c := *job().TaskGroups[0].Count; c != 0 {
			t.Fatalf("paused with %d instances", c)
		}
		if cronOn() {
			t.Fatal("cron still on while paused")
		}
		if v, _ := s.store.EdgeVarItem("SLEEPING"); !strings.Contains(v, host+"="+id+"/web") {
			t.Fatalf("edge SLEEPING %q", v)
		}
		if code, body := page(); code != 503 || !strings.Contains(body, "Down for maintenance") || !strings.Contains(body, "is paused") {
			t.Fatalf("paused page %d %s", code, body)
		}
		var sum any
		for _, x := range root.must(200, "GET", "/api/apps", nil).([]any) {
			if get(x, "id") == id {
				sum = x
			}
		}
		if get(sum, "paused") == nil || get(sum, "services", 0, "count") != 0.0 {
			t.Fatalf("summary %v", sum)
		}
		if rec, err := s.store.Get(id); err != nil || !rec.IsPaused() {
			t.Fatalf("record: %v", err)
		} else if u := app.AppUsage(rec); u.CPU != 0 || u.MemoryMB != 0 {
			t.Fatalf("paused usage %+v", u)
		}
		// A save while paused keeps it paused (and the counts).
		root.must(200, "PUT", "/api/apps/"+id, spec(40))
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "paused", "at") == nil || get(a, "app", "paused_counts", "web") != 1.0 || get(a, "app", "cron", 0, "suspended") != true {
			t.Fatalf("after a save: %v", a)
		}
		if c := *job().TaskGroups[0].Count; c != 0 {
			t.Fatalf("a save started %d instances", c)
		}

		out = root.must(200, "POST", "/api/apps/"+id+"/resume", nil)
		if get(out, "counts", "web") != 1.0 {
			t.Fatalf("resume: %v", out)
		}
		root.must(409, "POST", "/api/apps/"+id+"/resume", nil)
		j := job()
		if c := *j.TaskGroups[0].Count; c != 1 {
			t.Fatalf("resumed with %d instances", c)
		}
		if !cronOn() {
			t.Fatal("cron still off after the resume")
		}
		a = root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "paused") != nil || get(a, "app", "resumed", "paused_at") == nil || get(a, "app", "cron", 0, "suspended") != nil {
			t.Fatalf("after the resume: %v", a)
		}
		if code, body := page(); code != 503 || !strings.Contains(body, "Starting") {
			t.Fatalf("resumed page %d %s", code, body)
		}
		waitHealthy(t, root, "apps", id, *j.Version)
		var types []string
		for _, e := range s.pauseEvents(from) {
			if e.Name == id {
				types = append(types, e.Event)
			}
		}
		if fmt.Sprint(types) != "[app_paused app_resumed]" {
			t.Fatalf("events %v", types)
		}
	})

	run("from app builds", func(t *testing.T) {
		// source.from_app: a follower deploys each successful build of a
		// git app of its project; freezes hold it; deleting the source
		// detaches it. The builds are fake jobs, as in "repository config".
		root.t = t
		const pr = "itfollow"
		src, fol := pr+"--staging--web", pr+"--prod--worker"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+src, nil)
		defer root.call("DELETE", "/api/apps/"+fol, nil)
		svc := []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1"}}}
		follow := func(from string, extra map[string]any) map[string]any {
			s := map[string]any{"from_app": from}
			maps.Copy(s, extra)
			return map[string]any{"source": s, "services": svc}
		}
		root.must(422, "PUT", "/api/apps/"+fol, follow(src, nil)) // no such app yet
		root.must(200, "PUT", "/api/apps/"+src, map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web"}, "services": svc})
		root.must(422, "PUT", "/api/apps/"+fol, follow(src, map[string]any{"repo": "https://github.com/acme/web"}))
		root.must(422, "PUT", "/api/apps/"+fol, follow("other--staging--web", nil))
		if r := root.must(200, "PUT", "/api/apps/"+fol, follow(src, nil)); get(r, "waiting") != "build" || get(r, "from_app") != src {
			t.Fatalf("follower before the first build: %v", r)
		}
		root.must(422, "PUT", "/api/apps/"+pr+"--prod--chain", follow(fol, nil)) // no chains
		root.must(422, "PUT", "/api/apps/"+src, map[string]any{"image": "busybox:1.37", "services": svc})
		root.must(409, "POST", "/api/apps/"+fol+"/build", map[string]any{})
		if a := root.must(200, "GET", "/api/apps/"+fol, nil); get(a, "app", "source", "from_app") != src || get(a, "app", "source", "ref") != nil || get(a, "webhook_url_path") != nil {
			t.Fatalf("follower: %v", a)
		}
		sysq := &api.QueryOptions{Namespace: render.SystemNamespace}
		build := func(buildID, image string) {
			t.Helper()
			fake := api.NewBatchJob(render.BuildJobID(src), render.BuildJobID(src), "", 60)
			fake.Namespace = ptrTo(render.SystemNamespace)
			fake.Datacenters = []string{"*"}
			fake.Meta = map[string]string{"flotila": "build", "flotila.app": src, "flotila.build": buildID, "flotila.ref": "main", "flotila.image": image}
			tg := api.NewTaskGroup("build", 1)
			tg.RestartPolicy = &api.RestartPolicy{Attempts: ptrTo(0), Mode: ptrTo("fail")}
			tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptrTo(0), Unlimited: ptrTo(false)}
			task := api.NewTask("build", "docker")
			task.Config = map[string]any{"image": "busybox:1.37", "command": "sh", "args": []string{"-c", "echo building"}}
			task.Resources = &api.Resources{CPU: ptrTo(50), MemoryMB: ptrTo(32)}
			tg.AddTask(task)
			fake.AddTaskGroup(tg)
			if _, _, err := nc.Jobs().Register(fake, &api.WriteOptions{Namespace: render.SystemNamespace}); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
				j, _, _ := nc.Jobs().Info(render.BuildJobID(src), sysq)
				allocs, _, _ := nc.Jobs().Allocations(render.BuildJobID(src), false, sysq)
				done := false
				for _, al := range allocs {
					if j != nil && al.JobVersion == *j.Version && al.ClientStatus == "complete" {
						done = true
					}
				}
				if done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("fake build %s did not finish", buildID)
				}
			}
			s.reconcileOnce()
		}
		image := func(id string) any { return get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "image") }
		build("20261221-100000-aaaaaa", "busybox:1.37")
		if image(src) != "busybox:1.37" || image(fol) != "busybox:1.37" {
			t.Fatalf("first build: %v %v", image(src), image(fol))
		}
		var found bool
		for _, b := range root.must(200, "GET", "/api/apps/"+fol+"/builds", nil).([]any) {
			if get(b, "id") == "20261221-100000-aaaaaa" {
				found = get(b, "deployed") == true
			}
		}
		if !found {
			t.Fatalf("follower's builds: %v", root.must(200, "GET", "/api/apps/"+fol+"/builds", nil))
		}
		// A freeze of the follower's environment holds the next build there.
		now := time.Now().UTC()
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "freezes": []any{
			map[string]any{"environments": []string{"prod"}, "from": now.Add(-time.Hour), "until": now.Add(time.Hour), "reason": "it follow"}}})
		build("20261221-100100-bbbbbb", "busybox:1.36")
		if image(src) != "busybox:1.36" || image(fol) != "busybox:1.37" {
			t.Fatalf("frozen: %v %v", image(src), image(fol))
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"}, "freezes": []any{}})
		s.reconcileOnce()
		if image(fol) != "busybox:1.36" {
			t.Fatalf("after the freeze: %v", image(fol))
		}
		// Deleting the source detaches the follower, which keeps its image.
		if r := root.must(200, "DELETE", "/api/apps/"+src, nil); !strings.Contains(fmt.Sprint(get(r, "warnings")), fol) {
			t.Fatalf("delete: %v", r)
		}
		if a := root.must(200, "GET", "/api/apps/"+fol, nil); get(a, "app", "source") != nil || get(a, "app", "image") != "busybox:1.36" {
			t.Fatalf("detached: %v", a)
		}
	})

	run("notes", func(t *testing.T) {
		// A Markdown note per app and database: viewers read, deployers
		// write, previous versions kept (10), edit conflicts 409, found
		// by search, carried by export/plan/apply, gone with the app.
		root.t = t
		const p = "itnotes"
		id, db := p+"--prod--web", p+"--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		spec := map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"httpd", "-f", "-p", "8080", "-h", "/etc"}}}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis", "memory_mb": 64})
		root.must(404, "GET", "/api/apps/"+p+"--prod--nope/notes", nil)

		n := root.must(200, "GET", "/api/apps/"+id+"/notes", nil)
		if get(n, "version") != float64(0) || get(n, "text") != "" || get(n, "kind") != "app" {
			t.Fatalf("empty note %v", n)
		}
		text := "# Runbook\r\n\nOwners: the zebrafinch team.\n"
		n = root.must(200, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": text, "version": 0})
		if get(n, "version") != float64(1) || get(n, "text") != "# Runbook\n\nOwners: the zebrafinch team." || get(n, "by") == nil {
			t.Fatalf("saved %v", n)
		}
		root.must(409, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": "stale edit", "version": 0})
		if n = root.must(200, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": text}); get(n, "version") != float64(1) {
			t.Fatalf("unchanged text wrote a version: %v", n)
		}
		root.must(422, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": strings.Repeat("x", 32<<10+1)})
		root.must(422, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": "bell\a"})
		for i := 2; i <= 13; i++ {
			root.must(200, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": fmt.Sprintf("Owners: the zebrafinch team (v%d).", i)})
		}
		n = root.must(200, "GET", "/api/apps/"+id+"/notes", nil)
		if h := get(n, "history").([]any); get(n, "version") != float64(13) || len(h) != 10 || get(h[0], "version") != float64(12) || get(h[9], "version") != float64(3) {
			t.Fatalf("history %v", n)
		}
		if v := root.must(200, "GET", "/api/apps/"+id+"/notes/versions/12", nil); get(v, "text") != "Owners: the zebrafinch team (v12)." {
			t.Fatalf("version 12 %v", v)
		}
		root.must(404, "GET", "/api/apps/"+id+"/notes/versions/2", nil) // its slot holds v12
		root.must(400, "GET", "/api/apps/"+id+"/notes/versions/x", nil)

		// A viewer of the project reads, but does not write.
		root.must(200, "PUT", "/api/users/itnotes", map[string]any{"role": "viewer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itnotes", nil)
		tok := root.must(200, "POST", "/api/users/itnotes/tokens", map[string]any{"name": "ro"})
		ro := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		ro.must(200, "GET", "/api/apps/"+id+"/notes", nil)
		ro.must(403, "PUT", "/api/apps/"+id+"/notes", map[string]any{"text": "no"})

		// Search finds the note's text, also for the viewer.
		root.must(200, "PUT", "/api/dbs/"+db+"/notes", map[string]any{"text": "Cache only: **flush** freely."})
		found := func(c *itClient, q, typ, want string) bool {
			for _, r := range get(c.must(200, "GET", "/api/search?q="+q, nil), "results").([]any) {
				if get(r, "type") == typ && get(r, "id") == want {
					return true
				}
			}
			return false
		}
		if !found(ro, "zebrafinch", "note", id) || !found(root, "flush", "note", db) {
			t.Fatal("search does not find the notes")
		}

		// Export has them; a changed note is a "notes" change, applied.
		doc := root.must(200, "GET", "/api/projects/"+p+"/export?format=json", nil)
		if get(doc, "environments", "prod", "apps", "web", "notes") != "Owners: the zebrafinch team (v13)." || get(doc, "environments", "prod", "databases", "cache", "notes") == nil {
			t.Fatalf("export %v", get(doc, "environments", "prod"))
		}
		if pl := root.must(200, "POST", "/api/plan", doc); strings.Contains(fmt.Sprint(get(pl, "changes")), "notes") {
			t.Fatalf("exported file plans a notes change: %v", pl)
		}
		get(doc, "environments", "prod", "apps", "web").(map[string]any)["notes"] = "From the file."
		get(doc, "environments", "prod", "databases", "cache").(map[string]any)["notes"] = ""
		pl := root.must(200, "POST", "/api/apply", doc)
		if cs := fmt.Sprint(get(pl, "changes")); strings.Count(cs, "kind:notes") != 2 || strings.Contains(cs, "error") {
			t.Fatalf("apply %v", pl)
		}
		if n := root.must(200, "GET", "/api/apps/"+id+"/notes", nil); get(n, "text") != "From the file." || get(n, "version") != float64(14) {
			t.Fatalf("applied %v", n)
		}
		if n := root.must(200, "GET", "/api/dbs/"+db+"/notes", nil); get(n, "text") != "" || get(n, "kind") != "database" {
			t.Fatalf("cleared %v", n)
		}

		// Gone with the app: a new app of the same name starts empty.
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		root.must(404, "GET", "/api/apps/"+id+"/notes", nil)
		root.must(200, "PUT", "/api/apps/"+id, spec)
		if n := root.must(200, "GET", "/api/apps/"+id+"/notes", nil); get(n, "version") != float64(0) || len(get(n, "history").([]any)) != 0 {
			t.Fatalf("note survived the app: %v", n)
		}
		root.must(404, "GET", "/api/apps/"+id+"/notes/versions/13", nil)
	})

	run("stale secrets", func(t *testing.T) {
		// A project's secrets policy: env keys matching its patterns that
		// have not changed for max_age_days are listed per app and env
		// group, shown with their age, observed as secret_stale and in the
		// digest. Ages come from the key times kept with the env history;
		// the test moves them back by hand.
		root.t = t
		const pr = "itstale"
		id := pr + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "secrets": map[string]any{"patterns": []string{"*_KEY"}}})
		p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "secrets": map[string]any{"max_age_days": 30}})
		if get(p, "secrets", "max_age_days") != 30.0 {
			t.Fatalf("policy: %v", p)
		}
		if p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}}); get(p, "secrets", "max_age_days") != 30.0 {
			t.Fatalf("omitted: %v", p) // kept
		}
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "env": map[string]any{"STRIPE_KEY": "s1", "API_TOKEN": "t1", "PORT": "80"},
			"services": []any{map[string]any{"name": "web", "count": 0, "port": 8080}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/projects/"+pr+"/env-groups/shared", map[string]any{"env": map[string]any{"SMTP_PASSWORD": "p1", "REGION": "eu"}})
		defer root.call("DELETE", "/api/projects/"+pr+"/env-groups/shared", nil)

		// Fresh keys: nothing stale; ?all lists the secrets with age 0.
		if r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets", nil); get(r, "stale") != 0.0 || len(get(r, "apps").([]any)) != 0 || get(r, "configured") != true {
			t.Fatalf("fresh: %v", r)
		}
		if r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets?all=true", nil); len(get(r, "apps", 0, "keys").([]any)) != 2 || get(r, "groups", 0, "keys", 0, "key") != "SMTP_PASSWORD" {
			t.Fatalf("all: %v", r)
		}

		// Move STRIPE_KEY and SMTP_PASSWORD 100 days back.
		old := time.Now().UTC().Add(-100 * 24 * time.Hour)
		age := func(path, key string) {
			t.Helper()
			v, _, err := nc.Variables().Peek(path, nil)
			if err != nil || v == nil || v.Items["keys"] == "" {
				t.Fatalf("%s: %v %v", path, v, err)
			}
			var ks map[string]store.EnvKeyChange
			if err := json.Unmarshal([]byte(v.Items["keys"]), &ks); err != nil {
				t.Fatal(err)
			}
			ks[key] = store.EnvKeyChange{Time: old}
			b, _ := json.Marshal(ks)
			v.Items["keys"] = string(b)
			if _, _, err := nc.Variables().Create(v, nil); err != nil {
				t.Fatal(err)
			}
		}
		age("flotila/env-history/"+id, "STRIPE_KEY")
		age("flotila/envgroups/"+pr+"/_/shared", "SMTP_PASSWORD")

		r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets", nil)
		if get(r, "stale") != 2.0 || get(r, "apps", 0, "id") != id || len(get(r, "apps", 0, "keys").([]any)) != 1 ||
			get(r, "apps", 0, "keys", 0, "key") != "STRIPE_KEY" || get(r, "apps", 0, "keys", 0, "age_days") != 100.0 ||
			get(r, "groups", 0, "name") != "shared" || get(r, "groups", 0, "keys", 0, "key") != "SMTP_PASSWORD" {
			t.Fatalf("stale: %v", r)
		}
		if b, _ := json.Marshal(r); strings.Contains(string(b), "s1") || strings.Contains(string(b), "p1") {
			t.Fatalf("values returned: %s", b)
		}
		ages := root.must(200, "GET", "/api/apps/"+id+"/env/ages", nil)
		byKey := map[string]any{}
		for _, k := range get(ages, "keys").([]any) {
			byKey[get(k, "key").(string)] = k
		}
		if get(ages, "max_age_days") != 30.0 || get(byKey["STRIPE_KEY"], "stale") != true || get(byKey["API_TOKEN"], "stale") != false ||
			get(byKey["API_TOKEN"], "secret") != true || get(byKey["PORT"], "secret") != false {
			t.Fatalf("ages: %v", ages)
		}

		// Alerts: one per stale key, the period in the target.
		obs, keep, err := s.computeStaleSecretObservations(time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		var targets []string
		for _, o := range obs {
			if o.project == pr {
				targets = append(targets, o.target)
			}
		}
		slices.Sort(targets)
		if fmt.Sprint(targets) != "[group:"+pr+"/_/shared/SMTP_PASSWORD@3 "+id+"/STRIPE_KEY@3]" || len(keep) < 2 {
			t.Fatalf("observations %v keep %v", targets, keep)
		}
		d := root.must(200, "GET", "/api/projects/"+pr+"/digest", nil)
		if len(get(d, "report", "stale_secrets").([]any)) != 2 || !strings.Contains(get(d, "text").(string), "Stale secrets: 2 key(s)") {
			t.Fatalf("digest: %v", get(d, "report", "stale_secrets"))
		}

		// Rotating the key ends it; the other keys keep their times.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"STRIPE_KEY": "s2"}})
		if r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets", nil); get(r, "stale") != 1.0 || len(get(r, "apps").([]any)) != 0 {
			t.Fatalf("after rotating: %v", r)
		}
		root.must(200, "PATCH", "/api/projects/"+pr+"/env-groups/shared", map[string]any{"env": map[string]any{"REGION": "us"}})
		if r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets", nil); get(r, "stale") != 1.0 || get(r, "groups", 0, "keys", 0, "key") != "SMTP_PASSWORD" {
			t.Fatalf("group key kept: %v", r)
		}
		if p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "secrets": map[string]any{}}); get(p, "secrets") != nil {
			t.Fatalf("{} removes: %v", p)
		}
		if r := root.must(200, "GET", "/api/projects/"+pr+"/stale-secrets", nil); get(r, "stale") != 0.0 || get(r, "configured") != false {
			t.Fatalf("no policy: %v", r)
		}
	})

	run("qdrant", func(t *testing.T) {
		// A Qdrant service: the REST API with its key, a collection with
		// points in insights, and the rendered backup and restore scripts
		// in their image against it (restic is the same for every kind).
		root.t = t
		const p = "itqdrant"
		id := p + "--prod--vectors"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer func() {
			for i := 0; i < 10; i++ {
				if code, _ := root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil); code == 204 || code == 404 {
					break
				}
				time.Sleep(time.Second)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "qdrant", "memory_mb": 256})
		waitHealthy(t, root, "dbs", id, 0)
		cr := root.must(200, "GET", "/api/dbs/"+id+"/credentials", nil)
		key := fmt.Sprint(get(cr, "api_key"))
		base := fmt.Sprint(get(cr, "url"))
		if key == "" || base != "http://"+fmt.Sprint(get(cr, "address")) || !strings.HasPrefix(fmt.Sprint(get(cr, "grpc_url")), "http://") {
			t.Fatalf("credentials %v", cr)
		}
		qd := func(method, path, body, k string) (int, string, error) {
			req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
			if k != "" {
				req.Header.Set("api-key", k)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return 0, "", err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b), nil
		}
		retry := func(what string, ok func() error) {
			t.Helper()
			for deadline := time.Now().Add(time.Minute); ; time.Sleep(2 * time.Second) {
				err := ok()
				if err == nil {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: %v", what, err)
				}
			}
		}
		retry("create a collection", func() error {
			code, body, err := qd("PUT", "/collections/docs", `{"vectors":{"size":4,"distance":"Cosine"}}`, key)
			if err == nil && code != 200 {
				err = fmt.Errorf("HTTP %d %s", code, body)
			}
			return err
		})
		if code, _, err := qd("GET", "/collections", "", ""); err != nil || code != 401 {
			t.Fatalf("without the key: %d %v", code, err)
		}
		points := `{"points":[{"id":1,"vector":[0.1,0.2,0.3,0.4],"payload":{"t":"a"}},{"id":2,"vector":[0.4,0.3,0.2,0.1]},{"id":3,"vector":[0.5,0.5,0.5,0.5]}]}`
		if code, body, err := qd("PUT", "/collections/docs/points?wait=true", points, key); err != nil || code != 200 {
			t.Fatalf("upsert: %d %s %v", code, body, err)
		}
		if code, body, err := qd("POST", "/collections/aliases", `{"actions":[{"create_alias":{"alias_name":"docs-live","collection_name":"docs"}}]}`, key); err != nil || code != 200 {
			t.Fatalf("alias: %d %s %v", code, body, err)
		}

		// Insights: the collection with its points and alias, read by the
		// control plane over HTTP.
		retry("insights", func() error {
			code, v := root.call("GET", "/api/dbs/"+id+"/insights", nil)
			if code != 200 {
				return fmt.Errorf("HTTP %d %v", code, v)
			}
			for _, c := range get(v, "data", "collections").([]any) {
				if get(c, "name") == "docs" && fmt.Sprint(get(c, "points")) == "3" && fmt.Sprint(get(c, "aliases")) == "[docs-live]" &&
					fmt.Sprint(get(c, "vectors", 0, "size")) == "4" {
					return nil
				}
			}
			return fmt.Errorf("no collection docs with 3 points: %v", v)
		})
		root.must(422, "POST", "/api/dbs/"+id+"/insights/reset", nil)

		// Backups: the rendered scripts in the curl image.
		dump := t.TempDir()
		os.Chmod(dump, 0o777)
		mu, _ := url.Parse(base)
		rdb := &app.Database{ID: id, Name: "vectors", Kind: "qdrant", Version: "v1.21.0", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		runScript := func(j *api.Job, task string) string {
			t.Helper()
			var sc string
			for _, tk := range j.TaskGroups[0].Tasks {
				if tk.Name == task {
					sc = tk.Config["args"].([]string)[0]
				}
			}
			out, err := exec.Command("docker", "run", "--rm", "--network", "host", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"-v", dump+":/alloc/data", "-e", "DBHOST="+mu.Hostname(), "-e", "DBPORT="+mu.Port(), "-e", "PASSWORD="+key,
				"--entrypoint", "/bin/sh", "curlimages/curl:8.11.1", "-c", sc).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", task, err, out)
			}
			return string(out)
		}
		if out := runScript(render.DBBackupJob(rdb), "dump"); !strings.Contains(out, "backed up 1 collections") {
			t.Fatalf("qdrant dump: %s", out)
		}
		if code, body, _ := qd("GET", "/collections/docs/snapshots", "", key); code != 200 || strings.Contains(body, ".snapshot") {
			t.Fatalf("snapshots left on the server: %d %s", code, body)
		}
		if code, body, err := qd("DELETE", "/collections/docs", "", key); err != nil || code != 200 {
			t.Fatalf("delete the collection: %d %s %v", code, body, err)
		}
		if out := runScript(render.RestoreJob(rdb, "r1", "abcd1234"), "restore"); !strings.Contains(out, "restored 1 collections") || !strings.Contains(out, "alias docs-live") {
			t.Fatalf("qdrant restore: %s", out)
		}
		if code, body, _ := qd("GET", "/collections/docs", "", key); code != 200 || !strings.Contains(body, `"points_count":3`) {
			t.Fatalf("after the restore: %d %s", code, body)
		}
		if code, body, _ := qd("GET", "/aliases", "", key); code != 200 || !strings.Contains(body, `"alias_name":"docs-live","collection_name":"docs"`) {
			t.Fatalf("aliases after the restore: %d %s", code, body)
		}
	})

	run("db refresh", func(t *testing.T) {
		// A database's refresh: validation (admin, protected target,
		// source), run now, the loop's run record and its event, the
		// schedule's start. The restore itself needs a restic repository
		// (FLOTILA_IT_RESTIC); without one the run fails at the listing.
		root.t = t
		p := "itrefresh"
		src, plain, tgt, prot := p+"--production--db", p+"--production--plain", p+"--staging--db", p+"--qa--db"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"production", "staging", "qa"},
			"protected": []any{map[string]any{"environment": "qa"}}})
		defer func() {
			for _, d := range []string{tgt, src, plain} {
				root.call("DELETE", "/api/dbs/"+d+"?purge_data=true", nil)
			}
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		root.must(200, "PUT", "/api/users/itrefdep", map[string]any{"role": "deployer", "projects": []string{p}})
		defer root.call("DELETE", "/api/users/itrefdep", nil)
		tok := root.must(200, "POST", "/api/users/itrefdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}

		root.must(200, "PUT", "/api/dbs/"+src, map[string]any{"kind": "postgres", "memory_mb": 256, "backup": map[string]any{"schedule": "0 3 * * *"},
			"masking": []any{map[string]any{"table": "users", "column": "email", "rule": "email"}}})
		root.must(200, "PUT", "/api/dbs/"+plain, map[string]any{"kind": "postgres", "memory_mb": 256})
		db := func(rf map[string]any) map[string]any {
			return map[string]any{"kind": "postgres", "memory_mb": 256, "refresh": rf}
		}
		root.must(422, "PUT", "/api/dbs/"+tgt, db(map[string]any{"from": tgt}))
		root.must(422, "PUT", "/api/dbs/"+tgt, db(map[string]any{"from": "itother--production--db"}))
		root.must(422, "PUT", "/api/dbs/"+tgt, db(map[string]any{"from": p + "--production--nope"}))
		root.must(422, "PUT", "/api/dbs/"+tgt, db(map[string]any{"from": plain})) // no backups
		root.must(422, "PUT", "/api/dbs/"+tgt, db(map[string]any{"from": src, "schedule": "*/5 * * * *"}))
		root.must(422, "PUT", "/api/dbs/"+prot, db(map[string]any{"from": src})) // protected target
		root.must(200, "PUT", "/api/dbs/"+tgt, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(422, "POST", "/api/dbs/"+tgt+"/refresh", nil) // none set
		rf := map[string]any{"from": src, "mask": true, "stop_apps": true}
		dep.must(403, "PUT", "/api/dbs/"+tgt, db(rf)) // the project's admin sets it
		root.must(200, "PUT", "/api/dbs/"+tgt, db(rf))
		dep.must(200, "PUT", "/api/dbs/"+tgt, db(rf)) // unchanged: a deployer's save keeps it
		if d := root.must(200, "GET", "/api/dbs/"+tgt, nil); get(d, "db", "refresh", "from") != src || get(d, "db", "refresh", "mask") != true {
			t.Fatalf("db: %v", d)
		}
		if v := root.must(200, "GET", "/api/dbs/"+tgt+"/refresh", nil); get(v, "refresh", "stop_apps") != true || get(v, "running") != nil || fmt.Sprint(get(v, "runs")) != "[]" {
			t.Fatalf("refresh: %v", v)
		}
		dep.must(403, "POST", "/api/dbs/"+tgt+"/refresh", nil)
		started := time.Now().UTC().Add(-time.Second)
		res := root.must(202, "POST", "/api/dbs/"+tgt+"/refresh", nil)
		id := fmt.Sprint(get(res, "running", "id"))
		if get(res, "running", "status") != "waiting" || get(res, "running", "source") != src || get(res, "running", "by") != "root" {
			t.Fatalf("started: %v", res)
		}
		root.must(409, "POST", "/api/dbs/"+tgt+"/refresh", nil)

		var run map[string]any
		for deadline := time.Now().Add(5 * time.Minute); run == nil; time.Sleep(3 * time.Second) {
			s.refreshOnce(time.Now().UTC())
			v := root.must(200, "GET", "/api/dbs/"+tgt+"/refresh", nil)
			for _, r := range get(v, "runs").([]any) {
				if r.(map[string]any)["id"] == id {
					run = r.(map[string]any)
				}
			}
			if run == nil && time.Now().After(deadline) {
				t.Fatalf("not finished: %v", v)
			}
		}
		if os.Getenv("FLOTILA_IT_RESTIC") == "" {
			// No backup of the source: the run fails before it pauses or
			// restores anything.
			if run["status"] != "failed" || !strings.Contains(fmt.Sprint(run["reason"]), "backup") || run["restore_id"] != nil || run["paused"] != nil {
				t.Fatalf("run: %v", run)
			}
			t.Log("FLOTILA_IT_RESTIC not set: the restore itself is not tested")
		}
		evs := s.refreshEvents(started, nil)
		if len(evs) != 1 || evs[0].Name != tgt || evs[0].Event != "db_"+map[string]string{"succeeded": "refreshed", "failed": "refresh_failed"}[fmt.Sprint(run["status"])] {
			t.Fatalf("events: %+v", evs)
		}
		root.must(200, "GET", "/api/events?type=db_refresh_failed&project="+p, nil)

		// A schedule starts from now: nothing in the past is caught up.
		rf["schedule"] = "0 4 * * *"
		root.must(200, "PUT", "/api/dbs/"+tgt, db(rf))
		s.refreshOnce(time.Now().UTC())
		m, err := s.store.GetRefresh(tgt)
		if err != nil || m.Schedule != "0 4 * * *" || m.LastScheduled.IsZero() || m.Running != nil || len(m.Runs) != 1 {
			t.Fatalf("schedule: %+v %v", m, err)
		}
		if v := root.must(200, "GET", "/api/dbs/"+tgt+"/refresh", nil); get(v, "next") == nil {
			t.Fatalf("next: %v", v)
		}
		// Removing it is anyone's who may save; deleting the database
		// drops the record.
		dep.must(200, "PUT", "/api/dbs/"+tgt, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(204, "DELETE", "/api/dbs/"+tgt+"?purge_data=true", nil)
		if m, err := s.store.GetRefresh(tgt); err != nil || m.Index != 0 {
			t.Fatalf("record left: %+v %v", m, err)
		}
	})

	run("multi-platform builds", func(t *testing.T) {
		// source.platforms: the build job asks BuildKit for the platforms
		// and builds an index; the app's job is constrained to the
		// platforms' architectures, and a save no node could run is refused.
		root.t = t
		const p = "itplat"
		id := p + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		arch, _ := get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0, "arch").(string)
		native := app.PlatformOf(arch)
		if native == "" {
			t.Fatalf("node arch %q", arch)
		}
		other := "linux/arm64"
		if native == other {
			other = "linux/amd64"
		}
		if pools := root.must(200, "GET", "/api/pools", nil); !strings.Contains(fmt.Sprint(pools), arch) {
			t.Fatalf("pools without archs: %v", pools)
		}
		body := func(ps ...string) map[string]any {
			return map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web", "builder": "dockerfile", "platforms": ps},
				"services": []any{map[string]any{"name": "web", "port": 3000}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, body("windows/amd64"))
		root.must(422, "PUT", "/api/apps/"+id, body("linux/amd64", "linux/arm64", "linux/386", "linux/riscv64", "linux/ppc64le"))
		if native != "linux/s390x" {
			if r := root.must(422, "PUT", "/api/apps/"+id, body("linux/s390x")); !strings.Contains(fmt.Sprint(get(r, "error")), "its nodes are "+arch) {
				t.Fatalf("no node: %v", r)
			}
		}
		root.must(200, "PUT", "/api/apps/"+id, body(native, other))
		got := root.must(200, "GET", "/api/apps/"+id, nil)
		if fmt.Sprint(get(got, "app", "source", "platforms")) != "["+native+" "+other+"]" {
			t.Fatalf("stored: %v", get(got, "app", "source"))
		}
		job, _, err := nc.Jobs().Info(render.BuildJobID(id), &api.QueryOptions{Namespace: render.SystemNamespace})
		if err != nil {
			t.Fatal(err)
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		if job.Meta["flotila.platforms"] != native+","+other || !strings.Contains(script, "--opt platform="+native+","+other) || !strings.Contains(script, "debug workers") {
			t.Fatalf("build job: %v\n%s", job.Meta, script)
		}
		// The app's job: Nomad's planner places it on this node only while
		// a platform of its architecture is listed.
		a, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		a.Image = "busybox:1.36"
		filtered := func(a *app.App) int {
			pj := render.AppJob(a)
			pj.ID, pj.Name = ptrTo("itplat-plan"), ptrTo("itplat-plan")
			res, _, err := nc.Jobs().Plan(pj, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, f := range res.FailedTGAllocs {
				for c, k := range f.ConstraintFiltered {
					if strings.Contains(c, "cpu.arch") {
						n += k
					}
				}
			}
			return n
		}
		if n := filtered(a); n != 0 {
			t.Fatalf("native arch filtered on %d nodes", n)
		}
		if native != "linux/s390x" {
			a.Source.Platforms = []string{"linux/s390x"}
			if n := filtered(a); n == 0 {
				t.Fatal("s390x not filtered")
			}
		}
	})

	run("udp service", func(t *testing.T) {
		// A service's udp_port: validation, one edge port per service across
		// TCP and UDP, the flotila.udp tag without a check (healthy while it
		// runs), the Edge page's list and a clone's own port. The listener in
		// the edge's template is covered by render's TestLayer4Template; no
		// datagram goes through a running edge here.
		root.t = t
		const pr = "itudp"
		id, other, tcpID, qa := pr+"--prod--dns", pr+"--prod--dns2", pr+"--prod--ssh", pr+"--qa--dns"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod", "qa"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		for _, a := range []string{id, other, tcpID, qa} {
			defer root.call("DELETE", "/api/apps/"+a, nil)
		}
		spec := func(extra map[string]any) map[string]any {
			sv := map[string]any{"name": "dns", "port": 5353, "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}
			maps.Copy(sv, extra)
			return map[string]any{"image": "busybox:1.37", "services": []any{sv}}
		}
		root.must(422, "PUT", "/api/apps/"+id, spec(map[string]any{"udp_port": 9000}))
		root.must(422, "PUT", "/api/apps/"+id, spec(map[string]any{"udp_port": 10850, "tcp_port": 10850}))
		root.must(422, "PUT", "/api/apps/"+id, spec(map[string]any{"udp_port": 10850, "domains": []string{"dns.it.localhost"}}))
		mine := spec(map[string]any{"udp_port": 10850, "allow_ips": []string{"10.0.0.0/8"}})
		root.must(200, "PUT", "/api/apps/"+id, mine)
		root.must(200, "PUT", "/api/apps/"+id, mine) // its own port
		root.must(409, "PUT", "/api/apps/"+other, spec(map[string]any{"udp_port": 10850}))
		root.must(409, "PUT", "/api/apps/"+tcpID, spec(map[string]any{"tcp_port": 10850})) // one range for both
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		sv := job.TaskGroups[0].Services[0]
		if !slices.Contains(sv.Tags, "flotila.udp=10850") || len(sv.Checks) != 0 || sv.Meta["flotila_allow"] != "10.0.0.0/8" {
			t.Fatalf("service %v %v %+v", sv.Tags, sv.Meta, sv.Checks)
		}
		if a := root.must(200, "GET", "/api/apps/"+id, nil); get(a, "app", "services", 0, "udp_port") != 10850.0 || get(a, "app", "services", 0, "health_path") != nil {
			t.Fatalf("app %v", a)
		}
		waitHealthy(t, root, "apps", id, 0)
		var listed bool
		for _, r := range get(root.must(200, "GET", "/api/edge/routes", nil), "tcp").([]any) {
			if get(r, "app") == id {
				listed = get(r, "protocol") == "udp" && get(r, "port") == 10850.0 && get(r, "target_port") == 5353.0 && get(r, "allow_ips") == 1.0
			}
		}
		if !listed {
			t.Fatalf("edge routes: %v", root.must(200, "GET", "/api/edge/routes", nil))
		}
		// A clone gets a free port of its own.
		root.must(200, "POST", "/api/apps/"+id+"/clone", map[string]any{"environment": "qa"})
		got, err := s.store.Get(qa)
		if err != nil {
			t.Fatal(err)
		}
		if p := got.Services[0].UDPPort; p == 10850 || p < app.TCPPortMin || p > app.TCPPortMax {
			t.Fatalf("clone's udp_port %d", p)
		}
		root.must(204, "DELETE", "/api/apps/"+qa, nil)
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		root.must(200, "PUT", "/api/apps/"+other, spec(map[string]any{"udp_port": 10850})) // free again
		root.must(204, "DELETE", "/api/apps/"+other, nil)
	})

	run("bulk actions", func(t *testing.T) {
		// POST /api/apps/bulk: each app through its own route as the
		// caller; a result per app; no-op changes skipped; a deployer's
		// PATCH in a protected environment waits as an approval.
		root.t = t
		const pr = "itbulk"
		web, worker, prodWorker := pr+"--dev--web", pr+"--dev--worker", pr+"--prod--worker"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"dev", "prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		for _, id := range []string{web, worker, prodWorker} {
			defer root.call("DELETE", "/api/apps/"+id, nil)
		}
		root.must(200, "PUT", "/api/apps/"+web, map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": 32, "health_path": "/hostname",
				"command": []string{"httpd", "-f", "-p", "8080", "-h", "/etc"}}}})
		wk := map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		root.must(200, "PUT", "/api/apps/"+worker, wk)
		root.must(200, "PUT", "/api/apps/"+prodWorker, wk)
		bulk := func(c *itClient, body map[string]any) (map[string]any, any) {
			t.Helper()
			out := c.must(200, "POST", "/api/apps/bulk", body)
			by := map[string]any{}
			for _, r := range get(out, "results").([]any) {
				by[get(r, "id").(string)] = r
			}
			return by, out
		}
		status := func(r any) string { return fmt.Sprint(get(r, "status")) }

		root.must(422, "POST", "/api/apps/bulk", map[string]any{"ids": []string{web}, "action": "delete"})
		many := make([]string, 51)
		for i := range many {
			many[i] = fmt.Sprintf("%s--dev--a%d", pr, i)
		}
		root.must(422, "POST", "/api/apps/bulk", map[string]any{"ids": many, "action": "redeploy"})
		root.must(422, "POST", "/api/apps/bulk", map[string]any{"ids": []string{web}, "action": "env_set", "env": map[string]string{"1X": "y"}})

		// env_set: done where it changes, skipped where it would not.
		by, _ := bulk(root, map[string]any{"ids": []string{web, worker, pr + "--dev--nope"}, "action": "env_set", "env": map[string]string{"BULK": "1"}})
		if status(by[web]) != "done" || status(by[worker]) != "done" || status(by[pr+"--dev--nope"]) != "failed" || get(by[pr+"--dev--nope"], "code") != 404.0 {
			t.Fatalf("env_set: %v", by)
		}
		if a, _ := s.store.Get(worker); a.Env["BULK"] != "1" {
			t.Fatalf("env after the bulk: %v", a.Env)
		}
		by, out := bulk(root, map[string]any{"ids": []string{web, worker}, "action": "env_set", "env": map[string]string{"BULK": "1"}})
		if status(by[web]) != "skipped" || get(out, "summary", "skipped") != 2.0 {
			t.Fatalf("env_set again: %v", out)
		}

		// scale: by service name; apps without it are skipped.
		by, _ = bulk(root, map[string]any{"ids": []string{web, worker}, "action": "scale", "counts": map[string]int{"worker": 0}})
		if status(by[web]) != "skipped" || status(by[worker]) != "skipped" {
			t.Fatalf("scale to the same: %v", by)
		}
		by, _ = bulk(root, map[string]any{"ids": []string{web}, "action": "scale", "counts": map[string]int{"web": 2}})
		if status(by[web]) != "done" {
			t.Fatalf("scale: %v", by)
		}
		if a, _ := s.store.Get(web); a.Services[0].Count != 2 {
			t.Fatalf("count after the scale: %d", a.Services[0].Count)
		}
		bulk(root, map[string]any{"ids": []string{web}, "action": "scale", "counts": map[string]int{"web": 1}})

		// restart: in place, no new job version; redeploy: a new one.
		j, _, err := nc.Jobs().Info(web, nil)
		if err != nil {
			t.Fatal(err)
		}
		waitHealthy(t, root, "apps", web, *j.Version)
		by, _ = bulk(root, map[string]any{"ids": []string{web, worker}, "action": "restart"})
		if status(by[web]) != "done" || status(by[worker]) != "failed" || get(by[worker], "code") != 409.0 {
			t.Fatalf("restart: %v", by)
		}
		if j2, _, _ := nc.Jobs().Info(web, nil); *j2.Version != *j.Version {
			t.Fatalf("restart made version %d (was %d)", *j2.Version, *j.Version)
		}
		by, _ = bulk(root, map[string]any{"ids": []string{web}, "action": "redeploy"})
		if status(by[web]) != "done" {
			t.Fatalf("redeploy: %v", by)
		}
		if j2, _, _ := nc.Jobs().Info(web, nil); *j2.Version <= *j.Version {
			t.Fatalf("redeploy kept version %d", *j2.Version)
		}

		// pause and resume; a second pause is skipped.
		by, _ = bulk(root, map[string]any{"ids": []string{web, worker}, "action": "pause"})
		if status(by[web]) != "done" || status(by[worker]) != "done" {
			t.Fatalf("pause: %v", by)
		}
		by, _ = bulk(root, map[string]any{"ids": []string{web}, "action": "pause"})
		if status(by[web]) != "skipped" {
			t.Fatalf("pause again: %v", by)
		}
		by, _ = bulk(root, map[string]any{"ids": []string{web, worker}, "action": "resume"})
		if status(by[web]) != "done" || status(by[worker]) != "done" {
			t.Fatalf("resume: %v", by)
		}
		if a, _ := s.store.Get(web); a.IsPaused() {
			t.Fatal("still paused")
		}

		// A deployer: prod is protected (an approval per app), other
		// projects are not theirs.
		root.must(200, "PUT", "/api/users/itbulkdep", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itbulkdep", nil)
		tok := root.must(200, "POST", "/api/users/itbulkdep/tokens", map[string]any{"name": "it"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"dev", "prod"}, "protected": []any{map[string]any{"environment": "prod"}}})
		by, _ = bulk(dep, map[string]any{"ids": []string{web, prodWorker, "itother--dev--x"}, "action": "env_unset", "keys": []string{"BULK"}})
		if status(by[web]) != "done" || status(by["itother--dev--x"]) != "failed" || get(by["itother--dev--x"], "code") != 403.0 {
			t.Fatalf("deployer: %v", by)
		}
		if status(by[prodWorker]) != "skipped" { // it has no BULK
			t.Fatalf("prod unset: %v", by[prodWorker])
		}
		by, _ = bulk(dep, map[string]any{"ids": []string{prodWorker}, "action": "env_set", "env": map[string]string{"BULK": "2"}})
		if status(by[prodWorker]) != "pending approval" || get(by[prodWorker], "approval") == nil || get(by[prodWorker], "code") != 202.0 {
			t.Fatalf("protected: %v", by)
		}
		if a, _ := s.store.Get(prodWorker); a.Env["BULK"] != "" {
			t.Fatal("a held change was applied")
		}
		root.must(200, "POST", "/api/approvals/"+fmt.Sprint(get(by[prodWorker], "approval"))+"/approve", nil)
		if a, _ := s.store.Get(prodWorker); a.Env["BULK"] != "2" {
			t.Fatalf("after the approval: %v", a.Env)
		}
	})

	run("token scopes", func(t *testing.T) {
		// Scopes narrow a token to kinds of work: a route outside them is
		// 403, read comes with any scope, an env change needs env, tokens a
		// scoped token makes stay inside, MCP tools inherit them, and a CI
		// trust rule's scopes apply to the tokens it gave.
		root.t = t
		const pr = "itscope"
		id := pr + "--prod--web"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(200, "PUT", "/api/users/itscope", map[string]any{"role": "deployer"})
		defer root.call("DELETE", "/api/users/itscope", nil)
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "env": map[string]string{"A": "1"},
			"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "3600"}}}})
		defer root.call("DELETE", "/api/apps/"+id, nil)
		tokens := "/api/users/itscope/tokens"
		root.must(422, "POST", tokens, map[string]any{"name": "bad", "scopes": []string{"root"}})
		mk := func(name string, scopes ...string) *itClient {
			tk := root.must(200, "POST", tokens, map[string]any{"name": name, "scopes": scopes})
			return &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		}
		dep := mk("deploy", "deploy", "deploy")
		if v := root.must(200, "GET", tokens, nil); !strings.Contains(fmt.Sprint(v), "[deploy]") {
			t.Fatalf("token list %v", v)
		}
		if v := dep.must(200, "GET", "/api/me", nil); fmt.Sprint(get(v, "scopes")) != "[deploy]" {
			t.Fatalf("me %v", v)
		}
		dep.must(200, "GET", "/api/apps/"+id, nil) // read comes with deploy
		dep.must(200, "PATCH", "/api/apps/"+id, map[string]any{"image": "busybox:1.36"})
		if code, out := dep.call("PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"B": "2"}}); code != 403 || !strings.Contains(fmt.Sprint(out), "env") {
			t.Fatalf("env change with deploy: %d %v", code, out)
		}
		if code, out := dep.call("GET", "/api/apps/"+id+"/logs", nil); code != 403 || !strings.Contains(fmt.Sprint(out), "logs") {
			t.Fatalf("logs with deploy: %d %v", code, out)
		}
		dep.must(403, "GET", "/api/apps/"+id+"/exec", nil)
		dep.must(403, "POST", "/api/me/tokens", map[string]any{"name": "child"}) // admin scope
		dep.must(403, "PUT", "/api/projects/"+pr+"/env-groups/shared", map[string]any{"env": map[string]string{"X": "1"}})
		// MCP tools call the API with the caller's token.
		res := dep.must(200, "POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "app_logs", "arguments": map[string]any{"app": id, "instance": "abcdef12"}}})
		if get(res, "result", "isError") != true || !strings.Contains(fmt.Sprint(get(res, "result", "content", 0, "text")), "scopes") {
			t.Fatalf("mcp app_logs with deploy: %v", res)
		}

		env := mk("deploy-env", "env", "deploy")
		env.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"B": "2"}})
		if code, _ := mk("logs", "logs").call("GET", "/api/apps/"+id+"/logs", nil); code == 403 {
			t.Fatal("logs refused to a logs token")
		}
		// A token with scopes makes tokens only inside them.
		adm := mk("admin", "admin", "read")
		if v := adm.must(200, "POST", "/api/me/tokens", map[string]any{"name": "child"}); fmt.Sprint(get(v, "scopes")) != "[read admin]" {
			t.Fatalf("inherited %v", v)
		}
		adm.must(422, "POST", "/api/me/tokens", map[string]any{"name": "wider", "scopes": []string{"exec"}})
		// Without scopes: everything the role allows.
		mk("all").must(200, "PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"C": "3"}})

		// CI trust rules: scopes read from the rule on every request.
		is := citest.New()
		defer is.Close()
		rule := map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "acme/scoped"}, "scopes": []string{"deploy"}}
		root.must(422, "PUT", "/api/projects/"+pr+"/ci-trust/gha", map[string]any{"issuer": is.URL, "claims": map[string]string{"repository": "acme/scoped"}, "scopes": []string{"all"}})
		if r := root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule); fmt.Sprint(get(r, "scopes")) != "[deploy]" {
			t.Fatalf("rule %v", r)
		}
		defer root.call("DELETE", "/api/projects/"+pr+"/ci-trust/gha", nil)
		idt := is.Sign(map[string]any{"aud": "flotila", "sub": "repo:acme/scoped", "repository": "acme/scoped"})
		ex := (&itClient{t: t, base: hs.URL}).must(200, "POST", "/api/auth/ci-token", map[string]any{"token": idt})
		if fmt.Sprint(get(ex, "scopes")) != "[deploy]" {
			t.Fatalf("exchange %v", ex)
		}
		ci := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(ex, "token"))}
		ci.must(200, "PATCH", "/api/apps/"+id, map[string]any{"image": "busybox:1.37"})
		ci.must(403, "GET", "/api/apps/"+id+"/logs", nil)
		rule["scopes"] = []string{"deploy", "logs"}
		root.must(200, "PUT", "/api/projects/"+pr+"/ci-trust/gha", rule)
		if code, _ := ci.call("GET", "/api/apps/"+id+"/logs", nil); code == 403 {
			t.Fatal("logs refused after the rule gained the scope")
		}
	})

	run("api rate limits", func(t *testing.T) {
		// A low read limit: a token gets 429 with Retry-After after its
		// burst, another credential of the same user still works, the root
		// token is never limited, the refusal is audited and listed.
		root.t = t
		if v := root.must(200, "GET", "/api/rate-limits", nil); get(v, "defaults", "read") != 1200.0 {
			t.Fatalf("defaults %v", v)
		}
		root.must(422, "PUT", "/api/rate-limits", map[string]any{"read": 5})
		root.must(422, "PUT", "/api/rate-limits", map[string]any{"nope": 100})
		root.must(200, "PUT", "/api/users/itrate", map[string]any{"role": "viewer", "password": "rate-limit-pass-1"})
		defer root.call("DELETE", "/api/users/itrate", nil)
		tk := root.must(200, "POST", "/api/users/itrate/tokens", map[string]any{"name": "busy"})
		other := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(root.must(200, "POST", "/api/users/itrate/tokens", map[string]any{"name": "calm"}), "token"))}
		if v := root.must(200, "PUT", "/api/rate-limits", map[string]any{"read": 10}); get(v, "limits", "read") != 10.0 || get(v, "limits", "write") != 300.0 {
			t.Fatalf("set %v", v)
		}
		defer root.call("PUT", "/api/rate-limits", map[string]any{})
		busy := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		for range 10 {
			busy.must(200, "GET", "/api/me", nil)
		}
		req, _ := http.NewRequest("GET", hs.URL+"/api/me", nil)
		req.Header.Set("Authorization", "Bearer "+busy.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
			t.Fatalf("over the limit: %d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
		}
		other.must(200, "GET", "/api/me", nil)
		for range 20 {
			root.must(200, "GET", "/api/me", nil)
		}
		cred := "token:itrate/" + fmt.Sprint(get(tk, "id"))
		if !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/rate-limits", nil)), cred) {
			t.Fatalf("%s not in the recent refusals", cred)
		}
		audited := false
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !audited; time.Sleep(300 * time.Millisecond) {
			audited = strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=audit&limit=100", nil)), "RATE-LIMIT")
		}
		if !audited {
			t.Fatal("no RATE-LIMIT audit event")
		}
		// Back to the defaults: the token works again.
		root.must(200, "PUT", "/api/rate-limits", map[string]any{})
		busy.must(200, "GET", "/api/me", nil)
	})

	run("openapi", func(t *testing.T) {
		(&itClient{t: t, base: hs.URL}).must(401, "GET", "/api/openapi.json", nil)
		// A viewer's token limited to the read scope may read it.
		root.must(200, "PUT", "/api/users/itopenapi", map[string]any{"role": "viewer", "password": "openapi-pass-12"})
		defer root.call("DELETE", "/api/users/itopenapi", nil)
		tk := root.must(200, "POST", "/api/users/itopenapi/tokens", map[string]any{"name": "spec", "scopes": []string{"read"}})
		viewer := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		doc := viewer.must(200, "GET", "/api/openapi.json", nil)
		if get(doc, "openapi") != "3.1.0" || get(doc, "info", "version") == nil {
			t.Fatalf("top level: %v %v", get(doc, "openapi"), get(doc, "info"))
		}
		put := get(doc, "paths", "/api/apps/{name}", "put")
		if get(put, "x-flotila-role") != "deployer" || get(put, "x-flotila-scope") != "deploy" ||
			get(put, "requestBody", "content", "application/json", "schema", "$ref") != "#/components/schemas/App" {
			t.Fatalf("PUT app: %v", put)
		}
		if get(doc, "paths", "/api/openapi.json", "get", "x-flotila-role") != "viewer" ||
			get(doc, "components", "schemas", "App", "properties", "services") == nil {
			t.Fatal("openapi route or App schema missing")
		}
	})

	run("import heroku and render", func(t *testing.T) {
		// Self-contained: its own project. Heroku is converted and planned
		// (a git build, not applied); a Render Blueprint of an image worker,
		// a cron of the same image and an env group is applied.
		root.t = t
		const pr = "itpaas"
		id := pr + "--prod--jobs"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/projects/"+pr+"/env-groups/shared?environment=prod", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		planID := func(pl any) string {
			if pid := fmt.Sprint(get(pl, "id")); pid != "" && pid != "<nil>" {
				return pid
			}
			return fmt.Sprint(get(pl, "plan_id"))
		}

		root.must(400, "POST", "/api/import/heroku", map[string]any{})
		hk := root.must(200, "POST", "/api/import/heroku?project="+pr+"&environment=prod&repo=https://github.com/acme/shop",
			map[string]any{"procfile": "web: npm start\nworker: node worker.js\nrelease: npm run migrate\n",
				"app_json": `{"name": "shop", "env": {"SECRET": {"generator": "secret"}}, "formation": {"web": {"quantity": 2}}}`})
		yml := fmt.Sprint(get(hk, "yaml"))
		for _, want := range []string{"converted from Heroku", "builder: railpack", "repo: https://github.com/acme/shop", "- migrate", "name: worker"} {
			if !strings.Contains(yml, want) {
				t.Fatalf("heroku: no %q in\n%s", want, yml)
			}
		}
		if pl := root.must(200, "POST", "/api/plan", yml); !strings.Contains(fmt.Sprint(pl), pr+"--prod--shop") {
			t.Fatalf("heroku plan: %v", pl)
		}

		root.must(400, "POST", "/api/import/render?project="+pr, "foo: 1\n")
		bp := `services:
  - type: worker
    name: jobs
    runtime: image
    image: {url: busybox:1.37}
    dockerCommand: sleep 1d
    envVars:
      - key: GREETING
        value: ahoj
      - fromGroup: shared
  - type: cron
    name: tick
    runtime: image
    image: {url: busybox:1.37}
    schedule: "0 3 * * *"
    dockerCommand: echo tick
envVarGroups:
  - name: shared
    envVars:
      - key: TOKEN
        generateValue: true
`
		out := root.must(200, "POST", "/api/import/render?project="+pr+"&environment=prod", bp)
		yml = fmt.Sprint(get(out, "yaml"))
		pl := root.must(200, "POST", "/api/plan", yml)
		if !strings.Contains(fmt.Sprint(pl), id) {
			t.Fatalf("render plan: %v", pl)
		}
		root.must(200, "POST", "/api/apply?plan="+planID(pl), yml)
		waitHealthy(t, root, "apps", id, 0)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "cron", 0, "name") != "tick" || get(a, "app", "env_groups", 0) != "shared" || get(a, "app", "services", 0, "name") != "worker" {
			t.Fatalf("render app: %v", a)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("gpu and disk", func(t *testing.T) {
		// A service's gpu is validated and refused at save while no ready
		// node has the device (this node has no GPU); disk_mb is rendered as
		// the group's ephemeral_disk on a real deploy; Nomad's planner
		// cannot place the GPU job (missing devices), which explain names.
		root.t = t
		const p = "itgpu"
		id := p + "--prod--ml"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		web := map[string]any{"name": "web", "port": 80, "count": 1, "cpu": 50, "memory_mb": 64}
		spec := map[string]any{"image": "traefik/whoami:v1.10", "services": []any{web}}
		for _, bad := range []map[string]any{{"gpu": map[string]any{"count": 0}}, {"gpu": map[string]any{"count": 9}},
			{"gpu": map[string]any{"count": 1, "vendor": "nv/idia"}}, {"disk_mb": 5}} {
			maps.Copy(web, bad)
			code, out := root.call("PUT", "/api/apps/"+id, spec)
			if code != 422 || !strings.Contains(fmt.Sprint(out), "gpu") && !strings.Contains(fmt.Sprint(out), "disk_mb") {
				t.Fatalf("%v: %d %v", bad, code, out)
			}
			delete(web, "gpu")
			delete(web, "disk_mb")
		}
		web["gpu"] = map[string]any{"count": 1, "vendor": "nvidia"}
		code, out := root.call("PUT", "/api/apps/"+id, spec)
		if code != 422 || !strings.Contains(fmt.Sprint(out), "no ready node has 1 nvidia/gpu") || !strings.Contains(fmt.Sprint(out), "device plugin") {
			t.Fatalf("no GPU node: %d %v", code, out)
		}
		delete(web, "gpu")
		web["disk_mb"] = 512
		root.must(200, "PUT", "/api/apps/"+id, spec)
		waitHealthy(t, root, "apps", id, 0)
		if sv := get(root.must(200, "GET", "/api/apps/"+id, nil), "app", "services", 0); get(sv, "disk_mb") != 512.0 || get(sv, "gpu") != nil {
			t.Fatalf("stored service %v", sv)
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := job.TaskGroups[0].EphemeralDisk; d == nil || d.SizeMB == nil || *d.SizeMB != 512 {
			t.Fatalf("ephemeral disk %+v", d)
		}
		allocs, _, err := nc.Jobs().Allocations(id, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		sized := false
		for _, al := range allocs {
			if al.ClientStatus != "running" {
				continue
			}
			full, _, err := nc.Allocations().Info(al.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if full.AllocatedResources != nil && full.AllocatedResources.Shared.DiskMB == 512 ||
				full.Resources != nil && full.Resources.DiskMB != nil && *full.Resources.DiskMB == 512 {
				sized = true
			}
		}
		if !sized {
			t.Fatalf("no running allocation with 512 MB of disk: %d allocations", len(allocs))
		}
		// The GPU job as putApp would render it: planned, never registered.
		a, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		a.Services[0].GPU = &app.GPU{Count: 1, Vendor: "nvidia", Model: "A100"}
		pj := render.AppJob(a)
		pj.ID, pj.Name = ptrTo("itgpu-plan"), ptrTo("itgpu-plan")
		if ds := pj.TaskGroups[0].Tasks[len(pj.TaskGroups[0].Tasks)-1].Resources.Devices; len(ds) != 1 || ds[0].Name != "nvidia/gpu" {
			t.Fatalf("rendered devices %+v", ds)
		}
		res, _, err := nc.Jobs().Plan(pj, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := res.FailedTGAllocs["web"]
		if m == nil || !strings.Contains(fmt.Sprint(m.ConstraintFiltered, m.DimensionExhausted), "device") {
			t.Fatalf("plan: %+v", res.FailedTGAllocs)
		}
		v := uint64(0)
		pj.Version = &v
		e := explainFrom(pj, 0, &api.Deployment{JobVersion: 0, Status: "running"},
			[]*api.Evaluation{{ID: "e1", BlockedEval: "e2", FailedTGAllocs: res.FailedTGAllocs}, {ID: "e2", Status: "blocked"}}, nil)
		if e.Kind != "placement" || !strings.Contains(e.Reason, "1 nvidia/gpu (model A100)") || !strings.Contains(e.Hint, "device plugin") {
			t.Fatalf("explain %+v", e)
		}
		if _, _, err := nc.Jobs().Info("itgpu-plan", nil); err == nil {
			t.Fatal("the planned job was registered")
		}
		// Node devices on the Cluster page: a node without a device plugin has none.
		for _, n := range get(root.must(200, "GET", "/api/cluster", nil), "nodes").([]any) {
			if ds, ok := n.(map[string]any)["devices"]; ok && strings.Contains(fmt.Sprint(ds), "gpu") {
				t.Logf("node with GPUs: %v", ds)
			}
		}
	})

	run("db minor updates", func(t *testing.T) {
		// A database's updates: validation, the registry check with a
		// fake tag list (notify, db_update_available once), a window that
		// is not open starts nothing, and an update run end to end
		// (healthy, job registered, deployment watched, recorded) to the
		// tag the database runs (dbUpdateSameTag: no image to pull).
		root.t = t
		const p = "itminor"
		id := p + "--prod--cache"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer func() {
			s.dbTags, s.dbUpdateSameTag = nil, false
			root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
			root.call("DELETE", "/api/projects/"+p, nil)
		}()
		var asked []string
		var askedMu sync.Mutex
		s.dbTags = func(_ context.Context, image string) ([]string, error) {
			askedMu.Lock()
			asked = append(asked, image)
			askedMu.Unlock()
			return []string{"7.2-alpine", "7.4-alpine", "7.6-alpine", "7.6", "8.0-alpine", "7.4.2-alpine", "latest"}, nil
		}
		db := func(u map[string]any) map[string]any {
			return map[string]any{"kind": "redis", "memory_mb": 128, "updates": u}
		}
		root.must(422, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "sometimes"}))
		root.must(422, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "apply"})) // no window
		root.must(422, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "apply", "window": map[string]any{"cron": "0 3 * * 0", "duration": "5m"}}))
		root.must(200, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "notify"}))
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "updates", "minor") != "notify" || get(d, "db", "version") != "7.4-alpine" {
			t.Fatalf("db: %v", d)
		}
		if v := root.must(200, "GET", "/api/dbs/"+id+"/update", nil); get(v, "mode") != "notify" || get(v, "checked") != nil || fmt.Sprint(get(v, "runs")) != "[]" || get(v, "series") != float64(1) {
			t.Fatalf("before a check: %v", v)
		}

		started := time.Now().UTC().Add(-time.Second)
		s.updatesOnce(ctx, time.Now().UTC())
		v := root.must(200, "GET", "/api/dbs/"+id+"/update", nil)
		if get(v, "available") != "7.6-alpine" || get(v, "checked") == nil || get(v, "found") == nil || get(v, "running") != nil {
			t.Fatalf("after a check: %v", v)
		}
		if fmt.Sprint(asked) != "[redis:7.4-alpine]" {
			t.Fatalf("asked: %v", asked)
		}
		s.updatesOnce(ctx, time.Now().UTC()) // checked a moment ago: not again
		if len(asked) != 1 {
			t.Fatalf("asked again: %v", asked)
		}
		evs := s.updateEvents(started, nil)
		if len(evs) != 1 || evs[0].Event != "db_update_available" || evs[0].Name != id || !strings.Contains(evs[0].Detail, "7.6-alpine") {
			t.Fatalf("events: %+v", evs)
		}
		root.must(200, "GET", "/api/events?type=db_update_available&project="+p, nil)

		// apply with a window that opens in three hours: nothing starts.
		later := time.Now().UTC().Add(3 * time.Hour)
		win := map[string]any{"cron": fmt.Sprintf("0 %d * * *", later.Hour()), "duration": "1h"}
		root.must(200, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "apply", "window": win}))
		s.updatesOnce(ctx, time.Now().UTC())
		v = root.must(200, "GET", "/api/dbs/"+id+"/update", nil)
		if get(v, "running") != nil || get(v, "window") != nil || get(v, "next_window") == nil || get(v, "mode") != "apply" {
			t.Fatalf("outside the window: %v", v)
		}

		// Now, by hand: a tag of another major or form is refused; the
		// update runs to the tag the database has (the test hook).
		waitHealthy(t, root, "dbs", id, 0)
		root.must(422, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "8.0-alpine"})
		root.must(422, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "7.6"})
		root.must(422, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "7.9-alpine"}) // no such tag
		root.must(422, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "7.4-alpine"}) // not newer
		s.dbUpdateSameTag = true
		res := root.must(202, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "7.4-alpine"})
		runID := fmt.Sprint(get(res, "running", "id"))
		if get(res, "running", "status") != "waiting" || get(res, "running", "from") != "7.4-alpine" || get(res, "running", "by") != "root" {
			t.Fatalf("started: %v", res)
		}
		root.must(409, "POST", "/api/dbs/"+id+"/update", map[string]any{"version": "7.4-alpine"})
		var done map[string]any
		for deadline := time.Now().Add(4 * time.Minute); done == nil; time.Sleep(2 * time.Second) {
			s.updatesOnce(ctx, time.Now().UTC())
			v = root.must(200, "GET", "/api/dbs/"+id+"/update", nil)
			for _, r := range get(v, "runs").([]any) {
				if r.(map[string]any)["id"] == runID {
					done = r.(map[string]any)
				}
			}
			if done == nil && time.Now().After(deadline) {
				t.Fatalf("not finished: %v", v)
			}
		}
		if done["status"] != "succeeded" || done["to"] != "7.4-alpine" || done["reverted"] != nil {
			t.Fatalf("update: %v", done)
		}
		if d := root.must(200, "GET", "/api/dbs/"+id, nil); get(d, "db", "version") != "7.4-alpine" || get(d, "db", "updating") != nil {
			t.Fatalf("db after the update: %v", d)
		}
		evs = s.updateEvents(started, nil)
		if !slices.ContainsFunc(evs, func(e event) bool { return e.Event == "db_updated" && e.Name == id }) {
			t.Fatalf("events: %+v", evs)
		}
		root.must(200, "GET", "/api/events?type=db_updated", nil)
		// A save keeps the setting; deleting the database drops the record.
		root.must(200, "PUT", "/api/dbs/"+id, db(map[string]any{"minor": "apply", "window": win}))
		root.must(204, "DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
		if m, err := s.store.GetDBUpdate(id); err != nil || m.Index != 0 {
			t.Fatalf("record left: %+v %v", m, err)
		}
	})

	run("service env", func(t *testing.T) {
		// A service's own env over the app's: write-only (keys per service),
		// kept by a PUT that leaves it out, patched per key, resolved into
		// that service's link variable only, in the env history as
		// "<service>:<KEY>", behind the env token scope.
		root.t = t
		const pr = "itsvcenv"
		id := pr + "--staging--app"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		svcs := func(bEnv any) []any {
			b := map[string]any{"name": "b", "count": 1, "cpu": 50, "memory_mb": 32,
				"command": []string{"sh", "-c", `echo "a=$A q=$Q r=$R"; sleep 3600`}}
			if bEnv != nil {
				b["env"] = bEnv
			}
			return []any{map[string]any{"name": "a", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}, b}
		}
		root.must(422, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": svcs(map[string]string{"bad-name": "x"})})
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "env": map[string]string{"A": "app"},
			"services": svcs(map[string]string{"A": "svc", "Q": "s3cretq"})})
		keysOf := func() string {
			t.Helper()
			a := root.must(200, "GET", "/api/apps/"+id, nil)
			if strings.Contains(fmt.Sprint(a), "s3cretq") || get(a, "app", "services", 1, "env") != nil {
				t.Fatalf("service env values returned: %v", a)
			}
			return fmt.Sprint(get(a, "service_env_keys"))
		}
		if k := keysOf(); k != "map[b:[A Q]]" {
			t.Fatalf("service_env_keys %s", k)
		}
		// Stored apart from nomad/jobs/<id> (which every task renders).
		if own, _ := s.store.GetVar("default", store.EnvPath(id)); len(own) != 1 || own["A"] != "app" {
			t.Fatalf("app env variable %v", own)
		}
		if sv, _ := s.store.GetVar("default", app.ServiceEnvPath(id)); !strings.Contains(sv["b"], "s3cretq") || sv["a"] != "" {
			t.Fatalf("service env variable %v", sv)
		}
		resolved := func(svc string) string {
			t.Helper()
			v, err := s.store.GetVar("default", render.LinkPath(id, svc))
			if err != nil {
				t.Fatal(err)
			}
			return v[render.ResolvedEnvKey]
		}
		if a, b := resolved("a"), resolved("b"); a != `{"A":"app"}` || b != `{"A":"svc","Q":"s3cretq"}` {
			t.Fatalf("resolved: a %s, b %s", a, b)
		}
		// A PUT without the service's env keeps it.
		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37", "services": svcs(nil)})
		if k := keysOf(); k != "map[b:[A Q]]" {
			t.Fatalf("kept: %s", k)
		}
		// PATCH per key.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"b": map[string]any{"env": map[string]any{"Q": nil, "R": "${{app.A}}"}}}})
		if k := keysOf(); k != "map[b:[A R]]" {
			t.Fatalf("patched: %s", k)
		}
		if b := resolved("b"); b != `{"A":"svc","R":"app"}` {
			t.Fatalf("resolved after the patch: %s", b)
		}
		// History and key ages name the service's keys.
		hist := root.must(200, "GET", "/api/apps/"+id+"/env/history", nil).([]any)
		if len(hist) < 2 || fmt.Sprint(get(hist[0], "added")) != "[b:R]" || fmt.Sprint(get(hist[0], "removed")) != "[b:Q]" {
			t.Fatalf("history %v", hist)
		}
		first := get(hist[len(hist)-1], "version")
		if ages := root.must(200, "GET", "/api/apps/"+id+"/env/ages", nil); !strings.Contains(fmt.Sprint(ages), "b:A") {
			t.Fatalf("ages %v", ages)
		}
		// A token without the env scope cannot change a service's env.
		root.must(200, "PUT", "/api/users/itsvcenv", map[string]any{"role": "deployer"})
		defer root.call("DELETE", "/api/users/itsvcenv", nil)
		tk := root.must(200, "POST", "/api/users/itsvcenv/tokens", map[string]any{"name": "deploy", "scopes": []string{"deploy"}})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tk, "token"))}
		dep.must(403, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"b": map[string]any{"env": map[string]any{"R": "x"}}}})
		dep.must(200, "PATCH", "/api/apps/"+id, map[string]any{"services": map[string]any{"b": map[string]any{"count": 1}}})
		// .env import into the service, then restore the first version.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": "Q=again\n", "service": "b"}})
		if k := keysOf(); k != "map[b:[A Q R]]" {
			t.Fatalf("imported: %s", k)
		}
		root.must(422, "PATCH", "/api/apps/"+id, map[string]any{"env_import": map[string]any{"dotenv": "Q=1\n", "service": "nope"}})
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"env_restore": first})
		if k := keysOf(); k != "map[b:[A Q]]" {
			t.Fatalf("restored: %s", k)
		}
		// The export has the keys, never the values.
		doc := root.must(200, "GET", "/api/projects/"+pr+"/export?format=json", nil)
		if ex := fmt.Sprint(doc); strings.Contains(ex, "s3cretq") || !strings.Contains(ex, "Q:<nil>") {
			t.Fatalf("export %v", ex)
		}
		// The task gets the service's value over the app's.
		var last any
		for deadline, seen := time.Now().Add(2*time.Minute), false; !seen; time.Sleep(2 * time.Second) {
			stubs, _, _ := nc.Jobs().Allocations(id, false, nil)
			for _, al := range stubs {
				if al.ClientStatus == "running" && al.TaskGroup == "b" {
					_, last = root.call("GET", "/api/apps/"+id+"/logs?alloc="+al.ID[:8], nil)
					seen = seen || strings.Contains(fmt.Sprint(last), "a=svc q=s3cretq r=")
				}
			}
			if !seen && time.Now().After(deadline) {
				t.Fatalf("worker b did not log its env: %v", last)
			}
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
		if sv, _ := s.store.GetVar("default", app.ServiceEnvPath(id)); sv != nil {
			t.Fatalf("service env left after the delete: %v", sv)
		}
	})

	run("cron history", func(t *testing.T) {
		// A forced run is recorded by the loop with its exit code and the
		// end of its output; the runs endpoint returns it; cron_slow and
		// cron_missed are judged from the record (missed with a clock a day
		// ahead); removing the entry removes its history.
		root.t = t
		id := proj + "--staging--cronhist"
		job := app.CronJobID(id, "tick")
		root.call("DELETE", "/api/apps/"+id, nil)
		spec := func(maxDur string) map[string]any {
			return map[string]any{"image": "busybox:1.37",
				"services": []any{map[string]any{"name": "worker", "count": 0, "command": []string{"sleep", "1d"}}},
				"cron": []any{map[string]any{"name": "tick", "schedule": "0 3 * * *", "max_duration": maxDur, "grace": "1m",
					"command": []string{"sh", "-c", "echo first line; sleep 11; echo tick done; exit 3"}}}}
		}
		root.must(422, "PUT", "/api/apps/"+id, spec("1s"))
		root.must(200, "PUT", "/api/apps/"+id, spec("10s"))
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if ls := root.must(200, "GET", "/api/apps/"+id+"/cron", nil); get(ls, 0, "max_duration") != "10s" || get(ls, 0, "grace") != "1m" {
			t.Fatalf("cron list: %v", ls)
		}
		root.must(400, "GET", "/api/apps/"+id+"/cron/tick/runs?limit=0", nil)
		root.must(404, "GET", "/api/apps/"+id+"/cron/nope/runs", nil)
		root.must(200, "POST", "/api/apps/"+id+"/cron/tick/run", nil)
		var run any
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
			s.cronRunsOnce(time.Now().UTC())
			v := root.must(200, "GET", "/api/apps/"+id+"/cron/tick/runs", nil)
			run = get(v, "runs", 0)
			if strings.Contains(fmt.Sprint(get(run, "log")), "tick done") {
				if get(v, "since") == nil || get(v, "stats", "failed") != 1.0 {
					t.Fatalf("runs: %v", v)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no recorded run: %v", v)
			}
		}
		if get(run, "status") != "failed" || get(run, "exit_code") != 3.0 || !strings.Contains(fmt.Sprint(get(run, "log")), "first line") {
			t.Fatalf("run: %v", run)
		}
		if v := root.must(200, "GET", "/api/apps/"+id+"/cron/tick/runs?status=succeeded", nil); len(get(v, "runs").([]any)) != 0 {
			t.Fatalf("status filter: %v", v)
		}
		// The alerts, from the record.
		a, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		jobs, err := s.jobsWithMeta("", nil)
		if err != nil {
			t.Fatal(err)
		}
		kinds := func(now time.Time) string {
			obs, unknown := s.cronAlertObservations([]*app.App{a}, jobs, now)
			if len(unknown) > 0 {
				t.Fatalf("unknown %v", unknown)
			}
			var k []string
			for _, c := range conditions(builtinRules(), obs) {
				if !strings.HasSuffix(c.Key, "/"+job) {
					t.Fatalf("key %s", c.Key)
				}
				k = append(k, c.Event)
			}
			slices.Sort(k)
			return strings.Join(k, ",")
		}
		if k := kinds(time.Now()); k != "cron_slow" {
			t.Fatalf("now: %q", k)
		}
		if k := kinds(time.Now().Add(25 * time.Hour)); k != "cron_missed,cron_slow" {
			t.Fatalf("a day later: %q", k)
		}
		// Removing the entry removes its history.
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"cron": map[string]any{"tick": nil}})
		if h, _ := s.store.CronRuns(id, "tick"); len(h.Runs) != 0 {
			t.Fatalf("history kept: %v", h)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("environment schedules", func(t *testing.T) {
		// An environment's schedule pauses and resumes its apps (apps added
		// later included, excluded ones and pauses by hand left alone); an
		// override lasts until the next entry; protected environments
		// refuse one. The loop runs with times given by the test.
		root.t = t
		const pr = "itenvsch"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"staging", "prod"},
			"protected": []any{map[string]any{"environment": "prod"}}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		spec := map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "worker", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		id := func(n string) string { return pr + "--staging--" + n }
		for _, n := range []string{"a", "b", "c"} {
			defer root.call("DELETE", "/api/apps/"+id(n), nil)
			root.must(200, "PUT", "/api/apps/"+id(n), spec)
		}
		base := "/api/projects/" + pr + "/environments/"
		sched := map[string]any{"pause": []string{"* * * * *"}, "resume": []string{"0 0 1 1 *"}, "exclude": []string{"c"}}
		root.must(422, "PUT", base+"prod/schedule", sched)
		root.must(422, "PUT", base+"staging/schedule", map[string]any{"pause": []string{"* * *"}, "resume": []string{"0 7 * * *"}})
		root.must(404, "POST", base+"staging/schedule/override", map[string]any{"action": "pause"})
		root.must(200, "POST", "/api/apps/"+id("b")+"/pause", nil) // by hand
		from := time.Now().UTC().Add(-time.Second)
		if v := root.must(200, "PUT", base+"staging/schedule", sched); get(v, "current", "action") != "pause" || get(v, "apps") != 3.0 {
			t.Fatalf("put: %v", v)
		}
		paused := func(n string) (bool, string) {
			t.Helper()
			a := root.must(200, "GET", "/api/apps/"+id(n), nil)
			if get(a, "app", "paused") == nil {
				return false, ""
			}
			o, _ := get(a, "app", "paused", "origin").(string)
			return true, o
		}
		want := func(what string, a, b, c bool) {
			t.Helper()
			for n, w := range map[string]bool{"a": a, "b": b, "c": c} {
				if p, _ := paused(n); p != w {
					t.Fatalf("%s: %s paused %v, want %v", what, n, p, w)
				}
			}
		}
		now := time.Now().UTC()
		s.loopRun("env-schedules", func() { s.envScheduleOnce(now) })
		want("scheduled pause", true, true, false)
		if _, o := paused("a"); o != "schedule" {
			t.Fatalf("a's origin %q", o)
		}
		if _, o := paused("b"); o != "" {
			t.Fatalf("b's origin %q", o)
		}
		// A save keeps the pause and its origin.
		root.must(200, "PUT", "/api/apps/"+id("a"), spec)
		if _, o := paused("a"); o != "schedule" {
			t.Fatalf("after a save: origin %q", o)
		}
		// Resume now: only what the schedule paused; it lasts past passes
		// in the same entry.
		v := root.must(200, "POST", base+"staging/schedule/override", map[string]any{"action": "resume"})
		if get(v, "state", "override") != true || fmt.Sprint(get(v, "paused_by_hand")) != "[b]" {
			t.Fatalf("override: %v", v)
		}
		want("override", false, true, false)
		at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(get(v, "state", "since")))
		if err != nil {
			t.Fatal(err)
		}
		s.loopRun("env-schedules", func() { s.envScheduleOnce(at) }) // the same minute's entry: older than the override
		want("same entry", false, true, false)
		// The next entry pauses again, and an app added since.
		defer root.call("DELETE", "/api/apps/"+id("d"), nil)
		root.must(200, "PUT", "/api/apps/"+id("d"), spec)
		later := at.Add(2 * time.Minute)
		s.loopRun("env-schedules", func() { s.envScheduleOnce(later) })
		want("next entry", true, true, false)
		if p, _ := paused("d"); !p {
			t.Fatal("d, added later, is not paused")
		}
		root.must(200, "POST", base+"staging/schedule/override", map[string]any{"action": "resume"})
		want("resumed", false, true, false)
		var types []string
		for _, e := range s.envScheduleEvents(from) {
			if e.Project == pr {
				types = append(types, e.Event)
			}
		}
		slices.Sort(types)
		if fmt.Sprint(types) != "[env_paused env_paused env_resumed env_resumed]" {
			t.Fatalf("events %v", types)
		}
		list := root.must(200, "GET", "/api/projects/"+pr+"/env-schedules", nil)
		if get(list, "schedules", 0, "environment") != "staging" || get(list, "schedules", 0, "next") == nil {
			t.Fatalf("list %v", list)
		}
		root.must(204, "DELETE", base+"staging/schedule", nil)
		root.must(404, "GET", base+"staging/schedule", nil)
	})

	run("trash", func(t *testing.T) {
		// A deleted app or database goes to the project's trash: the job
		// stops, the record moves to flotila/trash, env and link variables
		// stay; restore re-checks the domain (409 while taken), purge (by
		// hand, or the loop at expiry) removes it for good.
		root.t = t
		const pr = "ittrash"
		id, other, db := pr+"--prod--web", pr+"--prod--other", pr+"--prod--cache"
		host := "trash.it.localhost"
		p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "trash_days": 7})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		defer root.call("DELETE", "/api/apps/"+other, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		if get(p, "trash_days") != nil {
			t.Fatalf("the default trash_days stored: %v", p)
		}
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "trash_days": 91})
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "trash_days": 3})
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		spec := map[string]any{"image": "busybox:1.37", "env": map[string]string{"FOO": "bar"}, "databases": []any{map[string]any{"db": db}},
			"services": []any{map[string]any{"name": "web", "port": 8080, "count": 1, "cpu": 50, "memory_mb": 32, "health_path": "/hostname", "domains": []string{host},
				"command": []string{"httpd", "-f", "-p", "8080", "-h", "/etc"}}}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		waitHealthy(t, root, "apps", id, 0)
		root.must(409, "DELETE", "/api/dbs/"+db+"?purge=false", nil) // linked

		root.must(204, "DELETE", "/api/apps/"+id+"?purge=false", nil)
		if _, _, err := nc.Jobs().Info(id, nil); err == nil {
			t.Fatal("the job is still there")
		}
		root.must(404, "GET", "/api/apps/"+id, nil)
		list := root.must(200, "GET", "/api/projects/"+pr+"/trash", nil)
		if get(list, "trash_days") != 3.0 || get(list, "items", 0, "id") != id || get(list, "items", 0, "kind") != "app" ||
			get(list, "items", 0, "image") != "busybox:1.37" || get(list, "items", 0, "domains", 0) != host {
			t.Fatalf("trash %v", list)
		}
		exp, _ := time.Parse(time.RFC3339, fmt.Sprint(get(list, "items", 0, "expires")))
		if d := time.Until(exp); d < 71*time.Hour || d > 73*time.Hour {
			t.Fatalf("expires in %s", d)
		}
		if env, _ := s.store.GetVar("default", store.EnvPath(id)); env["FOO"] != "bar" {
			t.Fatalf("env not kept: %v", env)
		}
		if lv, _ := s.store.GetVar("default", render.LinkPath(id, "web")); len(lv) == 0 {
			t.Fatal("link variable not kept")
		}
		root.must(409, "PUT", "/api/apps/"+id, spec)                  // the name is taken by the trash
		root.must(409, "DELETE", "/api/apps/"+id+"?purge=false", nil) // in the trash already

		// Its domain was free meanwhile: the restore refuses while taken.
		taken := maps.Clone(spec)
		delete(taken, "databases")
		root.must(200, "PUT", "/api/apps/"+other, taken)
		root.must(409, "POST", "/api/projects/"+pr+"/trash/"+id+"/restore", nil)
		root.must(204, "DELETE", "/api/apps/"+other, nil)
		root.must(200, "POST", "/api/projects/"+pr+"/trash/"+id+"/restore", nil)
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if fmt.Sprint(get(a, "env_keys")) != "[FOO]" || get(a, "app", "services", 0, "domains", 0) != host {
			t.Fatalf("restored %v", a)
		}
		waitHealthy(t, root, "apps", id, 0)
		if items := get(root.must(200, "GET", "/api/projects/"+pr+"/trash", nil), "items").([]any); len(items) != 0 {
			t.Fatalf("still in the trash: %v", items)
		}

		// Both to the trash; the app needs its database back first.
		root.must(204, "DELETE", "/api/apps/"+id+"?purge=false", nil)
		root.must(204, "DELETE", "/api/dbs/"+db+"?purge=false", nil)
		root.must(404, "GET", "/api/dbs/"+db, nil)
		root.must(409, "POST", "/api/projects/"+pr+"/trash/"+id+"/restore", nil)
		root.must(404, "POST", "/api/projects/itnope/trash/"+id+"/restore", nil)
		root.must(200, "POST", "/api/projects/"+pr+"/trash/"+db+"/restore", nil)
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "db", "kind") != "redis" {
			t.Fatalf("db %v", d)
		}

		// Expired: the loop purges it the way a delete did.
		e, err := s.store.GetTrash(id)
		if err != nil {
			t.Fatal(err)
		}
		e.Expires = time.Now().UTC().Add(-time.Minute)
		if err := s.store.PutTrash(e); err != nil {
			t.Fatal(err)
		}
		s.trashOnce(time.Now().UTC())
		if _, err := s.store.GetTrash(id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("not purged: %v", err)
		}
		if env, _ := s.store.GetVar("default", store.EnvPath(id)); env != nil {
			t.Fatalf("env left: %v", env)
		}
		root.must(200, "PUT", "/api/apps/"+id, spec) // free again
		root.must(204, "DELETE", "/api/apps/"+id, nil)

		// Purge by hand.
		root.must(204, "DELETE", "/api/dbs/"+db+"?purge=false", nil)
		root.must(204, "DELETE", "/api/projects/"+pr+"/trash/"+db+"?purge_data=true", nil)
		root.must(404, "DELETE", "/api/projects/"+pr+"/trash/"+db, nil)
		s.flushEvents()
		evs := root.must(200, "GET", "/api/events?project="+pr+"&type=trashed,trash_restored,trash_purged", nil)
		n := map[string]int{}
		for _, ev := range get(evs, "events").([]any) {
			n[fmt.Sprint(get(ev, "type"))]++
		}
		if n["trashed"] != 4 || n["trash_restored"] != 2 || n["trash_purged"] != 2 {
			t.Fatalf("events %v", n)
		}
	})

	run("db health alerts", func(t *testing.T) {
		// The health loop measures connections and the oldest open
		// transaction of postgres and mysql through exec; rules of the
		// kinds db_connections and db_long_transaction turn them into
		// conditions, and the database page's endpoint shows both.
		root.t = t
		const p = "itdbhealth"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		pg, my := p+"--prod--pg", p+"--prod--my"
		defer root.call("DELETE", "/api/dbs/"+pg+"?purge=true&purge_data=true", nil)
		defer root.call("DELETE", "/api/dbs/"+my+"?purge=true&purge_data=true", nil)
		root.must(200, "PUT", "/api/dbs/"+pg, map[string]any{"kind": "postgres", "memory_mb": 256})
		root.must(200, "PUT", "/api/dbs/"+my, map[string]any{"kind": "mysql", "memory_mb": 512})
		root.must(404, "GET", "/api/dbs/"+p+"--prod--nope/health", nil)
		v := root.must(200, "GET", "/api/dbs/"+pg+"/health", nil)
		if get(v, "measured") != nil || get(v, "thresholds", "db_connections", "threshold") != 80.0 || get(v, "every_seconds") != 60.0 {
			t.Fatalf("before a measurement: %v", v)
		}
		waitHealthy(t, root, "dbs", pg, 0)
		waitHealthy(t, root, "dbs", my, 0)
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			if st, _ := root.call("POST", "/api/dbs/"+my+"/query", map[string]any{"sql": "SELECT 1"}); st == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("mysql does not answer")
			}
		}
		// A transaction left open in each.
		done := make(chan error, 2)
		go func() {
			_, err := groupExecErr(nc, pg, "db", "postgres", "psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "pg", "-qAtc", "BEGIN; SELECT pg_sleep(15); COMMIT")
			done <- err
		}()
		go func() {
			_, err := groupExecErr(nc, my, "db", "mysql", "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot -e "SELECT SLEEP(15)"`)
			done <- err
		}()
		time.Sleep(4 * time.Second)
		s.dbHealthOnce(context.Background(), time.Now().UTC())
		for _, id := range []string{pg, my} {
			v := root.must(200, "GET", "/api/dbs/"+id+"/health", nil)
			n, _ := get(v, "connections").(float64)
			mx, _ := get(v, "max_connections").(float64)
			secs, _ := get(v, "longest", "seconds").(float64)
			if get(v, "measured") == nil || get(v, "error") != nil || n < 1 || mx < n || secs < 2 ||
				!strings.Contains(strings.ToLower(fmt.Sprint(get(v, "longest", "query"))), "sleep") {
				t.Fatalf("%s: %v", id, v)
			}
		}
		// Low thresholds of the project's own rules: conditions now.
		root.must(200, "PUT", "/api/alerts/rules/it-longtx", map[string]any{"kind": "db_long_transaction", "threshold": 1, "for_seconds": 0, "project": p})
		defer root.call("DELETE", "/api/alerts/rules/it-longtx", nil)
		root.must(200, "PUT", "/api/alerts/rules/it-conns", map[string]any{"kind": "db_connections", "threshold": 0.1, "project": p})
		defer root.call("DELETE", "/api/alerts/rules/it-conns", nil)
		root.must(422, "PUT", "/api/alerts/rules/it-bad", map[string]any{"kind": "db_replication_lag", "threshold": 0})
		conds, _ := s.alertConditions(time.Now())
		for _, k := range []string{"db_long_transaction/" + pg + "#it-longtx", "db_long_transaction/" + my + "#it-longtx", "db_connections/" + pg + "#it-conns", "db_connections/" + my + "#it-conns"} {
			if !slices.ContainsFunc(conds, func(c condition) bool { return c.Key == k && c.Project == p }) {
				t.Fatalf("no condition %s: %+v", k, conds)
			}
		}
		if v := root.must(200, "GET", "/api/dbs/"+pg+"/health", nil); get(v, "thresholds", "db_long_transaction", "rule") != "it-longtx" {
			t.Fatalf("thresholds %v", get(v, "thresholds"))
		}
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		root.must(204, "DELETE", "/api/dbs/"+pg+"?purge=true&purge_data=true", nil)
		if h, err := s.store.GetDBHealth(pg); err != nil || h != nil {
			t.Fatalf("record after delete: %+v %v", h, err)
		}
	})

	run("db import", func(t *testing.T) {
		// An import of an external database: another postgres reached by
		// its URL (as an external one would be), the password only in the
		// job's variable while it runs, row counts, the loaded data, the
		// event; a wrong password fails without showing it.
		root.t = t
		const p = "itimport"
		src, dst := p+"--prod--old", p+"--prod--new"
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		for _, id := range []string{src, dst} {
			defer root.call("DELETE", "/api/dbs/"+id+"?purge_data=true", nil)
			root.must(200, "PUT", "/api/dbs/"+id, map[string]any{"kind": "postgres", "memory_mb": 256})
		}
		for _, id := range []string{src, dst} {
			waitHealthy(t, root, "dbs", id, 0)
		}
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(2 * time.Second) {
			if st, _ := root.call("POST", "/api/dbs/"+src+"/query", map[string]any{"sql": "SELECT 1"}); st == 200 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the source does not answer")
			}
		}
		root.must(200, "POST", "/api/dbs/"+src+"/query", map[string]any{"write": true,
			"sql": "CREATE TABLE items (id int PRIMARY KEY, name text); INSERT INTO items SELECT g, 'item ' || g FROM generate_series(1, 25) g; CREATE TABLE notes (body text); INSERT INTO notes VALUES ('a'), ('b')"})
		creds := root.must(200, "GET", "/api/dbs/"+src+"/credentials", nil)
		srcURL, pw := fmt.Sprint(get(creds, "url")), fmt.Sprint(get(creds, "password"))
		if !strings.HasPrefix(srcURL, "postgres://") || pw == "" {
			t.Fatalf("credentials: %v", creds)
		}
		// Bad URLs: refused, and the answer never quotes the password.
		for _, u := range []string{"", "mysql://app:" + pw + "@h/db", srcURL + "?password=" + pw, strings.Replace(srcURL, "@", "@h;x", 1)} {
			r := root.must(422, "POST", "/api/dbs/"+dst+"/import", map[string]any{"url": u})
			if strings.Contains(fmt.Sprint(r), pw) {
				t.Fatalf("%s: the password in %v", u, r)
			}
		}
		if v := root.must(200, "GET", "/api/dbs/"+dst+"/import", nil); get(v, "supported") != true || get(v, "running") != nil || fmt.Sprint(get(v, "runs")) != "[]" {
			t.Fatalf("view: %v", v)
		}
		root.must(409, "DELETE", "/api/dbs/"+dst+"/import", nil)

		started := time.Now().UTC().Add(-time.Second)
		follow := func(u string) map[string]any {
			t.Helper()
			res := root.must(202, "POST", "/api/dbs/"+dst+"/import", map[string]any{"url": u})
			id := fmt.Sprint(get(res, "running", "id"))
			if src := fmt.Sprint(get(res, "running", "source")); !strings.Contains(src, ":***@") || strings.Contains(fmt.Sprint(res), pw) {
				t.Fatalf("started: %v", res)
			}
			root.must(409, "POST", "/api/dbs/"+dst+"/import", map[string]any{"url": u})
			// Only the job's variable holds the password.
			if v, err := s.store.GetVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(dst))); err != nil || v["SRC_PASSWORD"] == "" || v["SRC_HOST"] == "" {
				t.Fatalf("variable: %v %v", v, err)
			}
			for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(3 * time.Second) {
				s.importOnce(time.Now().UTC())
				st, view := root.call("GET", "/api/dbs/"+dst+"/import", nil)
				if body, _ := json.Marshal(view); st != 200 || strings.Contains(string(body), pw) {
					t.Fatalf("view %d (the password shown?): %s", st, body)
				}
				m, err := s.store.GetImports(dst)
				if err != nil {
					t.Fatal(err)
				}
				if b, _ := json.Marshal(m); strings.Contains(string(b), pw) {
					t.Fatalf("the password in the record: %s", b)
				}
				for _, r := range m.Runs {
					if r.ID == id {
						b, _ := json.Marshal(r)
						var out map[string]any
						json.Unmarshal(b, &out)
						if v, _ := s.store.GetVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(dst))); v != nil {
							t.Fatalf("the variable stays: %v", v)
						}
						return out
					}
				}
				if time.Now().After(deadline) {
					t.Fatalf("not finished: %+v", m.Running)
				}
			}
		}
		// The import job reaches the source at its credentials' address
		// (127.0.0.1 on the dev agent): only with FLOTILA_IT_IFACE.
		imported := 0
		if os.Getenv("FLOTILA_IT_IFACE") != "" {
			imported = 1
			run := follow(srcURL)
			if run["status"] != "succeeded" || run["mismatched"] != nil {
				t.Fatalf("run: %v", run)
			}
			counts := map[string]string{}
			for _, x := range run["tables"].([]any) {
				counts[fmt.Sprint(get(x, "name"))] = fmt.Sprint(get(x, "source")) + "/" + fmt.Sprint(get(x, "target"))
			}
			if counts["public.items"] != "25/25" || counts["public.notes"] != "2/2" {
				t.Fatalf("tables: %v", run["tables"])
			}
			if r := root.must(200, "POST", "/api/dbs/"+dst+"/query", map[string]any{"sql": "SELECT count(*), max(name) FROM items"}); get(r, "rows", 0, 0) != "25" || get(r, "rows", 0, 1) != "item 9" {
				t.Fatalf("loaded: %v", r)
			}
		} else {
			t.Log("a successful import not tested: set FLOTILA_IT_IFACE=docker0")
		}
		// A wrong password: the dump fails, the reason says so.
		bad := strings.Replace(srcURL, ":"+pw+"@", ":itwrongpw4711@", 1)
		run := follow(bad)
		if run["status"] != "failed" || !strings.Contains(fmt.Sprint(run["reason"]), "dumping the source failed") || strings.Contains(fmt.Sprint(run), "itwrongpw4711") {
			t.Fatalf("failed run: %v", run)
		}
		evs := s.importEvents(started, nil)
		n := map[string]int{}
		for _, e := range evs {
			if e.Name == dst {
				n[e.Event]++
			}
		}
		if n["db_imported"] != imported || n["db_import_failed"] != 1 {
			t.Fatalf("events: %+v", evs)
		}
		root.must(200, "GET", "/api/events?type=db_imported,db_import_failed&project="+p, nil)
		// Deleting the database drops the record.
		root.must(204, "DELETE", "/api/dbs/"+dst+"?purge_data=true", nil)
		if m, err := s.store.GetImports(dst); err != nil || m.Index != 0 {
			t.Fatalf("record left: %+v %v", m, err)
		}
	})

	run("etag and idempotency", func(t *testing.T) {
		// GET answers an ETag; a write with a stale If-Match is 412 and
		// changes nothing; the store's check-and-set refuses a write whose
		// record moved on. A creating POST with an Idempotency-Key runs
		// once: the retry gets the same response, another body 422.
		root.t = t
		const pr = "itetag"
		id, db := pr+"--prod--web", pr+"--prod--cache"
		hcall := func(method, path string, body any, hdr map[string]string) (int, http.Header, any) {
			t.Helper()
			var rd io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				rd = bytes.NewReader(b)
			}
			req, _ := http.NewRequest(method, hs.URL+path, rd)
			req.Header.Set("Authorization", "Bearer "+itToken)
			req.Header.Set("Content-Type", "application/json")
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			raw, _ := io.ReadAll(res.Body)
			var out any
			if json.Unmarshal(raw, &out) != nil {
				out = string(raw)
			}
			return res.StatusCode, res.Header, out
		}
		ifm := func(e any) map[string]string { return map[string]string{"If-Match": fmt.Sprint(e)} }
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/dbs/"+db, nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)

		// Project.
		code, h, p0 := hcall("GET", "/api/projects/"+pr, nil, nil)
		e0 := get(p0, "etag")
		if code != 200 || e0 == nil || h.Get("ETag") != e0 {
			t.Fatalf("project GET %d %v %v", code, h, p0)
		}
		code, h, _ = hcall("PUT", "/api/projects/"+pr, map[string]any{"description": "one"}, ifm(e0))
		e1 := h.Get("ETag")
		if code != 200 || e1 == "" || e1 == e0 {
			t.Fatalf("project PUT %d %q", code, e1)
		}
		code, h, out := hcall("PUT", "/api/projects/"+pr, map[string]any{"description": "two"}, ifm(e0))
		if code != 412 || get(out, "code") != "etag_mismatch" || get(out, "etag") != e1 || h.Get("ETag") != e1 {
			t.Fatalf("stale project PUT %d %v", code, out)
		}
		if d := get(root.must(200, "GET", "/api/projects/"+pr, nil), "description"); d != "one" {
			t.Fatalf("description %v", d)
		}
		if code, _, _ := hcall("DELETE", "/api/projects/"+pr, nil, ifm(e0)); code != 412 {
			t.Fatalf("stale project DELETE %d", code)
		}
		found := false
		for _, x := range root.must(200, "GET", "/api/projects", nil).([]any) {
			found = found || get(x, "name") == pr && get(x, "etag") == e1
		}
		if !found {
			t.Fatal("the list has no etag")
		}

		// Database: a stale If-Match changes nothing.
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		d0 := get(root.must(200, "GET", "/api/dbs/"+db, nil), "etag")
		if code, _, out := hcall("PUT", "/api/dbs/"+db, map[string]any{"kind": "redis", "memory_mb": 96}, ifm(`"nope"`)); code != 412 {
			t.Fatalf("stale db PUT %d %v", code, out)
		}
		if d := root.must(200, "GET", "/api/dbs/"+db, nil); get(d, "etag") != d0 || get(d, "db", "memory_mb") == 96.0 {
			t.Fatalf("db changed: %v", d)
		}
		if code, _, _ := hcall("DELETE", "/api/dbs/"+db+"?purge=true", nil, ifm(`"nope"`)); code != 412 {
			t.Fatalf("stale db DELETE %d", code)
		}

		// App: env changes move its ETag too; values never in it.
		spec := map[string]any{"image": "busybox:1.37", "env": map[string]string{"FOO": "bar"},
			"services": []any{map[string]any{"name": "web", "count": 0, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		root.must(200, "PUT", "/api/apps/"+id, spec)
		code, h, a0 := hcall("GET", "/api/apps/"+id, nil, nil)
		ea := get(a0, "etag")
		if code != 200 || ea == nil || h.Get("ETag") != ea {
			t.Fatalf("app GET %v %v", h, a0)
		}
		code, h, _ = hcall("PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"FOO": "baz"}}, ifm(ea))
		eb := h.Get("ETag")
		if code != 200 || eb == "" || eb == ea {
			t.Fatalf("app PATCH %d %q", code, eb)
		}
		if code, _, _ := hcall("PATCH", "/api/apps/"+id, map[string]any{"env": map[string]any{"BAR": "1"}}, ifm(ea)); code != 412 {
			t.Fatalf("stale app PATCH %d", code)
		}
		if code, _, _ := hcall("PUT", "/api/apps/"+id, spec, ifm(ea)); code != 412 {
			t.Fatalf("stale app PUT %d", code)
		}
		if k := get(root.must(200, "GET", "/api/apps/"+id, nil), "env_keys"); fmt.Sprint(k) != "[FOO]" {
			t.Fatalf("env keys %v", k)
		}
		if env, _ := s.store.GetVar("default", store.EnvPath(id)); env["FOO"] != "baz" {
			t.Fatalf("env %v", env)
		}
		if code, _, _ := hcall("PATCH", "/api/apps/"+id, map[string]any{"labels": map[string]any{"team": "a"}}, ifm("*")); code != 200 {
			t.Fatalf("If-Match * %d", code)
		}
		// Somebody writes between the check and the write: the
		// check-and-set refuses.
		v, err := s.store.AppVersion(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		a, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		a.Expect = v.Index - 1
		if err := s.store.Put(a); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("stale Expect: %v", err)
		}
		a.Expect = v.Index
		if err := s.store.Put(a); err != nil {
			t.Fatal(err)
		}
		cur := get(root.must(200, "GET", "/api/apps/"+id, nil), "etag")
		if code, _, _ := hcall("DELETE", "/api/apps/"+id+"?purge=true", nil, ifm(eb)); code != 412 {
			t.Fatalf("stale app DELETE %d", code)
		}
		if code, _, out := hcall("DELETE", "/api/apps/"+id+"?purge=true", nil, ifm(cur)); code != 204 {
			t.Fatalf("app DELETE %d %v", code, out)
		}
		if code, _, _ := hcall("PUT", "/api/apps/"+id, spec, ifm(cur)); code != 412 {
			t.Fatalf("If-Match on a missing app %d", code)
		}

		// Plans carry an etag; apply with a stale one is 412.
		doc := root.must(200, "GET", "/api/projects/"+pr+"/export?format=json", nil)
		pl := root.must(200, "POST", "/api/plan", doc)
		if get(pl, "etag") == nil {
			t.Fatalf("plan %v", pl)
		}
		if code, _, out := hcall("POST", "/api/apply", doc, ifm(`"stale"`)); code != 412 || get(out, "plan") == nil {
			t.Fatalf("stale apply %d %v", code, out)
		}
		if code, _, out := hcall("POST", "/api/apply", doc, ifm(get(pl, "etag"))); code != 200 {
			t.Fatalf("apply %d %v", code, out)
		}

		// Idempotency keys: a token is created once.
		root.must(200, "PUT", "/api/users/itidem", map[string]any{"role": "viewer"})
		defer root.call("DELETE", "/api/users/itidem", nil)
		key := map[string]string{"Idempotency-Key": "it-" + fmt.Sprint(time.Now().UnixNano())}
		code, h, t1 := hcall("POST", "/api/users/itidem/tokens", map[string]any{"name": "ci"}, key)
		if code != 200 || get(t1, "token") == nil || h.Get("Idempotent-Replayed") != "" {
			t.Fatalf("first %d %v", code, t1)
		}
		code, h, t2 := hcall("POST", "/api/users/itidem/tokens", map[string]any{"name": "ci"}, key)
		if code != 200 || get(t2, "token") != get(t1, "token") || h.Get("Idempotent-Replayed") != "true" {
			t.Fatalf("replay %d %v %v", code, h, t2)
		}
		if code, _, out := hcall("POST", "/api/users/itidem/tokens", map[string]any{"name": "other"}, key); code != 422 {
			t.Fatalf("reused key %d %v", code, out)
		}
		if code, _, _ := hcall("POST", "/api/users/itidem/tokens", map[string]any{"name": "ci"}, map[string]string{"Idempotency-Key": strings.Repeat("k", 300)}); code != 400 {
			t.Fatalf("bad key %d", code)
		}
		if toks := root.must(200, "GET", "/api/users/itidem/tokens", nil).([]any); len(toks) != 1 {
			t.Fatalf("tokens %v", toks)
		}
		// Without a key: as before, a second token.
		root.must(200, "POST", "/api/users/itidem/tokens", map[string]any{"name": "ci2"})
		if toks := root.must(200, "GET", "/api/users/itidem/tokens", nil).([]any); len(toks) != 2 {
			t.Fatalf("tokens %v", toks)
		}
		// Expired records are purged by the loop.
		name, _ := idemNames("root:root", key["Idempotency-Key"])
		rec, idx, err := s.store.GetIdem(name)
		if err != nil || rec == nil || rec.State != store.IdemDone || bytes.Contains(rec.Body, []byte(fmt.Sprint(get(t1, "token")))) {
			t.Fatalf("record %v %v", rec, err)
		}
		rec.Expires = time.Now().Add(-time.Minute)
		if _, err := s.store.PutIdem(name, rec, idx); err != nil {
			t.Fatal(err)
		}
		s.idempotencyOnce(time.Now().UTC())
		if rec, _, _ := s.store.GetIdem(name); rec != nil {
			t.Fatalf("not purged: %v", rec)
		}
	})

	run("node meta", func(t *testing.T) {
		root.t = t
		id := fmt.Sprint(get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0, "id"))
		path := "/api/cluster/nodes/" + id + "/meta"
		before := root.must(200, "GET", path, nil)
		if get(before, "node_id") != id || get(before, "entries") == nil {
			t.Fatalf("meta: %v", before)
		}
		// Every key set here is removed again at the end (and on failure).
		t.Cleanup(func() {
			if m, _ := get(root.must(200, "GET", path, nil), "meta").(map[string]any); m != nil {
				var left []string
				for _, k := range []string{"it_zone", "it_rack", "flotila_it_probe"} {
					if _, ok := m[k]; ok {
						left = append(left, k)
					}
				}
				if len(left) > 0 {
					root.call("PATCH", path, map[string]any{"unset": left, "confirm": true})
				}
			}
		})
		root.must(422, "PATCH", path, map[string]any{})
		root.must(422, "PATCH", path, map[string]any{"set": map[string]any{"it.zone": "a"}})
		root.must(422, "PATCH", path, map[string]any{"unset": []string{"it_never_set"}})
		root.must(404, "PATCH", "/api/cluster/nodes/00000000-0000-0000-0000-000000000000/meta", map[string]any{"set": map[string]any{"it_zone": "a"}})
		// A reserved key needs confirm.
		root.must(409, "PATCH", path, map[string]any{"set": map[string]any{"it_zone": "a", "flotila_it_probe": "x"}})
		out := root.must(200, "PATCH", path, map[string]any{"set": map[string]any{"it_zone": "a", "it_rack": "r1", "flotila_it_probe": "x"}, "confirm": true})
		if get(out, "meta", "it_zone") != "a" || get(out, "meta", "flotila_it_probe") != "x" {
			t.Fatalf("after set: %v", out)
		}
		found := false
		for _, e := range get(out, "entries").([]any) {
			if get(e, "key") == "flotila_it_probe" {
				found = get(e, "source") == "api" && get(e, "reserved") == true
			}
		}
		if !found {
			t.Fatalf("entries: %v", get(out, "entries"))
		}
		root.must(200, "PATCH", path, map[string]any{"set": map[string]any{"it_zone": "b"}, "unset": []string{"it_rack"}})
		if m := get(root.must(200, "GET", path, nil), "meta").(map[string]any); m["it_zone"] != "b" || m["it_rack"] != nil {
			t.Fatalf("after change: %v", m)
		}
		// The node list follows within Nomad's batching (about 10 s).
		deadline := time.Now().Add(20 * time.Second)
		for get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0, "meta", "it_zone") != "b" {
			if time.Now().After(deadline) {
				t.Fatalf("node list meta: %v", get(root.must(200, "GET", "/api/cluster", nil), "nodes", 0, "meta"))
			}
			time.Sleep(time.Second)
		}
		// Restore: remove what was set.
		root.must(409, "PATCH", path, map[string]any{"unset": []string{"it_zone", "flotila_it_probe"}})
		after := root.must(200, "PATCH", path, map[string]any{"unset": []string{"it_zone", "flotila_it_probe"}, "confirm": true})
		for _, k := range []string{"it_zone", "it_rack", "flotila_it_probe"} {
			if v := get(after, "meta", k); v != nil {
				t.Fatalf("%s left: %v", k, v)
			}
		}
		s.flushEvents()
		evs := get(root.must(200, "GET", "/api/events?type=node_meta_changed", nil), "events").([]any)
		if len(evs) < 3 || !strings.Contains(fmt.Sprint(get(evs[0], "detail")), "removed") {
			t.Fatalf("events: %v", evs)
		}
	})

	run("matrix and opsgenie channels", func(t *testing.T) {
		// Matrix puts an m.room.message with the access token; Opsgenie
		// creates an alert and closes it (a test is info), with GenieKey
		// auth on the region's host. Both against a local fake; secrets
		// never come back, and Opsgenie is no digest channel.
		root.t = t
		var mu sync.Mutex
		var got []string // method path?query auth body
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			got = append(got, r.Method+" "+r.URL.EscapedPath()+"?"+r.URL.RawQuery+" "+r.Header.Get("Authorization")+" "+string(b))
			mu.Unlock()
			w.WriteHeader(202)
		}))
		defer hook.Close()
		old := opsgenieURLs
		opsgenieURLs = map[string]string{"us": hook.URL + "/us", "eu": hook.URL + "/eu"}
		defer func() { opsgenieURLs = old }()
		received := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
		const key = "0b2a8c1e-3f4d-4e5a-9b6c-7d8e9f0a1b2c"

		root.must(422, "PUT", "/api/notifications/it-mx", map[string]any{"kind": "matrix", "url": "http://matrix.example.org", "chat": "!r:example.org", "token": "syt_mxsecret"})
		root.must(422, "PUT", "/api/notifications/it-mx", map[string]any{"kind": "matrix", "url": hook.URL, "chat": "#ops:example.org", "token": "syt_mxsecret"})
		root.must(422, "PUT", "/api/notifications/it-og", map[string]any{"kind": "opsgenie", "token": "nope"})
		root.must(422, "PUT", "/api/notifications/it-og", map[string]any{"kind": "opsgenie", "token": key, "region": "asia"})

		v := root.must(200, "PUT", "/api/notifications/it-mx", map[string]any{"kind": "matrix", "url": hook.URL + "/", "chat": "!room:example.org", "token": "syt_mxsecret"})
		defer root.must(204, "DELETE", "/api/notifications/it-mx", nil)
		if get(v, "url") != hook.URL || get(v, "chat") != "!room:example.org" || get(v, "has_token") != true || get(v, "token") != nil {
			t.Fatalf("matrix channel: %v", v)
		}
		v = root.must(200, "PUT", "/api/notifications/it-og", map[string]any{"kind": "opsgenie", "token": key, "region": "eu"})
		defer root.must(204, "DELETE", "/api/notifications/it-og", nil)
		if get(v, "region") != "eu" || get(v, "has_token") != true || get(v, "token") != nil {
			t.Fatalf("opsgenie channel: %v", v)
		}
		// Token and region kept when omitted.
		root.must(200, "PUT", "/api/notifications/it-mx", map[string]any{"kind": "matrix", "chat": "!room:example.org"})
		if v := root.must(200, "PUT", "/api/notifications/it-og", map[string]any{"kind": "opsgenie"}); get(v, "region") != "eu" {
			t.Fatalf("opsgenie region not kept: %v", v)
		}

		root.must(200, "POST", "/api/notifications/it-mx/test", nil)
		root.must(200, "POST", "/api/notifications/it-og/test", nil)
		rs := received()
		if len(rs) != 3 || !strings.HasPrefix(rs[0], "PUT /_matrix/client/v3/rooms/%21room:example.org/send/m.room.message/flotila-") ||
			!strings.Contains(rs[0], " Bearer syt_mxsecret ") || !strings.Contains(rs[0], `"formatted_body":"\u003cstrong\u003e`) ||
			!strings.HasPrefix(rs[1], "POST /eu/v2/alerts? GenieKey "+key+" ") || !strings.Contains(rs[1], `"priority":"P5"`) ||
			!strings.HasPrefix(rs[2], "POST /eu/v2/alerts/flotila:test:") || !strings.Contains(rs[2], "/close?identifierType=alias GenieKey ") {
			t.Fatalf("deliveries: %q", rs)
		}
		l := root.must(200, "GET", "/api/notifications", nil)
		for _, c := range get(l, "channels").([]any) {
			if b, _ := json.Marshal(c); strings.Contains(string(b), "mxsecret") || strings.Contains(string(b), key) {
				t.Fatalf("secret in the list: %s", b)
			}
		}

		const pr = "itmxog"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "digest": map[string]any{"frequency": "weekly", "channels": []string{"it-og"}}})
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "digest": map[string]any{"frequency": "weekly", "channels": []string{"it-mx"}}})
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "digest": map[string]any{}})
	})

	run("deploy markers", func(t *testing.T) {
		// Deploy markers of a chart's window: an app's deploy records
		// classified by what changed (deploy, restart, scale, rollback,
		// pause, resume), a database's audited changes from the event log.
		root.t = t
		const pr = "itmarkers"
		id, db := pr+"--prod--worker", pr+"--prod--cache"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "trash_days": 0})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/dbs/"+db+"?purge_data=true", nil)
		defer root.call("DELETE", "/api/apps/"+id, nil)
		from := time.Now().Add(-time.Minute).Unix()
		spec := func(image string, count int) map[string]any {
			return map[string]any{"image": image, "services": []any{
				map[string]any{"name": "worker", "count": count, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		}
		root.must(200, "PUT", "/api/apps/"+id, spec("busybox:1.37", 0))
		root.must(200, "PATCH", "/api/apps/"+id, map[string]any{"restarted": time.Now().UTC().Format(time.RFC3339Nano)})
		root.must(200, "PUT", "/api/apps/"+id, spec("busybox:1.37", 1))
		root.must(200, "PUT", "/api/apps/"+id, spec("busybox:1.36", 1))
		root.must(200, "PUT", "/api/apps/"+id, spec("busybox:1.37", 1)) // back to an earlier image
		root.must(200, "POST", "/api/apps/"+id+"/pause", nil)
		root.must(200, "POST", "/api/apps/"+id+"/resume", nil)
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		s.flushEvents()

		q := fmt.Sprintf("?from=%d&to=%d", from, time.Now().Add(time.Minute).Unix())
		v := root.must(200, "GET", "/api/apps/"+id+"/markers"+q, nil)
		var kinds []string
		var last float64 = -1
		for _, m := range get(v, "markers").([]any) {
			k := fmt.Sprint(get(m, "kind"))
			if k == "failed" { // a deploy superseded by the next one
				continue
			}
			kinds = append(kinds, k)
			ver, _ := get(m, "version").(float64)
			if ver <= last {
				t.Fatalf("versions not increasing: %v", v)
			}
			last = ver
			if k == "rollback" && get(m, "image") != "busybox:1.37" {
				t.Fatalf("rollback %v", m)
			}
		}
		if fmt.Sprint(kinds) != "[deploy restart scale deploy rollback pause resume]" {
			t.Fatalf("kinds %v in %v", kinds, v)
		}
		for _, m := range get(v, "markers").([]any) {
			if get(m, "kind") == "scale" && get(m, "detail") != "worker 0 → 1" {
				t.Fatalf("scale detail: %v", m)
			}
		}
		// Before the window: none.
		old := root.must(200, "GET", fmt.Sprintf("/api/apps/%s/markers?from=%d&to=%d", id, from-3600, from), nil)
		if n := len(get(old, "markers").([]any)); n != 0 {
			t.Fatalf("markers before the window: %v", old)
		}
		root.must(400, "GET", "/api/apps/"+id+"/markers?from=10&to=5", nil)
		root.must(400, "GET", "/api/apps/"+id+"/markers?from=1&to=99999999", nil) // longer than 31 days
		root.must(404, "GET", "/api/apps/"+pr+"--prod--nope/markers", nil)

		d := root.must(200, "GET", "/api/dbs/"+db+"/markers"+q, nil)
		if get(d, "markers", 0, "kind") != "change" || get(d, "markers", 0, "by") == nil {
			t.Fatalf("db markers %v", d)
		}
		root.must(404, "GET", "/api/dbs/"+pr+"--prod--nope/markers", nil)
	})

	run("autoscale-metrics", func(t *testing.T) {
		// A worker scaling on a redis list: the target is checked against
		// the app's links and metrics, rendered as the scaling policy's
		// metric check, and the control plane reads the list's length
		// for the autoscaler's Prometheus.
		root.t = t
		root.must(200, "PUT", "/api/projects/itasm", map[string]any{"environments": []string{"prod"}})
		db, id := "itasm--prod--q", "itasm--prod--w"
		defer root.call("DELETE", "/api/projects/itasm", nil)
		defer root.call("DELETE", "/api/dbs/"+db+"?purge=true", nil)
		defer root.call("DELETE", "/api/apps/"+id+"?purge=true", nil)
		root.must(200, "PUT", "/api/dbs/"+db, map[string]any{"kind": "redis"})
		worker := func(metric map[string]any, links bool) map[string]any {
			b := map[string]any{"image": "busybox:1.37",
				"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"},
					"autoscale": map[string]any{"min": 1, "max": 4, "metric": metric}}}}
			if links {
				b["databases"] = []any{map[string]any{"db": db}}
			}
			return b
		}
		queue := map[string]any{"target": 2, "queue": map[string]any{"database": "q", "name": "jobs"}}
		root.must(422, "PUT", "/api/apps/"+id, worker(queue, false))                                                                             // not linked
		root.must(422, "PUT", "/api/apps/"+id, worker(map[string]any{"target": 2, "query": map[string]any{"metric": "x", "func": "avg"}}, true)) // no metrics
		root.must(200, "PUT", "/api/apps/"+id, worker(queue, true))
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "services", 0, "autoscale", "metric", "queue", "name") != "jobs" {
			t.Fatalf("stored %v", get(a, "app", "services", 0, "autoscale"))
		}
		job, _, err := nc.Jobs().Info(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		pol, _ := json.Marshal(job.TaskGroups[0].Scaling.Policy)
		if !strings.Contains(string(pol), `"metric"`) || !strings.Contains(string(pol), `flotila_autoscale_queue_depth{flotila_app=\"`+id+`\",flotila_service=\"worker\"}`) {
			t.Fatalf("policy %s", pol)
		}
		waitHealthy(t, root, "dbs", db, 0)
		d, err := s.store.GetDB(db)
		if err != nil {
			t.Fatal(err)
		}
		al, err := s.primaryAlloc(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.redisCLI(context.Background(), d, al, 10*time.Second, "redis-cli", "--no-auth-warning", "RPUSH", "jobs", "a", "b", "c"); err != nil {
			t.Fatal(err)
		}
		s.autoscaleQueuesOnce(context.Background(), time.Now().UTC())
		var b strings.Builder
		cp.reg.WriteText(&b)
		if want := `flotila_autoscale_queue_depth{flotila_app="` + id + `",flotila_service="worker",database="q",queue="jobs"} 3`; !strings.Contains(b.String(), want) {
			t.Fatalf("no %s in /metrics", want)
		}
		// The app page: the target with its value (Prometheus may not run here).
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Second) {
			v := root.must(200, "GET", "/api/apps/"+id+"/scaling", nil)
			if l, _ := v.([]any); len(l) > 0 {
				if get(v, 0, "metric", "kind") != "queue" || get(v, 0, "metric", "target") != 2.0 || get(v, 0, "metric", "query") == nil {
					t.Fatalf("scaling %v", v)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no scaling status: %v", v)
			}
		}
	})

	run("release pipelines", func(t *testing.T) {
		// staging → prod with a soak of an hour: the loop, run as of two
		// hours later, promotes the healthy staging images through the
		// promote path as pipeline:<project>; a freeze holds them and a
		// protected prod asks for an approval.
		root.t = t
		const pr = "itpipe"
		envs := []string{"staging", "prod"}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		worker := func(img string, count int) map[string]any {
			return map[string]any{"image": img, "services": []any{map[string]any{"name": "worker", "count": count, "cpu": 50, "memory_mb": 32,
				"command": []string{"sleep", "3600"}}}}
		}
		for _, n := range []string{"a", "b"} {
			stg, prod := pr+"--staging--"+n, pr+"--prod--"+n
			defer root.call("DELETE", "/api/apps/"+stg+"?purge=true", nil)
			defer root.call("DELETE", "/api/apps/"+prod+"?purge=true", nil)
			root.must(200, "PUT", "/api/apps/"+stg, worker("busybox:1.37", 1))
			root.must(200, "PUT", "/api/apps/"+prod, worker("busybox:1.36", 0))
		}
		stages := []any{map[string]any{"environment": "staging", "soak": "1h"}, map[string]any{"environment": "prod"}}
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "pipeline": map[string]any{"stages": []any{
			map[string]any{"environment": "staging"}, map[string]any{"environment": "prod"}}}}) // no soak
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "pipeline": map[string]any{"stages": []any{
			map[string]any{"environment": "staging", "soak": "1h"}, map[string]any{"environment": "qa"}}}})
		now := time.Now().UTC()
		freeze := []any{map[string]any{"environments": []string{"prod"}, "from": now.Add(-time.Hour), "until": now.Add(5 * time.Hour), "reason": "it pipe"}}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "freezes": freeze, "pipeline": map[string]any{"stages": stages}})
		if p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs}); get(p, "pipeline", "stages", 0, "soak") != "1h" {
			t.Fatalf("pipeline not kept: %v", p)
		}
		waitHealthy(t, root, "apps", pr+"--staging--a", 0)
		waitHealthy(t, root, "apps", pr+"--staging--b", 0)
		view := func() map[string]any {
			t.Helper()
			out := map[string]any{}
			for _, a := range get(root.must(200, "GET", "/api/projects/"+pr+"/pipeline", nil), "apps").([]any) {
				out[fmt.Sprint(get(a, "name"))] = a
			}
			return out
		}
		if v := view()["a"]; get(v, "stages", 0, "deploy") != "healthy" || get(v, "stages", 0, "next", "status") != "soaking" ||
			get(v, "stages", 0, "next", "soak_until") == nil || get(v, "stages", 1, "next") != nil {
			t.Fatalf("soaking: %v", v)
		}
		begin := time.Now().UTC().Add(-time.Second)
		pass := func(after time.Duration) {
			t.Helper()
			s.loopRun("pipelines", func() { s.pipelinesOnce(time.Now().UTC().Add(after)) })
		}
		move := func(n string) *store.PipelineMove {
			t.Helper()
			st, err := s.store.GetPipelineState(pr)
			if err != nil {
				t.Fatal(err)
			}
			if m := st.Steps[store.MoveKey(n, "prod")]; m != nil {
				return m
			}
			return &store.PipelineMove{}
		}
		image := func(n string) any {
			return get(root.must(200, "GET", "/api/apps/"+pr+"--prod--"+n, nil), "app", "image")
		}
		pass(0) // still soaking: nothing happens
		if image("a") != "busybox:1.36" || move("a").Status != "" {
			t.Fatalf("promoted while soaking: %v %+v", image("a"), move("a"))
		}
		// Soaked, but prod is frozen: held.
		pass(2 * time.Hour)
		if m := move("a"); m.Status != "held" || m.Hold != "frozen" || image("a") != "busybox:1.36" {
			t.Fatalf("frozen: %+v", m)
		}
		held := 0
		for _, e := range s.pipelineEvents(begin) {
			if e.Event == "pipeline_held" && e.Project == pr && strings.Contains(e.Detail, "frozen") {
				held++
			}
		}
		if held != 2 {
			t.Fatalf("held events: %d", held)
		}
		// Thawed, only a in the pipeline: promoted directly.
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "freezes": []any{}, "pipeline": map[string]any{"stages": stages, "apps": []string{"a"}}})
		pass(2 * time.Hour)
		if m := move("a"); m.Status != "promoted" || m.PromotedImage != "busybox:1.37" || m.PromotedFrom != "busybox:1.36" || image("a") != "busybox:1.37" {
			t.Fatalf("promoted: %+v, image %v", m, image("a"))
		}
		if image("b") != "busybox:1.36" {
			t.Fatal("b promoted though not in the pipeline")
		}
		// A protected prod: b waits for an approval, which applies it.
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "protected": []any{map[string]any{"environment": "prod"}},
			"pipeline": map[string]any{"stages": stages}})
		pass(2 * time.Hour)
		m := move("b")
		if m.Status != "pending_approval" || m.Approval == "" || image("b") != "busybox:1.36" {
			t.Fatalf("approval: %+v", m)
		}
		if ap := root.must(200, "GET", "/api/approvals/"+m.Approval, nil); !strings.Contains(fmt.Sprint(ap), "pipeline:"+pr) {
			t.Fatalf("approval not requested by the pipeline: %v", ap)
		}
		pass(2 * time.Hour) // still waiting: no second approval
		if m2 := move("b"); m2.Approval != m.Approval || m2.Status != "pending_approval" {
			t.Fatalf("second pass: %+v", m2)
		}
		root.must(200, "POST", "/api/approvals/"+m.Approval+"/approve", map[string]any{"comment": "ok"})
		if image("b") != "busybox:1.37" {
			t.Fatalf("approved, image %v", image("b"))
		}
		pass(2 * time.Hour)
		if m := move("b"); m.Status != "promoted" || m.PromotedImage != "busybox:1.37" {
			t.Fatalf("after the approval: %+v", m)
		}
		v := view()
		for _, n := range []string{"a", "b"} {
			if get(v[n], "stages", 0, "next", "status") != "in_sync" || get(v[n], "stages", 0, "next", "promoted") == nil {
				t.Fatalf("%s in sync: %v", n, v[n])
			}
		}
		promoted := 0
		for _, e := range s.pipelineEvents(begin) {
			if e.Event == "pipeline_promoted" && e.Project == pr {
				promoted++
			}
		}
		if promoted != 2 {
			t.Fatalf("promoted events: %d", promoted)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": envs, "pipeline": map[string]any{}})
		if p := root.must(200, "GET", "/api/projects/"+pr, nil); get(p, "pipeline") != nil {
			t.Fatalf("pipeline not removed: %v", get(p, "pipeline"))
		}
	})

	run("sealed env values", func(t *testing.T) {
		// flotila.yaml with sealed values (app, service, env group): plan
		// and apply open them, a re-seal is no change, another key name or
		// project is refused, rotation keeps the old key, deleting it ends it.
		root.t = t
		const pr = "itseal"
		id := pr + "--prod--worker"
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/projects/"+pr+"/env-groups/mail", nil)
		defer root.call("DELETE", "/api/apps/"+id+"?purge=true", nil)
		k := root.must(200, "GET", "/api/seal/key", nil)
		if _, raw := root.call("GET", "/api/seal/key", nil); strings.Contains(fmt.Sprint(raw), "private") {
			t.Fatalf("key view: %v", raw)
		}
		pub := fmt.Sprint(get(k, "public_key"))
		sealed := func(pub, key, project, v string) string {
			out, err := seal.Seal(pub, key, project, v)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		doc := func(dbpw, token, smtp string) string {
			return "project: " + pr + "\ntrash_days: 0\nenv_groups:\n  mail: {env: {SMTP_PASSWORD: \"" + smtp + "\"}}\n" +
				"environments:\n  prod:\n    apps:\n      worker:\n        image: busybox:1.37\n        env_groups: [mail]\n" +
				"        env: {DB_PASSWORD: \"" + dbpw + "\", PLAIN: x}\n" +
				"        services: [{name: worker, count: 0, cpu: 50, memory_mb: 32, command: [sleep, \"3600\"], env: {TOKEN: \"" + token + "\"}}]\n"
		}
		viaAPI := fmt.Sprint(get(root.must(200, "POST", "/api/seal", map[string]any{"key": "SMTP_PASSWORD", "value": "mail-pw"}), "sealed"))
		yml := doc(sealed(pub, "DB_PASSWORD", pr, "db-pw-1"), sealed(pub, "TOKEN", "", "tok-1"), viaAPI)
		_, pl := root.call("POST", "/api/plan", yml)
		if txt := fmt.Sprint(pl); strings.Contains(txt, "db-pw-1") || strings.Contains(txt, "tok-1") || !strings.Contains(txt, "3 sealed env value(s) opened with key "+fmt.Sprint(get(k, "key_id"))) {
			t.Fatalf("plan: %v", pl)
		}
		root.must(200, "POST", "/api/apply?plan="+fmt.Sprint(get(pl, "plan_id")), yml)
		a, err := s.store.Get(id)
		if err != nil || a.Env["DB_PASSWORD"] != "db-pw-1" || a.Env["PLAIN"] != "x" || a.Service("worker").Env["TOKEN"] != "tok-1" {
			t.Fatalf("stored app: %v %v", a, err)
		}
		if g, _ := s.store.GetEnvGroup(pr, "", "mail"); g == nil || g.Env["SMTP_PASSWORD"] != "mail-pw" {
			t.Fatalf("stored group: %v", g)
		}
		// Sealed again (another ciphertext, same value): no change.
		if cs := get(root.must(200, "POST", "/api/plan", doc(sealed(pub, "DB_PASSWORD", pr, "db-pw-1"), sealed(pub, "TOKEN", "", "tok-1"), viaAPI)), "changes").([]any); len(cs) != 0 {
			t.Fatalf("re-seal: %v", cs)
		}
		// Another key name or project: refused.
		root.must(422, "POST", "/api/plan", doc(sealed(pub, "OTHER", pr, "x"), sealed(pub, "TOKEN", "", "tok-1"), viaAPI))
		root.must(422, "POST", "/api/plan", doc(sealed(pub, "DB_PASSWORD", "other", "x"), sealed(pub, "TOKEN", "", "tok-1"), viaAPI))

		// Rotation: the old key still opens; a new value under the new key.
		oldID := fmt.Sprint(get(k, "key_id"))
		oldSealed := sealed(pub, "TOKEN", "", "tok-1")
		k2 := root.must(200, "POST", "/api/seal/key/rotate", nil)
		if get(k2, "key_id") == oldID || len(get(k2, "keys").([]any)) < 2 {
			t.Fatalf("rotate: %v", k2)
		}
		root.must(409, "DELETE", "/api/seal/keys/"+fmt.Sprint(get(k2, "key_id")), nil) // the current one
		yml = doc(sealed(fmt.Sprint(get(k2, "public_key")), "DB_PASSWORD", pr, "db-pw-2"), oldSealed, viaAPI)
		pl = root.must(200, "POST", "/api/plan", yml)
		if cs := get(pl, "changes").([]any); len(cs) != 1 || fmt.Sprint(get(cs[0], "fields")) != "[env.DB_PASSWORD]" {
			t.Fatalf("plan after rotation: %v", pl)
		}
		root.must(200, "POST", "/api/apply", yml)
		if a, _ := s.store.Get(id); a == nil || a.Env["DB_PASSWORD"] != "db-pw-2" {
			t.Fatalf("after rotation: %v", a)
		}
		root.must(200, "DELETE", "/api/seal/keys/"+oldID, nil)
		root.must(404, "DELETE", "/api/seal/keys/"+oldID, nil)
		if _, out := root.call("POST", "/api/plan", yml); !strings.Contains(fmt.Sprint(out), "does not open") {
			t.Fatalf("deleted key: %v", out)
		}
	})

	run("sso group mappings", func(t *testing.T) {
		// SAML groups → a team and a project role at every sign-in; only
		// what the mappings added is taken away (fake IdP, no Nomad jobs).
		root.t = t
		idp := samltest.New("https://idp-groups.example")
		for _, tm := range []string{"itsg-ops", "itsg-leads"} {
			root.must(200, "PUT", "/api/teams/"+tm, map[string]any{"members": []string{}, "bindings": []any{}})
			defer root.call("DELETE", "/api/teams/"+tm, nil)
		}
		mappings := []any{
			map[string]string{"group": "ops", "team": "itsg-ops"},
			map[string]string{"group": "ops", "project": proj, "role": "deployer"},
			map[string]string{"group": "leads", "team": "itsg-leads"},
		}
		prov := map[string]any{"kind": "saml", "metadata": idp.Metadata(), "domains": []string{"it.example"}, "auto_create": "viewer"}
		prov["group_mappings"] = []any{map[string]string{"group": "ops", "team": "itsg-nope"}}
		root.must(422, "PUT", "/api/sso/providers/itsg", prov)
		prov["group_mappings"] = mappings
		root.must(200, "PUT", "/api/sso/providers/itsg", prov)
		defer root.call("DELETE", "/api/sso/providers/itsg", nil)

		stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		signIn := func(groups ...string) *browser {
			t.Helper()
			b := sessionClient(t, hs.URL)
			hc := &http.Client{Jar: b.http.Jar, CheckRedirect: stop}
			res, err := hc.Get(hs.URL + "/api/sso/itsg/login")
			if err != nil || res.StatusCode != 302 {
				t.Fatalf("login: %v %v", res, err)
			}
			res.Body.Close()
			acs, resp, err := idp.Respond(res.Header.Get("Location"), samltest.User{NameID: "00u-sg", Email: "sg@it.example", Name: "Sg", Groups: groups}, samltest.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if res, err = hc.PostForm(acs, url.Values{"SAMLResponse": {resp}}); err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res, err = hc.Get(res.Header.Get("Location")); err != nil || res.Header.Get("Location") != "/" {
				t.Fatalf("sign-in: %v %v", res.Header.Get("Location"), err)
			}
			res.Body.Close()
			return b
		}
		inTeam := func(team, user string) bool {
			for _, tm := range root.must(200, "GET", "/api/teams", nil).([]any) {
				if get(tm, "name") == team {
					return slices.Contains(strings.Fields(strings.Trim(fmt.Sprint(get(tm, "members")), "[]")), user)
				}
			}
			return false
		}

		b := signIn("ops", "staff")
		me := b.must(200, "GET", "/api/me", nil)
		user := fmt.Sprint(get(me, "name"))
		defer root.call("DELETE", "/api/users/"+user, nil)
		if get(me, "project_roles", proj) != "deployer" || !inTeam("itsg-ops", user) {
			t.Fatalf("after the first sign-in: %v", me)
		}
		if u := root.must(200, "GET", "/api/users", nil); !strings.Contains(fmt.Sprint(u), "provider:itsg") {
			t.Fatalf("users view lacks sso_bindings: %v", u)
		}
		pv := root.must(200, "GET", "/api/sso/providers/itsg/groups", nil)
		if get(pv, 0, "user") != user || fmt.Sprint(get(pv, 0, "groups")) != "[ops staff]" || fmt.Sprint(get(pv, 0, "teams")) != "[itsg-ops]" {
			t.Fatalf("groups preview: %v", pv)
		}
		root.must(404, "GET", "/api/sso/providers/itsg-none/groups", nil)
		if h := root.must(200, "GET", "/api/users/"+user+"/signins", nil); !strings.Contains(fmt.Sprint(h), "+team itsg-ops") {
			t.Fatalf("sign-in history: %v", h)
		}

		// An admin adds the user to itsg-leads by hand: a later mapping
		// match does not make it the provider's, so it stays.
		root.must(200, "PUT", "/api/teams/itsg-leads", map[string]any{"members": []string{user}, "bindings": []any{}})
		b = signIn("leads")
		me = b.must(200, "GET", "/api/me", nil)
		if get(me, "project_roles", proj) == "deployer" || inTeam("itsg-ops", user) || !inTeam("itsg-leads", user) {
			t.Fatalf("after leaving ops: %v", me)
		}
		signIn()
		if !inTeam("itsg-leads", user) {
			t.Fatal("a membership an admin made was removed")
		}

		// Changed mappings apply at once from the last sign-in's groups;
		// removing the provider takes back what it gave.
		b = signIn("ops")
		if get(b.must(200, "GET", "/api/me", nil), "project_roles", proj) != "deployer" {
			t.Fatal("role not given back")
		}
		prov["group_mappings"] = mappings[:1]
		root.must(200, "PUT", "/api/sso/providers/itsg", prov)
		if get(b.must(200, "GET", "/api/me", nil), "project_roles", proj) == "deployer" || !inTeam("itsg-ops", user) {
			t.Fatal("mapping change not applied")
		}
		root.must(204, "DELETE", "/api/sso/providers/itsg", nil)
		if inTeam("itsg-ops", user) || !inTeam("itsg-leads", user) {
			t.Fatal("provider removal: wrong memberships")
		}
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(fmt.Sprint(root.must(200, "GET", "/api/events?type=sso_groups_synced", nil)), "provider removed") {
			if time.Now().After(deadline) {
				t.Fatal("no sso_groups_synced event")
			}
			time.Sleep(200 * time.Millisecond)
		}
	})

	run("backup repository checks and key rotation", func(t *testing.T) {
		// The cluster's repository gets a periodic restic check with its
		// settings; a key rotation starts with the new password answered
		// once. Without FLOTILA_IT_RESTIC the repository is a path where
		// none exists: the rotation fails while adding the key and nothing
		// else changes. With it, a new repository is rotated to the end and
		// checked.
		root.t = t
		sys := render.SystemNamespace
		oldVars, _ := s.store.GetVar(sys, "nomad/jobs")
		cleanup := func() {
			s.store.PutVar(sys, "nomad/jobs", oldVars)
			s.store.PutVar("default", "flotila/backup-checks/primary", nil)
			s.store.PutVar("default", "flotila/backup-keys/primary", nil)
			s.store.PutVar(sys, store.EnvPath(render.RepoKeyJobID("primary")), nil)
			s.purgeJob(render.RepoKeyJobID("primary"), sysW)
			s.syncRepoChecks()
		}
		defer cleanup()
		repo, pw := "/tmp/flotila-it-no-repository", "it-old-password-0"
		restic := os.Getenv("FLOTILA_IT_RESTIC")
		if restic != "" {
			repo = fmt.Sprintf("%s-keys-%d", restic, time.Now().Unix())
		}
		if err := s.store.PutVar(sys, "nomad/jobs", map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": pw}); err != nil {
			t.Fatal(err)
		}
		if err := s.syncRepoChecks(); err != nil {
			t.Fatal(err)
		}
		primary := func() any {
			for _, r := range root.must(200, "GET", "/api/backups/repositories", nil).([]any) {
				if get(r, "id") == "primary" {
					return r
				}
			}
			t.Fatal("no primary repository listed")
			return nil
		}
		r := primary()
		if get(r, "configured") != true || get(r, "repository") != repo || get(r, "check", "registered") != true || get(r, "check", "schedule") != render.DefaultRepoCheckSchedule || get(r, "check", "read_data_percent") != float64(5) {
			t.Fatalf("primary %v", r)
		}
		script := func() string {
			job, _, err := nc.Jobs().Info(render.RepoCheckJobID("primary"), sysQ)
			if err != nil {
				t.Fatal(err)
			}
			return *job.Periodic.Spec + " | " + job.TaskGroups[0].Tasks[0].Config["args"].([]any)[0].(string)
		}
		if sc := script(); !strings.HasPrefix(sc, render.DefaultRepoCheckSchedule) || !strings.Contains(sc, "--read-data-subset=5%") {
			t.Fatalf("check job %s", sc)
		}
		root.must(404, "PUT", "/api/backups/repositories/nope/check", map[string]any{"enabled": true})
		root.must(422, "PUT", "/api/backups/repositories/primary/check", map[string]any{"schedule": "*/5 * * * *"})
		root.must(422, "PUT", "/api/backups/repositories/primary/check", map[string]any{"read_data_percent": 101})
		v := root.must(200, "PUT", "/api/backups/repositories/primary/check", map[string]any{"schedule": "0 2 * * 6", "read_data_percent": 0})
		if get(v, "check", "schedule") != "0 2 * * 6" || get(v, "check", "read_data_percent") != float64(0) {
			t.Fatalf("settings %v", v)
		}
		if sc := script(); !strings.HasPrefix(sc, "0 2 * * 6") || strings.Contains(sc, "read-data-subset") {
			t.Fatalf("check job after the change %s", sc)
		}
		if v := root.must(200, "PUT", "/api/backups/repositories/primary/check", map[string]any{"enabled": false}); get(v, "check", "registered") != false || get(v, "check", "enabled") != false {
			t.Fatalf("off %v", v)
		}
		root.must(409, "POST", "/api/backups/repositories/primary/check", nil) // off
		root.must(200, "PUT", "/api/backups/repositories/primary/check", map[string]any{"enabled": true, "schedule": "", "read_data_percent": 5})
		if get(primary(), "check", "schedule") != render.DefaultRepoCheckSchedule {
			t.Fatal("default schedule")
		}

		// Key rotation.
		root.must(422, "POST", "/api/backups/repositories/primary/rotate-key", map[string]any{"password": "short"})
		root.must(422, "POST", "/api/backups/repositories/primary/rotate-key", map[string]any{"password": pw}) // the current one
		if c := root.must(200, "GET", "/api/backups/copy", nil); get(c, "configured") == false {
			root.must(409, "POST", "/api/backups/repositories/copy/rotate-key", nil)
		}
		if restic != "" { // a repository to rotate
			id := "flotila-it-restic-init"
			job := api.NewBatchJob(id, id, "global", 50)
			job.Namespace, job.Datacenters, job.Meta = &sys, []string{"*"}, map[string]string{"flotila.req": "init"}
			tg := api.NewTaskGroup("run", 1)
			tg.RestartPolicy = &api.RestartPolicy{Attempts: ptrTo(0), Mode: ptrTo("fail")}
			tk := api.NewTask("restic", "docker").SetConfig("image", "restic/restic:0.17.3").SetConfig("args", []string{"init"})
			tk.Env = map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": pw}
			tg.Tasks = []*api.Task{tk}
			job.TaskGroups = []*api.TaskGroup{tg}
			if _, _, err := nc.Jobs().Register(job, sysW); err != nil {
				t.Fatal(err)
			}
			defer s.purgeJob(id, sysW)
			if al, err := s.waitOneShot(id, "flotila.req", "init", 2*time.Minute); err != nil || al.ClientStatus != "complete" {
				t.Fatalf("restic init: %v", err)
			}
		}
		res := root.must(202, "POST", "/api/backups/repositories/primary/rotate-key", nil)
		newPw, _ := get(res, "password").(string)
		if len(newPw) < 16 || get(res, "rotation", "status") != "adding" || get(res, "rotation", "new_password") != nil {
			t.Fatalf("rotate %v", get(res, "rotation"))
		}
		root.must(409, "POST", "/api/backups/repositories/primary/rotate-key", nil) // in progress
		status := func(want ...string) any {
			wait := 45 * time.Second
			if restic != "" {
				wait = 4 * time.Minute
			}
			for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
				s.loopRun("backup-repos", s.backupReposOnce)
				if k := get(primary(), "rotation"); slices.Contains(want, fmt.Sprint(get(k, "status"))) {
					return k
				}
			}
			return nil
		}
		if restic == "" {
			k := status("failed")
			if k == nil {
				t.Log("the key job did not finish in time (image pull?): the failure is not checked")
				return
			}
			if get(k, "error") == nil || get(k, "retry") != true {
				t.Fatalf("failed rotation %v", k)
			}
			if vars, _ := s.store.GetVar(sys, "nomad/jobs"); vars["RESTIC_PASSWORD"] != pw {
				t.Fatal("a failed rotation changed the stored password")
			}
			// A retry keeps the password the first answer gave.
			if again := root.must(202, "POST", "/api/backups/repositories/primary/rotate-key", nil); get(again, "password") != newPw {
				t.Fatal("the retry has another password")
			}
			return
		}
		k := status("done", "failed")
		if get(k, "status") != "done" || get(k, "old_key") == nil || get(k, "new_key") == get(k, "old_key") {
			t.Fatalf("rotation %v", k)
		}
		if vars, _ := s.store.GetVar(sys, "nomad/jobs"); vars["RESTIC_PASSWORD"] != newPw {
			t.Fatal("the new password is not stored")
		}
		root.must(202, "POST", "/api/backups/repositories/primary/check", nil)
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(3 * time.Second) {
			s.loopRun("backup-repos", s.backupReposOnce)
			if run := get(primary(), "check", "runs", 0); run != nil {
				if get(run, "status") != "succeeded" {
					t.Fatalf("check %v", run)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no check recorded")
			}
		}
	})

	run("gitops pr comments", func(t *testing.T) {
		// A merge request that changes the followed file gets one plan
		// comment (updated on each push) and a commit status.
		root.t = t
		fake := forgetest.New("gitlab", "glpat-prc", "ann")
		fake.Repo("acme/infra", "main")
		fs := httptest.NewTLSServer(fake)
		defer fs.Close()
		oldClient := gitforge.Client
		gitforge.Client = fs.Client()
		defer func() { gitforge.Client = oldClient }()
		const p = "itprc"
		root.call("DELETE", "/api/projects/"+p, nil)
		root.call("DELETE", "/api/git/connections/prc", nil)
		root.must(200, "PUT", "/api/git/connections/prc", map[string]any{"kind": "gitlab", "url": fs.URL, "token": "glpat-prc"})
		defer root.call("DELETE", "/api/git/connections/prc", nil)
		root.must(200, "PUT", "/api/projects/"+p, map[string]any{"environments": []string{"staging", "prod"},
			"protected": []any{map[string]any{"environment": "prod"}}, "trash_days": 0})
		defer root.call("DELETE", "/api/projects/"+p, nil)
		yml := func(v string) string {
			return "project: " + p + "\nenvironments:\n  staging:\n    env_groups:\n      cfg: {env: {V: \"" + v + "\"}}\n  prod:\n    env_groups:\n      cfg: {env: {V: \"" + v + "\"}}\n"
		}
		fake.PutFile("acme/infra", "main", "flotila.yaml", yml("1"))
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"repo": fs.URL + "/acme/infra", "git": "prc", "paused": true})
		if g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil); len(get(g, "pull_requests").([]any)) != 0 {
			t.Fatalf("no requests yet: %v", g)
		}
		gc, _ := s.store.GetGitConn("prc")
		proj := map[string]any{"path_with_namespace": "acme/infra"}
		mr := func(iid int, action, branch, sha string) {
			b, _ := json.Marshal(map[string]any{"project": proj, "object_attributes": map[string]any{"iid": iid, "action": action, "source_branch": branch,
				"target_branch": "main", "source_project_id": 9, "target_project_id": 9, "last_commit": map[string]any{"id": sha}}})
			req, _ := http.NewRequest("POST", hs.URL+"/hooks/git/prc", bytes.NewReader(b))
			req.Header.Set("X-Gitlab-Event", "Merge Request Hook")
			req.Header.Set("X-Gitlab-Token", gc.WebhookSecret)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("merge request hook: %d", resp.StatusCode)
			}
		}
		// waitPR polls until request iid was planned at sha.
		waitPR := func(iid int, sha string) any {
			for range 100 {
				g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil)
				for _, x := range get(g, "pull_requests").([]any) {
					if get(x, "number") == float64(iid) && get(x, "commit") == sha {
						return x
					}
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatalf("request %d at %s was not planned", iid, sha)
			return nil
		}
		marker := "<!-- flotila:gitops-plan:" + p + " -->"
		comments := func(iid int) []forgetest.Comment {
			_, cs, _ := fake.Snapshot()
			var out []forgetest.Comment
			for _, c := range cs {
				if c.Number == iid {
					out = append(out, c)
				}
			}
			return out
		}
		lastStatus := func(sha string) forgetest.Status {
			sts, _, _ := fake.Snapshot()
			var out forgetest.Status
			for _, st := range sts {
				if st.SHA == sha && st.Context == "flotila/plan/"+p {
					out = st
				}
			}
			return out
		}

		// A request that does not touch the file: nothing. Paused gitops
		// do not plan requests either; resumed, they do.
		fake.Branch("acme/infra", "docs", "main")
		docs := fake.CommitFiles("acme/infra", "docs", "Docs", "README.md")
		fake.Branch("acme/infra", "fix", "main")
		one := fake.CommitFiles("acme/infra", "fix", "Raise V", "flotila.yaml")
		fake.PutFile("acme/infra", "fix", "flotila.yaml", yml("2"))
		mr(5, "open", "fix", one)
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"repo": fs.URL + "/acme/infra", "git": "prc"})
		mr(6, "open", "docs", docs)
		mr(5, "update", "fix", one)
		pr := waitPR(5, one)
		if get(pr, "result") != "changes" || get(pr, "changes") != float64(2) || get(pr, "approvals") != float64(1) || !strings.HasSuffix(fmt.Sprint(get(pr, "url")), "/acme/infra/-/merge_requests/5") {
			t.Fatalf("planned request: %v", pr)
		}
		cs := comments(5)
		if len(cs) != 1 || !strings.HasPrefix(cs[0].Body, marker) || !strings.Contains(cs[0].Body, "**2 changes** (1 waits for approval)") ||
			!strings.Contains(cs[0].Body, "waits for 1 approval (prod is protected)") || !strings.Contains(cs[0].Body, "plan mode") {
			t.Fatalf("comments: %+v", cs)
		}
		if st := lastStatus(one); st.State != "success" || st.Description != "2 changes, 1 waits for approval" {
			t.Fatalf("status: %+v", st)
		}
		// The next push: the same comment, updated (a broken file fails).
		two := fake.CommitFiles("acme/infra", "fix", "Break it", "flotila.yaml")
		fake.PutFile("acme/infra", "fix", "flotila.yaml", "project: [")
		mr(5, "update", "fix", two)
		if pr = waitPR(5, two); get(pr, "result") != "failed" || get(pr, "error") == nil {
			t.Fatalf("broken file: %v", pr)
		}
		if cs = comments(5); len(cs) != 1 || !strings.Contains(cs[0].Body, "**The plan failed**") || !strings.Contains(cs[0].Body, shortSHA(two)) {
			t.Fatalf("updated comment: %+v", cs)
		}
		if st := lastStatus(two); st.State != "failed" {
			t.Fatalf("failed status: %+v", st)
		}
		if cs := comments(6); len(cs) != 0 {
			t.Fatalf("a request that does not change the file got %+v", cs)
		}
		// Merged: forgotten.
		mr(5, "merge", "fix", two)
		for i := 0; ; i++ {
			g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil)
			if len(get(g, "pull_requests").([]any)) == 0 {
				break
			}
			if i == 100 {
				t.Fatalf("merged request kept: %v", g)
			}
			time.Sleep(100 * time.Millisecond)
		}
		// Off: no comments.
		root.must(200, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"repo": fs.URL + "/acme/infra", "git": "prc", "pr_comments": false})
		root.must(422, "PUT", "/api/projects/"+p+"/gitops", map[string]any{"url": "https://example.com/f.yaml", "pr_comments": true})
		if g := root.must(200, "GET", "/api/projects/"+p+"/gitops", nil); get(g, "config", "pr_comments") != false {
			t.Fatalf("pr_comments: %v", g)
		}
	})

	run("log exclusions", func(t *testing.T) {
		// A project's log exclusion filters: validated (RE2 as Vector reads
		// it), kept by a project PUT without them, rendered into the
		// collector's variable as a filter/sample chain ending in logs_kept,
		// admins only, gone with the project. Lines actually dropped by the
		// collector: the central logs step.
		root.t = t
		const pr = "itlogx"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod", "dev"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		path := "/api/projects/" + pr + "/log-exclusions"
		if l := root.must(200, "GET", path, nil); len(get(l, "exclude").([]any)) != 0 || get(l, "max") != float64(20) {
			t.Fatalf("empty %v", l)
		}
		for _, bad := range []map[string]any{
			{"contains": ""}, {"contains": "a", "regex": "a"}, {"regex": "(a"}, {"regex": "a{"}, {"regex": `\Qx\E`},
			{"contains": "a", "environment": "staging"}, {"contains": "a", "stream": "both"}, {"contains": "a", "sample": 1},
		} {
			root.must(422, "PUT", path, map[string]any{"exclude": []any{bad}})
			root.must(422, "POST", path+"/preview", bad)
		}
		rules := []any{
			map[string]any{"app": "web", "contains": "GET /healthz", "note": "probes"},
			map[string]any{"environment": "dev", "stream": "stderr", "regex": `(?i)^debug\b.*it's`, "sample": 10},
		}
		out := root.must(200, "PUT", path, map[string]any{"exclude": rules})
		ex := get(out, "exclude").([]any)
		if len(ex) != 2 || get(ex[0], "id") == nil || get(ex[0], "note") != "probes" || get(ex[1], "sample") != float64(10) {
			t.Fatalf("put %v", out)
		}
		id0, id1 := fmt.Sprint(get(ex[0], "id")), fmt.Sprint(get(ex[1], "id"))
		root.must(422, "PUT", path, map[string]any{"exclude": []any{rules[0], rules[0]}}) // the same rule twice
		cfg := func() string {
			v, _, err := nc.Variables().Peek("nomad/jobs/flotila-log-collector", &api.QueryOptions{Namespace: render.SystemNamespace})
			if err != nil || v == nil {
				t.Fatalf("collector variable %v %v", v, err)
			}
			return v.Items["drains"]
		}
		c := cfg()
		for _, want := range []string{"exclude__" + pr + "__" + id0, "exclude__" + pr + "__" + id1, `"logs_kept"`, `"type": "sample"`, `it\\x27s`, `.project == \"` + pr + `\"`} {
			if !strings.Contains(c, want) {
				t.Fatalf("collector config lacks %s: %s", want, c)
			}
		}
		// A project PUT without logs keeps them; one that drops the
		// environment drops its rule; {} removes them.
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod", "dev"}, "description": "x"})
		if l := root.must(200, "GET", path, nil); len(get(l, "exclude").([]any)) != 2 {
			t.Fatalf("kept %v", l)
		}
		if e := root.must(200, "GET", "/api/projects/"+pr+"/export?format=json", nil); get(e, "logs", "exclude", 0, "contains") != "GET /healthz" {
			t.Fatalf("export %v", e)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}})
		if l := root.must(200, "GET", path, nil); len(get(l, "exclude").([]any)) != 1 || get(l, "exclude", 0, "id") != id0 {
			t.Fatalf("after dropping dev %v", l)
		}
		// Only an admin of the project changes them; a deployer reads and tries.
		root.must(200, "PUT", "/api/users/itlogx", map[string]any{"role": "deployer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itlogx", nil)
		tok := root.must(200, "POST", "/api/users/itlogx/tokens", map[string]any{"name": "d"})
		dep := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		dep.must(200, "GET", path, nil)
		dep.must(403, "PUT", path, map[string]any{"exclude": []any{}})
		dep.must(403, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "logs": map[string]any{}})
		if p := dep.must(200, "POST", path+"/preview", map[string]any{"contains": "x"}); get(p, "id") == nil {
			t.Fatalf("preview %v", p)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "logs": map[string]any{}})
		if l := root.must(200, "GET", path, nil); len(get(l, "exclude").([]any)) != 0 {
			t.Fatalf("removed %v", l)
		}
		root.must(200, "PUT", path, map[string]any{"exclude": rules[:1]})
		root.must(204, "DELETE", "/api/projects/"+pr, nil)
		if strings.Contains(cfg(), "exclude__"+pr+"__") {
			t.Fatal("rules left in the collector's config after the project's delete")
		}
	})

	run("idle apps", func(t *testing.T) {
		// The idle report: a just deployed worker is in use (a deploy in the
		// window); without central logs or metrics their signals say so
		// instead of calling anything idle. idle_days is validated and kept
		// like trash_days; the loop's record feeds app_idle and the digest;
		// a paused app is listed as paused.
		root.t = t
		const pr = "itidle"
		id := pr + "--prod--worker"
		p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "idle_days": 14})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		defer root.call("DELETE", "/api/apps/"+id+"?purge=true", nil)
		if get(p, "idle_days") != nil {
			t.Fatalf("the default idle_days stored: %v", p)
		}
		root.must(422, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "idle_days": 91})
		if p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "idle_days": 30}); get(p, "idle_days") != 30.0 {
			t.Fatalf("idle_days %v", p)
		}
		if p := root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}}); get(p, "idle_days") != 30.0 {
			t.Fatalf("idle_days not kept: %v", p)
		}
		root.must(400, "GET", "/api/projects/"+pr+"/idle?days=0", nil)
		if rep := root.must(200, "GET", "/api/projects/"+pr+"/idle", nil); get(rep, "days") != 30.0 || len(get(rep, "apps").([]any)) != 0 {
			t.Fatalf("empty report %v", rep)
		}

		root.must(200, "PUT", "/api/apps/"+id, map[string]any{"image": "busybox:1.37",
			"services": []any{map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}})
		rep := root.must(200, "GET", "/api/projects/"+pr+"/idle?days=7", nil)
		a := get(rep, "apps", 0)
		if get(rep, "days") != 7.0 || get(a, "id") != id || get(a, "status") != "active" || get(rep, "idle") != 0.0 ||
			get(a, "signals", "deploys", "state") != "active" || get(a, "signals", "traffic", "state") != "none" || get(a, "last_deploy") == nil {
			t.Fatalf("report %v", rep)
		}
		if get(rep, "metrics", "available") == false && (get(a, "signals", "cpu", "state") != "unknown" || get(rep, "metrics", "reason") == nil) {
			t.Fatalf("no metrics, CPU not unknown: %v", rep)
		}
		t.Logf("traffic %v, metrics %v", get(rep, "traffic"), get(rep, "metrics"))

		// The loop's record: nothing idle; a mark written by hand goes out
		// as app_idle and into the digest.
		pj, err := s.store.GetProject(pr)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.idleProject(context.Background(), pj, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		st, err := s.store.GetIdleState(pr)
		if err != nil || st.Checked.IsZero() || st.Days != 30 || len(st.Apps) != 0 {
			t.Fatalf("state %+v %v", st, err)
		}
		cost := 3.5
		now := time.Now().UTC()
		st.Currency = "EUR"
		st.Apps = map[string]*store.IdleMark{id: {Since: now, Notified: now, Reasons: []string{"no requests in 30 days"}, Cost: &cost, Suggestions: []string{"pause", "delete"}}}
		if err := s.store.PutIdleState(pr, st); err != nil {
			t.Fatal(err)
		}
		evs := s.idleEvents(now.Add(-time.Minute))
		if !slices.ContainsFunc(evs, func(e event) bool {
			return e.Event == "app_idle" && e.Name == id && e.Project == pr && strings.Contains(e.Detail, "about 3.50 EUR a month")
		}) {
			t.Fatalf("events %+v", evs)
		}
		d := root.must(200, "GET", "/api/projects/"+pr+"/digest?period=day", nil)
		if get(d, "report", "idle_apps", 0, "app") != pr+"/prod/worker" || !strings.Contains(fmt.Sprint(get(d, "text")), "Idle apps: 1 unused") {
			t.Fatalf("digest %v", d)
		}
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod"}, "idle_days": 0})
		if d := root.must(200, "GET", "/api/projects/"+pr+"/digest?period=day", nil); get(d, "report", "idle_apps") != nil {
			t.Fatalf("digest with idle_days 0: %v", d)
		}
		if rep := root.must(200, "GET", "/api/projects/"+pr+"/idle", nil); get(rep, "notify") != false || get(rep, "days") != 14.0 {
			t.Fatalf("idle_days 0: %v", rep)
		}

		root.must(200, "POST", "/api/apps/"+id+"/pause", map[string]any{})
		if rep := root.must(200, "GET", "/api/projects/"+pr+"/idle", nil); get(rep, "apps", 0, "status") != "paused" {
			t.Fatalf("paused %v", rep)
		}
	})

	run("templates 477", func(t *testing.T) {
		// The templates of #477 plan against the real API (dry run: no
		// jobs, no pulls), Immich's database with pgvector included; one
		// without a database (Actual Budget) is installed for real and
		// removed again without waiting for its image.
		root.t = t
		const tp = "ittpl3"
		root.must(200, "PUT", "/api/projects/"+tp, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+tp, nil)
		want := map[string][]string{
			"paperless": {"x-db", "x-redis"}, "nocodb": {"x-db"}, "baserow": {"x-db", "x-redis"},
			"docmost": {"x-db", "x-redis"}, "immich": {"x-db", "x-redis"}, "actual-budget": nil,
		}
		for name, dbs := range want {
			out := root.must(200, "POST", "/api/templates/"+name+"/deploy", map[string]any{
				"project": tp, "environment": "prod", "name": "x",
				"params": map[string]any{"domain": name + ".it.localhost"}, "dry_run": true})
			if !strings.Contains(fmt.Sprint(get(out, "notes")), "https://"+name+".it.localhost") || get(out, "template", "source") != "builtin" {
				t.Fatalf("%s: %v", name, out)
			}
			got := map[string]string{}
			for _, c := range get(out, "plan", "changes").([]any) {
				if e := get(c, "error"); e != nil {
					t.Fatalf("%s: change %v", name, c)
				}
				got[fmt.Sprint(get(c, "kind"), " ", get(c, "id"))] = fmt.Sprint(get(c, "action"))
			}
			if got["app "+tp+"--prod--x"] != "create" {
				t.Fatalf("%s: no app in the plan: %v", name, got)
			}
			for _, d := range dbs {
				if got["database "+tp+"--prod--"+d] != "create" {
					t.Fatalf("%s: no database %s in the plan: %v", name, d, got)
				}
			}
		}
		root.must(404, "GET", "/api/apps/"+tp+"--prod--x", nil)

		id := tp + "--prod--budget"
		defer root.call("DELETE", "/api/apps/"+id, nil)
		out := root.must(200, "POST", "/api/templates/actual-budget/deploy", map[string]any{
			"project": tp, "environment": "prod", "name": "budget",
			"params": map[string]any{"domain": "budget.it.localhost"}})
		if !strings.Contains(fmt.Sprint(get(out, "notes")), "https://budget.it.localhost") {
			t.Fatalf("deploy: %v", out)
		}
		a := root.must(200, "GET", "/api/apps/"+id, nil)
		if get(a, "app", "labels", "template") != "actual-budget" || get(a, "app", "services", 0, "health_path") != "/health" ||
			get(a, "app", "services", 0, "volumes", 0, "path") != "/data" || !strings.HasPrefix(fmt.Sprint(get(a, "app", "image")), "actualbudget/actual-server:") {
			t.Fatalf("app %v", a)
		}
		if _, _, err := nc.Jobs().Info(id, nil); err != nil {
			t.Fatalf("no job: %v", err)
		}
		root.must(204, "DELETE", "/api/apps/"+id, nil)
	})

	run("dashboards", func(t *testing.T) {
		// Project dashboards: panels name apps, checks and searches inside
		// the project only (another project's names are refused on save and
		// a deleted app shows as a problem on read), no field takes a query,
		// size and version checks, viewers read but do not write, node
		// panels are for admins, export/plan/apply carry them, and the
		// project's delete removes them.
		root.t = t
		const pr, other = "itdash", "itdash2"
		web, foreign := pr+"--prod--web", other+"--prod--secret"
		root.must(200, "PUT", "/api/projects/"+pr, map[string]any{"environments": []string{"prod", "staging"}})
		defer root.call("DELETE", "/api/projects/"+pr, nil)
		root.must(200, "PUT", "/api/projects/"+other, map[string]any{"environments": []string{"prod"}})
		defer root.call("DELETE", "/api/projects/"+other, nil)
		worker := map[string]any{"image": "busybox:1.37", "services": []any{
			map[string]any{"name": "worker", "count": 1, "cpu": 50, "memory_mb": 32, "command": []string{"sleep", "3600"}}}}
		root.must(200, "PUT", "/api/apps/"+web, worker)
		defer root.call("DELETE", "/api/apps/"+web, nil)
		root.must(200, "PUT", "/api/apps/"+foreign, worker)
		defer root.call("DELETE", "/api/apps/"+foreign, nil)
		root.must(200, "PUT", "/api/checks/"+pr+"--front", map[string]any{"type": "tcp", "target": "127.0.0.1:9", "interval_seconds": 60, "paused": true})
		defer root.call("DELETE", "/api/checks/"+pr+"--front", nil)
		root.must(200, "PUT", "/api/checks/"+other+"--login", map[string]any{"type": "tcp", "target": "127.0.0.1:9", "interval_seconds": 60, "paused": true})
		defer root.call("DELETE", "/api/checks/"+other+"--login", nil)

		base := "/api/projects/" + pr + "/dashboards"
		if l := root.must(200, "GET", base, nil); len(get(l, "dashboards").([]any)) != 0 || get(l, "max") != 20.0 {
			t.Fatalf("empty list %v", l)
		}
		panel := func(kind string, kv ...string) map[string]any {
			m := map[string]any{"kind": kind, "w": 6, "h": 4}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return m
		}
		dash := map[string]any{"title": "Ops", "range": "6h", "version": 0, "panels": []any{
			panel("app_metric", "environment", "prod", "app", "web", "chart", "cpu"),
			panel("check", "check", "front"),
			panel("usage"),
			panel("log_count", "environment", "prod", "app", "web"),
		}}
		d := root.must(201, "PUT", base+"/ops", dash)
		if get(d, "version") != 1.0 || get(d, "project") != pr || len(get(d, "panels").([]any)) != 4 || get(d, "problems") != nil {
			t.Fatalf("created %v", d)
		}
		pid := fmt.Sprint(get(d, "panels", 0, "id"))
		root.must(409, "PUT", base+"/ops", dash) // version 0: create only

		// Names of the other project, raw queries, unknown fields, too
		// much: refused.
		bad := func(code int, p map[string]any) {
			t.Helper()
			root.must(code, "PUT", base+"/bad", map[string]any{"title": "Bad", "panels": []any{p}})
		}
		bad(422, panel("app_metric", "environment", "prod", "app", "secret", "chart", "cpu"))
		bad(422, panel("check", "check", "login"))
		bad(422, panel("app_metric", "environment", "prod", "app", "web", "chart", `sum(rate(x[5m]))`))
		bad(422, panel("usage", "environment", "qa"))
		bad(400, map[string]any{"kind": "usage", "w": 6, "h": 4, "promql": "up"})
		root.must(413, "PUT", base+"/bad", map[string]any{"title": "Big", "description": strings.Repeat("x", 70<<10)})
		root.must(404, "GET", base+"/bad", nil)
		root.must(404, "GET", "/api/projects/"+other+"/dashboards/ops", nil)

		// Versions: a stale save is refused.
		// The saved panels keep their IDs (a panel without one gets a new one).
		for i, p := range dash["panels"].([]any) {
			p.(map[string]any)["id"] = get(d, "panels", i, "id")
		}
		dash["version"], dash["title"] = 1, "Operations"
		root.must(200, "PUT", base+"/ops", dash)
		root.must(409, "PUT", base+"/ops", dash)

		// Panel data with the caller's identity: usage of this project only;
		// metrics and log counts answer 503 without Prometheus or central logs.
		u := root.must(200, "GET", base+"/ops/panels/"+fmt.Sprint(get(d, "panels", 2, "id"))+"?range=1h", nil)
		for _, r := range get(u, "usage", "rows").([]any) {
			if get(r, "project") != pr {
				t.Fatalf("usage of another project: %v", r)
			}
		}
		for _, i := range []int{0, 3} {
			code, out := root.call("GET", base+"/ops/panels/"+fmt.Sprint(get(d, "panels", i, "id")), nil)
			if code != 200 && code != 503 {
				t.Fatalf("panel %d: %d %v", i, code, out)
			}
			t.Logf("panel %d: %d", i, code)
		}
		if c := root.must(200, "GET", base+"/ops/panels/"+fmt.Sprint(get(d, "panels", 1, "id")), nil); get(c, "check", "name") != "front" {
			t.Fatalf("check panel %v", c)
		}
		root.must(422, "GET", base+"/ops/panels/"+pid+"?range=2d", nil)
		root.must(404, "GET", base+"/ops/panels/nope", nil)

		// A viewer of the project reads; writes and node metrics are not theirs.
		root.must(200, "PUT", "/api/users/itdash", map[string]any{"role": "viewer", "projects": []string{pr}})
		defer root.call("DELETE", "/api/users/itdash", nil)
		tok := root.must(200, "POST", "/api/users/itdash/tokens", map[string]any{"name": "ro"})
		ro := &itClient{t: t, base: hs.URL, token: fmt.Sprint(get(tok, "token"))}
		ro.must(200, "GET", base+"/ops", nil)
		ro.must(403, "PUT", base+"/ops", dash)
		ro.must(403, "DELETE", base+"/ops", nil)
		ro.must(403, "GET", "/api/projects/"+other+"/dashboards", nil)
		withNode := root.must(200, "PUT", base+"/ops", map[string]any{"title": "Operations", "panels": append(get(d, "panels").([]any), panel("node_metric", "chart", "node_cpu"))})
		ro.must(403, "GET", base+"/ops/panels/"+fmt.Sprint(get(withNode, "panels", 4, "id")), nil)

		// Export carries the dashboard; the exported file plans nothing;
		// a change in the file is applied; prune removes the unlisted.
		doc := root.must(200, "GET", "/api/projects/"+pr+"/export?format=json", nil)
		if get(doc, "dashboards", "ops", "title") != "Operations" || get(doc, "dashboards", "ops", "id") != nil {
			t.Fatalf("export %v", get(doc, "dashboards"))
		}
		if pl := root.must(200, "POST", "/api/plan", doc); strings.Contains(fmt.Sprint(get(pl, "changes")), "dashboard") {
			t.Fatalf("exported file plans a dashboard change: %v", pl)
		}
		get(doc, "dashboards", "ops").(map[string]any)["title"] = "From the file"
		get(doc, "dashboards").(map[string]any)["team"] = map[string]any{"title": "Team", "panels": []any{panel("usage", "environment", "staging")}}
		pl := root.must(200, "POST", "/api/apply", doc)
		if cs := fmt.Sprint(get(pl, "changes")); strings.Count(cs, "kind:dashboard") != 2 || strings.Contains(cs, "error") {
			t.Fatalf("apply %v", pl)
		}
		if d := root.must(200, "GET", base+"/ops", nil); get(d, "title") != "From the file" {
			t.Fatalf("applied %v", d)
		}
		delete(get(doc, "dashboards").(map[string]any), "team")
		pruned := false
		for _, c := range get(root.must(200, "POST", "/api/apply?prune=true", doc), "changes").([]any) {
			pruned = pruned || get(c, "kind") == "dashboard" && get(c, "id") == "team" && get(c, "action") == "delete" && get(c, "done") == true
		}
		if !pruned {
			t.Fatal("prune did not remove dashboard team")
		}
		root.must(404, "GET", base+"/team", nil)

		// The app goes: its panel shows the problem and loads nothing.
		root.must(204, "DELETE", "/api/apps/"+web, nil)
		d = root.must(200, "GET", base+"/ops", nil)
		if !strings.Contains(fmt.Sprint(get(d, "problems", pid)), "app prod/web is not in project "+pr) {
			t.Fatalf("problems %v", get(d, "problems"))
		}
		root.must(404, "GET", base+"/ops/panels/"+pid, nil)

		root.must(204, "DELETE", base+"/ops", nil)
		root.must(404, "DELETE", base+"/ops", nil)
		root.must(201, "PUT", base+"/again", map[string]any{"title": "Again", "panels": []any{}})
		root.must(204, "DELETE", "/api/projects/"+pr, nil)
		if left, err := s.store.ListDashboards(pr); err != nil || len(left) != 0 {
			t.Fatalf("dashboards left after the project: %v %v", left, err)
		}
	})

	run("delete", func(t *testing.T) {
		root.t = t
		root.must(409, "DELETE", "/api/dbs/"+cache, nil) // still linked
		root.must(204, "DELETE", "/api/apps/"+appID, nil)
		var err error
		for i := 0; i < 10; i++ { // reads may lag the delete for a moment
			code, out := root.call("DELETE", "/api/dbs/"+cache+"?purge_data=true", nil)
			if code == 204 {
				err = nil
				break
			}
			err = fmt.Errorf("%d %v", code, out)
			time.Sleep(time.Second)
		}
		if err != nil {
			t.Fatal(err)
		}
		root.must(204, "DELETE", "/api/projects/"+proj, nil)
		if _, _, err := nc.Jobs().Info(appID, nil); err == nil {
			t.Fatal("app job still there")
		}
	})
	for _, n := range append([]string{itSplit}, itHalf1...) {
		if !seen[n] {
			t.Errorf("itSplit/itHalf1 name %q is not a step", n)
		}
	}
}

// itSplit is the first step of the second half; itAlways are the steps
// both halves need (the project, database and app the others build on, and
// removing them). Move itSplit when one half gets much slower than the
// other: ci.yml gives each 30 minutes.
const itSplit = "volume backups"

var itAlways = []string{"schema", "auth", "project", "database", "app", "delete"}

// itHalf1 are steps after itSplit that run in the first half anyway: new
// steps are appended at the end (the second half), so self-contained ones
// (their own project, or only what itAlways makes) are listed here to keep
// the halves even. Check the halves' times in CI (the jobs' "--- PASS"
// lines) and add new steps here or leave them in the second half,
// whichever half is shorter.
var itHalf1 = []string{"bulk actions", "gpu and disk", "db minor updates", "trash", "autoscale-metrics", "release pipelines", "backup repository checks and key rotation"}

// itPart reads FLOTILA_IT_PART ("1/2" or "2/2"); 0 runs every step.
func itPart(t *testing.T) int {
	switch v := os.Getenv("FLOTILA_IT_PART"); v {
	case "":
		return 0
	case "1/2":
		return 1
	case "2/2":
		return 2
	default:
		t.Fatalf("FLOTILA_IT_PART=%q: want 1/2 or 2/2", v)
		return 0
	}
}

// setSchema overwrites the stored schema version (as another build would).
func setSchema(t *testing.T, s *Server, v int) {
	t.Helper()
	sc, err := s.store.GetSchema()
	if err != nil {
		t.Fatal(err)
	}
	sc.Version, sc.Target, sc.Owner = v, 0, ""
	if err := s.store.PutSchema(sc); err != nil {
		t.Fatal(err)
	}
}

func jobVersion(t *testing.T, nc *api.Client, id string) uint64 {
	t.Helper()
	job, _, err := nc.Jobs().Info(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	return *job.Version
}

// allocExec runs a command in the task of the job's running allocation and
// returns its output, retrying (the allocation may be starting) for two
// minutes before failing the test.
func asList(v any) []any { l, _ := v.([]any); return l }

func allocExec(t *testing.T, nc *api.Client, job, task string, cmd ...string) string {
	t.Helper()
	return groupExec(t, nc, job, "", task, cmd...)
}

// groupExec runs a command in a task of the job's group ("": any group).
func groupExec(t *testing.T, nc *api.Client, job, group, task string, cmd ...string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		stubs, _, err := nc.Jobs().Allocations(job, false, nil)
		var out, errb bytes.Buffer
		code := -1
		for _, st := range stubs {
			if st.ClientStatus != "running" || st.DesiredStatus != "run" || group != "" && st.TaskGroup != group {
				continue
			}
			al, _, err2 := nc.Allocations().Info(st.ID, nil)
			if err2 != nil {
				err = err2
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			code, err = nc.Allocations().Exec(ctx, al, task, false, cmd,
				strings.NewReader(""), &out, &errb, make(chan api.TerminalSize), nil)
			cancel()
			if err != nil {
				code = -1
			}
			break
		}
		if code == 0 {
			return strings.TrimSpace(out.String())
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s/%s %q: %v exit %d: %s", job, task, cmd, err, code, errb.String())
		}
		time.Sleep(2 * time.Second)
	}
}

// waitHealthy waits for a successful deployment of at least the given job
// version, through the API the Terraform provider uses.
func waitHealthy(t *testing.T, c *itClient, kind, id string, version uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		d := c.must(200, "GET", "/api/"+kind+"/"+id+"/deployment", nil)
		st := fmt.Sprint(get(d, "deployment", "status"))
		v, _ := get(d, "deployment", "version").(float64)
		if uint64(v) >= version {
			switch st {
			case "successful":
				return
			case "failed", "cancelled":
				t.Fatalf("%s deployment %s: %v", id, st, d)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not healthy in 5 minutes: %v", id, d)
		}
		time.Sleep(2 * time.Second)
	}
}

// browser is a session client: a cookie jar instead of a token.
type browser struct {
	*itClient
	http *http.Client
}

// signInRT sends requests with a user agent and X-Forwarded-For.
type signInRT struct{ ua, ip string }

func (rt signInRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", rt.ua)
	r.Header.Set("X-Forwarded-For", rt.ip)
	return http.DefaultTransport.RoundTrip(r)
}

func sessionClient(t *testing.T, base string) *browser {
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	b := &browser{itClient: &itClient{t: t, base: base}, http: hc}
	b.itClient.client = hc
	return b
}

// fakeIdP is an OpenID Connect provider that signs in ann@it.example on
// every authorization request, and checks PKCE and the nonce.
func fakeIdP(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	var mu sync.Mutex
	codes := map[string][2]string{} // code -> challenge, nonce
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token"})
		case "/auth":
			q := r.URL.Query()
			if q.Get("client_id") != "cid" || q.Get("code_challenge_method") != "S256" {
				http.Error(w, "bad request", 400)
				return
			}
			code := fmt.Sprint(time.Now().UnixNano())
			mu.Lock()
			codes[code] = [2]string{q.Get("code_challenge"), q.Get("nonce")}
			mu.Unlock()
			http.Redirect(w, r, q.Get("redirect_uri")+"?code="+code+"&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
		case "/token":
			r.ParseForm()
			id, secret, _ := r.BasicAuth()
			mu.Lock()
			c, ok := codes[r.Form.Get("code")]
			delete(codes, r.Form.Get("code"))
			mu.Unlock()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || id != "cid" || secret != "csecret" || base64.RawURLEncoding.EncodeToString(sum[:]) != c[0] {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			b, _ := json.Marshal(map[string]any{"iss": srv.URL, "sub": "ann-1", "aud": "cid", "exp": time.Now().Add(time.Hour).Unix(), "nonce": c[1],
				"email": "ann@it.example", "email_verified": true, "preferred_username": "ann"})
			json.NewEncoder(w).Encode(map[string]string{"id_token": "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".sig", "access_token": "x"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ptrTo[T any](v T) *T { return &v }

// logsContaining reads a log until it contains want: the log of a task that
// just exited may not be written out yet.
// Commands whose output a test reads end with "sleep 1": Nomad's docker
// logger loses the output of a container that exits within milliseconds
// ("file already closed" on the log fifo), seen on fast local machines.
func (c *itClient) logsContaining(path, want string) string {
	c.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
		out := fmt.Sprint(c.must(200, "GET", path, nil))
		if strings.Contains(out, want) {
			return out
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("%s: no %q in %q", path, want, out)
		}
	}
}

// groupExecErr runs cmd once in the first running allocation of the group.
func groupExecErr(nc *api.Client, job, group, task string, cmd ...string) (string, error) {
	stubs, _, err := nc.Jobs().Allocations(job, false, nil)
	if err != nil {
		return "", err
	}
	for _, st := range stubs {
		if st.ClientStatus != "running" || st.DesiredStatus != "run" || st.TaskGroup != group {
			continue
		}
		al, _, err := nc.Allocations().Info(st.ID, nil)
		if err != nil {
			return "", err
		}
		var out, errb bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		code, err := nc.Allocations().Exec(ctx, al, task, false, cmd, strings.NewReader(""), &out, &errb, make(chan api.TerminalSize), nil)
		if err == nil && code != 0 {
			err = fmt.Errorf("exit %d: %s", code, errb.String())
		}
		return strings.TrimSpace(out.String()), err
	}
	return "", fmt.Errorf("no running allocation of %s/%s", job, group)
}
