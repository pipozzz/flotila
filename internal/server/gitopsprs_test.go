package server

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestGitOpsPRComment(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	pl := &plan{Project: "shop", Changes: []change{
		{Kind: "app", ID: "shop--prod--web", Action: "update", Fields: []string{"services.web.count", "image"}},
		{Kind: "database", ID: "shop--staging--db", Action: "create", Policy: &app.Violations{Warn: []string{"no backups | <b>x</b>"}}},
		{Kind: "app", ID: "shop--staging--api", Action: "delete", Policy: &app.Violations{Deny: []string{"min instances 2"}}},
	}, Notes: []string{"environment old is not in the file; it is kept"}}
	in := prComment{Project: "shop", Path: "deploy/flotila.yaml", Commit: "0123456789abcdef", Mode: app.GitOpsApply, Role: "deployer",
		Link: "https://flotila.example/#/p/shop", Plan: pl, Approvals: map[int]string{0: "waits for 2 approvals (prod is protected)"}}
	body := gitopsPRCommentBody(in, now)
	for _, want := range []string{
		"<!-- flotila:gitops-plan:shop -->\n",
		"**3 changes** (1 waits for approval, 1 denied by policy, 1 policy warning)",
		"| update | app | `shop--prod--web` | services.web.count, image | waits for 2 approvals (prod is protected) |",
		"warning: no backups \\| &lt;b&gt;x&lt;/b&gt;",
		"denied: min instances 2",
		"- environment old is not in the file",
		"applies these changes as deployer when the request is merged",
		"[Open the project in flotila](https://flotila.example/#/p/shop)",
		"Updated for 0123456 at 2026-12-22 10:00 UTC",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	if !strings.HasPrefix(body, gitopsPRMarker("shop")) {
		t.Fatal("the marker comes first")
	}
	in.Mode = app.GitOpsPlan
	if b := gitopsPRCommentBody(in, now); !strings.Contains(b, "plan mode") {
		t.Errorf("plan mode: %s", b)
	}
	if b := gitopsPRCommentBody(prComment{Project: "shop", Path: "f.yaml", Commit: "abc", Err: "parse: line 3\nbad"}, now); !strings.Contains(b, "**The plan failed**") || !strings.Contains(b, "> parse: line 3 bad") {
		t.Errorf("failed: %s", b)
	}
	if b := gitopsPRCommentBody(prComment{Project: "shop", Path: "f.yaml", Plan: &plan{}}, now); !strings.Contains(b, "**no changes**") {
		t.Errorf("no changes: %s", b)
	}
	if b := gitopsPRCommentBody(prComment{Project: "shop", Path: "f.yaml", Unchanged: true}, now); !strings.Contains(b, "no longer changes `f.yaml`") {
		t.Errorf("unchanged: %s", b)
	}
	// Long plans are cut.
	many := &plan{}
	for range gitopsPRMaxRows + 5 {
		many.Changes = append(many.Changes, change{Kind: "app", ID: "x", Action: "create"})
	}
	if b := gitopsPRCommentBody(prComment{Project: "shop", Plan: many}, now); !strings.Contains(b, "…and 5 more.") || strings.Count(b, "| create |") != gitopsPRMaxRows {
		t.Errorf("long plan: %s", b)
	}
}

func TestGitOpsPRStatus(t *testing.T) {
	for _, c := range []struct {
		rec         store.GitOpsPR
		state, desc string
	}{
		{store.GitOpsPR{Result: "changes", Changes: 3, Approvals: 1, Warnings: 2}, "success", "3 changes, 1 waits for approval, 2 policy warnings"},
		{store.GitOpsPR{Result: "changes", Changes: 1, Denied: 1}, "failure", "1 change, 1 denied by policy"},
		{store.GitOpsPR{Result: "no_changes"}, "success", "No changes: the project matches the file"},
		{store.GitOpsPR{Result: "failed", Error: "plan: boom"}, "failure", "Plan failed: plan: boom"},
		{store.GitOpsPR{Result: "unchanged"}, "success", "The request does not change f.yaml"},
	} {
		if st, d := gitopsPRStatus(c.rec, "f.yaml"); st != c.state || d != c.desc {
			t.Errorf("%+v: %s %q, want %s %q", c.rec, st, d, c.state, c.desc)
		}
	}
}

func TestChangeEnv(t *testing.T) {
	p := &app.Project{Name: "shop", Protected: []app.ProtectedEnv{{Environment: "prod"}}}
	for _, c := range []struct {
		ch   change
		want string
	}{
		{change{Kind: "app", ID: "shop--staging--web"}, "staging"},
		{change{Kind: "database", ID: "shop--prod--db"}, "prod"},
		{change{Kind: "env_group", ID: "shop/staging/g"}, "staging"},
		{change{Kind: "env_group", ID: "shop/g"}, "prod"}, // project-wide: reaches the protected one
		{change{Kind: "project", ID: "shop"}, ""},
	} {
		if got := changeEnv(p, c.ch); got != c.want {
			t.Errorf("%+v: %q, want %q", c.ch, got, c.want)
		}
	}
}

func TestParsePullRequestBase(t *testing.T) {
	for hdr, body := range map[[2]string]string{
		{"X-GitHub-Event", "pull_request"}:       `{"action":"synchronize","number":4,"pull_request":{"head":{"ref":"fix","sha":"abc","repo":{"full_name":"a/b"}},"base":{"ref":"main","repo":{"full_name":"a/b"}}}}`,
		{"X-Gitea-Event", "pull_request"}:        `{"action":"synchronized","number":4,"pull_request":{"head":{"ref":"fix","sha":"abc","repo":{"full_name":"a/b"}},"base":{"ref":"main","repo":{"full_name":"a/b"}}}}`,
		{"X-Gitlab-Event", "Merge Request Hook"}: `{"object_attributes":{"iid":4,"action":"update","source_branch":"fix","target_branch":"main","source_project_id":1,"target_project_id":1,"last_commit":{"id":"abc"}}}`,
	} {
		r, _ := http.NewRequest("POST", "/", bytes.NewReader(nil))
		r.Header.Set(hdr[0], hdr[1])
		pr, ok, err := parsePullRequest(r, []byte(body))
		if !ok || err != nil || pr.Base != "main" || pr.Branch != "fix" || pr.Action != "update" || pr.Number != 4 || !pr.SameRepo {
			t.Errorf("%s: %+v %v %v", hdr[0], pr, ok, err)
		}
	}
}

func TestGitOpsPRRecords(t *testing.T) {
	g := &store.GitOpsState{}
	for i := 1; i <= store.GitOpsPRKeep+2; i++ {
		g.SetPR(store.GitOpsPR{Number: i})
	}
	g.SetPR(store.GitOpsPR{Number: 10, Result: "changes"})
	if len(g.PRs) != store.GitOpsPRKeep || g.PRs[0].Number != 10 || g.PR(10).Result != "changes" || g.PR(1) != nil {
		t.Fatalf("records: %+v", g.PRs)
	}
	g.DropPR(10)
	if g.PR(10) != nil || len(g.PRs) != store.GitOpsPRKeep-1 {
		t.Fatalf("dropped: %+v", g.PRs)
	}
}

func TestGitOpsPRCommentsConfig(t *testing.T) {
	off := false
	on := true
	g := app.GitOps{Repo: "https://github.com/a/b", GitHub: "gh"}
	g.Normalize()
	if !g.PlansRequests() {
		t.Fatal("on by default")
	}
	g.PRComments = &off
	if g.PlansRequests() {
		t.Fatal("pr_comments false")
	}
	u := app.GitOps{URL: "https://example.com/f.yaml", PRComments: &on}
	u.Normalize()
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "pr_comments") {
		t.Fatalf("url with pr_comments: %v", err)
	}
	u.PRComments = nil
	if err := u.Validate(); err != nil || u.PlansRequests() {
		t.Fatalf("url: %v", err)
	}
}
