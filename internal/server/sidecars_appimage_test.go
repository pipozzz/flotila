package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// An init task without an image pulls the app's image with that
// registry's credentials, copied to its own task path (#674).
func TestPullAuthCopiesAppImageSidecar(t *testing.T) {
	a := sidecarTestApp()
	a.Services[0].Sidecars = append(a.Services[0].Sidecars, app.Sidecar{Name: "migrate", Lifecycle: app.LifecycleInit})
	for _, c := range pullAuthCopies(a) {
		if c.path == "nomad/jobs/shop--prod--api/web/migrate" {
			if c.image != "ghcr.io/org/api:1" {
				t.Fatalf("image %q", c.image)
			}
			return
		}
	}
	t.Fatal("no copy for migrate")
}
