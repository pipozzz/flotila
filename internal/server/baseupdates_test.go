package server

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseBuildBases(t *testing.T) {
	d1, d2 := "sha256:"+strings.Repeat("1", 64), "sha256:"+strings.Repeat("2", 64)
	df := "ARG GO=1.23\nFROM golang:${GO} AS build\nFROM gcr.io/distroless/static\nCOPY --from=build /a /a\n"
	stdout := "flotila: building x\nflotila: builder dockerfile\n" + render.DockerfileMark + base64.StdEncoding.EncodeToString([]byte(df)) + "\n"
	stderr := "#3 [internal] load metadata for docker.io/library/golang:1.24\n" +
		"#5 [build 1/2] FROM docker.io/library/golang:1.24@" + d1 + "\n" +
		"#6 [stage-1 1/2] FROM gcr.io/distroless/static:latest@" + d2 + "\n"
	rec := parseBuildBases([]byte(stdout), []byte(stderr), map[string]string{"GO": "1.24"})
	if rec.Builder != "dockerfile" || len(rec.Bases) != 2 || len(rec.Notes) != 0 {
		t.Fatalf("%+v", rec)
	}
	if b := rec.Bases[0]; b.Image != "golang:1.24" || b.Digest != d1 || b.Stages[0] != "build" {
		t.Fatalf("golang: %+v", b)
	}
	if b := rec.Bases[1]; b.Image != "gcr.io/distroless/static:latest" || b.Digest != d2 {
		t.Fatalf("distroless: %+v", b)
	}

	// Railpack: the plan's images, no digests in the log.
	rec = parseBuildBases([]byte("flotila: builder railpack\n"+render.BaseImageMark+"ghcr.io/railwayapp/railpack-runtime:latest\n"), nil, nil)
	if len(rec.Bases) != 1 || rec.Bases[0].Stages[0] != "railpack" || rec.Bases[0].Digest != "" {
		t.Fatalf("railpack: %+v", rec)
	}
	rec = parseBuildBases([]byte("flotila: builder railpack\n"), nil, nil)
	if len(rec.Bases) != 0 || !strings.Contains(rec.Notes[0], "Railpack plan names no images") {
		t.Fatalf("railpack without images: %+v", rec)
	}
	// An old build: no Dockerfile line.
	rec = parseBuildBases([]byte("flotila: builder dockerfile\n"), nil, nil)
	if len(rec.Bases) != 0 || !strings.Contains(rec.Notes[0], "no Dockerfile") {
		t.Fatalf("old build: %+v", rec)
	}
}

// A newer digest of a base's tag in the registry is an update; the
// notification is raised once per set of updates.
func TestBaseUpdatesCheck(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	ctx := context.Background()
	rc := &registry.Client{}
	img := reg.Host() + "/base/golang:1.24"
	old := reg.PutImage("base/golang", "1.24", []byte(`{"schemaVersion":2,"layers":[{"size":1}]}`))
	got, err := rc.Digest(ctx, img)
	if err != nil || got != old {
		t.Fatalf("digest: %s %v", got, err)
	}
	recorded := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rec := &store.BaseImages{App: "shop--prod--web", Build: "b1", Recorded: recorded, Bases: []store.BaseImageState{
		{Image: img, Digest: old},
		{Image: "alpine@sha256:" + strings.Repeat("a", 64), Pinned: true, Digest: "sha256:" + strings.Repeat("a", 64)},
	}}
	checks := map[string]store.BaseCheck{}
	check := func(at time.Time) {
		d, err := rc.Digest(ctx, img)
		if err != nil {
			t.Fatal(err)
		}
		checks[app.ImageKey(img)] = store.BaseCheck{Digest: d, Checked: at}
		applyBaseChecks(rec, checks)
	}
	check(recorded.Add(time.Hour))
	if k, _ := updatedBases(rec); k != "" || rec.Bases[0].Checked.IsZero() {
		t.Fatalf("no update yet: %q %+v", k, rec.Bases[0])
	}

	newer := reg.PutImage("base/golang", "1.24", []byte(`{"schemaVersion":2,"layers":[{"size":2}]}`))
	check(recorded.Add(7 * time.Hour))
	key, text := updatedBases(rec)
	if key != img+"@"+newer || !strings.Contains(text, shortDigest(old)+" → "+shortDigest(newer)) || !rec.Bases[0].Updated() || rec.Bases[1].Updated() {
		t.Fatalf("update: %q %q", key, text)
	}

	s := &Server{}
	a := &app.App{ID: rec.App, Project: "shop", Source: &app.GitSource{Repo: "https://example.com/x", BaseUpdates: app.BaseUpdatesNotify}}
	now := recorded.Add(7 * time.Hour)
	s.actOnBases(a, rec, now)
	if rec.Notified != key || !rec.NotifiedAt.Equal(now) || !strings.HasPrefix(rec.Detail, "newer base image: ") {
		t.Fatalf("notified: %+v", rec)
	}
	s.actOnBases(a, rec, now.Add(6*time.Hour))
	if !rec.NotifiedAt.Equal(now) {
		t.Fatal("notified twice for the same update")
	}

	// A check older than the record (made before the build) is not applied.
	rec2 := &store.BaseImages{Recorded: recorded.Add(10 * time.Hour), Bases: []store.BaseImageState{{Image: img, Digest: old}}}
	applyBaseChecks(rec2, checks)
	if rec2.Bases[0].Latest != "" {
		t.Fatalf("stale check applied: %+v", rec2.Bases[0])
	}
}
