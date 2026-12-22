package server

// GitOps plans on pull requests: a pull/merge request to the branch a
// project follows that changes its file gets the file's plan against the
// project as a comment and a commit status flotila/plan/<project>. The
// comment is found again by a hidden marker and updated on each push, so
// a request has one comment per project however often it changes. The
// plan is the same read-only plan a sync makes (makePlan as the gitops
// worker identity); nothing is applied from a request. Requests from
// forks are skipped: their file is not trusted with the project's
// details. Off with the config's pr_comments: false.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/store"
)

// gitopsPRMarker identifies a project's plan comment in a request.
func gitopsPRMarker(project string) string {
	return "<!-- flotila:gitops-plan:" + project + " -->"
}

// gitopsStatusContext is the commit status a request's plan sets.
func gitopsStatusContext(project string) string { return "flotila/plan/" + project }

// gitopsHost is what planning a request needs from its git host.
type gitopsHost struct {
	base string // flotila's public URL, for links
	// file reads a file at a ref.
	file func(ctx context.Context, path, ref string) ([]byte, error)
	// files lists the paths changed between base and head; partial when
	// the host did not list them all.
	files func(ctx context.Context, base, head string) (files []string, partial bool, err error)
	// status sets a commit status: pending, success or failure.
	status func(ctx context.Context, sha, state, name, desc, target string) error
	// comment adds or replaces the request's comment that has marker.
	comment func(ctx context.Context, number int, marker, body string) error
	// url is a request's page.
	url func(number int) string
}

// gitopsHostOf connects to the config's repository.
func (s *Server) gitopsHostOf(ctx context.Context, cfg app.GitOps) (*gitopsHost, error) {
	switch {
	case cfg.GitHub != "":
		gh, err := s.connected(cfg.GitHub)
		if err != nil {
			return nil, err
		}
		owner, repo, ok := github.ParseRepo(cfg.Repo)
		if !ok {
			return nil, fmt.Errorf("repo %q is not a GitHub repository URL", cfg.Repo)
		}
		t, err := ghApp(gh).RepoToken(ctx, owner, repo, map[string]string{"contents": "read", "pull_requests": "write", "statuses": "write"})
		if err != nil {
			return nil, err
		}
		c, tok := ghClient(), t.Token
		return &gitopsHost{
			base: gh.Base,
			file: func(ctx context.Context, path, ref string) ([]byte, error) {
				return github.File(ctx, c, tok, owner, repo, path, ref)
			},
			files: func(ctx context.Context, base, head string) ([]string, bool, error) {
				cmp, err := github.Compare(ctx, c, tok, owner, repo, base, head)
				if err != nil {
					return nil, false, err
				}
				return cmp.Files, cmp.FilesPartial, nil
			},
			status: func(ctx context.Context, sha, state, name, desc, target string) error {
				return github.Status(ctx, c, tok, owner, repo, sha, state, name, desc, target)
			},
			comment: func(ctx context.Context, number int, marker, body string) error {
				return github.UpsertComment(ctx, c, tok, owner, repo, number, marker, body)
			},
			url: func(n int) string {
				return fmt.Sprintf("%s/%s/%s/pull/%d", strings.TrimRight(github.Web, "/"), owner, repo, n)
			},
		}, nil
	case cfg.Git != "":
		gc, err := s.gitConn(cfg.Git)
		if err != nil {
			return nil, err
		}
		f := forgeOf(gc)
		full, ok := f.ParseRepo(cfg.Repo)
		if !ok {
			return nil, fmt.Errorf("repo %q is not on %s", cfg.Repo, gc.URL)
		}
		return &gitopsHost{
			base: gc.Base,
			file: func(ctx context.Context, path, ref string) ([]byte, error) { return f.File(ctx, full, path, ref) },
			files: func(ctx context.Context, base, head string) ([]string, bool, error) {
				cmp, err := f.Compare(ctx, full, base, head)
				if err != nil {
					return nil, false, err
				}
				return cmp.Files, cmp.FilesPartial, nil
			},
			status: func(ctx context.Context, sha, state, name, desc, target string) error {
				return f.Status(ctx, full, sha, state, name, desc, target)
			},
			comment: func(ctx context.Context, number int, marker, body string) error {
				return f.UpsertComment(ctx, full, number, marker, body)
			},
			url: func(n int) string {
				if f.Kind == gitforge.GitLab {
					return fmt.Sprintf("%s/%s/-/merge_requests/%d", f.URL, full, n)
				}
				return fmt.Sprintf("%s/%s/pulls/%d", f.URL, full, n)
			},
		}, nil
	}
	return nil, errors.New("the file is not in a repository")
}

// gitopsPullRequest acts on a pull/merge request event of a connection's
// repository: each project that follows the branch the request targets
// plans the request's file in the background.
func (s *Server) gitopsPullRequest(r *http.Request, body []byte, kind, conn, full string) {
	pr, ok, err := parsePullRequest(r, body)
	if !ok || err != nil || pr.Action == "" || pr.Base == "" || pr.Number <= 0 {
		return
	}
	names, err := s.store.ListGitOps()
	if err != nil {
		return
	}
	for _, p := range names {
		g, err := s.store.GetGitOps(p)
		if err != nil || g.Config.Branch != pr.Base || !s.gitopsFollows(g.Config, kind, conn, full) {
			continue
		}
		if pr.Action != "close" && (g.Config.Paused || !g.Config.PlansRequests()) {
			continue
		}
		go s.gitopsPlanPR(p, pr)
	}
}

// gitopsPlanPR plans one request's file for project, comments and sets
// the commit status; a closed request is forgotten.
func (s *Server) gitopsPlanPR(project string, pr pullRequest) {
	if s.writable() != nil {
		return
	}
	if pr.Action == "close" {
		s.gitopsRecordPR(project, func(g *store.GitOpsState) bool {
			had := g.PR(pr.Number) != nil
			g.DropPR(pr.Number)
			return had
		})
		return
	}
	g, err := s.store.GetGitOps(project)
	if err != nil {
		return
	}
	cfg := g.Config
	if !pr.SameRepo {
		slog.Info("gitops: a request from a fork is not planned", "project", project, "number", pr.Number)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	h, err := s.gitopsHostOf(ctx, cfg)
	if err != nil {
		slog.Warn("gitops: request plan", "project", project, "number", pr.Number, "err", err)
		return
	}
	rec := store.GitOpsPR{Number: pr.Number, URL: h.url(pr.Number), Branch: pr.Branch, Commit: pr.SHA, Time: time.Now().UTC()}

	// Does the request change the file? The host's list of changed
	// files; without a full list, the file's content against the branch.
	changed := false
	files, partial, err := h.files(ctx, pr.Base, pr.SHA)
	if err == nil && !partial {
		changed = slices.Contains(files, cfg.Path)
	} else {
		head, err1 := h.file(ctx, cfg.Path, pr.SHA)
		base, err2 := h.file(ctx, cfg.Path, pr.Base)
		changed = (err1 == nil) != (err2 == nil) || string(head) != string(base)
	}
	if !changed && g.PR(pr.Number) == nil {
		return // never planned: nothing to say
	}

	var in prComment
	in.Project, in.Path, in.Commit, in.Mode, in.Role = project, cfg.Path, pr.SHA, cfg.Mode, cfg.Role
	if h.base != "" {
		in.Link = strings.TrimRight(h.base, "/") + "/#/p/" + url.PathEscape(project)
	}
	name := gitopsStatusContext(project)
	var report []string
	if !changed {
		rec.Result = "unchanged"
		in.Unchanged = true
	} else {
		if err := h.status(ctx, pr.SHA, "pending", name, "Planning "+cfg.Path, in.Link); err != nil {
			report = append(report, "status: "+err.Error())
		}
		pl, approvals, err := s.gitopsPlanFile(ctx, h, project, cfg, pr.SHA)
		in.Plan, in.Approvals = pl, approvals
		switch {
		case err != nil:
			rec.Result, rec.Error, in.Err = "failed", err.Error(), err.Error()
		case len(pl.Changes) == 0:
			rec.Result = "no_changes"
		default:
			rec.Result, rec.Changes, rec.Approvals = "changes", len(pl.Changes), len(approvals)
			for _, c := range pl.Changes {
				if c.Policy != nil {
					if len(c.Policy.Deny) > 0 {
						rec.Denied++
					}
					rec.Warnings += len(c.Policy.Warn)
				}
			}
		}
	}
	state, desc := gitopsPRStatus(rec, cfg.Path)
	if err := h.comment(ctx, pr.Number, gitopsPRMarker(project), gitopsPRCommentBody(in, time.Now().UTC())); err != nil {
		report = append(report, "comment: "+err.Error())
	}
	if err := h.status(ctx, pr.SHA, state, name, desc, in.Link); err != nil {
		report = append(report, "status: "+err.Error())
	}
	rec.Report = strings.Join(report, "; ")
	if rec.Report != "" {
		slog.Warn("gitops: request plan", "project", project, "number", pr.Number, "err", rec.Report)
	}
	s.gitopsRecordPR(project, func(g *store.GitOpsState) bool {
		if cur := g.PR(pr.Number); cur != nil && cur.Time.After(rec.Time) {
			return false // a newer push was planned meanwhile
		}
		g.SetPR(rec)
		return true
	})
}

// gitopsPlanFile reads the file at ref and plans it against the project
// like a sync does; approvals are the changes that would wait for an
// approval (by index), with why.
func (s *Server) gitopsPlanFile(ctx context.Context, h *gitopsHost, project string, cfg app.GitOps, ref string) (*plan, map[int]string, error) {
	raw, err := h.file(ctx, cfg.Path, ref)
	if github.NotFound(err) || gitforge.NotFound(err) {
		return nil, nil, fmt.Errorf("the request removes %s", cfg.Path)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", cfg.Path, err)
	}
	if len(raw) > gitopsMax {
		return nil, nil, errors.New("the file is larger than 4 MiB")
	}
	js, err := cliEscapes(raw)
	if err != nil {
		return nil, nil, err
	}
	d, err := parseDoc(js)
	if err != nil {
		return nil, nil, err
	}
	if d.Project != project {
		return nil, nil, fmt.Errorf("the file describes project %q, not %q", d.Project, project)
	}
	pl, err := s.makePlan(gitopsRequest(project, cfg.Role), d, cfg.Prune)
	if err != nil {
		return nil, nil, fmt.Errorf("plan: %w", err)
	}
	approvals := map[int]string{}
	if p, err := s.store.GetProject(project); err == nil && cfg.Role != "admin" {
		for i, c := range pl.Changes {
			if pe := p.ProtectionOf(changeEnv(p, c)); pe != nil {
				n := pe.RequiredApprovals()
				approvals[i] = fmt.Sprintf("waits for %d %s (%s is protected)", n, nounFor(n, "approval", "approvals"), pe.Environment)
			}
		}
	}
	return pl, approvals, nil
}

// changeEnv is the environment a planned change is in ("" for the
// project itself). A project-wide env group counts as the first protected
// environment, like the approvals gate.
func changeEnv(p *app.Project, c change) string {
	switch c.Kind {
	case "app", "database":
		_, env, _ := splitID(c.ID)
		return env
	case "env_group":
		parts := strings.Split(c.ID, "/")
		if len(parts) == 3 {
			return parts[1]
		}
		if len(p.Protected) > 0 {
			return p.Protected[0].Environment
		}
	}
	return ""
}

func nounFor(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// gitopsRecordPR changes the record's requests check-and-set (a sync may
// write the record meanwhile); change reports whether to write.
func (s *Server) gitopsRecordPR(project string, change func(g *store.GitOpsState) bool) {
	for range 5 {
		g, err := s.store.GetGitOps(project)
		if err != nil || !change(g) {
			return
		}
		if s.store.PutGitOps(g) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// gitopsPRStatus is the commit status of a request's plan.
func gitopsPRStatus(rec store.GitOpsPR, path string) (state, desc string) {
	switch rec.Result {
	case "unchanged":
		return "success", "The request does not change " + path
	case "failed":
		return "failure", "Plan failed: " + rec.Error
	case "no_changes":
		return "success", "No changes: the project matches the file"
	}
	parts := []string{fmt.Sprintf("%d %s", rec.Changes, nounFor(rec.Changes, "change", "changes"))}
	if rec.Approvals > 0 {
		parts = append(parts, fmt.Sprintf("%d %s approval", rec.Approvals, nounFor(rec.Approvals, "waits for", "wait for")))
	}
	if rec.Warnings > 0 {
		parts = append(parts, fmt.Sprintf("%d policy %s", rec.Warnings, nounFor(rec.Warnings, "warning", "warnings")))
	}
	state = "success"
	if rec.Denied > 0 {
		state = "failure"
		parts = append(parts, fmt.Sprintf("%d denied by policy", rec.Denied))
	}
	desc = strings.Join(parts, ", ")
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	return state, desc
}

// prComment is what a request's comment says.
type prComment struct {
	Project, Path, Commit, Mode, Role string
	Link                              string // the project in flotila
	Plan                              *plan
	Approvals                         map[int]string
	Err                               string
	Unchanged                         bool
}

// gitopsPRMaxRows: the comment lists at most this many changes.
const gitopsPRMaxRows = 50

// mdCell makes text safe in a Markdown table cell: no HTML, no pipes, one
// line.
func mdCell(s string) string {
	r := strings.NewReplacer("|", "\\|", "<", "&lt;", ">", "&gt;", "\r", " ", "\n", " ", "`", "'")
	return r.Replace(s)
}

// gitopsPRCommentBody renders the comment (Markdown, the marker first).
func gitopsPRCommentBody(in prComment, now time.Time) string {
	var b strings.Builder
	b.WriteString(gitopsPRMarker(in.Project) + "\n")
	fmt.Fprintf(&b, "### flotila plan for project `%s`\n\n", in.Project)
	at := shortSHA(in.Commit)
	switch {
	case in.Unchanged:
		fmt.Fprintf(&b, "This request no longer changes `%s` (at %s): merging it changes nothing in the project.\n", in.Path, at)
	case in.Err != "":
		fmt.Fprintf(&b, "**The plan failed** for `%s` at %s:\n\n> %s\n", in.Path, at, mdCell(in.Err))
	case in.Plan == nil || len(in.Plan.Changes) == 0:
		fmt.Fprintf(&b, "`%s` at %s matches the project: **no changes**.\n", in.Path, at)
	default:
		pl := in.Plan
		n := len(pl.Changes)
		var deny, warn int
		for _, c := range pl.Changes {
			if c.Policy != nil {
				if len(c.Policy.Deny) > 0 {
					deny++
				}
				warn += len(c.Policy.Warn)
			}
		}
		fmt.Fprintf(&b, "`%s` at %s differs from the project in **%d %s**", in.Path, at, n, nounFor(n, "change", "changes"))
		var extra []string
		if a := len(in.Approvals); a > 0 {
			extra = append(extra, fmt.Sprintf("%d %s approval", a, nounFor(a, "waits for", "wait for")))
		}
		if deny > 0 {
			extra = append(extra, fmt.Sprintf("%d denied by policy", deny))
		}
		if warn > 0 {
			extra = append(extra, fmt.Sprintf("%d policy %s", warn, nounFor(warn, "warning", "warnings")))
		}
		if len(extra) > 0 {
			b.WriteString(" (" + strings.Join(extra, ", ") + ")")
		}
		b.WriteString(".\n\n| Action | Kind | ID | Fields | Notes |\n|---|---|---|---|---|\n")
		for i, c := range pl.Changes {
			if i == gitopsPRMaxRows {
				fmt.Fprintf(&b, "\n…and %d more.\n", n-gitopsPRMaxRows)
				break
			}
			var notes []string
			if a, ok := in.Approvals[i]; ok {
				notes = append(notes, a)
			}
			if c.Policy != nil {
				for _, d := range c.Policy.Deny {
					notes = append(notes, "denied: "+d)
				}
				for _, w := range c.Policy.Warn {
					notes = append(notes, "warning: "+w)
				}
			}
			fields := strings.Join(c.Fields, ", ")
			if len(fields) > 300 {
				fields = fields[:297] + "..."
			}
			fmt.Fprintf(&b, "| %s | %s | `%s` | %s | %s |\n", c.Action, c.Kind, mdCell(c.ID), mdCell(fields), mdCell(strings.Join(notes, "; ")))
		}
		if len(pl.Notes) > 0 {
			b.WriteString("\n")
			for _, note := range pl.Notes {
				b.WriteString("- " + mdCell(note) + "\n")
			}
		}
		b.WriteString("\n")
		if in.Mode == app.GitOpsApply {
			fmt.Fprintf(&b, "flotila applies these changes as %s when the request is merged.\n", in.Role)
		} else {
			b.WriteString("The project is in plan mode: merging reports these changes as drift and applies nothing.\n")
		}
	}
	b.WriteString("\n")
	if in.Link != "" {
		fmt.Fprintf(&b, "[Open the project in flotila](%s) · ", in.Link)
	}
	fmt.Fprintf(&b, "<sub>Updated for %s at %s. flotila updates this comment on every push.</sub>\n", at, now.Format("2006-01-02 15:04 UTC"))
	return b.String()
}
