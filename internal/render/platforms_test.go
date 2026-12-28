package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// The platform check runs against a fake buildctl-daemonless.sh that
// prints `buildctl debug workers` as BuildKit does.
func TestPlatformFlags(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if platformFlags(&app.GitSource{}) != "" {
		t.Fatal("flags without platforms")
	}
	dir := t.TempDir()
	fake := "#!/bin/sh\n[ \"$1 $2\" = 'debug workers' ] || exit 2\nprintf 'ID\\t\\t\\t\\tPLATFORMS\\nabc123\\t\\t\\t\\tlinux/amd64,linux/amd64/v2,linux/arm64,linux/386\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "buildctl-daemonless.sh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(ps ...string) (string, error) {
		script := "set --\n" + platformFlags(&app.GitSource{Platforms: ps}) + `printf '%s\n' "$@"`
		cmd := exec.Command(sh, "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FLOTILA_NODE=n1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("linux/amd64", "linux/arm64")
	if err != nil || !strings.Contains(out, "--opt\nplatform=linux/amd64,linux/arm64\n") || !strings.Contains(out, "flotila: platforms linux/amd64,linux/arm64") {
		t.Fatalf("available: %v %s", err, out)
	}
	out, err = run("linux/amd64", "linux/s390x")
	if err == nil || !strings.Contains(out, "platform linux/s390x is not available on the build node n1") || !strings.Contains(out, "tonistiigi/binfmt") || strings.Contains(out, "platform=") {
		t.Fatalf("missing: %v %s", err, out)
	}
	// linux/amd64/v2 is not linux/amd64's match for a missing linux/arm.
	if out, err := run("linux/arm/v7"); err == nil {
		t.Fatalf("arm/v7: %s", out)
	}
}

func TestBuildJobPlatforms(t *testing.T) {
	a := buildApp(app.BuilderDockerfile)
	job := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000"})
	if _, ok := job.Meta["flotila.platforms"]; ok || strings.Contains(job.TaskGroups[0].Tasks[0].Config["args"].([]string)[0], "platform=") {
		t.Fatal("platforms without source.platforms")
	}
	a.Source.Platforms = []string{"linux/amd64", "linux/arm64"}
	job = BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000"})
	script := job.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	if job.Meta["flotila.platforms"] != "linux/amd64,linux/arm64" || !strings.Contains(script, "--opt platform=linux/amd64,linux/arm64") || !strings.Contains(script, "debug workers") {
		t.Fatalf("meta %v script:\n%s", job.Meta, script)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("sh -n: %v %s", err, out)
		}
	}
}

func TestArchConstraint(t *testing.T) {
	has := func(cs []*api.Constraint) string {
		for _, c := range cs {
			if c.LTarget == "${attr.cpu.arch}" {
				return c.Operand + " " + c.RTarget
			}
		}
		return ""
	}
	a := buildApp("")
	a.Image = "reg:5000/shop--prod--web:b1"
	if c := has(AppJob(a).TaskGroups[0].Constraints); c != "" {
		t.Fatalf("no platforms: %s", c)
	}
	a.ImageArchs = []string{"amd64"} // what the image itself says
	if c := has(AppJob(a).TaskGroups[0].Constraints); c != "= amd64" {
		t.Fatalf("image's architecture: %q", c)
	}
	a.ImageArchs = nil
	b := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000", Archs: []string{"arm64"}, PreferArch: "arm64"})
	if c := has(b.Constraints); c != "= arm64" || len(b.Affinities) != 1 || b.Affinities[0].RTarget != "arm64" {
		t.Fatalf("build: %q %v", c, b.Affinities)
	}
	a.Source.Platforms = []string{"linux/arm64"}
	if c := has(AppJob(a).TaskGroups[0].Constraints); c != "= arm64" {
		t.Fatalf("one: %q", c)
	}
	a.Source.Platforms = []string{"linux/arm64", "linux/amd64", "linux/arm/v7", "linux/arm/v6"}
	if c := has(AppJob(a).TaskGroups[0].Constraints); c != "regexp ^(amd64|arm|arm64)$" {
		t.Fatalf("several: %q", c)
	}
	a.Release = []string{"true"}
	for name, j := range map[string]*api.Job{"release": ReleaseJob(a, "r1"), "run": RunJob(a, Run{ID: "r1", Command: []string{"true"}}),
		"cron": CronJob(a, app.Cron{Name: "nightly", Schedule: "0 3 * * *", Command: []string{"true"}})} {
		if has(j.Constraints) == "" {
			t.Errorf("%s: no arch constraint", name)
		}
	}
	// An image app or a follower (which deploys another app's builds) is not pinned.
	a.Source = nil
	if c := has(AppJob(a).TaskGroups[0].Constraints); c != "" {
		t.Fatalf("image app: %s", c)
	}
}
