package app

import (
	"strings"
	"testing"
	"time"
)

func TestPreviewDataValidate(t *testing.T) {
	ok := []PreviewData{
		{DB: "main", Mode: "backup"},
		{DB: "cache", Mode: "empty"},
		{DB: "search", Mode: "backup", MaxAge: "36h"},
		{DB: "events", Mode: "seed", App: "api", Command: []string{"npm", "run", "seed"}},
		{Mode: "volumes", App: "files", MaxAge: "2d", SkipServices: []string{"cache"}},
		{Mode: "volumes", App: "api"}, // an app may also seed a database
	}
	if errs := validatePreviewData(ok); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, c := range []struct {
		d    PreviewData
		want string
	}{
		{PreviewData{DB: "main", Mode: "copy"}, "mode"},
		{PreviewData{DB: "Main", Mode: "backup"}, "addon name"},
		{PreviewData{DB: "main", Mode: "seed", Command: []string{"x"}}, "seed needs app"},
		{PreviewData{DB: "main", Mode: "seed", App: "api"}, "seed needs a command"},
		{PreviewData{DB: "main", Mode: "backup", App: "api"}, "app is for modes seed and volumes"},
		{PreviewData{DB: "main", Mode: "backup", MaxAge: "soon"}, "max_age"},
		{PreviewData{DB: "main", Mode: "backup", MaxAge: "120d"}, "at most 90d"},
		{PreviewData{DB: "main", Mode: "empty", MaxAge: "7d"}, "max_age is for modes backup and volumes"},
		{PreviewData{DB: "main", Mode: "volumes", App: "files"}, "takes an app, not an addon"},
		{PreviewData{Mode: "volumes"}, "volumes needs app"},
		{PreviewData{DB: "main", Mode: "backup", SkipServices: []string{"web"}}, "skip_services is for mode volumes"},
		{PreviewData{Mode: "volumes", App: "files", Command: []string{"x"}}, "command for seed"},
	} {
		errs := validatePreviewData([]PreviewData{c.d})
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.d, errs, c.want)
		}
	}
	if errs := validatePreviewData([]PreviewData{{DB: "a", Mode: "empty"}, {DB: "a", Mode: "backup"}}); len(errs) == 0 {
		t.Error("a database twice passed")
	}
}

func TestPreviewDataAge(t *testing.T) {
	if a := (&PreviewData{}).Age(); a != 7*24*time.Hour {
		t.Fatal(a)
	}
	if a := (&PreviewData{MaxAge: "2d"}).Age(); a != 48*time.Hour {
		t.Fatal(a)
	}
	if a := (&PreviewData{MaxAge: "90m"}).Age(); a != 90*time.Minute {
		t.Fatal(a)
	}
}

func TestParseEnvTTL(t *testing.T) {
	for in, want := range map[string]time.Duration{"10m": 10 * time.Minute, "8h": 8 * time.Hour, "3d": 72 * time.Hour, "30d": 720 * time.Hour} {
		if d, err := ParseEnvTTL(in); err != nil || d != want {
			t.Errorf("%s: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"", "5m", "31d", "x", "-1h"} {
		if _, err := ParseEnvTTL(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
