package store

import (
	"encoding/json"
	"time"
)

// Build image retention: the cluster settings (flotila/registry/retention)
// and the last run of the loop (flotila/registry/retention-state), apart
// so a settings save never races the loop's write.

const (
	imageRetentionPath  = "flotila/registry/retention"
	imageRetentionState = "flotila/registry/retention-state"
	imageRetentionLease = "flotila/registry/retention-lease"
)

// ImageRetention is the cluster's retention setting.
type ImageRetention struct {
	// KeepImages: the newest build images kept per app when the app does
	// not say (source.keep_images). 0: app.DefaultKeepImages.
	KeepImages int `json:"keep_images,omitempty"`
	// Off: the loop deletes nothing (manual deletes still work).
	Off bool `json:"off,omitempty"`
}

// ImageRetentionRun is what the last run did.
type ImageRetentionRun struct {
	Last     time.Time `json:"last,omitzero"`
	Apps     int       `json:"apps"`    // repositories looked at
	Deleted  int       `json:"deleted"` // tags deleted
	Freed    int64     `json:"freed"`   // bytes of the deleted images (before zot's GC dedups)
	Error    string    `json:"error,omitempty"`
	Total    int       `json:"total_deleted"` // since the record was created
	Registry string    `json:"registry,omitempty"`
}

func (s *Store) ImageRetention() (*ImageRetention, error) {
	items, err := s.GetVar("default", imageRetentionPath)
	if err != nil {
		return nil, err
	}
	r := &ImageRetention{}
	if items != nil {
		json.Unmarshal([]byte(items["settings"]), r)
	}
	return r, nil
}

func (s *Store) PutImageRetention(r *ImageRetention) error {
	b, _ := json.Marshal(r)
	return s.PutVar("default", imageRetentionPath, map[string]string{"settings": string(b)})
}

func (s *Store) ImageRetentionRun() (*ImageRetentionRun, error) {
	items, err := s.GetVar("default", imageRetentionState)
	if err != nil {
		return nil, err
	}
	r := &ImageRetentionRun{}
	if items != nil {
		json.Unmarshal([]byte(items["run"]), r)
	}
	return r, nil
}

func (s *Store) PutImageRetentionRun(r *ImageRetentionRun) error {
	b, _ := json.Marshal(r)
	return s.PutVar("default", imageRetentionState, map[string]string{"run": string(b)})
}

// TakeImageRetentionLease: one replica at a time prunes the registry.
func (s *Store) TakeImageRetentionLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(imageRetentionLease, owner, now, until)
}
