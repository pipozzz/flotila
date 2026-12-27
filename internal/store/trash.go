package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// The trash: a deleted app or database of a project with trash_days is
// moved here, flotila/trash/<project>/<environment>/<name> (the ID's
// parts: the full ID after the project would pass Nomad's 128 characters).
// The live record (flotila/apps/<id> or flotila/dbs/<id>) is gone, so
// every list and loop skips it; its env, files, password, link variables
// and volumes stay where they are until the entry is purged
// (server/trash.go).
const trashPrefix = "flotila/trash/"

// Trash entry kinds.
const (
	TrashApp = "app"
	TrashDB  = "addon"
)

// TrashEntry describes a trashed app or database. Items are the live
// record's variable items (the spec, and an app's previous spec and
// webhook secret), put back by a restore.
type TrashEntry struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // app | addon
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Name        string    `json:"name"`
	DeletedBy   string    `json:"deleted_by,omitempty"`
	Deleted     time.Time `json:"deleted"`
	Expires     time.Time `json:"expires"`
	// PurgeData: the delete asked for ?purge_data=true; the volumes go
	// with the purge.
	PurgeData bool `json:"purge_data,omitempty"`
	// Status: "" (in the trash), purging (expired; under way) or failed
	// (the purge failed: retried, Error says why).
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`

	Items map[string]string `json:"-"`
	Index uint64            `json:"-"`
}

// TrashPath is the entry's variable path ("" for a legacy ID, which has
// no project and so no trash).
func TrashPath(id string) string {
	p, rest, ok := strings.Cut(id, app.Sep)
	if !ok {
		return ""
	}
	env, name, ok := strings.Cut(rest, app.Sep)
	if !ok {
		return ""
	}
	return trashPrefix + p + "/" + env + "/" + name
}

func (s *Store) readTrash(path string, q *api.QueryOptions) (*TrashEntry, error) {
	v, _, err := s.c.Variables().Peek(path, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var e TrashEntry
	if err := json.Unmarshal([]byte(v.Items["entry"]), &e); err != nil {
		return nil, fmt.Errorf("decode trash %s: %w", path, err)
	}
	e.Kind = app.AddonKind(e.Kind)
	e.Items = map[string]string{}
	for k, val := range v.Items {
		if k != "entry" {
			e.Items[k] = val
		}
	}
	e.Index = v.ModifyIndex
	return &e, nil
}

// GetTrash reads the entry of an app or database ID (ErrNotFound: not in
// the trash). Read from the leader: a restore or purge right after the
// delete must see it.
func (s *Store) GetTrash(id string) (*TrashEntry, error) {
	path := TrashPath(id)
	if path == "" {
		return nil, ErrNotFound
	}
	return s.readTrash(path, nil)
}

// PutTrash writes the entry if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutTrash(e *TrashEntry) error {
	path := TrashPath(e.ID)
	if path == "" {
		return fmt.Errorf("%s has no project and cannot go to the trash", e.ID)
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	items := api.VariableItems{}
	maps.Copy(items, e.Items)
	items["entry"] = string(b)
	rec := &api.Variable{Path: path, Items: items, ModifyIndex: e.Index}
	var out *api.Variable
	if e.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		e.Index = out.ModifyIndex
	}
	return err
}

// DeleteTrash drops the entry (nothing else).
func (s *Store) DeleteTrash(id string) error {
	path := TrashPath(id)
	if path == "" {
		return nil
	}
	_, err := s.c.Variables().Delete(path, nil)
	return err
}

// ListTrash lists the entries of one project (all with ""), newest first.
func (s *Store) ListTrash(project string) ([]*TrashEntry, error) {
	prefix := trashPrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*TrashEntry{}
	for _, m := range metas {
		e, err := s.readTrash(m.Path, Stale)
		if err != nil {
			continue // purged meanwhile
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Deleted.After(out[j].Deleted) })
	return out, nil
}

// RecordItems reads the live record's variable items of an app or
// database (nil when there is none), for TrashEntry.Items.
func (s *Store) RecordItems(kind, id string) (map[string]string, error) {
	v, _, err := s.c.Variables().Peek(recordPath(kind, id), nil)
	if err != nil || v == nil {
		return nil, err
	}
	return maps.Clone(map[string]string(v.Items)), nil
}

// PutRecordItems writes the live record back as it was (a restore).
func (s *Store) PutRecordItems(kind, id string, items map[string]string) error {
	_, _, err := s.c.Variables().Create(&api.Variable{Path: recordPath(kind, id), Items: api.VariableItems(items)}, nil)
	return err
}

// DeleteRecord removes the live record alone: env, files, history, the
// password and everything else of the app or database stay.
func (s *Store) DeleteRecord(kind, id string) error {
	_, err := s.c.Variables().Delete(recordPath(kind, id), nil)
	return err
}

func recordPath(kind, id string) string {
	if kind == TrashDB {
		return dbPrefix + id
	}
	return appPrefix + id
}

// App decodes a trashed app's spec (no env, no file contents).
func (e *TrashEntry) App() (*app.App, error) {
	if e.Kind != TrashApp {
		return nil, fmt.Errorf("%s is a database", e.ID)
	}
	var a app.App
	if err := json.Unmarshal([]byte(e.Items["spec"]), &a); err != nil {
		return nil, fmt.Errorf("decode %s: %w", e.ID, err)
	}
	a.ID = e.ID
	a.Normalize()
	return &a, nil
}

// DB decodes a trashed database's spec.
func (e *TrashEntry) DB() (*app.Database, error) {
	if e.Kind != TrashDB {
		return nil, fmt.Errorf("%s is an app", e.ID)
	}
	var d app.Database
	if err := json.Unmarshal([]byte(e.Items["spec"]), &d); err != nil {
		return nil, fmt.Errorf("decode %s: %w", e.ID, err)
	}
	d.ID = e.ID
	d.Normalize()
	return &d, nil
}
