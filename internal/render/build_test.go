package render

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

func buildApp(builder string) *app.App {
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web",
		Source:   &app.GitSource{Repo: "https://github.com/acme/web", Context: "svc/web/", Builder: builder},
		Services: []app.Service{{Name: "web", Port: 3000}}}
	a.Defaults()
	return a
}

func TestBuildScript(t *testing.T) {
	for _, b := range []string{"", app.BuilderDockerfile, app.BuilderRailpack} {
		a := buildApp(b)
		job := BuildJob(a, "b1", "v1.2", BuildOpts{Registry: "reg:5000"})
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
		want := b
		if b == "" {
			want = app.BuilderAuto
		}
		for _, s := range []string{
			"git remote add origin 'https://github.com/acme/web.git'",
			"fetch -q --depth 1 origin 'v1.2'",
			`echo "flotila-commit-time: $(git log -1 --format=%ct)"`,
			`CTX="$W/src/svc/web"`,
			"B='" + want + "'",
			"--opt 'filename=Dockerfile'",
			"railpack-frontend:v" + RailpackVersion,
			railpackAMD64, railpackARM64,
			"--output 'type=image,name=reg:5000/shop--prod--web:b1,push=true'",
			// The builder's input digest, for the build's provenance.
			`echo "` + BuildInputMark + `dockerfile $(sha256sum "$CTX/Dockerfile" | cut -d' ' -f1)"`,
			`echo "` + BuildInputMark + `railpack $(sha256sum "$W/plan/railpack-plan.json" | cut -d' ' -f1)"`,
		} {
			if !strings.Contains(script, s) {
				t.Errorf("builder %q: script misses %q", b, s)
			}
		}
		if sh, err := exec.LookPath("sh"); err == nil {
			if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
				t.Errorf("builder %q: sh -n: %v %s", b, err, out)
			}
		}
	}
}

func TestSourcePort(t *testing.T) {
	a := buildApp("")
	a.Image = "reg:5000/shop--prod--web:b1"
	task := AppJob(a).TaskGroups[0].Tasks[0]
	if task.Env["PORT"] != "3000" {
		t.Fatalf("PORT = %q", task.Env["PORT"])
	}
	a.Source = nil
	if task := AppJob(a).TaskGroups[0].Tasks[0]; task.Env["PORT"] != "" {
		t.Fatalf("image app got PORT %q", task.Env["PORT"])
	}
}

func TestUploadBuildScript(t *testing.T) {
	a := buildApp("")
	job := UploadBuildJob(a, "b2", "upload:0123456789ab", "http://10.0.0.5:24312/api/sources/tok", BuildOpts{Registry: "reg:5000", By: "ana"})
	if job.Meta["flotila.ref"] != "upload:0123456789ab" || job.Meta["flotila.build"] != "b2" || job.Meta["flotila.by"] != "ana" {
		t.Fatalf("meta %v", job.Meta)
	}
	if _, ok := BuildJob(a, "b3", "main", BuildOpts{Registry: "reg:5000"}).Meta["flotila.by"]; ok {
		t.Fatal("a build nobody started names a user")
	}
	script := job.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	for _, s := range []string{"unset GIT_TOKEN", "wget -q -O \"$W/src.tar.gz\" 'http://10.0.0.5:24312/api/sources/tok'", `CTX="$W/src/svc/web"`, "B='auto'"} {
		if !strings.Contains(script, s) {
			t.Errorf("script misses %q", s)
		}
	}
	if strings.Contains(script, "git remote") || strings.Contains(script, "%!") {
		t.Errorf("script:\n%s", script)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v %s", err, out)
		}
	}
	if git := BuildJob(a, "b1", "v1.2", BuildOpts{Registry: "reg:5000"}).TaskGroups[0].Tasks[0].Config["args"].([]string)[0]; strings.Contains(git, "%!") {
		t.Errorf("git script:\n%s", git)
	}
}

func TestBuilderValidate(t *testing.T) {
	a := buildApp("buildpacks")
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "source.builder") {
		t.Fatalf("err = %v", err)
	}
	if err := buildApp("railpack").Validate(); err != nil {
		t.Fatal(err)
	}
}

// The config file block of the build script, run with sh in a directory
// with and without the file.
func TestBuildScriptRepoConfig(t *testing.T) {
	a := buildApp("")
	if strings.Contains(BuildJob(a, "b1", "main", BuildOpts{Registry: "reg"}).TaskGroups[0].Tasks[0].Config["args"].([]string)[0], RepoConfigMark) {
		t.Fatal("config block without config_path")
	}
	a.Source.ConfigPath = "deploy/flotila.yaml"
	script := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg"}).TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	i := strings.Index(script, "if [ -f 'deploy/flotila.yaml' ]")
	j := strings.Index(script[i:], "\nfi") + i + 3
	if i < 0 || j < i {
		t.Fatalf("no config block:\n%s", script)
	}
	block := script[i:j]
	run := func(dir string) string {
		cmd := exec.Command("sh", "-c", block)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	dir := t.TempDir()
	if got := run(dir); got != RepoConfigNone {
		t.Fatalf("without the file: %q", got)
	}
	os.MkdirAll(filepath.Join(dir, "deploy"), 0o755)
	content := strings.Repeat("services:\n  - name: web\n    health_path: /up\n", 40)
	os.WriteFile(filepath.Join(dir, "deploy/flotila.yaml"), []byte(content), 0o644)
	got := run(dir)
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, RepoConfigMark))
	if !strings.HasPrefix(got, RepoConfigMark) || err != nil || string(b) != content || strings.Contains(got, "\n") {
		t.Fatalf("with the file: %q %v", got, err)
	}
	os.WriteFile(filepath.Join(dir, "deploy/flotila.yaml"), make([]byte, app.MaxRepoConfig+1), 0o644)
	cmd := exec.Command("sh", "-c", block)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "larger than 64 KiB") {
		t.Fatalf("too large: %v %s", err, out)
	}
}

// TestBuildCacheFrom: a preview's build imports its source app's cache
// too, and exports only its own.
func TestBuildCacheFrom(t *testing.T) {
	script := func(o BuildOpts) string {
		o.Registry, o.CacheFrom = "reg:5000", "shop--staging--web"
		return BuildJob(buildApp(app.BuilderDockerfile), "b1", "main", o).TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	}
	from := "type=registry,ref=reg:5000/shop--staging--web:buildcache"
	if s := script(BuildOpts{}); !strings.Contains(s, "--import-cache "+from) || strings.Contains(s, "--export-cache "+from) ||
		!strings.Contains(s, "--import-cache type=registry,ref=reg:5000/shop--prod--web:buildcache") {
		t.Errorf("caches: %s", s)
	}
	if strings.Contains(script(BuildOpts{NoCache: true}), "--import-cache "+from) {
		t.Error("imported although without the cache")
	}
}

func TestBuildCache(t *testing.T) {
	off := false
	for _, c := range []struct {
		cache            *bool
		noCache          bool
		insecure         bool
		mode             string
		export, imp, sec bool
	}{
		{nil, false, false, "registry", true, true, false},
		{nil, true, true, "fresh", true, false, true},
		{&off, false, false, "off", false, false, false},
		{&off, true, false, "off", false, false, false},
	} {
		a := buildApp(app.BuilderDockerfile)
		a.Source.Cache = c.cache
		job := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000/", NoCache: c.noCache, Insecure: c.insecure})
		if job.Meta["flotila.cache"] != c.mode {
			t.Errorf("%+v: meta %q", c, job.Meta["flotila.cache"])
		}
		script := job.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
		ref := "type=registry,ref=reg:5000/shop--prod--web:buildcache"
		if got := strings.Contains(script, "--export-cache "+ref+",mode=max"); got != c.export {
			t.Errorf("%+v: export %v", c, got)
		}
		if got := strings.Contains(script, "--import-cache "+ref); got != c.imp {
			t.Errorf("%+v: import %v", c, got)
		}
		if got := strings.Contains(script, "registry.insecure=true,") || strings.Contains(script, ",registry.insecure=true'"); got != c.sec {
			t.Errorf("%+v: insecure %v", c, got)
		}
		if n := strings.Count(script, "$CACHE $SECRET"); n != 3 {
			t.Errorf("%+v: $CACHE in %d buildctl calls", c, n)
		}
		if sh, err := exec.LookPath("sh"); err == nil {
			if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
				t.Errorf("%+v: sh -n: %v %s", c, err, out)
			}
		}
	}
}

// The build prints its Dockerfile and a Railpack plan's images for the
// base image updates.
func TestBuildScriptBases(t *testing.T) {
	script := BuildJob(buildApp(app.BuilderAuto), "b1", "main", BuildOpts{Registry: "reg"}).TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	line := func(prefix string) string {
		i := strings.Index(script, prefix)
		if i < 0 {
			t.Fatalf("no %q in:\n%s", prefix, script)
		}
		return script[i : i+strings.Index(script[i:], "\n")]
	}
	dir := t.TempDir()
	df := "FROM golang:1.23 AS build\nFROM alpine:3.20\n"
	os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(df), 0o644)
	os.WriteFile(filepath.Join(dir, "big"), make([]byte, 70000), 0o644)
	os.MkdirAll(filepath.Join(dir, "plan"), 0o755)
	os.WriteFile(filepath.Join(dir, "plan/railpack-plan.json"), []byte(`{"steps":[{"inputs":[{"image": "ghcr.io/railwayapp/railpack-builder:latest"}]},{"inputs":[{"step":"x"}]}],
"deploy":{"base":{"image":"ghcr.io/railwayapp/railpack-runtime:latest"}},"x":{"image": "ghcr.io/railwayapp/railpack-builder:latest"}}`), 0o644)
	sh := line("fdf() {") + "\nfdf Dockerfile\nfdf big\nW=.\n" + line("grep -o '\"image\"")
	cmd := exec.Command("sh", "-c", sh)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 4 {
		t.Fatalf("output: %q", out)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(lines[0], DockerfileMark))
	if !strings.HasPrefix(lines[0], DockerfileMark) || err != nil || string(b) != df {
		t.Fatalf("dockerfile line: %q", lines[0])
	}
	if !strings.Contains(lines[1], "too large") ||
		lines[2] != BaseImageMark+"ghcr.io/railwayapp/railpack-builder:latest" || lines[3] != BaseImageMark+"ghcr.io/railwayapp/railpack-runtime:latest" {
		t.Fatalf("output: %q", lines)
	}
	if !strings.Contains(script, `fdf "$W/static/Dockerfile"`) || !strings.Contains(script, `fdf "$CTX/Dockerfile"`) {
		t.Fatal("fdf calls")
	}
}

func TestBuildOverSSH(t *testing.T) {
	a := buildApp("")
	a.Source.Repo = "ssh://git@git.example.com:2222/acme/web.git"
	job := BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000"})
	task := job.TaskGroups[0].Tasks[0]
	script := task.Config["args"].([]string)[0]
	for _, s := range []string{
		"export GIT_SSH_COMMAND='ssh -F /dev/null -i /secrets/ssh/key -o IdentitiesOnly=yes -o UserKnownHostsFile=/secrets/ssh/known_hosts",
		"-o StrictHostKeyChecking=yes -o BatchMode=yes",
		"git remote add origin 'ssh://git@git.example.com:2222/acme/web.git'",
	} {
		if !strings.Contains(script, s) {
			t.Errorf("script misses %q", s)
		}
	}
	if strings.Contains(script, "StrictHostKeyChecking=no") || strings.Contains(script, "accept-new") {
		t.Error("host key checking is not strict")
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("sh -n: %v %s", err, out)
		}
	}
	var key, kh bool
	for _, tp := range task.Templates {
		switch *tp.DestPath {
		case "secrets/ssh/key":
			key = *tp.Perms == "0600" && *tp.Uid == BuildUID && strings.Contains(*tp.EmbeddedTmpl, `"`+BuildSecretsPath(a.ID)+`"`) && strings.Contains(*tp.EmbeddedTmpl, `"`+SSHKeyItem+`"`)
		case "secrets/ssh/known_hosts":
			kh = strings.Contains(*tp.EmbeddedTmpl, `"`+SSHKnownHostsItem+`"`)
		}
	}
	if !key || !kh {
		t.Errorf("templates: key %v known_hosts %v", key, kh)
	}
	// An https repository and an upload get neither.
	for _, j := range []*api.Job{BuildJob(buildApp(""), "b1", "main", BuildOpts{}), UploadBuildJob(a, "b2", "upload:x", "http://cp/u", BuildOpts{})} {
		for _, tp := range j.TaskGroups[0].Tasks[0].Templates {
			if strings.HasPrefix(*tp.DestPath, "secrets/ssh/") {
				t.Errorf("%s: %s", *j.ID, *tp.DestPath)
			}
		}
		if strings.Contains(j.TaskGroups[0].Tasks[0].Config["args"].([]string)[0], "GIT_SSH_COMMAND") {
			t.Errorf("%s: GIT_SSH_COMMAND", *j.ID)
		}
	}
}
