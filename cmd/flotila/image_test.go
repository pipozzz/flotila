package main

import (
	"strings"
	"testing"
)

func TestFormatImageInfo(t *testing.T) {
	in := imageInfo{Image: "ghost:5", Platform: "linux/amd64", Platforms: []string{"linux/amd64", "linux/arm64"}, Size: 52_000_000,
		User: "node", ExposedPorts: []string{"2368/tcp"}, Volumes: []string{"/var/lib/ghost/content"}}
	in.Hints.Summary = []string{"port 2368", "volume /var/lib/ghost/content", "runs as user node"}
	got := formatImageInfo(in)
	for _, want := range []string{"platform     linux/amd64 (of linux/amd64, linux/arm64)", "size         52.0 MB", "ports        2368/tcp", "for the app  port 2368, volume"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "entrypoint") {
		t.Errorf("empty rows printed:\n%s", got)
	}
}
