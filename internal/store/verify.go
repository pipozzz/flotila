package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const verifyPrefix = "flotila/verify/"

// Verification is the state of an app's latest deploy verification
// (app.Verify), one record per app, written with check-and-set like a
// rollout. It also keeps what the app's last deploy deployed (Deployed)
// and what the one before it did (Previous: what a failed verification
// rolls back to). Both include env values, so they never leave the
// server.
type Verification struct {
	App     string `json:"app"`
	Project string `json:"project"`
	// Version is the job version under verification.
	Version uint64 `json:"version"`
	// Status: waiting (for the deployment), verifying, passed, failed
	// (notify only), rolled_back, superseded (a newer version came), or
	// skipped (the deployment itself failed).
	Status   string          `json:"status"`
	Reason   string          `json:"reason,omitempty"`
	Started  time.Time       `json:"started"`
	Since    time.Time       `json:"since,omitzero"` // the deployment turned healthy
	Finished time.Time       `json:"finished,omitzero"`
	Services []VerifyService `json:"services"`
	// RolledBackTo is the job version the rollback deployed.
	RolledBackTo uint64 `json:"rolled_back_to,omitempty"`
	// Alert: the alert that failed it ("<kind>" or "<kind>#<rule>"), when
	// an alert did (verify.alerts).
	Alert string `json:"alert,omitempty"`

	Previous json.RawMessage `json:"previous,omitempty"`
	Deployed json.RawMessage `json:"deployed,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// VerifyService is one service's checks.
type VerifyService struct {
	Name      string    `json:"name"`
	Rounds    int       `json:"rounds"`
	Failed    int       `json:"failed"`       // consecutive failed rounds
	FailedAll int       `json:"failed_total"` // failed rounds in all
	Instances int       `json:"instances"`    // checked in the last round
	Last      string    `json:"last,omitempty"`
	LastOK    bool      `json:"last_ok"`
	At        time.Time `json:"at,omitzero"`
	// Alerts: the alert window (verify.alerts), e.g. "10m", and its end
	// once the deployment is healthy.
	Alerts      string    `json:"alerts,omitempty"`
	AlertsUntil time.Time `json:"alerts_until,omitzero"`
	// Requests: the service makes HTTP checks (a path is set).
	Requests bool `json:"requests,omitempty"`
}

// Active: the verification still has work to do.
func (v *Verification) Active() bool {
	return v.Status == "waiting" || v.Status == "verifying"
}

func (s *Store) GetVerification(app string) (*Verification, error) {
	v, _, err := s.c.Variables().Peek(verifyPrefix+app, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out Verification
	if err := json.Unmarshal([]byte(v.Items["state"]), &out); err != nil {
		return nil, fmt.Errorf("decode verification %s: %w", app, err)
	}
	out.Index = v.ModifyIndex
	return &out, nil
}

// PutVerification writes it if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutVerification(v *Verification) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: verifyPrefix + v.App, Items: api.VariableItems{"state": string(b)}, ModifyIndex: v.Index}
	var out *api.Variable
	if v.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		v.Index = out.ModifyIndex
	}
	return err
}

// ListVerifications lists the apps with a verification record.
func (s *Store) ListVerifications() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(verifyPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, verifyPrefix))
	}
	return out, nil
}

func (s *Store) DeleteVerification(app string) error {
	_, err := s.c.Variables().Delete(verifyPrefix+app, nil)
	return err
}
