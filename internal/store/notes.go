package store

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Notes: a Markdown note per app and per database (runbook, owners,
// links), written by the project's deployers (server/notes.go). The note
// is flotila/notes/<id> (apps and databases share the ID space of Nomad
// jobs); each of the previous NoteVersionsKept versions is a variable of
// its own, flotila/note-versions/<id>/<slot> with slot = version % 10, so
// a 32 KiB note and its history never share one variable (64 KiB).

const (
	notesPrefix       = "flotila/notes/"
	noteVersionPrefix = "flotila/note-versions/"
	// NoteVersionsKept: previous versions kept.
	NoteVersionsKept = 10
)

// Note is an app's or a database's note.
type Note struct {
	Kind    string    `json:"kind"` // app | addon
	ID      string    `json:"id"`
	Text    string    `json:"text"`
	Version int       `json:"version"` // 0: never written
	By      string    `json:"by,omitempty"`
	Updated time.Time `json:"updated,omitzero"`
	// History: the previous versions without their text, newest first.
	History []NoteVersion `json:"history"`
	Index   uint64        `json:"-"`
}

// NoteVersion is one version of a note (Text only when read by itself).
type NoteVersion struct {
	Version int       `json:"version"`
	By      string    `json:"by,omitempty"`
	Updated time.Time `json:"updated"`
	Bytes   int       `json:"bytes"`
	Text    string    `json:"text,omitempty"`
}

// Meta is the note's version without its text.
func (n *Note) Meta() NoteVersion {
	return NoteVersion{Version: n.Version, By: n.By, Updated: n.Updated, Bytes: len(n.Text)}
}

// Next is the note after a change to text by by: the current version
// goes to the front of the history (capped at NoteVersionsKept).
func (n *Note) Next(text, by string, now time.Time) *Note {
	hist := []NoteVersion{}
	if n.Version > 0 {
		hist = append(hist, n.Meta())
	}
	hist = append(hist, n.History...)
	if len(hist) > NoteVersionsKept {
		hist = hist[:NoteVersionsKept]
	}
	return &Note{Kind: n.Kind, ID: n.ID, Text: text, Version: n.Version + 1, By: by, Updated: now.UTC(), History: hist, Index: n.Index}
}

func noteVersionPath(id string, version int) string {
	return noteVersionPrefix + id + "/" + strconv.Itoa(version%NoteVersionsKept)
}

func decodeNote(v *api.Variable) (*Note, error) {
	var n Note
	if err := json.Unmarshal([]byte(v.Items["meta"]), &n); err != nil {
		return nil, err
	}
	n.Kind = app.AddonKind(n.Kind)
	n.Text, n.Index = v.Items["text"], v.ModifyIndex
	if n.History == nil {
		n.History = []NoteVersion{}
	}
	return &n, nil
}

// GetNote reads a note from the leader (ErrNotFound: none).
func (s *Store) GetNote(id string) (*Note, error) {
	return s.getNote(id, nil)
}

// GetNoteStale reads a note from any server (search).
func (s *Store) GetNoteStale(id string) (*Note, error) {
	return s.getNote(id, Stale)
}

func (s *Store) getNote(id string, q *api.QueryOptions) (*Note, error) {
	v, _, err := s.c.Variables().Peek(notesPrefix+id, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeNote(v)
}

// PutNote writes n if the note is unchanged since read (Index; 0 = new).
func (s *Store) PutNote(n *Note) error {
	meta := *n
	meta.Text = ""
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	err = s.checkedPut(&api.Variable{Path: notesPrefix + n.ID, ModifyIndex: n.Index,
		Items: api.VariableItems{"meta": string(b), "text": n.Text}})
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrChanged
	}
	return err
}

// PutNoteVersion keeps a previous version in its slot.
func (s *Store) PutNoteVersion(id string, v NoteVersion) error {
	text := v.Text
	v.Text = ""
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: noteVersionPath(id, v.Version),
		Items: api.VariableItems{"meta": string(b), "text": text}}, nil)
	return err
}

// NoteVersionAt reads a previous version (ErrNotFound: not kept).
func (s *Store) NoteVersionAt(id string, version int) (*NoteVersion, error) {
	if version < 1 {
		return nil, ErrNotFound
	}
	v, _, err := s.c.Variables().Peek(noteVersionPath(id, version), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var nv NoteVersion
	if err := json.Unmarshal([]byte(v.Items["meta"]), &nv); err != nil {
		return nil, err
	}
	if nv.Version != version { // the slot holds a newer one
		return nil, ErrNotFound
	}
	nv.Text = v.Items["text"]
	return &nv, nil
}

// NoteIDs lists the IDs that have a note.
func (s *Store) NoteIDs() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(notesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		if id := strings.TrimPrefix(m.Path, notesPrefix); !strings.Contains(id, "/") {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// DeleteNote removes a note and its versions (with the app or database).
func (s *Store) DeleteNote(id string) error {
	n, err := s.GetNote(id)
	if errors.Is(err, ErrNotFound) {
		return nil // versions exist only beside a note
	} else if err != nil {
		return err
	}
	for v := n.Version - 1; v >= max(1, n.Version-NoteVersionsKept); v-- {
		if _, err := s.c.Variables().Delete(noteVersionPath(id, v), nil); err != nil {
			return err
		}
	}
	_, err = s.c.Variables().Delete(notesPrefix+id, nil)
	return err
}
