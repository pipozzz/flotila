package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
)

// Every route behind need() has a scope, and the table names no route
// that does not exist.
func TestRouteScopes(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`mux\.HandleFunc\("([^"]+)",\s*s\.need(?:Any|Opt)?\(`)
	routes := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		routes[m[1]] = true
		sc, ok := routeScopes[m[1]]
		if !ok {
			t.Errorf("route %q has no scope in routeScopes (scopes.go)", m[1])
			continue
		}
		if !slices.Contains(allScopes, sc) {
			t.Errorf("route %q: unknown scope %q", m[1], sc)
		}
	}
	if len(routes) < 400 {
		t.Fatalf("found only %d routes in server.go: the pattern needs updating", len(routes))
	}
	for p := range routeScopes {
		if !routes[p] {
			t.Errorf("routeScopes names %q, which is no route behind need()", p)
		}
	}
	// A few that must not drift.
	for p, want := range map[string]string{
		"GET /api/apps/{name}":                                   scopeRead,
		"PATCH /api/apps/{name}":                                 scopeDeploy,
		"POST /api/apps/{name}/build":                            scopeDeploy,
		"GET /api/apps/{name}/logs":                              scopeLogs,
		"GET /api/apps/{name}/exec":                              scopeExec,
		"POST /api/apps/{name}/runs":                             scopeExec,
		"GET /api/apps/{name}/proxy":                             scopeExec,
		"POST /api/addons/{name}/query":                          scopeDB,
		"POST /api/addons/{name}/insights/indexes/advice/create": scopeDB,
		"GET /api/addons/{name}/credentials":                     scopeDB,
		"POST /api/addons/{name}/dumps":                          scopeDB,
		"PUT /api/projects/{project}/env-groups/{group}":         scopeEnv,
		"POST /api/me/tokens":                                    scopeAdmin,
		"PUT /api/users/{name}":                                  scopeAdmin,
	} {
		if routeScopes[p] != want {
			t.Errorf("%s: scope %q, want %q", p, routeScopes[p], want)
		}
	}
	// GETs that only read need no write scope, and no write is "read".
	for p, sc := range routeScopes {
		if !strings.HasPrefix(p, "GET ") && sc == scopeRead {
			switch p {
			case "POST /api/plan", "POST /api/import/compose", "POST /api/import/docker-run", "POST /api/import/heroku", "POST /api/import/render", "POST /api/import/kubernetes", "POST /api/projects/{project}/signatures/verify",
				"POST /api/apps/{name}/template", "POST /api/apps/{name}/fit", "POST /api/watches/{name}/check", "POST /api/seal", "POST /api/as-code",
				"POST /api/me/inbox/read",              // a read receipt of the caller's own inbox
				"POST /api/announcements/{id}/dismiss": // hiding a banner for oneself
			default:
				t.Errorf("%s changes something but has scope read", p)
			}
		}
	}
}

func TestNormalizeScopes(t *testing.T) {
	got, err := normalizeScopes([]string{" Logs", "deploy", "logs", ""})
	if err != nil || !slices.Equal(got, []string{"deploy", "logs"}) {
		t.Errorf("got %v %v", got, err)
	}
	if got, err := normalizeScopes(nil); err != nil || got != nil {
		t.Errorf("nil: %v %v", got, err)
	}
	if _, err := normalizeScopes([]string{"root"}); err == nil {
		t.Error("unknown scope accepted")
	}
}

func TestScopesWithin(t *testing.T) {
	if got, _ := scopesWithin(nil, []string{"deploy"}); !slices.Equal(got, []string{"deploy"}) {
		t.Errorf("inherit: %v", got)
	}
	if got, err := scopesWithin([]string{"read"}, []string{"deploy"}); err != nil || !slices.Equal(got, []string{"read"}) {
		t.Errorf("read inside any: %v %v", got, err)
	}
	if _, err := scopesWithin([]string{"exec"}, []string{"deploy"}); err == nil {
		t.Error("exec outside deploy accepted")
	}
	if got, _ := scopesWithin([]string{"exec"}, nil); !slices.Equal(got, []string{"exec"}) {
		t.Errorf("unscoped parent: %v", got)
	}
}

func TestIdentityCan(t *testing.T) {
	all := identity{}
	if !all.can(scopeExec) || !all.can(scopeAdmin) {
		t.Error("no scopes = everything")
	}
	d := identity{Scopes: []string{scopeDeploy}}
	if !d.can(scopeRead) || !d.can(scopeDeploy) || d.can(scopeEnv) || d.can(scopeLogs) {
		t.Error("deploy token")
	}
	if err := d.checkScope("GET /api/apps/{name}/logs"); err == nil {
		t.Error("logs route open to a deploy token")
	}
	if err := d.checkScope("GET /api/nope"); err == nil {
		t.Error("an unknown route must be refused to a scoped token")
	}
	if err := all.checkScope("GET /api/nope"); err != nil {
		t.Error("an unscoped token is not checked")
	}
}

// need() refuses a route outside the token's scopes with 403.
func TestNeedChecksScopes(t *testing.T) {
	s := &Server{}
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) }
	mux.HandleFunc("GET /api/logs", s.need(auth.Viewer, ok))
	mux.HandleFunc("GET /api/system", s.need(auth.Viewer, ok))
	call := func(path string, scopes ...string) int {
		id := identity{Name: "u", Role: auth.Admin, Via: "token", base: auth.Admin, baseAll: true, Scopes: scopes}
		req := httptest.NewRequestWithContext(context.WithValue(context.Background(), hookIDKey{}, id), "GET", path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := call("/api/logs", scopeDeploy); c != 403 {
		t.Errorf("logs with deploy: %d", c)
	}
	if c := call("/api/logs", scopeLogs); c != 200 {
		t.Errorf("logs with logs: %d", c)
	}
	if c := call("/api/system", scopeDeploy); c != 200 {
		t.Errorf("read with deploy: %d", c)
	}
	if c := call("/api/logs"); c != 200 {
		t.Errorf("logs without scopes: %d", c)
	}
}
