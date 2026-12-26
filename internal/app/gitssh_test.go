package app

import (
	"strings"
	"testing"
)

func TestParseSSHRepo(t *testing.T) {
	ok := map[string]SSHRepo{
		"git@bitbucket.org:team/repo.git":            {User: "git", Host: "bitbucket.org", Port: 22, Path: "team/repo.git"},
		"git@ssh.dev.azure.com:v3/org/proj/repo":     {User: "git", Host: "ssh.dev.azure.com", Port: 22, Path: "v3/org/proj/repo"},
		"ssh://git@git.example.com:2222/srv/app.git": {User: "git", Host: "git.example.com", Port: 2222, Path: "/srv/app.git"},
		"ssh://git.example.com/app.git":              {User: "git", Host: "git.example.com", Port: 22, Path: "/app.git"},
		"ssh://deploy@[2001:db8::1]:22/r.git":        {User: "deploy", Host: "2001:db8::1", Port: 22, Path: "/r.git"},
		"gitea@10.0.0.5:/home/git/r.git":             {User: "gitea", Host: "10.0.0.5", Port: 22, Path: "/home/git/r.git"},
	}
	for in, want := range ok {
		if !IsSSHRepo(in) {
			t.Errorf("%s: not seen as SSH", in)
		}
		got, err := ParseSSHRepo(in)
		if err != nil || got != want {
			t.Errorf("%s: %+v %v, want %+v", in, got, err, want)
		}
	}
	bad := []string{
		"ssh://git@host", "ssh://git@host/", "ssh://git:pw@host/r.git", "git@host:r';rm -rf /;'.git",
		"git@-oProxyCommand=x:r.git", "ssh://git@host:99999/r.git", "git@host:../etc/passwd", "ssh://g it@host/r",
		"git@host:r.git?x=1", "git@host:r$(id).git", "-oProxyCommand=x@host:r.git", "git@host:-x", "ssh://git@host/-x",
	}
	for _, in := range bad {
		if _, err := ParseSSHRepo(in); err == nil {
			t.Errorf("%s: accepted", in)
		}
	}
	for _, in := range []string{"https://github.com/a/b", "http://x/y", "file:///tmp/r", ""} {
		if IsSSHRepo(in) {
			t.Errorf("%s: seen as SSH", in)
		}
	}
	if r, _ := ParseSSHRepo("ssh://git@h:2222/r"); r.KnownHostsName() != "[h]:2222" || r.Addr() != "h:2222" {
		t.Errorf("%s %s", r.KnownHostsName(), r.Addr())
	}
}

const testHostKey = "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

func TestValidateSSHSource(t *testing.T) {
	mk := func(g GitSource) []error {
		a := &App{Name: "web", Source: &g}
		a.Defaults()
		return a.Source.validateSSH()
	}
	if errs := mk(GitSource{Repo: "git@github.com:a/b.git"}); len(errs) != 0 {
		t.Fatal(errs)
	}
	if errs := mk(GitSource{Repo: "git@github.com:a/b.git", Token: "x"}); len(errs) != 1 {
		t.Fatal(errs)
	}
	if errs := mk(GitSource{Repo: "git@github.com:a/b.git", KnownHosts: "# c\ngithub.com ssh-ed25519 " + testHostKey + "\n"}); len(errs) != 0 {
		t.Fatal(errs)
	}
	errs := mk(GitSource{Repo: "git@github.com:a/b.git", KnownHosts: "gitlab.com ssh-ed25519 " + testHostKey})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "no key for github.com") {
		t.Fatal(errs)
	}
	if errs := mk(GitSource{Repo: "git@github.com:a/b.git", KnownHosts: "github.com ssh-ed25519 AAAAnope"}); len(errs) != 1 {
		t.Fatal(errs)
	}
	if errs := mk(GitSource{Repo: "git@github.com:a/b.git", KnownHosts: "|1|abc= ssh-ed25519 " + testHostKey}); len(errs) != 1 {
		t.Fatal(errs)
	}
	if errs := mk(GitSource{Repo: "https://github.com/a/b", KnownHosts: "github.com ssh-ed25519 " + testHostKey}); len(errs) != 1 {
		t.Fatal(errs)
	}
	keys, err := ParseKnownHosts("github.com,1.2.3.4 ssh-ed25519 " + testHostKey + " comment\n\n")
	if err != nil || len(keys) != 1 || keys[0].Type != "ssh-ed25519" || !strings.HasPrefix(keys[0].Fingerprint, "SHA256:") || len(keys[0].Hosts) != 2 {
		t.Fatal(keys, err)
	}
}
