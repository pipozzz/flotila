package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// An init task without an image runs the app's image with the app's env
// and links, and pulls it with credentials at its own task path (#674).
func TestSidecarAppImage(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "ghcr.io/org/api:3",
		Env:       map[string]string{"SECRET": "x"},
		Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL", Kind: "postgres"}},
		Signature: &app.ImageCheck{Image: "ghcr.io/org/api:3", Digest: "sha256:abc"},
		Services: []app.Service{{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
			Sidecars: []app.Sidecar{
				{Name: "migrate", Lifecycle: app.LifecycleInit, CPU: 50, MemoryMB: 64, Command: []string{"./migrate"}},
				{Name: "plain", Lifecycle: app.LifecycleInit, CPU: 50, MemoryMB: 64, InheritEnv: ptr(false)},
			}}}}
	tg := AppJob(a).TaskGroups[0]
	migrate, plain, main := tg.Tasks[0], tg.Tasks[1], tg.Tasks[2]
	if migrate.Name != "migrate" || main.Name != "app" {
		t.Fatalf("tasks %s %s", migrate.Name, main.Name)
	}
	if migrate.Config["image"] != main.Config["image"] || migrate.Config["image"] != "ghcr.io/org/api:3@sha256:abc" {
		t.Errorf("image %v, app %v", migrate.Config["image"], main.Config["image"])
	}
	if len(migrate.Templates) != 3 || *migrate.Templates[0].DestPath != "secrets/app.env" || *migrate.Templates[1].DestPath != "secrets/links.env" ||
		!strings.Contains(*migrate.Templates[2].EmbeddedTmpl, `"nomad/jobs/shop--prod--api/web/migrate"`) {
		t.Errorf("migrate templates %d", len(migrate.Templates))
	}
	if len(plain.Templates) != 1 {
		t.Errorf("inherit_env false: %d templates", len(plain.Templates))
	}
}
