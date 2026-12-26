package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Restore drill results, flotila/drills/<database id>: the last DrillKeep
// runs, newest first. The drill jobs themselves are garbage collected by
// Nomad within hours; this is what the UI and notifications read.
const drillPrefix = "flotila/drills/"

// volumeDrillPrefix keeps the runs of apps' volume drills,
// flotila/volume-drills/<app id> (Drills.DB is then the app's ID).
const volumeDrillPrefix = "flotila/volume-drills/"

// DrillKeep is how many runs a database keeps.
const DrillKeep = 20

// DrillRun is one finished restore drill.
type DrillRun struct {
	Job      string    `json:"job"`    // the periodic child job ID
	Status   string    `json:"status"` // succeeded, failed
	Snapshot string    `json:"snapshot,omitempty"`
	Taken    time.Time `json:"taken,omitzero"` // when the snapshot was taken
	Check    string    `json:"check,omitempty"`
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
}

// Drills is a database's (or an app's) recorded runs and the variable's
// index (for check-and-set).
type Drills struct {
	DB     string
	Runs   []DrillRun
	Index  uint64
	prefix string
}

// Has reports whether the run of job is recorded.
func (d *Drills) Has(job string) bool {
	for _, r := range d.Runs {
		if r.Job == job {
			return true
		}
	}
	return false
}

// Add records a run (newest first, at most DrillKeep).
func (d *Drills) Add(r DrillRun) {
	d.Runs = append([]DrillRun{r}, d.Runs...)
	for i := 0; i+1 < len(d.Runs) && d.Runs[i+1].Finished.After(d.Runs[i].Finished); i++ {
		d.Runs[i], d.Runs[i+1] = d.Runs[i+1], d.Runs[i]
	}
	if len(d.Runs) > DrillKeep {
		d.Runs = d.Runs[:DrillKeep]
	}
}

func decodeDrills(prefix, db string, v *api.Variable) (*Drills, error) {
	d := &Drills{DB: db, prefix: prefix}
	if v == nil {
		return d, nil
	}
	d.Index = v.ModifyIndex
	if err := json.Unmarshal([]byte(v.Items["runs"]), &d.Runs); err != nil {
		return nil, fmt.Errorf("decode drills of %s: %w", db, err)
	}
	return d, nil
}

// GetDrills reads a database's runs from the leader (none: an empty record).
func (s *Store) GetDrills(db string) (*Drills, error) { return s.getDrills(drillPrefix, db) }

// GetVolumeDrills reads an app's volume drill runs.
func (s *Store) GetVolumeDrills(appID string) (*Drills, error) {
	return s.getDrills(volumeDrillPrefix, appID)
}

func (s *Store) getDrills(prefix, id string) (*Drills, error) {
	v, _, err := s.c.Variables().Peek(prefix+id, nil)
	if err != nil {
		return nil, err
	}
	return decodeDrills(prefix, id, v)
}

// ListDrills reads every database's runs.
func (s *Store) ListDrills() ([]*Drills, error) { return s.listDrills(drillPrefix) }

// ListVolumeDrills reads every app's volume drill runs.
func (s *Store) ListVolumeDrills() ([]*Drills, error) { return s.listDrills(volumeDrillPrefix) }

func (s *Store) listDrills(prefix string) ([]*Drills, error) {
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	var out []*Drills
	for _, m := range metas {
		db := strings.TrimPrefix(m.Path, prefix)
		d, err := s.getDrills(prefix, db)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// PutDrills writes with check-and-set on Index (0: create).
func (s *Store) PutDrills(d *Drills) error {
	b, err := json.Marshal(d.Runs)
	if err != nil {
		return err
	}
	prefix := d.prefix
	if prefix == "" {
		prefix = drillPrefix
	}
	v := &api.Variable{Path: prefix + d.DB, Items: api.VariableItems{"runs": string(b)}, ModifyIndex: d.Index}
	var out *api.Variable
	if d.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		d.Index = out.ModifyIndex
	}
	return err
}

// DeleteDrills removes a database's runs.
func (s *Store) DeleteDrills(db string) error {
	_, err := s.c.Variables().Delete(drillPrefix+db, nil)
	return err
}

// DeleteVolumeDrills removes an app's volume drill runs.
func (s *Store) DeleteVolumeDrills(appID string) error {
	_, err := s.c.Variables().Delete(volumeDrillPrefix+appID, nil)
	return err
}
