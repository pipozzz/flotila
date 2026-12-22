package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// GitOps records, flotila/gitops/<project>: a project's GitOps config and
// the state of its sync (server/gitops.go).
const gitopsPrefix = "flotila/gitops/"

// GitOpsKeep is how many runs a record keeps.
const GitOpsKeep = 20

// GitOpsState is one project's GitOps config and sync state.
type GitOpsState struct {
	Project   string     `json:"project"`
	Config    app.GitOps `json:"config"`
	UpdatedBy string     `json:"updated_by,omitempty"`

	// Status: pending (not checked yet), synced (the project matches the
	// file), drift (it differs and nothing was applied: mode plan, or
	// the file did not change), waiting (applied, with changes waiting
	// for approvals), error (reading, planning or applying failed).
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
	Checked   time.Time `json:"checked,omitzero"`
	Commit    string    `json:"commit,omitempty"`    // of the file read last (repositories)
	FileHash  string    `json:"file_hash,omitempty"` // sha256 of the file read last
	Applied   string    `json:"applied,omitempty"`   // FileHash of the version applied last
	AppliedAt time.Time `json:"applied_at,omitzero"`
	// Plan is the last plan (the server's plan JSON).
	Plan json.RawMessage `json:"plan,omitempty"`
	// Due: a push arrived; check before the interval is up.
	Due  bool        `json:"due,omitempty"`
	Runs []GitOpsRun `json:"runs,omitempty"`
	// PRs: the open pull/merge requests whose file was planned, newest
	// first (server/gitopsprs.go).
	PRs []GitOpsPR `json:"prs,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// GitOpsRun is a check that did something: applied, failed or found
// drift.
type GitOpsRun struct {
	Time    time.Time `json:"time"`
	By      string    `json:"by"`               // push, interval or a user
	Result  string    `json:"result"`           // applied | waiting | failed | drift
	Commit  string    `json:"commit,omitempty"` //
	Changes int       `json:"changes"`
	Error   string    `json:"error,omitempty"`
}

// GitOpsPRKeep is how many pull/merge requests a record keeps.
const GitOpsPRKeep = 20

// GitOpsPR is the last plan of a pull/merge request's file.
type GitOpsPR struct {
	Number int       `json:"number"`
	URL    string    `json:"url,omitempty"` // the request's page
	Branch string    `json:"branch,omitempty"`
	Commit string    `json:"commit"`
	Time   time.Time `json:"time"`
	// Result: changes (the file differs from the project), no_changes,
	// failed (reading or planning the file), unchanged (the request no
	// longer changes the file).
	Result    string `json:"result"`
	Changes   int    `json:"changes"`
	Approvals int    `json:"approvals,omitempty"` // changes that would wait for approval
	Denied    int    `json:"denied,omitempty"`    // changes a policy denies
	Warnings  int    `json:"warnings,omitempty"`  // policy warnings
	Error     string `json:"error,omitempty"`
	// Report: what failed posting the comment or the commit status.
	Report string `json:"report,omitempty"`
}

// SetPR records a request's plan (replacing its earlier one), newest first.
func (g *GitOpsState) SetPR(pr GitOpsPR) {
	g.DropPR(pr.Number)
	g.PRs = append([]GitOpsPR{pr}, g.PRs...)
	if len(g.PRs) > GitOpsPRKeep {
		g.PRs = g.PRs[:GitOpsPRKeep]
	}
}

// DropPR forgets a request (closed or merged).
func (g *GitOpsState) DropPR(number int) {
	for i, p := range g.PRs {
		if p.Number == number {
			g.PRs = append(g.PRs[:i:i], g.PRs[i+1:]...)
			return
		}
	}
}

// PR is a request's record (nil: none).
func (g *GitOpsState) PR(number int) *GitOpsPR {
	for i := range g.PRs {
		if g.PRs[i].Number == number {
			return &g.PRs[i]
		}
	}
	return nil
}

// AddRun records a run, newest first.
func (g *GitOpsState) AddRun(r GitOpsRun) {
	g.Runs = append([]GitOpsRun{r}, g.Runs...)
	if len(g.Runs) > GitOpsKeep {
		g.Runs = g.Runs[:GitOpsKeep]
	}
}

func (s *Store) GetGitOps(project string) (*GitOpsState, error) {
	v, _, err := s.c.Variables().Peek(gitopsPrefix+project, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out GitOpsState
	if err := json.Unmarshal([]byte(v.Items["state"]), &out); err != nil {
		return nil, fmt.Errorf("decode gitops of %s: %w", project, err)
	}
	out.Index = v.ModifyIndex
	return &out, nil
}

// PutGitOps writes it if nobody changed it since it was read (Index; 0:
// it must not exist yet).
func (s *Store) PutGitOps(g *GitOpsState) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: gitopsPrefix + g.Project, Items: api.VariableItems{"state": string(b)}, ModifyIndex: g.Index}
	var out *api.Variable
	if g.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		g.Index = out.ModifyIndex
	}
	return err
}

// ListGitOps lists the projects with a GitOps record.
func (s *Store) ListGitOps() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(gitopsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, gitopsPrefix))
	}
	return out, nil
}

func (s *Store) DeleteGitOps(project string) error {
	_, err := s.c.Variables().Delete(gitopsPrefix+project, nil)
	return err
}
