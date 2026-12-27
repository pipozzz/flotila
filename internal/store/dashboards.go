package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Project dashboards (server/dashboards.go):
//
//	flotila/dashboards/<project>/<id>   item "dashboard": StoredDashboard
const dashboardsPrefix = "flotila/dashboards/"

// StoredDashboard is a dashboard with who saved it last and its version
// (counted up by every save; a save naming an older one is refused).
type StoredDashboard struct {
	app.Dashboard
	Project string    `json:"project"`
	Version int       `json:"version"`
	Updated time.Time `json:"updated,omitzero"`
	By      string    `json:"by,omitempty"`
}

// ErrDashboardChanged: the dashboard was saved by somebody else since the
// version the caller read.
var ErrDashboardChanged = errors.New("dashboard changed since you read it: reload it and apply your change again")

func dashboardPath(project, id string) string { return dashboardsPrefix + project + "/" + id }

func decodeDashboard(v *api.Variable) (*StoredDashboard, error) {
	var d StoredDashboard
	if err := json.Unmarshal(app.UpgradeDashboard([]byte(v.Items["dashboard"])), &d); err != nil {
		return nil, fmt.Errorf("decode dashboard %s: %w", v.Path, err)
	}
	d.Normalize()
	return &d, nil
}

// GetDashboard reads one dashboard of a project.
func (s *Store) GetDashboard(project, id string) (*StoredDashboard, error) {
	v, _, err := s.c.Variables().Peek(dashboardPath(project, id), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeDashboard(v)
}

// ListDashboards returns a project's dashboards by ID.
func (s *Store) ListDashboards(project string) ([]*StoredDashboard, error) {
	metas, _, err := s.c.Variables().PrefixList(dashboardsPrefix+project+"/", nil)
	if err != nil {
		return nil, err
	}
	out := []*StoredDashboard{}
	for _, m := range metas {
		if strings.Contains(strings.TrimPrefix(m.Path, dashboardsPrefix+project+"/"), "/") {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		d, err := decodeDashboard(v)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// CountDashboards is how many dashboards a project has.
func (s *Store) CountDashboards(project string) (int, error) {
	metas, _, err := s.c.Variables().PrefixList(dashboardsPrefix+project+"/", nil)
	return len(metas), err
}

// PutDashboard writes a dashboard check-and-set: version is the one the
// caller read (0: a new dashboard, refused when one exists; -1: whatever
// is stored). The stored version is counted up.
func (s *Store) PutDashboard(d *StoredDashboard, version int) error {
	path := dashboardPath(d.Project, d.ID)
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return err
	}
	var idx uint64
	cur := 0
	if v != nil {
		old, err := decodeDashboard(v)
		if err != nil {
			return err
		}
		idx, cur = v.ModifyIndex, old.Version
	}
	if version >= 0 && version != cur {
		return ErrDashboardChanged
	}
	d.Version = cur + 1
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"dashboard": string(b)}})
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrDashboardChanged
	}
	return err
}

// DeleteDashboard removes one dashboard.
func (s *Store) DeleteDashboard(project, id string) error {
	v, _, err := s.c.Variables().Peek(dashboardPath(project, id), nil)
	if err != nil {
		return err
	}
	if v == nil {
		return ErrNotFound
	}
	_, err = s.c.Variables().Delete(v.Path, nil)
	return err
}

// DeleteDashboards removes a project's dashboards (a deleted project's).
func (s *Store) DeleteDashboards(project string) error {
	metas, _, err := s.c.Variables().PrefixList(dashboardsPrefix+project+"/", nil)
	if err != nil {
		return err
	}
	for _, m := range metas {
		if _, err := s.c.Variables().Delete(m.Path, nil); err != nil {
			return err
		}
	}
	return nil
}
