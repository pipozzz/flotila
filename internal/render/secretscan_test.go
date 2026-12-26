package render

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/secretscan"
)

func TestSecretScanStepOff(t *testing.T) {
	g := &app.GitSource{Repo: "https://example.com/r.git", SecretScan: &app.SecretScan{Mode: "off"}}
	if secretScanStep(g, "", false) != "" {
		t.Fatal("off: no step")
	}
	a := &app.App{ID: "p--e--web", Source: g, Services: []app.Service{{Name: "web"}}}
	if j := BuildJob(a, "b1", "main", BuildOpts{Registry: "r:5000"}); j.Meta["flotila.secret_scan"] != "" {
		t.Fatal("off: no meta")
	}
	a.Source = &app.GitSource{Repo: "https://example.com/r.git"}
	j := BuildJob(a, "b1", "main", BuildOpts{Registry: "r:5000", ScanBase: "$(rm -rf /)"})
	script := j.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	if j.Meta["flotila.secret_scan"] != "warn" || !strings.Contains(script, "fss()") || strings.Contains(script, "rm -rf /)") {
		t.Fatal("default warn, base checked")
	}
	if strings.Contains(secretScanStep(a.Source, "", false), "${") {
		t.Fatal("Nomad interpolates ${")
	}
}

// TestSecretScanStep runs the step with busybox's applets (the build
// image's tools) on a git repository.
func TestSecretScanStep(t *testing.T) {
	bb, err := exec.LookPath("busybox")
	if err != nil {
		t.Skip("no busybox")
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin := t.TempDir()
	for _, a := range []string{"awk", "sed", "find", "head", "tail", "cut", "tr", "base64", "sha256sum", "rm", "mkdir", "cat", "sh"} {
		os.Symlink(bb, filepath.Join(bin, a))
	}
	os.Symlink(gitBin, filepath.Join(bin, "git"))
	key := strings.Join([]string{"AKIA", "Q3EGTKZ7X5NB2WPL"}, "")
	tok := strings.Join([]string{"ghp_", strings.Repeat("aB3dE5", 6)}, "")
	run := func(t *testing.T, g *app.GitSource, base string, files map[string]string) (string, int) {
		w := t.TempDir()
		src := filepath.Join(w, "src")
		os.MkdirAll(src, 0o755)
		gitc := func(args ...string) string {
			cmd := exec.Command(gitBin, append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
			cmd.Dir = src
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		gitc("init", "-q")
		for p, c := range files {
			os.MkdirAll(filepath.Dir(filepath.Join(src, p)), 0o755)
			os.WriteFile(filepath.Join(src, p), []byte(c), 0o644)
		}
		gitc("add", "-A")
		gitc("commit", "-q", "-m", "x")
		if base == "HEAD~" {
			first := gitc("rev-parse", "HEAD")
			os.WriteFile(filepath.Join(src, "new.env"), []byte("T="+tok+"\n"), 0o644)
			gitc("add", "-A")
			gitc("commit", "-q", "-m", "y")
			gitc("remote", "add", "origin", src)
			base = first
		}
		script := "set -e\nW='" + w + "'\ncd \"$W/src\"\ng() { git \"$@\"; }\n" + secretScanStep(g, base, false) + "\necho done\n"
		cmd := exec.Command(filepath.Join(bin, "sh"), "-c", script)
		cmd.Env = []string{"PATH=" + bin, "HOME=" + w}
		out, err := cmd.CombinedOutput()
		code := 0
		if e, ok := err.(*exec.ExitError); ok {
			code = e.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), key) || strings.Contains(string(out), tok) {
			t.Fatalf("a value in the log:\n%s", out)
		}
		return string(out), code
	}
	files := map[string]string{
		"config/prod.env":    "AWS_ACCESS_KEY_ID=" + key + "\n",
		"README.md":          "hello\n",
		"testdata/fake.env":  "T=" + tok + "\n",
		"bin.dat":            "\x00\x01" + key,
		"odd \"na\tme\\.env": "K=" + key + "\n",
	}
	t.Run("warn", func(t *testing.T) {
		out, code := run(t, &app.GitSource{}, "", files)
		res := secretscan.ParseLog([]byte(out))
		if code != 0 || !strings.Contains(out, "done") || res == nil || res.Summary == nil {
			t.Fatalf("%d\n%s", code, out)
		}
		if len(res.Findings) != 3 || res.Summary.Scanned != 4 || res.Summary.Scope != "all" || res.Summary.Total != 3 || res.Summary.Unreadable != 0 {
			t.Fatalf("%+v %+v\n%s", res.Findings, res.Summary, out)
		}
		for _, f := range res.Findings {
			if f.File == "config/prod.env" && (f.Rule != "aws_access_key" || f.Line != 1 || f.Hash != secretscan.Hash(key) || f.Prefix != "AKIA") {
				t.Fatalf("%+v", f)
			}
		}
	})
	t.Run("block with ignores", func(t *testing.T) {
		g := &app.GitSource{SecretScan: &app.SecretScan{Mode: "block", Ignore: []string{"testdata/"}}}
		out, code := run(t, g, "", files)
		if code != 1 || !strings.Contains(out, secretscan.BlockedLine) || strings.Contains(out, "done") {
			t.Fatalf("%d\n%s", code, out)
		}
		g.SecretScan.Ignore = append(g.SecretScan.Ignore, secretscan.Hash(key))
		out, code = run(t, g, "", files)
		res := secretscan.ParseLog([]byte(out))
		if code != 0 || res == nil || len(res.Findings) != 0 || res.Summary.Ignored != 2 || res.Summary.Excluded != 1 {
			t.Fatalf("%d %+v\n%s", code, res, out)
		}
	})
	t.Run("scan fails", func(t *testing.T) {
		// git grep fails in the step (the setup uses git by its path).
		os.Remove(filepath.Join(bin, "git"))
		os.WriteFile(filepath.Join(bin, "git"), []byte("#!"+bb+" sh\nexit 5\n"), 0o755)
		defer func() { os.Remove(filepath.Join(bin, "git")); os.Symlink(gitBin, filepath.Join(bin, "git")) }()
		out, code := run(t, &app.GitSource{SecretScan: &app.SecretScan{Mode: "block"}}, "", files)
		if code != 1 || !strings.Contains(out, secretscan.FailedLine) {
			t.Fatalf("block: %d\n%s", code, out)
		}
		out, code = run(t, &app.GitSource{}, "", files)
		if code != 0 || !strings.Contains(out, secretscan.FailedLine) || !strings.Contains(out, "done") {
			t.Fatalf("warn: %d\n%s", code, out)
		}
	})
	t.Run("changed files", func(t *testing.T) {
		out, code := run(t, &app.GitSource{}, "HEAD~", files)
		res := secretscan.ParseLog([]byte(out))
		if code != 0 || res == nil || res.Summary.Scope != "changed" || res.Summary.Scanned != 1 || len(res.Findings) != 1 || res.Findings[0].File != "new.env" {
			t.Fatalf("%d %+v\n%s", code, res, out)
		}
	})
}
