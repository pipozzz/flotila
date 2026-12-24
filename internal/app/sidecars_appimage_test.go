package app

import "testing"

// A sidecar without an image runs the app's (#674): the pinned digest when
// a verified signature pins it, the app's env unless inherit_env says no,
// and policies check only the images sidecars name.
func TestSidecarAppImage(t *testing.T) {
	a := sidecarApp(Sidecar{Name: "migrate", Lifecycle: LifecycleInit}, Sidecar{Name: "proxy", Image: "envoy:1"},
		Sidecar{Name: "quiet", Lifecycle: LifecycleInit, InheritEnv: new(false)})
	a.Image = "ghcr.io/org/api:1"
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	sv := &a.Services[0]
	if got := a.SidecarImage(&sv.Sidecars[0]); got != "ghcr.io/org/api:1" {
		t.Errorf("image %q", got)
	}
	if got := a.SidecarImage(&sv.Sidecars[1]); got != "envoy:1" {
		t.Errorf("own image %q", got)
	}
	if !sv.Sidecars[0].InheritsEnv() || sv.Sidecars[1].InheritsEnv() || sv.Sidecars[2].InheritsEnv() {
		t.Error("inherit_env defaults")
	}
	if !sv.Sidecars[0].AppImage() || sv.Sidecars[1].AppImage() {
		t.Error("AppImage")
	}
	a.Signature = &ImageCheck{Image: a.Image, Digest: "sha256:abc"}
	if got := a.SidecarImage(&sv.Sidecars[0]); got != "ghcr.io/org/api:1@sha256:abc" {
		t.Errorf("pinned %q", got)
	}
	p := &Policy{Registries: []string{"ghcr.io/"}}
	out := p.CheckApp(&a)
	if len(out) != 1 || out[0] != "service web: sidecar proxy: image envoy:1 is not from ghcr.io/" {
		t.Errorf("policy %q", out)
	}
}
