package deploy

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Nomad interpolates a task's config again when it starts the task, so a
// shell expansion like "$${VAR:-x}" (a literal "${VAR:-x}" after the job is
// parsed) fails the task with "Extra characters after interpolation
// expression". In args, command and entrypoint only Nomad's own variables
// may follow "${".
func TestJobConfigInterpolation(t *testing.T) {
	line := regexp.MustCompile(`^\s*(args|command|entrypoint)\s*=`)
	expr := regexp.MustCompile(`\$\$\{([^}]*)\}`)
	nomadVar := regexp.MustCompile(`^(attr|node|meta|env|NOMAD_)[A-Za-z0-9_.\-\[\]"]*$`)
	files, err := fs.Glob(Jobs, "jobs/*.nomad.hcl")
	if err != nil || len(files) == 0 {
		t.Fatalf("job files: %v %v", files, err)
	}
	for _, f := range files {
		b, err := fs.ReadFile(Jobs, f)
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(b), "\n") {
			if !line.MatchString(l) {
				continue
			}
			for _, m := range expr.FindAllStringSubmatch(l, -1) {
				if !nomadVar.MatchString(m[1]) {
					t.Errorf("%s:%d: %q is not a Nomad variable: Nomad would interpolate it when the task starts", f, i+1, "${"+m[1]+"}")
				}
			}
		}
	}
}
