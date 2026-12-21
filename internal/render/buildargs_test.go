package render

import (
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestBuildArgFlags(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	g := &app.GitSource{BuildArgs: map[string]string{"VERSION": "1.2 'x' ${HOME} $(id)", "NODE_ENV": "production"}, BuildSecrets: []string{"NPM_TOKEN"}}
	for b, want := range map[string][]string{
		"dockerfile": {"--opt", "build-arg:NODE_ENV=production", "--opt", "build-arg:VERSION=1.2 'x' ${HOME} $(id)", "--secret", "id=NPM_TOKEN,src=/secrets/build/NPM_TOKEN"},
		"railpack":   {"--secret", "id=NODE_ENV,env=FLOTILA_BUILD_ARG_0", "--secret", "id=VERSION,env=FLOTILA_BUILD_ARG_1", "--secret", "id=NPM_TOKEN,src=/secrets/build/NPM_TOKEN", "VERSION=1.2 'x' ${HOME} $(id)"},
	} {
		script := "B=" + b + "\n" + buildArgFlags(g) + `printf '%s\n' "$@"` + "\n" + `[ "$B" = railpack ] && printf 'VERSION=%s\n' "$FLOTILA_BUILD_ARG_1"` + "\ntrue"
		out, err := exec.Command(sh, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", b, err, out)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var got []string
		for _, l := range lines {
			if !strings.HasPrefix(l, "flotila: ") {
				got = append(got, l)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", b, got, want)
		}
		if !strings.Contains(string(out), "flotila: build arguments NODE_ENV VERSION") || !strings.Contains(string(out), "flotila: build secrets NPM_TOKEN") {
			t.Errorf("%s: no log lines: %s", b, out)
		}
	}
	if s := buildArgFlags(&app.GitSource{}); s != "set --\n" {
		t.Errorf("no args: %q", s)
	}
}

func TestBuildJobSecrets(t *testing.T) {
	for _, b := range []string{app.BuilderDockerfile, app.BuilderRailpack} {
		a := buildApp(b)
		a.Source.BuildArgs = map[string]string{"VERSION": "1.2"}
		a.Source.BuildSecrets = []string{"NPM_TOKEN"}
		job := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000"})
		task := job.TaskGroups[0].Tasks[0]
		script := task.Config["args"].([]string)[0]
		for _, s := range []string{`--secret id=NPM_TOKEN,src=/secrets/build/NPM_TOKEN`, `$SECRET "$@"`, `--env "NPM_TOKEN=$(cat /secrets/build/NPM_TOKEN)"`, `--env "VERSION=$FLOTILA_BUILD_ARG_0"`} {
			if !strings.Contains(script, s) {
				t.Errorf("%s: script misses %q", b, s)
			}
		}
		if sh, err := exec.LookPath("sh"); err == nil {
			if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
				t.Errorf("%s: sh -n: %v %s", b, err, out)
			}
		}
		var tmpl string
		for _, tp := range task.Templates {
			if *tp.DestPath == "secrets/build/NPM_TOKEN" {
				tmpl = *tp.EmbeddedTmpl
			}
		}
		if !strings.Contains(tmpl, `nomadVar "nomad/jobs/flotila-build-shop--prod--web/build"`) || !strings.Contains(tmpl, `eq .K "NPM_TOKEN"`) {
			t.Errorf("%s: secret template %q", b, tmpl)
		}
		if spec, _ := json.Marshal(job); strings.Contains(string(spec), "s3cr3t") {
			t.Error("a secret value in the job")
		}
	}
}
