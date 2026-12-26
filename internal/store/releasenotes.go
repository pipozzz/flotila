package store

import (
	"fmt"
	"time"
)

// Release notes: the text a deployer wrote for one deploy, replacing the
// notes flotila generates from its commits and settings changes
// (server/releasenotes.go). One variable per deploy,
// flotila/release-notes/<app>/<seq>, removed with the deploy record.

const releaseNotesPrefix = "flotila/release-notes/"

// ReleaseNote is a deploy's own release notes.
type ReleaseNote struct {
	Text    string
	By      string
	Updated time.Time
}

func releaseNotePath(app string, seq int) string {
	return fmt.Sprintf("%s%s/%06d", releaseNotesPrefix, app, seq)
}

// GetReleaseNote is the deploy's own notes (nil: none written).
func (s *Store) GetReleaseNote(app string, seq int) (*ReleaseNote, error) {
	items, err := s.GetVar("default", releaseNotePath(app, seq))
	if err != nil || items == nil {
		return nil, err
	}
	t, _ := time.Parse(time.RFC3339, items["updated"])
	return &ReleaseNote{Text: items["text"], By: items["by"], Updated: t}, nil
}

// PutReleaseNote stores the deploy's own notes.
func (s *Store) PutReleaseNote(app string, seq int, n *ReleaseNote) error {
	return s.PutVar("default", releaseNotePath(app, seq), map[string]string{
		"text": n.Text, "by": n.By, "updated": n.Updated.UTC().Format(time.RFC3339)})
}

// DeleteReleaseNote removes the deploy's own notes (back to generated).
func (s *Store) DeleteReleaseNote(app string, seq int) error {
	_, err := s.c.Variables().Delete(releaseNotePath(app, seq), nil)
	return err
}
