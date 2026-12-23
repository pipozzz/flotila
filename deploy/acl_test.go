package deploy

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// hclBlock returns the body of the first top-level block that starts with
// head (e.g. `namespace "flotila-ops"`), "" if there is none.
func hclBlock(src, head string) string {
	i := strings.Index(src, "\n"+head+" {")
	if i < 0 {
		return ""
	}
	rest := src[i+len(head)+3:]
	depth := 1
	for j, r := range rest {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:j]
			}
		}
	}
	return rest
}

// The Raft snapshot job's namespace stays out of the control plane's
// reach: it may read jobs there (the Components page), never register,
// exec, read logs or variables. A job that may save a snapshot holds
// the whole cluster's state.
func TestControlPlanePolicyOps(t *testing.T) {
	b, err := os.ReadFile("acl/flotila-cp.hcl")
	if err != nil {
		t.Fatal(err)
	}
	cp := string(b)
	ops := hclBlock(cp, `namespace "flotila-ops"`)
	if ops == "" {
		t.Fatal(`flotila-cp.hcl: no namespace "flotila-ops" block (the Components page reads the snapshot job there)`)
	}
	caps := regexp.MustCompile(`(?m)^\s*capabilities\s*=\s*\[(.*)\]`).FindStringSubmatch(ops)
	if caps == nil || strings.Contains(ops, "policy") || strings.Contains(ops, "variables") {
		t.Fatalf("flotila-ops block: only capabilities, got %q", ops)
	}
	for _, c := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(caps[1], -1) {
		if c[1] != "list-jobs" && c[1] != "read-job" {
			t.Errorf("flotila-ops: capability %s", c[1])
		}
	}
	for _, bad := range []string{`namespace "*"`, `snapshot-save`, `operator {
  policy = "write"`, `"nomad/jobs/flotila-snapshot"`} {
		if strings.Contains(cp, bad) {
			t.Errorf("flotila-cp.hcl contains %q", bad)
		}
	}
	if op := hclBlock(cp, "operator"); !strings.Contains(op, `policy = "read"`) {
		t.Errorf("operator block %q", op)
	}
}

// The snapshot job saves with its workload identity (policy
// flotila-snapshot, operator snapshot-save only); install.sh never stores
// a token in flotila-system and moves an older job out of it.
func TestSnapshotJobNoManagementToken(t *testing.T) {
	pol, err := os.ReadFile("acl/flotila-snapshot.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if op := hclBlock(string(pol), "operator"); !strings.Contains(op, `capabilities = ["snapshot-save"]`) || strings.Contains(op, "policy") {
		t.Errorf("flotila-snapshot.hcl operator block %q", op)
	}
	if strings.Contains(string(pol), `namespace "`) || strings.Contains(string(pol), `"write"`) {
		t.Error("flotila-snapshot.hcl grants more than snapshot-save")
	}
	repo, err := os.ReadFile("acl/flotila-snapshot-repo.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(repo), "operator") || strings.Contains(string(repo), `"write"`) || !strings.Contains(string(repo), `path "nomad/jobs" { capabilities = ["read"] }`) {
		t.Errorf("flotila-snapshot-repo.hcl: %s", repo)
	}
	job, err := Jobs.ReadFile("jobs/snapshot.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`namespace   = "flotila-ops"`, "identity {", `nomadVar "nomad/jobs@flotila-system"`} {
		if !strings.Contains(string(job), want) {
			t.Errorf("snapshot.nomad.hcl lacks %q", want)
		}
	}
	inst, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(inst), "\n") {
		if strings.Contains(l, "nomad var put") && strings.Contains(l, "flotila-system") && strings.Contains(l, "flotila-snapshot") {
			t.Errorf("install.sh writes the snapshot job's variable in flotila-system: %s", strings.TrimSpace(l))
		}
	}
	for _, want := range []string{"-job flotila-snapshot -group snapshot -task save", "-job flotila-snapshot -group snapshot -task restic", "nomad var purge -namespace flotila-system nomad/jobs/flotila-snapshot", "nomad job stop -purge -namespace flotila-system flotila-snapshot"} {
		if !strings.Contains(string(inst), want) {
			t.Errorf("install.sh lacks %q", want)
		}
	}
}
