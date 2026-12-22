package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestKeepLogs(t *testing.T) {
	old := &app.ProjectLogs{Exclude: []app.LogExclusion{{Contains: "a"}, {Environment: "staging", Contains: "b"}}}
	if got := keepLogs(nil, old, []string{"production", "staging"}); len(got.Exclude) != 2 {
		t.Fatalf("omitted keeps: %v", got)
	}
	if got := keepLogs(nil, old, []string{"production"}); len(got.Exclude) != 1 || got.Exclude[0].Contains != "a" {
		t.Fatalf("removed environment: %v", got)
	}
	if got := keepLogs(&app.ProjectLogs{}, old, nil); got != nil {
		t.Fatalf("{} removes: %v", got)
	}
	if got := keepLogs(nil, nil, nil); got != nil {
		t.Fatalf("nothing: %v", got)
	}
	in := &app.ProjectLogs{Exclude: []app.LogExclusion{{Regex: "x"}}}
	if got := keepLogs(in, old, nil); got != in {
		t.Fatalf("given: %v", got)
	}
}
