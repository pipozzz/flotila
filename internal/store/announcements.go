package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Announcements (server/announcements.go, #794): banners admins show to
// users ("cluster maintenance Saturday 22:00"), in one variable
// flotila/announcements (item "announcements": a JSON list), written
// check-and-set. Ended ones are pruned on the next write once they are
// older than AnnouncementKeep.

const (
	announcementsPath = "flotila/announcements"

	// AnnouncementsMax announcements kept at once (ended ones included
	// until they are pruned).
	AnnouncementsMax = 50
	// AnnouncementKeep: how long an ended announcement stays listed for
	// admins.
	AnnouncementKeep = 7 * 24 * time.Hour
	// announcementsMaxBytes keeps the variable under Nomad's 64 KiB.
	announcementsMaxBytes = 56 << 10
)

// Announcement is one banner.
type Announcement struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Body: Markdown, rendered without HTML (like notes).
	Body  string `json:"body,omitempty"`
	Level string `json:"level"` // info | warning | critical
	// Starts/Ends: shown from Starts until Ends (zero: until deleted).
	Starts time.Time `json:"starts"`
	Ends   time.Time `json:"ends,omitzero"`
	// Projects: empty = everyone signed in; else users who see one of them.
	Projects    []string `json:"projects,omitempty"`
	Dismissible bool     `json:"dismissible"`
	// Public: also on the sign-in page (title, body and level only).
	Public bool `json:"public,omitempty"`
	// Source: what made it ("" by hand, "node-maintenance:<id>",
	// "upgrade:<id>"); such ones end with what made them.
	Source  string    `json:"source,omitempty"`
	By      string    `json:"by"`
	Created time.Time `json:"created"`
}

// ActiveAt: shown at t.
func (a *Announcement) ActiveAt(t time.Time) bool {
	return !t.Before(a.Starts) && (a.Ends.IsZero() || t.Before(a.Ends))
}

// ErrAnnouncementsFull: AnnouncementsMax are kept already.
var ErrAnnouncementsFull = fmt.Errorf("at most %d announcements (56 KiB in all); delete some first", AnnouncementsMax)

// ListAnnouncements reads every announcement (from any server: the banner
// polls it and must work without quorum).
func (s *Store) ListAnnouncements() ([]Announcement, error) {
	l, _, err := s.peekAnnouncements(Stale)
	return l, err
}

func (s *Store) peekAnnouncements(q *api.QueryOptions) ([]Announcement, uint64, error) {
	if q != nil {
		cp := *q
		q = &cp
	}
	out, _, idx, err := s.readAnnouncements(q)
	return out, idx, err
}

// readAnnouncements also returns the stored text (a write that would not
// change it is skipped).
func (s *Store) readAnnouncements(q *api.QueryOptions) ([]Announcement, string, uint64, error) {
	v, _, err := s.c.Variables().Peek(announcementsPath, q)
	if err != nil {
		return nil, "", 0, err
	}
	out := []Announcement{}
	if v == nil {
		return out, "", 0, nil
	}
	raw := v.Items["announcements"]
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, "", 0, fmt.Errorf("announcements: %w", err)
		}
	}
	return out, raw, v.ModifyIndex, nil
}

// UpdateAnnouncements changes the list check-and-set (fn is retried on a
// concurrent write; read from the leader) and prunes announcements ended
// more than AnnouncementKeep ago; over the cap, the oldest ended ones go
// first. fn returning an error leaves the list as it was; a list that did
// not change is not written.
func (s *Store) UpdateAnnouncements(fn func([]Announcement) ([]Announcement, error)) ([]Announcement, error) {
	for range 8 {
		cur, raw, idx, err := s.readAnnouncements(nil)
		if err != nil {
			return nil, err
		}
		next, err := fn(cur)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		kept := []Announcement{}
		for _, a := range next {
			if !a.Ends.IsZero() && now.Sub(a.Ends) > AnnouncementKeep {
				continue
			}
			kept = append(kept, a)
		}
		for len(kept) > AnnouncementsMax {
			oldest := -1
			for i, a := range kept {
				if !a.Ends.IsZero() && !now.Before(a.Ends) && (oldest < 0 || a.Ends.Before(kept[oldest].Ends)) {
					oldest = i
				}
			}
			if oldest < 0 {
				return nil, ErrAnnouncementsFull
			}
			kept = append(kept[:oldest], kept[oldest+1:]...)
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.Encode(kept)
		b := bytes.TrimSpace(buf.Bytes())
		if len(b) > announcementsMaxBytes {
			return nil, ErrAnnouncementsFull
		}
		if string(b) == raw || (raw == "" && len(kept) == 0) {
			return kept, nil
		}
		v := &api.Variable{Path: announcementsPath, ModifyIndex: idx, Items: api.VariableItems{"announcements": string(b)}}
		if idx == 0 {
			_, _, err = s.c.Variables().CheckedCreate(v, nil)
		} else {
			_, _, err = s.c.Variables().CheckedUpdate(v, nil)
		}
		if err == nil {
			return kept, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("announcements: too many concurrent writes")
}
