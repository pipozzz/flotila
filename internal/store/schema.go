package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	schemaPath   = "flotila/schema"
	backupPrefix = "flotila/backup/"
	statePrefix  = "flotila/"
)

// Schema is the version of the stored data. A control plane migrates the
// data up to the version it knows; a control plane that finds a newer
// version (or a migration in progress) only reads.
type Schema struct {
	Version int `json:"version"`
	// A migration in progress: target version, the replica running it, its
	// lease and the backup taken before it started.
	Target     int          `json:"target,omitempty"`
	Owner      string       `json:"owner,omitempty"`
	LeaseUntil time.Time    `json:"lease_until,omitzero"`
	Backup     string       `json:"backup,omitempty"`
	History    []SchemaStep `json:"history,omitempty"`

	index uint64
}

// SchemaStep records one migration or restore.
type SchemaStep struct {
	From   int       `json:"from"`
	To     int       `json:"to"`
	At     time.Time `json:"at"`
	By     string    `json:"by"`               // binary version
	Backup string    `json:"backup,omitempty"` // taken before it
	Note   string    `json:"note,omitempty"`
}

// GetSchema reads the schema from the leader. No record: version 0.
func (s *Store) GetSchema() (*Schema, error) {
	v, _, err := s.c.Variables().Peek(schemaPath, nil)
	if err != nil {
		return nil, err
	}
	sc := &Schema{}
	if v == nil {
		return sc, nil
	}
	if err := json.Unmarshal([]byte(v.Items["schema"]), sc); err != nil {
		return nil, fmt.Errorf("decode schema: %w", err)
	}
	sc.index = v.ModifyIndex
	return sc, nil
}

// PutSchema writes the schema if nobody changed it since it was read.
func (s *Store) PutSchema(sc *Schema) error {
	if len(sc.History) > 50 {
		sc.History = sc.History[len(sc.History)-50:]
	}
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: schemaPath, Items: api.VariableItems{"schema": string(b)}, ModifyIndex: sc.index}
	if err := s.checkedPut(v); err != nil {
		return err
	}
	if got, _, err := s.c.Variables().Peek(schemaPath, nil); err == nil && got != nil {
		sc.index = got.ModifyIndex
	}
	return nil
}

// statePaths lists every variable of the platform state: flotila/* without
// the schema record and the backups.
func (s *Store) statePaths() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(statePrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		// Share links and their snapshots are short-lived copies of what
		// the views show (megabytes): not part of a state backup.
		if m.Path == schemaPath || strings.HasPrefix(m.Path, backupPrefix) ||
			strings.HasPrefix(m.Path, sharesPrefix) || strings.HasPrefix(m.Path, shareDataPrefix) {
			continue
		}
		out = append(out, m.Path)
	}
	sort.Strings(out)
	return out, nil
}

// Backup copies the platform state to flotila/backup/<name>/<path>. App
// env and database passwords (nomad/jobs/*) are not part of it: migrations
// do not change them.
func (s *Store) Backup(name string) (int, error) {
	paths, err := s.statePaths()
	if err != nil {
		return 0, err
	}
	for _, p := range paths {
		v, _, err := s.c.Variables().Peek(p, nil)
		if err != nil {
			return 0, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		if _, _, err := s.c.Variables().Create(&api.Variable{Path: backupPrefix + name + "/" + p, Items: v.Items}, nil); err != nil {
			return 0, fmt.Errorf("backup %s: %w", p, err)
		}
	}
	return len(paths), nil
}

// Backups lists backup names, oldest first (names start with a timestamp).
func (s *Store) Backups() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(backupPrefix, nil)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range metas {
		name, _, _ := strings.Cut(strings.TrimPrefix(m.Path, backupPrefix), "/")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Restore writes a backup back over the platform state. Records created
// after the backup are kept and returned.
func (s *Store) Restore(name string) (restored int, extra []string, err error) {
	prefix := backupPrefix + name + "/"
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return 0, nil, err
	}
	if len(metas) == 0 {
		return 0, nil, ErrNotFound
	}
	inBackup := map[string]bool{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return restored, nil, err
		}
		if v == nil {
			continue
		}
		p := strings.TrimPrefix(m.Path, prefix)
		inBackup[p] = true
		if _, _, err := s.c.Variables().Create(&api.Variable{Path: p, Items: v.Items}, nil); err != nil {
			return restored, nil, fmt.Errorf("restore %s: %w", p, err)
		}
		restored++
	}
	paths, err := s.statePaths()
	if err != nil {
		return restored, nil, err
	}
	for _, p := range paths {
		if !inBackup[p] {
			extra = append(extra, p)
		}
	}
	return restored, extra, nil
}

// DeleteBackup removes one backup.
func (s *Store) DeleteBackup(name string) error {
	metas, _, err := s.c.Variables().PrefixList(backupPrefix+name+"/", nil)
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

// RawSpec reads the spec item of a record (apps, dbs) with its index, for
// rewriting it in place.
func (s *Store) RawSpec(path string) (spec string, v *api.Variable, err error) {
	v, _, err = s.c.Variables().Peek(path, nil)
	if err != nil || v == nil {
		return "", v, err
	}
	return v.Items["spec"], v, nil
}

// PutRawSpec replaces the spec item, keeping the other items, if the
// record did not change since it was read.
func (s *Store) PutRawSpec(v *api.Variable, spec string) error {
	items := api.VariableItems{}
	for k, val := range v.Items {
		items[k] = val
	}
	items["spec"] = spec
	return s.checkedPut(&api.Variable{Path: v.Path, Items: items, ModifyIndex: v.ModifyIndex})
}

// AppPaths and DBPaths list the record paths (for migrations).
func (s *Store) AppPaths() ([]string, error) { return s.paths(appPrefix) }
func (s *Store) DBPaths() ([]string, error)  { return s.paths(dbPrefix) }

func (s *Store) ProjectPaths() ([]string, error)          { return s.paths(projectPrefix) }
func (s *Store) TemplateRegistryPaths() ([]string, error) { return s.paths(templateRegistryPrefix) }

func (s *Store) paths(prefix string) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, m.Path)
	}
	return out, nil
}
