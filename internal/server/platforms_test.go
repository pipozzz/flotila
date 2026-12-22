package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestPlatformRefusal(t *testing.T) {
	have := map[string]map[string]bool{"default": {"amd64": true}, "arm": {"arm64": true}}
	a := &app.App{Source: &app.GitSource{Repo: "https://github.com/acme/web", Platforms: []string{"linux/arm64"}}}
	svc := func(p *app.Placement) app.Service { return app.Service{Name: "web", Placement: p} }
	if err := platformRefusal(a, svc(nil), a.Archs(), have, nil); err == nil || !strings.Contains(err.Error(), "its nodes are amd64") || !strings.Contains(err.Error(), "e.g. linux/amd64") {
		t.Fatalf("default pool: %v", err)
	}
	if err := platformRefusal(a, svc(&app.Placement{Pool: "arm"}), a.Archs(), have, nil); err != nil {
		t.Fatalf("arm pool: %v", err)
	}
	if err := platformRefusal(a, svc(&app.Placement{Pool: "arm", Prefer: true}), a.Archs(), have, nil); err != nil {
		t.Fatalf("preferred arm pool: %v", err)
	}
	// Autoscaled or empty pools are not judged here.
	if err := platformRefusal(a, svc(nil), a.Archs(), have, map[string]bool{"default": true}); err != nil {
		t.Fatalf("autoscaled: %v", err)
	}
	if err := platformRefusal(a, svc(&app.Placement{Pool: "gpu"}), a.Archs(), have, nil); err != nil {
		t.Fatalf("empty pool: %v", err)
	}
	a.Source.Platforms = []string{"linux/arm64", "linux/amd64"}
	if err := platformRefusal(a, svc(nil), a.Archs(), have, nil); err != nil {
		t.Fatalf("both: %v", err)
	}
}
