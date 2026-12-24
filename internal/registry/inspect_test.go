package registry_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
)

// image stores a config blob and returns a manifest pointing at it.
func image(t *testing.T, reg *regtest.Registry, cfg map[string]any) []byte {
	t.Helper()
	raw, _ := json.Marshal(cfg)
	d := reg.PutBlob(raw)
	m, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": map[string]any{"mediaType": "application/vnd.oci.image.config.v1+json", "digest": d, "size": len(raw)},
		"layers": []map[string]any{{"digest": "sha256:aa", "size": 1000}, {"digest": "sha256:bb", "size": 24}}})
	return m
}

func TestInspect(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	reg.User, reg.Pass = "u", "p"
	m := image(t, reg, map[string]any{"os": "linux", "architecture": "amd64", "created": "2026-01-02T03:04:05Z", "config": map[string]any{
		"User": "1000:1000", "WorkingDir": "/app",
		"ExposedPorts": map[string]any{"9090/tcp": map[string]any{}, "8080/tcp": map[string]any{}, "53/udp": map[string]any{}},
		"Volumes":      map[string]any{"/data": map[string]any{}, "/config": map[string]any{}},
		"Env":          []string{"PATH=/usr/bin", "SECRET=hunter2"},
		"Entrypoint":   []string{"/entry.sh"}, "Cmd": []string{"serve"},
		"Labels":      map[string]string{"org.opencontainers.image.source": "https://example.com/x", "maintainer": "someone"},
		"Healthcheck": map[string]any{"Test": []string{"CMD-SHELL", "curl -f http://localhost:8080/health || exit 1"}, "Interval": 30e9, "Retries": 3},
	}})
	reg.PutImage("team/app", "1.0", m)
	c := &registry.Client{Auth: func(string) (string, string) { return "u", "p" }}
	got, err := c.Inspect(context.Background(), reg.Host()+"/team/app:1.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.User != "1000:1000" || got.WorkingDir != "/app" || got.Platform != "linux/amd64" || got.Created == "" {
		t.Fatalf("%+v", got)
	}
	if !slices.Equal(got.ExposedPorts, []string{"53/udp", "8080/tcp", "9090/tcp"}) || !slices.Equal(got.Volumes, []string{"/config", "/data"}) {
		t.Fatalf("ports %v volumes %v", got.ExposedPorts, got.Volumes)
	}
	if !slices.Equal(got.EnvKeys, []string{"PATH", "SECRET"}) {
		t.Fatalf("env keys %v", got.EnvKeys)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "hunter2") || len(got.Labels) != 1 {
		t.Fatalf("labels %v", got.Labels)
	}
	if got.Healthcheck == nil || got.Healthcheck.Interval != 30 || got.Healthcheck.Retries != 3 {
		t.Fatalf("health %+v", got.Healthcheck)
	}
	if got.Size < 1024 {
		t.Fatalf("size %d", got.Size)
	}
	// Wrong credentials: an error, never a panic.
	bad := &registry.Client{Auth: func(string) (string, string) { return "u", "x" }}
	if _, err := bad.Inspect(context.Background(), reg.Host()+"/team/app:1.0"); err == nil {
		t.Fatal("want an error with bad credentials")
	}
}

func TestInspectIndex(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	mk := func(arch string) []byte {
		return image(t, reg, map[string]any{"os": "linux", "architecture": arch, "config": map[string]any{"User": arch}})
	}
	_, kids := reg.PutIndex("app", "latest", map[string][]byte{"linux/amd64": mk("amd64"), "linux/arm64": mk("arm64")})
	c := &registry.Client{}
	for _, tc := range []struct {
		prefer []string
		user   string
	}{{nil, "amd64"}, {[]string{"linux/arm64"}, "arm64"}, {[]string{"linux/s390x"}, "amd64"}} {
		got, err := c.Inspect(context.Background(), reg.Host()+"/app", tc.prefer...)
		if err != nil {
			t.Fatal(err)
		}
		if got.User != tc.user || got.Digest != kids["linux/"+tc.user] || !slices.Equal(got.Platforms, []string{"linux/amd64", "linux/arm64"}) {
			t.Fatalf("%v: %+v", tc.prefer, got)
		}
	}
	if _, err := c.Inspect(context.Background(), reg.Host()+"/nope"); err == nil {
		t.Fatal(fmt.Sprint("want not found"))
	}
}
