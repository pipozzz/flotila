package server

import "testing"

func TestEdgeImageHasCache(t *testing.T) {
	for img, want := range map[string]bool{
		"ghcr.io/pipozzz/flotila-caddy:2.11-6": true,
		"ghcr.io/pipozzz/flotila-caddy:2.11-7": true,
		"ghcr.io/pipozzz/flotila-caddy:2.12-1": true,
		"ghcr.io/pipozzz/flotila-caddy:2.11-5": false,
		"ghcr.io/pipozzz/flotila-caddy:2.10-9": false,
		"registry.local/caddy:custom":          true,
		"probe image: curlimages/curl:8.11.1":  true,
	} {
		if got := edgeImageHasCache(img); got != want {
			t.Errorf("%s: %v", img, got)
		}
	}
}
