package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestOpenAPI(t *testing.T) {
	routes := parseRoutes(serverSource)
	b, err := json.Marshal(buildOpenAPI(routes, "test"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OpenAPI    string                               `json:"openapi"`
		Info       map[string]any                       `json:"info"`
		Paths      map[string]map[string]map[string]any `json:"paths"`
		Components struct {
			Schemas         map[string]map[string]any `json:"schemas"`
			SecuritySchemes map[string]any            `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.1.0" || doc.Info["title"] == nil || len(doc.Components.SecuritySchemes) != 2 {
		t.Fatalf("top level: %s %v", doc.OpenAPI, doc.Info)
	}
	// Every route behind need() is described with its role and scope
	// (the same pattern as TestRouteScopes).
	re := regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+) ([^"]+)",\s*s\.need(?:Any|Opt)?\(`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(serverSource, -1) {
		n++
		path := routeParam.ReplaceAllString(m[2], "{$1}")
		op := doc.Paths[path][strings.ToLower(m[1])]
		if op == nil {
			t.Errorf("%s %s missing", m[1], m[2])
			continue
		}
		if op["x-flotila-role"] == nil || op["x-flotila-scope"] != routeScopes[m[1]+" "+m[2]] || op["operationId"] == nil {
			t.Errorf("%s %s: %v", m[1], m[2], op)
		}
	}
	if n < 400 {
		t.Fatalf("only %d routes", n)
	}
	// operationIds are unique and every $ref resolves.
	ids := map[string]bool{}
	for p, ops := range doc.Paths {
		for m, op := range ops {
			id, _ := op["operationId"].(string)
			if ids[id] {
				t.Errorf("duplicate operationId %s (%s %s)", id, m, p)
			}
			ids[id] = true
		}
	}
	for _, ref := range regexp.MustCompile(`"\$ref":"#/components/schemas/([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
		if doc.Components.Schemas[ref[1]] == nil {
			t.Errorf("dangling $ref %s", ref[1])
		}
	}
	// The records' schemas follow their JSON tags.
	appProps, _ := doc.Components.Schemas["App"]["properties"].(map[string]any)
	for _, f := range []string{"name", "project", "environment", "services", "env"} {
		if appProps[f] == nil {
			t.Errorf("App has no %q: %v", f, appProps)
		}
	}
	if appProps["EnvVersion"] != nil || appProps["env_version"] != nil {
		t.Error(`json:"-" field described`)
	}
	put := doc.Paths["/api/apps/{name}"]["put"]
	if put["requestBody"] == nil || put["x-flotila-approval-gate"] != "app.put" || put["x-flotila-role"] != "deployer" {
		t.Errorf("PUT app: %v", put)
	}
	if login := doc.Paths["/api/login"]["post"]; login == nil || login["security"] == nil {
		t.Errorf("login: %v", login)
	}
}

// Every route of server.go is named in docs/reference/api.md: a method
// (or several, "GET|PUT" or "GET/PUT") and the path, parameters by any
// name, "[...]" optional, "a|b" in a segment for a parameter.
func TestAPIDocsCoverRoutes(t *testing.T) {
	md, err := os.ReadFile("../../docs/reference/api.md")
	if err != nil {
		t.Fatal(err)
	}
	// norm gives the forms a documented path stands for: a segment with a
	// parameter is "{}" ("{project}--{name}" too), "a|b" is a, b or "{}".
	norm := func(p string) []string {
		p, _, _ = strings.Cut(p, "?")
		out := []string{""}
		for _, s := range strings.Split(strings.Trim(p, "/.,;:)`"), "/") {
			alts := []string{s}
			if strings.Contains(s, "{") {
				alts = []string{"{}"}
			} else if strings.Contains(s, "|") {
				alts = append(strings.Split(s, "|"), "{}")
			}
			var next []string
			for _, o := range out {
				for _, a := range alts {
					next = append(next, o+"/"+a)
				}
			}
			out = next
		}
		return out
	}
	// expand "[...]" optional parts (not nested) into both forms.
	var expand func(string) []string
	expand = func(p string) []string {
		i := strings.Index(p, "[")
		j := strings.Index(p, "]")
		if i < 0 || j < i {
			return []string{p}
		}
		return append(expand(p[:i]+p[j+1:]), expand(p[:i]+p[i+1:j]+p[j+1:])...)
	}
	documented := map[string]bool{}
	meth := `(?:GET|POST|PUT|PATCH|DELETE|HEAD)`
	re := regexp.MustCompile(`(` + meth + `(?:[|/]` + meth + `)*)\s+(/[^\s"]*)`)
	for _, m := range re.FindAllStringSubmatch(string(md), -1) {
		for _, method := range strings.FieldsFunc(m[1], func(r rune) bool { return r == '|' || r == '/' }) {
			for _, p := range expand(m[2]) {
				for _, n := range norm(p) {
					documented[method+" "+n] = true
				}
			}
		}
	}
	for _, r := range parseRoutes(serverSource) {
		if r.Path == "/" || r.Path == "/healthz" {
			continue
		}
		key := r.Method + " " + norm(r.Path)[0]
		found := documented[key]
		if prefix, ok := strings.CutSuffix(key, "{}"); ok && strings.HasSuffix(r.Path, "...}") {
			for d := range documented { // {rest...}: any path below the prefix
				found = found || strings.HasPrefix(d, prefix)
			}
		}
		if !found {
			t.Errorf("%s %s has no line in docs/reference/api.md", r.Method, r.Path)
		}
	}
}

func TestGetOpenAPI(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).getOpenAPI(rec, httptest.NewRequest("GET", "/api/openapi.json?download=1", nil))
	if rec.Code != 200 || !json.Valid(rec.Body.Bytes()) || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("%d %q", rec.Code, rec.Header())
	}
}

func TestHumanize(t *testing.T) {
	for name, want := range map[string]string{"listDBs": "List add-ons", "getDBUsers": "Get add-on users", "dbMarkers": "Add-on markers", "getPITR": "Get point in time recovery", "dropPGExtension": "Drop postgres extension"} {
		if got := humanize(name); got != want {
			t.Errorf("humanize(%s) = %q, want %q", name, got, want)
		}
	}
	if got := humanize("listProjects"); got != "List projects" {
		t.Error(got)
	}
}
