package server

// Notes (store/notes.go): a Markdown note per app and per database
// (runbook, owners, links), shown by the UI without HTML
// (web/src/lib/markdown.js). GET for the project's viewers, PUT for its
// deployers; every change keeps the previous version (10 kept), a PUT
// with "version" is refused with 409 when someone else saved meanwhile.
// Global search matches note text; export/apply carry it as `notes`;
// the note goes with its app or database.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

const (
	noteMaxBytes = 32 << 10
	// noteMaxEncoded bounds the text as JSON (quotes, backslashes and
	// tabs take two bytes there), so the variable stays under 64 KiB.
	noteMaxEncoded = 56 << 10
)

// validNote normalizes a note's text (CRLF to LF, trailing space
// trimmed) and checks it: UTF-8, no control characters but newlines and
// tabs, at most 32 KiB.
func validNote(text string) (string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	if !utf8.ValidString(text) {
		return "", errors.New("text: not valid UTF-8")
	}
	if len(text) > noteMaxBytes {
		return "", fmt.Errorf("text: at most %d KiB (%d bytes)", noteMaxBytes>>10, len(text))
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", fmt.Errorf("text: control character %U", r)
		}
	}
	if b, _ := json.Marshal(text); len(b) > noteMaxEncoded {
		return "", errors.New("text: too long once encoded (many quotes, backslashes or tabs)")
	}
	return text, nil
}

// noteKind: the kind of the note's owner from the route, after checking
// that it exists ("" and a written error otherwise).
func (s *Server) noteKind(w http.ResponseWriter, r *http.Request) (string, string) {
	id := r.PathValue("name")
	var err error
	kind := "app"
	if strings.HasPrefix(r.URL.Path, "/api/addons/") {
		kind = "database"
		_, err = s.store.GetDB(id)
	} else {
		_, err = s.store.Get(id)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpErr(w, 404, err)
		return "", ""
	case err != nil:
		httpErr(w, 500, err)
		return "", ""
	}
	return kind, id
}

// readNote: the note of id, an empty one when none was written.
func (s *Server) readNote(kind, id string) (*store.Note, error) {
	n, err := s.store.GetNote(id)
	if errors.Is(err, store.ErrNotFound) {
		return &store.Note{Kind: kind, ID: id, History: []store.NoteVersion{}}, nil
	}
	return n, err
}

// getNote: GET /api/{apps,dbs}/{name}/notes.
func (s *Server) getNote(w http.ResponseWriter, r *http.Request) {
	kind, id := s.noteKind(w, r)
	if id == "" {
		return
	}
	n, err := s.readNote(kind, id)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, n)
}

// getNoteVersion: GET /api/{apps,dbs}/{name}/notes/versions/{version},
// a previous version with its text.
func (s *Server) getNoteVersion(w http.ResponseWriter, r *http.Request) {
	_, id := s.noteKind(w, r)
	if id == "" {
		return
	}
	v, err := strconv.Atoi(r.PathValue("version"))
	if err != nil {
		httpErr(w, 400, errors.New("version: a number"))
		return
	}
	nv, err := s.store.NoteVersionAt(id, v)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("version not kept"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, nv)
}

// putNote: PUT /api/{apps,dbs}/{name}/notes {"text", "version"}; version
// (optional): the version the edit started from (409 when the note has
// moved on). An unchanged text writes nothing.
func (s *Server) putNote(w http.ResponseWriter, r *http.Request) {
	kind, id := s.noteKind(w, r)
	if id == "" {
		return
	}
	var b struct {
		Text    string `json:"text"`
		Version *int   `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	text, err := validNote(b.Text)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	n, code, err := s.writeNote(kind, id, text, b.Version, who(r).Name)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, n)
}

// writeNote stores text as the note's next version (check-and-set,
// retried); text is already valid.
func (s *Server) writeNote(kind, id, text string, base *int, by string) (*store.Note, int, error) {
	for range 5 {
		cur, err := s.readNote(kind, id)
		if err != nil {
			return nil, 500, err
		}
		if base != nil && *base != cur.Version {
			return nil, 409, fmt.Errorf("the note was changed meanwhile (version %d by %s); reload it", cur.Version, cur.By)
		}
		if cur.Text == text {
			return cur, 0, nil
		}
		if cur.Version > 0 {
			// Its slot first: if the note write loses, the slot still
			// holds this version's text (the winner writes the same).
			v := cur.Meta()
			v.Text = cur.Text
			if err := s.store.PutNoteVersion(id, v); err != nil {
				return nil, 500, err
			}
		}
		next := cur.Next(text, by, time.Now())
		next.Kind = kind
		if err = s.store.PutNote(next); err == nil {
			return next, 0, nil
		} else if !errors.Is(err, store.ErrChanged) {
			return nil, 500, err
		}
	}
	return nil, 409, errors.New("the note keeps changing; try again")
}

// noteSnippet: about width characters of text around the first match of
// q (lowercased), on one line.
func noteSnippet(text, q string, width int) string {
	lower := strings.ToLower(text)
	i := strings.Index(lower, q)
	if i < 0 || len(lower) != len(text) { // no match, or case folding moved the offsets
		i = 0
	}
	start := max(0, i-width/3)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(len(text), start+width)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	out := strings.Join(strings.Fields(text[start:end]), " ")
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}
