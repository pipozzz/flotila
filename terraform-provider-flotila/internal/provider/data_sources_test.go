package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fakeAPI answers the endpoints the data sources read, like flotila does:
// the token "admin" may read credentials, "viewer" gets 403 there.
func fakeAPI(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	js := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
	}
	mux.HandleFunc("GET /api/projects", js([]map[string]any{
		{"name": "other", "environments": []string{"production"}, "apps": map[string]int{}, "addons": map[string]int{}},
		{"name": "shop", "description": "The shop", "environments": []string{"production", "staging", "pr-1"},
			"apps": map[string]int{"production": 2, "staging": 1}, "addons": map[string]int{"production": 1},
			"protected": []map[string]any{{"environment": "production", "required": 2}},
			"frozen":    map[string]any{"staging": map[string]any{"until": "2026-12-24T00:00:00Z"}},
			"ephemeral": map[string]any{"pr-1": map[string]any{"expires": "2026-12-30T12:00:00Z", "status": "ready"}}},
	}))
	mux.HandleFunc("GET /api/apps", js([]map[string]any{
		{"id": "shop--production--web", "name": "web", "project": "shop", "environment": "production", "image": "nginx:1.27", "domains": []string{"shop.example.com"}, "count": 2, "running": 2, "status": "running"},
		{"id": "shop--staging--web", "name": "web", "project": "shop", "environment": "staging", "image": "nginx:1.27", "domains": []string{}, "count": 1, "running": 0, "status": "pending"},
		{"id": "shop--production--api", "name": "api", "project": "shop", "environment": "production", "image": "", "domains": []string{}, "count": 1, "running": 0, "status": "awaiting build"},
		{"id": "other--production--web", "name": "web", "project": "other", "environment": "production", "image": "x", "domains": []string{}, "status": "running"},
	}))
	mux.HandleFunc("GET /api/apps/shop--production--web", js(map[string]any{
		"app": map[string]any{"id": "shop--production--web", "name": "web", "project": "shop", "environment": "production", "image": "nginx:1.27",
			"labels": map[string]string{"tier": "front"},
			"services": []map[string]any{
				{"name": "web", "port": 8080, "count": 2, "cpu": 200, "memory_mb": 256, "domains": []string{"shop.example.com", "www.shop.example.com"}},
				{"name": "worker", "count": 1},
			}},
		"env_keys": []string{"SECRET_KEY", "DATABASE_URL"},
	}))
	mux.HandleFunc("GET /api/apps/shop--production--web/deployment", js(map[string]any{"version": 7, "status": "running"}))
	mux.HandleFunc("GET /api/apps/shop--production--api", js(map[string]any{
		"app":      map[string]any{"id": "shop--production--api", "name": "api", "project": "shop", "environment": "production", "image": "", "source": map[string]any{"repo": "https://github.com/acme/api"}, "services": []map[string]any{{"name": "web", "port": 3000, "count": 1}}},
		"env_keys": []string{},
	}))
	mux.HandleFunc("GET /api/addons", js([]map[string]any{
		{"id": "shop--production--db", "name": "db", "project": "shop", "environment": "production", "kind": "postgres"},
		{"id": "other--production--db", "name": "db", "project": "other", "environment": "production", "kind": "redis"},
	}))
	mux.HandleFunc("GET /api/addons/shop--production--db", js(map[string]any{
		"addon":          map[string]any{"id": "shop--production--db", "name": "db", "project": "shop", "environment": "production", "kind": "postgres", "version": "17", "replicas": 1},
		"summary":     map[string]any{"id": "shop--production--db", "status": "running", "running": 2, "node": "n1"},
		"linked_apps": []string{"shop--production--web"},
	}))
	mux.HandleFunc("GET /api/addons/shop--production--db/credentials", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin" {
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"error": "needs the deployer role"})
			return
		}
		js(map[string]string{"user": "app", "password": "pw", "address": "10.0.0.5:23456", "url": "postgres://app:pw@10.0.0.5:23456/db"})(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// readData runs a data source's Read with the given arguments (the others
// null) and decodes the state into out.
func readData(t *testing.T, ds datasource.DataSource, c *client, args map[string]tftypes.Value, out any) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	var sr datasource.SchemaResponse
	ds.Schema(ctx, datasource.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatalf("schema: %v", sr.Diagnostics)
	}
	typ := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		if v, ok := args[name]; ok {
			vals[name] = v
		} else {
			vals[name] = tftypes.NewValue(at, nil)
		}
	}
	var cr datasource.ConfigureResponse
	ds.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: c}, &cr)
	req := datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, vals)}}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(typ, nil)}}
	ds.Read(ctx, req, &resp)
	if !resp.Diagnostics.HasError() && out != nil {
		if d := resp.State.Get(ctx, out); d.HasError() {
			t.Fatalf("state: %v", d)
		}
	}
	return resp.Diagnostics
}

func str(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func strs(t *testing.T, l types.List) []string {
	t.Helper()
	var out []string
	if d := l.ElementsAs(context.Background(), &out, false); d.HasError() {
		t.Fatal(d)
	}
	return out
}

func mustOK(t *testing.T, d diag.Diagnostics) {
	t.Helper()
	if d.HasError() || d.WarningsCount() > 0 {
		t.Fatalf("diagnostics: %v", d)
	}
}

func TestProjectDataSource(t *testing.T) {
	c := newClient(fakeAPI(t).URL, "viewer", false)
	var m projectDataModel
	mustOK(t, readData(t, newProjectDataSource(), c, map[string]tftypes.Value{"name": str("shop")}, &m))
	if m.ID.ValueString() != "shop" || m.Description.ValueString() != "The shop" {
		t.Fatalf("project: %+v", m)
	}
	if got := strs(t, m.Environments); !reflect.DeepEqual(got, []string{"production", "staging", "pr-1"}) {
		t.Fatalf("environments: %v", got)
	}
	if got := strs(t, m.Protected); !reflect.DeepEqual(got, []string{"production"}) {
		t.Fatalf("protected: %v", got)
	}
	if n := m.Apps.Elements()["production"]; n.String() != "2" {
		t.Fatalf("apps: %v", m.Apps)
	}
	if n := m.Databases.Elements()["production"]; n.String() != "1" {
		t.Fatalf("databases: %v", m.Databases)
	}
	d := readData(t, newProjectDataSource(), c, map[string]tftypes.Value{"name": str("nope")}, nil)
	if !d.HasError() || !strings.Contains(d.Errors()[0].Summary(), "not found") {
		t.Fatalf("missing project: %v", d)
	}
}

func TestEnvironmentDataSource(t *testing.T) {
	c := newClient(fakeAPI(t).URL, "viewer", false)
	var m environmentDataModel
	mustOK(t, readData(t, newEnvironmentDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "name": str("production")}, &m))
	if m.ID.ValueString() != "shop/production" || !m.Protected.ValueBool() || m.Frozen.ValueBool() || !m.Expires.IsNull() {
		t.Fatalf("environment: %+v", m)
	}
	if got := strs(t, m.Apps); !reflect.DeepEqual(got, []string{"api", "web"}) {
		t.Fatalf("apps: %v", got)
	}
	if got := strs(t, m.Databases); !reflect.DeepEqual(got, []string{"db"}) {
		t.Fatalf("databases: %v", got)
	}
	mustOK(t, readData(t, newEnvironmentDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "name": str("staging")}, &m))
	if !m.Frozen.ValueBool() || m.Protected.ValueBool() || len(m.Databases.Elements()) != 0 {
		t.Fatalf("staging: %+v", m)
	}
	mustOK(t, readData(t, newEnvironmentDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "name": str("pr-1")}, &m))
	if m.Expires.ValueString() != "2026-12-30T12:00:00Z" {
		t.Fatalf("ephemeral: %+v", m)
	}
	if d := readData(t, newEnvironmentDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "name": str("qa")}, nil); !d.HasError() {
		t.Fatal("unknown environment read")
	}
}

func TestAppDataSource(t *testing.T) {
	c := newClient(fakeAPI(t).URL, "viewer", false)
	var m appDataModel
	mustOK(t, readData(t, newAppDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "environment": str("production"), "name": str("web")}, &m))
	if m.ID.ValueString() != "shop--production--web" || m.Image.ValueString() != "nginx:1.27" || m.Status.ValueString() != "running" || m.Version.ValueInt64() != 7 || !m.GitRepo.IsNull() {
		t.Fatalf("app: %+v", m)
	}
	if got := strs(t, m.Domains); !reflect.DeepEqual(got, []string{"shop.example.com", "www.shop.example.com"}) {
		t.Fatalf("domains: %v", got)
	}
	if got := strs(t, m.EnvKeys); !reflect.DeepEqual(got, []string{"DATABASE_URL", "SECRET_KEY"}) {
		t.Fatalf("env_keys: %v", got)
	}
	if len(m.Services) != 2 || m.Services[0].Port.ValueInt64() != 8080 || m.Services[0].MemoryMB.ValueInt64() != 256 || m.Services[1].Name.ValueString() != "worker" || len(m.Services[1].Domains.Elements()) != 0 {
		t.Fatalf("services: %+v", m.Services)
	}
	if m.Labels.Elements()["tier"].String() != `"front"` {
		t.Fatalf("labels: %v", m.Labels)
	}
	// By id; a git app without a build has no job.
	mustOK(t, readData(t, newAppDataSource(), c, map[string]tftypes.Value{"id": str("shop--production--api")}, &m))
	if m.Status.ValueString() != "awaiting build" || m.Version.ValueInt64() != -1 || m.GitRepo.ValueString() != "https://github.com/acme/api" || m.Name.ValueString() != "api" {
		t.Fatalf("git app: %+v", m)
	}
	if d := readData(t, newAppDataSource(), c, map[string]tftypes.Value{"project": str("shop")}, nil); !d.HasError() {
		t.Fatal("read without id or full name")
	}
	if d := readData(t, newAppDataSource(), c, map[string]tftypes.Value{"id": str("shop--production--nope")}, nil); !d.HasError() {
		t.Fatal("missing app read")
	}
}

func TestAppsDataSource(t *testing.T) {
	c := newClient(fakeAPI(t).URL, "viewer", false)
	var m appsDataModel
	mustOK(t, readData(t, newAppsDataSource(), c, map[string]tftypes.Value{"project": str("shop")}, &m))
	if got := strs(t, m.IDs); !reflect.DeepEqual(got, []string{"shop--production--api", "shop--production--web", "shop--staging--web"}) {
		t.Fatalf("ids: %v", got)
	}
	mustOK(t, readData(t, newAppsDataSource(), c, map[string]tftypes.Value{"project": str("shop"), "environment": str("production")}, &m))
	if m.ID.ValueString() != "shop/production" || len(m.Apps) != 2 || m.Apps[1].Name.ValueString() != "web" || m.Apps[1].Running.ValueInt64() != 2 ||
		strs(t, m.Apps[1].Domains)[0] != "shop.example.com" || m.Apps[0].Status.ValueString() != "awaiting build" {
		t.Fatalf("apps: %+v", m)
	}
	if d := readData(t, newAppsDataSource(), c, map[string]tftypes.Value{"project": str("nope")}, nil); !d.HasError() {
		t.Fatal("missing project read")
	}
}

func TestDatabaseDataSource(t *testing.T) {
	srv := fakeAPI(t)
	byName := map[string]tftypes.Value{"project": str("shop"), "environment": str("production"), "name": str("db")}

	var m databaseDataModel
	mustOK(t, readData(t, newDatabaseDataSource(), newClient(srv.URL, "admin", false), byName, &m))
	if m.ID.ValueString() != "shop--production--db" || m.Kind.ValueString() != "postgres" || m.Version.ValueString() != "17" || m.Replicas.ValueInt64() != 1 ||
		m.Status.ValueString() != "running" || m.Running.ValueInt64() != 2 || m.Node.ValueString() != "n1" {
		t.Fatalf("database: %+v", m)
	}
	if m.Host.ValueString() != "10.0.0.5" || m.Port.ValueInt64() != 23456 || m.URL.ValueString() != "postgres://app:pw@10.0.0.5:23456/db" {
		t.Fatalf("credentials: %+v", m)
	}
	if got := strs(t, m.LinkedApps); !reflect.DeepEqual(got, []string{"shop--production--web"}) {
		t.Fatalf("linked: %v", got)
	}

	// A viewer: everything but the credentials, and a warning.
	d := readData(t, newDatabaseDataSource(), newClient(srv.URL, "viewer", false), byName, &m)
	if d.HasError() || d.WarningsCount() != 1 || !m.URL.IsNull() || !m.Host.IsNull() || !m.Port.IsNull() || m.Kind.ValueString() != "postgres" {
		t.Fatalf("viewer: %v %+v", d, m)
	}
	// credentials = false: no call, no warning.
	args := map[string]tftypes.Value{"id": str("shop--production--db"), "credentials": tftypes.NewValue(tftypes.Bool, false)}
	mustOK(t, readData(t, newDatabaseDataSource(), newClient(srv.URL, "viewer", false), args, &m))
	if !m.URL.IsNull() || m.Name.ValueString() != "db" {
		t.Fatalf("no credentials: %+v", m)
	}
	// The url is sensitive.
	var sr datasource.SchemaResponse
	newDatabaseDataSource().Schema(context.Background(), datasource.SchemaRequest{}, &sr)
	if !sr.Schema.Attributes["url"].IsSensitive() {
		t.Fatal("url not sensitive")
	}
}

func TestProviderDataSources(t *testing.T) {
	ds := New("test")().DataSources(context.Background())
	names := map[string]bool{}
	for _, f := range ds {
		var r datasource.MetadataResponse
		f().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: "flotila"}, &r)
		names[r.TypeName] = true
	}
	for _, n := range []string{"flotila_project", "flotila_environment", "flotila_app", "flotila_apps", "flotila_addon"} {
		if !names[n] {
			t.Errorf("data source %s missing", n)
		}
	}
}
