package main

import (
	"encoding/json"
	"testing"
)

func TestMergePatch(t *testing.T) {
	dst := map[string]any{}
	mergePatch(dst, map[string]any{"services": map[string]any{"web": map[string]any{"container": map[string]any{"no_new_privileges": true}}}})
	mergePatch(dst, map[string]any{"services": map[string]any{"web": map[string]any{"headers": map[string]any{"security": map[string]any{}}}}})
	mergePatch(dst, map[string]any{"services": map[string]any{"worker": map[string]any{"container": map[string]any{"no_new_privileges": true}}}})
	b, _ := json.Marshal(dst)
	want := `{"services":{"web":{"container":{"no_new_privileges":true},"headers":{"security":{}}},"worker":{"container":{"no_new_privileges":true}}}}`
	if string(b) != want {
		t.Fatalf("%s", b)
	}
}
