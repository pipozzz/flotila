package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/secretscan"
)

// Secret scans of git builds (#829): per app the scans of its newest
// builds in flotila/secret-scans/<app>, recorded from the build logs by
// the reconciler (server/secretscan.go). Never a value: findings hold a
// hash and at most 4 characters.

const secretScansPrefix = "flotila/secret-scans/"

// MaxSecretScans: the scans kept per app.
const MaxSecretScans = 20

// SecretScanRun is one build's scan.
type SecretScanRun struct {
	Build    string    `json:"build"`
	Ref      string    `json:"ref,omitempty"`
	Recorded time.Time `json:"recorded"`
	// Status: clean, findings (reported, the build went on), blocked (the
	// build stopped), failed (the scan could not run) or none (the log
	// had no scan: gone, or a build from before).
	Status string `json:"status"`
	// Config: the rules and ignore list it ran with (secretscan.ConfigHash).
	Config   string               `json:"config,omitempty"`
	Summary  *secretscan.Summary  `json:"summary,omitempty"`
	Findings []secretscan.Finding `json:"findings"`
}

// SecretScans is an app's record, newest scan first.
type SecretScans struct {
	App   string          `json:"app"`
	Scans []SecretScanRun `json:"scans"`
}

func secretScansPath(appID string) string { return secretScansPrefix + appID }

// SecretScans reads an app's record (empty when none) and its index.
func (s *Store) SecretScans(appID string) (*SecretScans, uint64, error) {
	r := &SecretScans{App: appID, Scans: []SecretScanRun{}}
	v, _, err := s.c.Variables().Peek(secretScansPath(appID), nil)
	if err != nil || v == nil {
		return r, 0, err
	}
	if err := json.Unmarshal([]byte(v.Items["record"]), r); err != nil {
		return nil, 0, err
	}
	if r.Scans == nil {
		r.Scans = []SecretScanRun{}
	}
	return r, v.ModifyIndex, nil
}

// errSecretScanTaken: another replica recorded the build first.
var errSecretScanTaken = errors.New("secret scan already recorded")

// AddSecretScan records a build's scan once (check-and-set: replicas
// that read the same build agree on one entry).
func (s *Store) AddSecretScan(appID string, run SecretScanRun) error {
	for range 3 {
		r, idx, err := s.SecretScans(appID)
		if err != nil {
			return err
		}
		for _, x := range r.Scans {
			if x.Build == run.Build {
				return nil
			}
		}
		r.Scans = append([]SecretScanRun{run}, r.Scans...)
		if len(r.Scans) > MaxSecretScans {
			r.Scans = r.Scans[:MaxSecretScans]
		}
		b, _ := json.Marshal(r)
		_, _, err = s.c.Variables().CheckedUpdate(&api.Variable{Path: secretScansPath(appID), Items: api.VariableItems{"record": string(b)}, ModifyIndex: idx}, nil)
		if err == nil {
			return nil
		}
		var cas api.ErrCASConflict
		if !errors.As(err, &cas) {
			return err
		}
	}
	return errSecretScanTaken
}

// SecretScansChanged lists the apps whose record was written since t.
func (s *Store) SecretScansChanged(t time.Time) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(secretScansPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		if time.Unix(0, m.ModifyTime).Before(t) {
			continue
		}
		out = append(out, strings.TrimPrefix(m.Path, secretScansPrefix))
	}
	return out, nil
}

// DeleteSecretScans removes an app's record.
func (s *Store) DeleteSecretScans(appID string) {
	_, _ = s.c.Variables().Delete(secretScansPath(appID), nil)
}
