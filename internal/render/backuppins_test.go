package render

import (
	"strings"
	"testing"
)

func TestPinJob(t *testing.T) {
	j := PinJob("shop--prod--db", "r1", true, []string{"abcd1234"}, nil)
	tk := j.TaskGroups[0].Tasks[0]
	s := tk.Config["args"].([]string)[0]
	if *j.ID != "flotila-pin-shop--prod--db" || j.Meta["flotila.req"] != "r1" ||
		!strings.Contains(s, "restic tag --retry-lock 5m --host flotila --add flotila-pinned abcd1234; ") || strings.Contains(s, "COPY_") ||
		strings.Contains(*tk.Templates[0].EmbeddedTmpl, "flotila-pin-") {
		t.Fatalf("pin: %s", s)
	}
	j = PinJob("shop--prod--db", "r2", false, nil, []string{"ef012345", "ab987654"})
	tk = j.TaskGroups[0].Tasks[0]
	s = tk.Config["args"].([]string)[0]
	if !strings.Contains(s, "("+CopyRepoEnv+"restic tag --retry-lock 5m --host flotila --remove flotila-pinned ef012345 ab987654); ") ||
		strings.Contains(s, "restic tag --retry-lock 5m --host flotila --remove flotila-pinned ef") && !strings.Contains(s, CopyRepoEnv) ||
		!strings.Contains(*tk.Templates[0].EmbeddedTmpl, `nomadVarExists "nomad/jobs/flotila-pin-shop--prod--db"`) {
		t.Fatalf("unpin copy: %s", s)
	}
}
