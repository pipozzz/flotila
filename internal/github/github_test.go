package github_test

import (
	"context"
	"net/http/httptest"
	"slices"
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

func TestCompare(t *testing.T) {
	fake := ghtest.New()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	old := github.API
	github.API = srv.URL
	defer func() { github.API = old }()
	ctx := context.Background()
	c := srv.Client()
	conv, err := github.Convert(ctx, c, "good1")
	if err != nil {
		t.Fatal(err)
	}
	app := &github.App{ID: conv.ID, PrivateKey: conv.PEM, HTTP: c}
	fake.Repo("acme/web", "main")
	fake.Install(conv.ID, "acme", "acme/web")
	tok, err := app.RepoToken(ctx, "acme", "web", map[string]string{"contents": "read"})
	if err != nil {
		t.Fatal(err)
	}
	base := ghtest.SHA("acme/web@main")
	one := fake.PutFile("acme/web", "main", "a.txt", "a")
	two := fake.Commit("acme/web", "main", "Fix the login\n\nLonger body.")
	three := fake.CommitFiles("acme/web", "main", "Add a page", "web/page.html", "a.txt")

	cmp, err := github.Compare(ctx, c, tok.Token, "acme", "web", base, three)
	if err != nil {
		t.Fatal(err)
	}
	var shas, msgs []string
	for _, x := range cmp.Commits {
		shas = append(shas, x.SHA)
		msgs = append(msgs, x.Message)
		if x.Author != ghtest.Author || x.Time.IsZero() || x.URL == "" {
			t.Fatalf("commit %+v", x)
		}
	}
	if !slices.Equal(shas, []string{one, two, three}) || !slices.Equal(msgs, []string{"Update a.txt", "Fix the login", "Add a page"}) {
		t.Fatalf("commits %v %v", shas, msgs)
	}
	if cmp.Total != 3 || cmp.Behind != 0 || cmp.URL != "https://github.com/acme/web/compare/"+base+"..."+three {
		t.Fatalf("comparison %+v", cmp)
	}
	if !slices.Equal(cmp.Files, []string{"a.txt", "web/page.html"}) || cmp.FilesPartial {
		t.Fatalf("files %q partial %v", cmp.Files, cmp.FilesPartial)
	}
	if !cmp.Commits[0].Time.Before(cmp.Commits[2].Time) {
		t.Fatalf("not oldest first: %+v", cmp.Commits)
	}
	// A branch name works as head; a rollback is behind.
	if cmp, err := github.Compare(ctx, c, tok.Token, "acme", "web", two, "main"); err != nil || cmp.Total != 1 || cmp.Commits[0].SHA != three {
		t.Fatalf("two...main %+v %v", cmp, err)
	}
	if cmp, err := github.Compare(ctx, c, tok.Token, "acme", "web", three, one); err != nil || cmp.Total != 0 || len(cmp.Commits) != 0 || cmp.Behind != 2 {
		t.Fatalf("rollback %+v %v", cmp, err)
	}
	if _, err := github.Compare(ctx, c, tok.Token, "acme", "web", base, ghtest.SHA("nope")); !github.NotFound(err) {
		t.Fatalf("unknown sha: %v", err)
	}
}

func TestUpsertComment(t *testing.T) {
	fake := ghtest.New()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	old := github.API
	github.API = srv.URL
	defer func() { github.API = old }()
	ctx := context.Background()
	c := srv.Client()
	conv, err := github.Convert(ctx, c, "good1")
	if err != nil {
		t.Fatal(err)
	}
	app := &github.App{ID: conv.ID, PrivateKey: conv.PEM, HTTP: c}
	fake.Repo("acme/web", "main")
	fake.Install(conv.ID, "acme", "acme/web")
	tok, err := app.RepoToken(ctx, "acme", "web", map[string]string{"pull_requests": "write"})
	if err != nil {
		t.Fatal(err)
	}
	if err := github.Comment(ctx, c, tok.Token, "acme", "web", 4, "someone else"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"<!-- m --> one", "<!-- m --> two", "<!-- m --> two"} {
		if err := github.UpsertComment(ctx, c, tok.Token, "acme", "web", 4, "<!-- m -->", body); err != nil {
			t.Fatal(err)
		}
	}
	_, cs := fake.Snapshot()
	if len(cs) != 2 || cs[0].Body != "someone else" || cs[1].Body != "<!-- m --> two" || cs[1].Number != 4 {
		t.Fatalf("comments: %+v", cs)
	}
	if err := github.EditComment(ctx, c, tok.Token, "acme", "web", 99, "x"); !github.NotFound(err) {
		t.Fatalf("edit a missing comment: %v", err)
	}
	fake.PutFile("acme/web", "main", "f.yaml", "a")
	fake.Branch("acme/web", "fix", "main")
	if b, err := github.File(ctx, c, tok.Token, "acme", "web", "f.yaml", "fix"); err != nil || string(b) != "a" {
		t.Fatalf("file of a new branch: %q %v", b, err)
	}
}
