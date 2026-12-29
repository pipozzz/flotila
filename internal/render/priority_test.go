package render

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// Nomad preempts only jobs at least 10 below: a database takes the room of
// apps without data, and nothing else takes anyone's.
func TestPriorities(t *testing.T) {
	const gap = 10
	if PriorityData-PriorityApp < gap || PriorityPlatform-PriorityApp >= gap || PriorityData-PriorityPlatform >= gap {
		t.Errorf("app %d, platform %d, data %d", PriorityApp, PriorityPlatform, PriorityData)
	}
	a := &app.App{ID: "a", Services: []app.Service{{Name: "web"}}}
	if appPriority(a) != PriorityApp {
		t.Error("an app without volumes")
	}
	a.Services[0].Volumes = []app.Volume{{Name: "data"}}
	if appPriority(a) != PriorityPlatform {
		t.Error("an app with a volume")
	}
	files, _ := filepath.Glob("../../deploy/jobs/*.nomad.hcl")
	if len(files) < 8 {
		t.Fatalf("job files: %v", files)
	}
	re := regexp.MustCompile(`(?m)^  priority\s*= (\d+)`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := re.FindSubmatch(b); m == nil || string(m[1]) != strconv.Itoa(PriorityPlatform) {
			t.Errorf("%s: priority %q", f, m)
		}
	}
}
