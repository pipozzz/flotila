package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestDockerfileBases(t *testing.T) {
	df := `# syntax=docker/dockerfile:1
ARG GO=1.23
ARG BASE
ARG DISTRO=alpine
FROM --platform=$BUILDPLATFORM golang:${GO}-${DISTRO} AS build
ARG GO=9 # a stage's ARG does not change FROM
RUN go build \
    -o /app .

# comment
FROM build AS test
FROM ${BASE:-gcr.io/distroless/static} AS run
COPY --from=build /app /app
COPY --link --from=nginx:1.27 /etc/nginx /etc/nginx
COPY --from=0 /x /y
FROM scratch
FROM $MISSING
from Alpine-X:Bad
FROM node@sha256:` + strings.Repeat("a", 64) + `
FROM golang:1.23-alpine
`
	bases, notes := DockerfileBases([]byte(df), map[string]string{"DISTRO": "bookworm"})
	got := fmt.Sprint(bases)
	want := "[{golang:1.23-bookworm [build] false} {gcr.io/distroless/static:latest [run] false} {nginx:1.27 [copy] false} {node@sha256:" + strings.Repeat("a", 64) + " [stage 6] true} {golang:1.23-alpine [stage 7] false}]"
	if got != want {
		t.Fatalf("bases:\n got %s\nwant %s", got, want)
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "$MISSING") || !strings.Contains(notes[1], "Alpine-X") {
		t.Fatalf("notes: %q", notes)
	}

	// The default of a global ARG; the escape directive.
	bases, _ = DockerfileBases([]byte("# escape=`\nARG V=\"3.20\"\nFROM `\n  alpine:$V\n"), nil)
	if fmt.Sprint(bases) != "[{alpine:3.20 [stage 0] false}]" {
		t.Fatalf("escape: %v", bases)
	}
}

func TestImageKey(t *testing.T) {
	for in, want := range map[string]string{
		"golang:1.23":                               "docker.io/library/golang:1.23",
		"docker.io/library/golang:1.23":             "docker.io/library/golang:1.23",
		"index.docker.io/bitnami/redis":             "docker.io/bitnami/redis:latest",
		"ghcr.io/x/y:2":                             "ghcr.io/x/y:2",
		"localhost:5000/a/b":                        "localhost:5000/a/b:latest",
		"node:22@sha256:" + strings.Repeat("b", 64): "docker.io/library/node:22",
	} {
		if got := ImageKey(in); got != want {
			t.Errorf("ImageKey(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestBaseUpdatesValid(t *testing.T) {
	g := &GitSource{Repo: "https://example.com/a/b", BaseUpdates: "weekly"}
	if errs := g.validateBaseUpdates(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "source.base_updates") {
		t.Fatalf("invalid policy: %v", errs)
	}
	g.BaseUpdates = BaseUpdatesRebuild
	if errs := g.validateBaseUpdates(); errs != nil {
		t.Fatal(errs)
	}
	if g.BasePolicy() != "rebuild" || (&GitSource{}).BasePolicy() != "off" || (&GitSource{FromApp: "x", BaseUpdates: "notify"}).BasePolicy() != "off" {
		t.Fatal("BasePolicy")
	}
	g.Upload = true
	if errs := g.validateBaseUpdates(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "uploads") {
		t.Fatalf("upload + rebuild: %v", errs)
	}
}

func FuzzDockerfileBases(f *testing.F) {
	f.Add([]byte("ARG V=1\nFROM alpine:$V AS a\nCOPY --from=a /x /y\nFROM ${V:+x}\n"), "V", "2")
	f.Add([]byte("# escape=`\nFROM `\nscratch"), "", "")
	f.Fuzz(func(t *testing.T, df []byte, k, v string) {
		bases, _ := DockerfileBases(df, map[string]string{k: v})
		if len(bases) > MaxBaseImages {
			t.Fatalf("%d bases", len(bases))
		}
		for _, b := range bases {
			if !dfImageRe.MatchString(b.Image) && !dfImageRe.MatchString(strings.TrimSuffix(b.Image, ":latest")) {
				t.Fatalf("not an image: %q", b.Image)
			}
		}
	})
}
