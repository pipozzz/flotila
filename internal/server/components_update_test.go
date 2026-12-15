package server

import (
	"reflect"
	"testing"
)

func TestReleaseValues(t *testing.T) {
	vars := []componentVar{
		{Name: "image", Default: "victoriametrics/victoria-logs:v1.55.0"},
		{Name: "retention", Default: "7d"},
		{Name: "max_disk_mb", Default: "8000"},
	}
	// Installed by an older release: its image followed that default.
	vals, ups := releaseValues(vars, map[string]string{"image": "victoriametrics/victoria-logs:v1.26.0", "retention": "30d"},
		map[string]string{"image": "victoriametrics/victoria-logs:v1.26.0", "retention": "7d"})
	if vals["image"] != "victoriametrics/victoria-logs:v1.55.0" || vals["retention"] != "30d" || vals["max_disk_mb"] != "8000" {
		t.Fatalf("values %v", vals)
	}
	if !reflect.DeepEqual(ups, []imageUpdate{{Variable: "image", From: "victoriametrics/victoria-logs:v1.26.0", To: "victoriametrics/victoria-logs:v1.55.0"}}) {
		t.Fatalf("updates %v", ups)
	}
	// Set on purpose: kept.
	if _, ups := releaseValues(vars, map[string]string{"image": "victoriametrics/victoria-logs:v1.30.0"}, map[string]string{"image": "victoriametrics/victoria-logs:v1.26.0"}); ups != nil {
		t.Fatalf("pinned image moved: %v", ups)
	}
	// Installed by hand: the same repository follows, another one is kept.
	if _, ups := releaseValues(vars, map[string]string{"image": "victoriametrics/victoria-logs:v1.26.0"}, nil); len(ups) != 1 {
		t.Fatalf("hand install: %v", ups)
	}
	if _, ups := releaseValues(vars, map[string]string{"image": "ghcr.io/acme/vlogs:1"}, nil); ups != nil {
		t.Fatalf("own image moved: %v", ups)
	}
	// Up to date.
	if _, ups := releaseValues(vars, map[string]string{"image": "victoriametrics/victoria-logs:v1.55.0"}, nil); ups != nil {
		t.Fatalf("current: %v", ups)
	}
}
