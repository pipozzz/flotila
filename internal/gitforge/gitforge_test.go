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
			// One comment per marker: added once, then replaced.
			for i, body := range []string{"<!-- m --> one", "<!-- m --> two", "<!-- m --> two"} {
				if err := f.UpsertComment(ctx, full, 8, "<!-- m -->", body); err != nil {
					t.Fatalf("upsert %d: %v", i, err)
				}
			}
			if err := f.UpsertComment(ctx, full, 9, "<!-- m -->", "<!-- m --> other request"); err != nil {
				t.Fatal(err)
			}
			if _, cs, _ := fake.Snapshot(); len(cs) != 3 || cs[1].Number != 8 || cs[1].Body != "<!-- m --> two" || cs[2].Number != 9 {
				t.Fatalf("upserted comments: %+v", cs)
			}
			if ns, err := f.Comments(ctx, full, 8); err != nil || len(ns) != 1 || ns[0].ID != 2 {
				t.Fatalf("comments: %+v %v", ns, err)
			}
			if err := f.EditComment(ctx, full, 8, 99, "x"); !gitforge.NotFound(err) {
				t.Fatalf("edit a missing comment: %v", err)
			}
			if sha := fake.Branch(full, "fix", "main"); sha == "" {
				t.Fatal("branch")
			}
			if b, err := f.File(ctx, full, "deploy/flotila.yaml", "fix"); err != nil || string(b) != "project: shop\n" {
				t.Fatalf("file of a new branch: %q %v", b, err)
			}
			sts, cs, hooks := fake.Snapshot()
			cs = cs[:1]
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

func TestCompare(t *testing.T) {
	ctx := context.Background()
	for _, kind := range gitforge.Kinds {
		t.Run(kind, func(t *testing.T) {
			fake := forgetest.New(kind, "tok", "ann")
			full := "acme/shop"
			if kind == gitforge.GitLab {
				full = "acme/web/shop"
			}
			fake.Repo(full, "main")
			fake.PutFile(full, "main", "a.txt", "a")
			hs := httptest.NewServer(fake)
			defer hs.Close()
			f := gitforge.New(kind, hs.URL, "tok")

			base := forgetest.SHA(full + "@main")
			one := fake.Commit(full, "main", "Fix the login\n\nLonger body.")
			two := fake.CommitFiles(full, "main", "Add a page", "web/page.html")
			three := fake.CommitFiles(full, "main", "Bump deps", "go.mod", "web/page.html")
			if h, err := f.Commit(ctx, full, "main"); err != nil || h != three {
				t.Fatalf("head %s %v", h, err)
			}
			if b, err := f.File(ctx, full, "a.txt", three); err != nil || string(b) != "a" {
				t.Fatalf("file at the new head: %q %v", b, err)
			}

			cmp, err := f.Compare(ctx, full, base, three)
			if err != nil {
				t.Fatal(err)
			}
			var shas, msgs []string
			for _, x := range cmp.Commits {
				shas = append(shas, x.SHA)
				msgs = append(msgs, x.Message)
				if x.Author != forgetest.Author || x.Time.IsZero() || x.URL == "" {
					t.Fatalf("commit %+v", x)
				}
			}
			if !slices.Equal(shas, []string{one, two, three}) || !slices.Equal(msgs, []string{"Fix the login", "Add a page", "Bump deps"}) {
				t.Fatalf("commits %v %v", shas, msgs)
			}
			wantURL := hs.URL + "/" + full + "/compare/" + base + "..." + three
			if kind == gitforge.GitLab {
				wantURL = hs.URL + "/" + full + "/-/compare/" + base + "..." + three
			}
			if slices.Sort(cmp.Files); !slices.Equal(cmp.Files, []string{"go.mod", "web/page.html"}) || cmp.FilesPartial {
				t.Fatalf("files %q partial %v", cmp.Files, cmp.FilesPartial)
			}
			if cmp.Total != 3 || cmp.URL != wantURL {
				t.Fatalf("comparison total %d url %s, want %s", cmp.Total, cmp.URL, wantURL)
			}
			// A branch as head: oldest first by time.
			if cmp, err := f.Compare(ctx, full, one, "main"); err != nil || len(cmp.Commits) != 2 || cmp.Commits[0].SHA != two || cmp.Commits[1].SHA != three {
				t.Fatalf("one...main %+v %v", cmp, err)
			}
			if cmp, err := f.Compare(ctx, full, three, one); err != nil || cmp.Total != 0 || len(cmp.Commits) != 0 {
				t.Fatalf("rollback %+v %v", cmp, err)
			}
			if _, err := f.Compare(ctx, full, base, forgetest.SHA("nope")); !gitforge.NotFound(err) {
				t.Fatalf("unknown sha: %v", err)
			}
		})
	}
}
