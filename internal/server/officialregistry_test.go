package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func registryNames(t *testing.T, s *Server) string {
	t.Helper()
	regs, err := s.store.ListTemplateRegistries()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range regs {
		out = append(out, r.Name)
	}
	return strings.Join(out, " ")
}

// A cluster just installed gets the official registry, also when
// bootstrap.sh stored its settings first; one that removed it, or that is
// older than the schema record, does not.
func TestOfficialRegistryOnNewClusters(t *testing.T) {
	s, _ := setupNomad(t)
	if err := s.store.PutVar("default", "flotila/apps-domain", map[string]string{"domain": "apps.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	r, err := s.store.GetTemplateRegistry("official")
	if err != nil || r.URL != officialRegistryURL || r.Ref != "main" || r.PublicKey != officialRegistryKey || r.RefreshHours != 24 || !registryDue(r, time.Now()) {
		t.Fatalf("new cluster: %+v %v", r, err)
	}
	// Removed by an admin: an upgrade (a migration from any later version)
	// leaves it removed, and the setup checklist does not ask again.
	req := httptest.NewRequest("DELETE", "/api/template-registries/official", nil)
	req.SetPathValue("name", "official")
	w := httptest.NewRecorder()
	s.deleteTemplateRegistry(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	sc, err := s.store.GetSchema()
	if err != nil {
		t.Fatal(err)
	}
	sc.Version--
	if err := s.store.PutSchema(sc); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := registryNames(t, s); got != "" {
		t.Fatalf("after an upgrade: %q", got)
	}
	if st, _, err := s.store.GetSetup(); err != nil || st.Skipped["templates"].At.IsZero() {
		t.Fatalf("setup step after the removal: %+v %v", st, err)
	}

	// Data from before schema versions: an old cluster.
	s, _ = setupNomad(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := registryNames(t, s); got != "" {
		t.Fatalf("old cluster: %q", got)
	}

	s, _ = setupNomad(t)
	s.SetDev(true)
	if err := s.Migrate(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := registryNames(t, s); got != "" {
		t.Fatalf("dev mode: %q", got)
	}
}

func TestRegistryDue(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name  string
		hours int
		ago   time.Duration
		err   string
		want  bool
	}{
		{"on demand only", 0, 1000 * time.Hour, "x", false},
		{"fresh", 24, 23 * time.Hour, "", false},
		{"due", 24, 24 * time.Hour, "", true},
		{"failed just now", 24, 10 * time.Minute, "no network", false},
		{"failed an hour ago", 24, time.Hour, "no network", true},
	} {
		if got := registryDue(&store.TemplateRegistry{RefreshHours: c.hours, CheckedAt: now.Add(-c.ago), Error: c.err}, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if !registryDue(&store.TemplateRegistry{RefreshHours: 24}, now) {
		t.Error("never fetched: not due")
	}
}

func TestIsOfficialRegistry(t *testing.T) {
	for u, want := range map[string]bool{
		officialRegistryURL: true, "https://www.github.com/Pipozzz/flotila-templates/": true, officialRegistryURL + ".git": true,
		"https://github.com/acme/flotila-templates": false, "https://example.com/pipozzz/flotila-templates": false,
	} {
		if got := isOfficialRegistry(&store.TemplateRegistry{URL: u}); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
	// The UI's button adds the same registry.
	js, err := os.ReadFile("../../web/src/lib/registries.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{officialRegistryName, officialRegistryURL, officialRegistryRef, officialRegistryKey} {
		if !strings.Contains(string(js), "'"+v+"'") {
			t.Errorf("web/src/lib/registries.js lacks %q", v)
		}
	}
}
