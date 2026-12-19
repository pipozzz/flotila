package github_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/github/ghtest"
)

func TestApp(t *testing.T) {
	fake := ghtest.New()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	old := github.API
	github.API = srv.URL
	defer func() { github.API = old }()
	ctx := context.Background()
	c := srv.Client()

	if _, err := github.Convert(ctx, c, "bad"); !github.NotFound(err) {
		t.Fatalf("bad code: %v", err)
	}
	conv, err := github.Convert(ctx, c, "good1")
	if err != nil {
		t.Fatal(err)
	}
	app := &github.App{ID: conv.ID, PrivateKey: conv.PEM, HTTP: c}
	fake.Repo("acme/web", "main", "dev")
	fake.Repo("acme/api", "main")
	fake.Repo("acme/secret", "main")
	fake.Install(conv.ID, "acme", "acme/web", "acme/api")

	insts, err := app.Installations(ctx)
	if err != nil || len(insts) != 1 || insts[0].Account != "acme" {
		t.Fatalf("installations %v %v", insts, err)
	}
	repos, err := app.Repos(ctx)
	if err != nil || len(repos) != 2 || repos[0].FullName != "acme/api" {
		t.Fatalf("repos %v %v", repos, err)
	}
	if _, err := app.RepoToken(ctx, "acme", "secret", nil); err == nil {
		t.Fatal("token for a repository the app cannot see")
	}
	tok, err := app.RepoToken(ctx, "acme", "web", map[string]string{"contents": "read"})
	if err != nil {
		t.Fatal(err)
	}
	headSHA := fake.PutFile("acme/web", "main", "deploy/flotila.yaml", "project: web\n")
	for _, ref := range []string{"main", headSHA} {
		if b, err := github.File(ctx, c, tok.Token, "acme", "web", "deploy/flotila.yaml", ref); err != nil || string(b) != "project: web\n" {
			t.Fatalf("file at %s: %q %v", ref, b, err)
		}
	}
	if h, err := github.Commit(ctx, c, tok.Token, "acme", "web", "main"); err != nil || h != headSHA {
		t.Fatalf("head after the file: %s %v", h, err)
	}
	if _, err := github.File(ctx, c, tok.Token, "acme", "web", "nope.yaml", "main"); !github.NotFound(err) {
		t.Fatalf("missing file: %v", err)
	}
	if b, err := github.Branches(ctx, c, tok.Token, "acme", "web"); err != nil || len(b) != 2 {
		t.Fatalf("branches %v %v", b, err)
	}
	if _, err := github.Branches(ctx, c, tok.Token, "acme", "api"); !github.NotFound(err) {
		t.Fatalf("a token for acme/web read acme/api: %v", err)
	}
	sha, err := github.Commit(ctx, c, tok.Token, "acme", "web", "dev")
	if err != nil || sha != ghtest.SHA("acme/web@dev") {
		t.Fatalf("commit %q %v", sha, err)
	}
	if err := github.Status(ctx, c, tok.Token, "acme", "web", sha, "pending", "flotila/web", "Building", ""); err != nil {
		t.Fatal(err)
	}
	if st, _ := fake.Snapshot(); len(st) != 1 || st[0].State != "pending" {
		t.Fatalf("statuses %v", st)
	}
	bad := &github.App{ID: conv.ID, PrivateKey: "nope", HTTP: c}
	if _, err := bad.Installations(ctx); err == nil {
		t.Fatal("bad key accepted")
	}
}

func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/web":      "acme/web",
		"https://github.com/acme/web.git":  "acme/web",
		"https://github.com/acme/web.js/":  "acme/web.js",
		"https://github.com/acme":          "",
		"git@github.com:acme/web.git":      "",
		"https://github.com/acme/web/tree": "",
	} {
		o, r, ok := github.ParseRepo(in)
		got := ""
		if ok {
			got = o + "/" + r
		}
		if got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
