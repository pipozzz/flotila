package gitforge_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/gitforge/forgetest"
)

func TestForges(t *testing.T) {
	ctx := context.Background()
	for _, kind := range gitforge.Kinds {
		t.Run(kind, func(t *testing.T) {
			fake := forgetest.New(kind, "tok", "ann")
			full := "acme/shop"
			if kind == gitforge.GitLab {
				full = "acme/web/shop" // subgroups
			}
			fake.Repo(full, "main", "feature")
			fake.Repo("acme/other", "main")
			hs := httptest.NewServer(fake)
			defer hs.Close()

			if _, err := gitforge.New(kind, hs.URL, "wrong").User(ctx); err == nil {
				t.Fatal("a wrong token works")
			}
			f := gitforge.New(kind, hs.URL+"/", "tok")
			if u, err := f.User(ctx); err != nil || u != "ann" {
				t.Fatalf("user: %q %v", u, err)
			}
			rs, err := f.Repos(ctx, "")
			if err != nil || len(rs) != 2 || rs[1].FullName != full || rs[1].DefaultBranch != "main" {
				t.Fatalf("repos: %+v %v", rs, err)
			}
			fake.PutFile(full, "main", "deploy/flotila.yaml", "project: shop\n")
			sha, err := f.Commit(ctx, full, "main")
			if err != nil {
				t.Fatal(err)
			}
			for _, ref := range []string{"main", sha} {
				if b, err := f.File(ctx, full, "deploy/flotila.yaml", ref); err != nil || string(b) != "project: shop\n" {
					t.Fatalf("file at %s: %q %v", ref, b, err)
				}
			}
			if _, err := f.File(ctx, full, "nope.yaml", "main"); !gitforge.NotFound(err) {
				t.Fatalf("missing file: %v", err)
			}
			if bs, err := f.Branches(ctx, full); err != nil || !slices.Equal(bs, []string{"main", "feature"}) {
				t.Fatalf("branches: %v %v", bs, err)
			}
			if sha, err := f.Commit(ctx, full, "feature"); err != nil || sha != forgetest.SHA(full+"@feature") {
				t.Fatalf("commit: %s %v", sha, err)
			}
			if _, err := f.Commit(ctx, full, "nope"); !gitforge.NotFound(err) {
				t.Fatalf("missing ref: %v", err)
			}
			if err := f.Status(ctx, full, "abc", "pending", "flotila/prod/web", "Building", ""); err != nil {
				t.Fatal(err)
			}
			if err := f.Comment(ctx, full, 7, "hi"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := f.EnsureHook(ctx, full, "https://f.example/hooks/git/gl", "sec"); err != nil {
					t.Fatal(err)
				}
			}
			sts, cs, hooks := fake.Snapshot()
			want := "pending"
			if kind == gitforge.GitLab {
				want = "running"
			}
			if len(sts) != 1 || sts[0].State != want || sts[0].Context != "flotila/prod/web" || sts[0].Repo != full {
				t.Fatalf("statuses: %+v", sts)
			}
			if len(cs) != 1 || cs[0].Number != 7 || len(hooks) != 1 || hooks[0].Secret != "sec" {
				t.Fatalf("comments %+v hooks %+v", cs, hooks)
			}

			for in, want := range map[string]string{
				hs.URL + "/" + full:          full,
				hs.URL + "/" + full + ".git": full,
				hs.URL + "/acme":             "",
				"https://elsewhere/acme/x":   "",
				hs.URL + "/acme/../x":        "",
			} {
				if got, ok := f.ParseRepo(in); got != want || ok != (want != "") {
					t.Errorf("ParseRepo(%s) = %q %v, want %q", in, got, ok, want)
				}
			}
		})
	}
}
