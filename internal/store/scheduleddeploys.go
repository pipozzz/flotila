package store

// Scheduled deploys: a change of an app (a PATCH body or a redeploy)
// applied at a time by the control plane (server/scheduleddeploys.go).
//
//	flotila/scheduled-deploys/<app>/<id>   one scheduled change (items
//	                                       "deploy" and "patch")
//
// The patch is a separate item so the record can be listed without it:
// it may hold env values, which the API never returns.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const scheduledDeploysPrefix = "flotila/scheduled-deploys/"

// ScheduledDeploysMax is how many pending scheduled deploys an app takes.
const ScheduledDeploysMax = 20

// ScheduledDeploy is one change of an app at a time.
type ScheduledDeploy struct {
	ID          string    `json:"id"`
	App         string    `json:"app"`
	Project     string    `json:"project,omitempty"`
	Environment string    `json:"environment,omitempty"`
	At          time.Time `json:"at"`
	// Redeploy: new instances of the same spec (no patch).
	Redeploy bool `json:"redeploy,omitempty"`
	// Summary: what the patch changes, without env values.
	Summary string `json:"summary"`
	Note    string `json:"note,omitempty"`
	// By: the creator, whose name and project role it runs with; ByUser:
	// a user account (re-checked when it runs) rather than the root token,
	// a CI token or a hook. Role: the creator's role in the project then.
	By      string    `json:"by"`
	ByUser  bool      `json:"by_user,omitempty"`
	Role    string    `json:"role,omitempty"`
	Created time.Time `json:"created"`
	// Status: pending (waiting for its time, or retried: Waiting says
	// why), running, done, failed or cancelled.
	Status   string    `json:"status"`
	Attempts int       `json:"attempts,omitempty"`
	Waiting  string    `json:"waiting,omitempty"`
	Finished time.Time `json:"finished,omitzero"`
	Code     int       `json:"code,omitempty"`     // the PATCH's HTTP status
	Error    string    `json:"error,omitempty"`    // why it failed
	Approval string    `json:"approval,omitempty"` // held for an approval (protected environment)
	// CancelledBy: who cancelled it.
	CancelledBy string `json:"cancelled_by,omitempty"`

	// The replica running it and until when (another one takes over a
	// running one after that).
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`

	Patch string `json:"-"` // the PATCH body (item "patch")
	Index uint64 `json:"-"`
}

func scheduledDeployPath(appID, id string) string { return scheduledDeploysPrefix + appID + "/" + id }

// GetScheduledDeploy reads one (from the leader).
func (s *Store) GetScheduledDeploy(appID, id string) (*ScheduledDeploy, error) {
	v, _, err := s.c.Variables().Peek(scheduledDeployPath(appID, id), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var d ScheduledDeploy
	if err := json.Unmarshal([]byte(v.Items["deploy"]), &d); err != nil {
		return nil, fmt.Errorf("decode scheduled deploy %s: %w", id, err)
	}
	d.Patch, d.Index = v.Items["patch"], v.ModifyIndex
	return &d, nil
}

// PutScheduledDeploy writes it if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutScheduledDeploy(d *ScheduledDeploy) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	items := api.VariableItems{"deploy": string(b)}
	if d.Patch != "" {
		items["patch"] = d.Patch
	}
	rec := &api.Variable{Path: scheduledDeployPath(d.App, d.ID), Items: items, ModifyIndex: d.Index}
	var out *api.Variable
	if d.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		d.Index = out.ModifyIndex
	}
	return err
}

// ScheduledDeploys lists the scheduled deploys of an app ("" = all apps),
// by time.
func (s *Store) ScheduledDeploys(appID string) ([]*ScheduledDeploy, error) {
	prefix := scheduledDeploysPrefix
	if appID != "" {
		prefix += appID + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*ScheduledDeploy{}
	for _, m := range metas {
		rest := strings.TrimPrefix(m.Path, scheduledDeploysPrefix)
		i := strings.LastIndex(rest, "/")
		if i <= 0 {
			continue
		}
		d, err := s.GetScheduledDeploy(rest[:i], rest[i+1:])
		if err != nil || (appID != "" && d.App != appID) {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (s *Store) DeleteScheduledDeploy(d *ScheduledDeploy) error {
	_, err := s.c.Variables().Delete(scheduledDeployPath(d.App, d.ID), nil)
	return err
}

// DeleteScheduledDeploys removes the scheduled deploys of an app (it is
// deleted).
func (s *Store) DeleteScheduledDeploys(appID string) {
	ds, err := s.ScheduledDeploys(appID)
	if err != nil {
		return
	}
	for _, d := range ds {
		s.DeleteScheduledDeploy(d)
	}
}

// TakeScheduledDeploysLease is the lease of the loop that applies due
// scheduled deploys.
func (s *Store) TakeScheduledDeploysLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/scheduled-deploys-lease", owner, now, until)
}
