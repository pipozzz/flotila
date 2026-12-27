package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const previewDataPrefix = "flotila/preview-data/"

// PreviewData is the state of filling one preview database (app.PreviewData),
// one record per preview database, written with check-and-set: the
// control plane waits for the database to be healthy, then restores the
// source's latest backup or starts the seed run, and follows it.
type PreviewData struct {
	DB     string `json:"addon"`  // the preview database's ID
	Source string `json:"source"` // the source environment's database ID
	Mode   string `json:"mode"`   // backup | seed
	// Status: waiting (for the database, or the seed app's image),
	// restoring, seeding, done, failed.
	Status   string    `json:"status"`
	Reason   string    `json:"reason,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	// MaxAge (backup) in seconds; Snapshot and SnapshotTime: the backup used.
	MaxAge       int64     `json:"max_age"`
	Snapshot     string    `json:"snapshot,omitempty"`
	SnapshotTime time.Time `json:"snapshot_time,omitzero"`
	RestoreID    string    `json:"restore_id,omitempty"`
	// App and Command (seed): the preview app that runs it, and the run.
	App     string   `json:"app,omitempty"`
	Command []string `json:"command,omitempty"`
	Run     string   `json:"run,omitempty"`
	// Masked: how many masking rules of the source ran on the copy
	// (app.MaskRule); Clone: a restore with mask, not a preview.
	Masked int  `json:"masked,omitempty"`
	Clone  bool `json:"clone,omitempty"`
	// Mode volumes (DB is then the copy app's ID, Source the source
	// app's): Services left to fill, the one being restored (Service, with
	// RestoreID), and what came of each: Filled, Skipped ("svc: why").
	Services  []string          `json:"services,omitempty"`
	Snapshots map[string]string `json:"snapshots,omitempty"` // service → snapshot ID
	Service   string            `json:"service,omitempty"`
	Filled    []string          `json:"filled,omitempty"`
	Skipped   []string          `json:"skipped,omitempty"`
	Size      int64             `json:"size,omitempty"` // bytes in the snapshots used

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// Active: there is work left.
func (p *PreviewData) Active() bool {
	return p.Status == "waiting" || p.Status == "restoring" || p.Status == "seeding" || p.Status == "masking"
}

func (s *Store) GetPreviewData(db string) (*PreviewData, error) {
	v, _, err := s.c.Variables().Peek(previewDataPrefix+db, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out PreviewData
	if err := json.Unmarshal([]byte(v.Items["state"]), &out); err != nil {
		return nil, fmt.Errorf("decode preview data %s: %w", db, err)
	}
	out.DB, out.Index = db, v.ModifyIndex
	return &out, nil
}

// PutPreviewData writes it if nobody changed it since it was read (Index;
// 0: it must not exist yet).
func (s *Store) PutPreviewData(p *PreviewData) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: previewDataPrefix + p.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: p.Index}
	var out *api.Variable
	if p.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		p.Index = out.ModifyIndex
	}
	return err
}

// ListPreviewData lists the databases with a record.
func (s *Store) ListPreviewData() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(previewDataPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, previewDataPrefix))
	}
	return out, nil
}

func (s *Store) DeletePreviewData(db string) error {
	_, err := s.c.Variables().Delete(previewDataPrefix+db, nil)
	return err
}
