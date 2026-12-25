package store

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Base image updates: per git app the base images its last successful
// build used (flotila/base-images/<app>), and the digests the loop found
// per image (flotila/base-checks, one record for every app so an image
// used by many apps is looked up once).

const (
	baseImagesPrefix = "flotila/base-images/"
	baseChecksPath   = "flotila/base-checks"
	baseChecksLease  = "flotila/base-checks-lease"
)

// BaseImageState is a base image of an app's build.
type BaseImageState struct {
	Image  string   `json:"image"`            // as the Dockerfile names it (app.BaseImage)
	Stages []string `json:"stages,omitempty"` // stages that use it
	Pinned bool     `json:"pinned,omitempty"` // by digest: never checked
	// Digest the build used (from BuildKit's log, else looked up when the
	// build was recorded).
	Digest string `json:"digest,omitempty"`
	// Latest: the digest the tag pointed to at the last check, when it
	// differs from Digest (an update); Checked the time of that check.
	Latest  string    `json:"latest,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	Error   string    `json:"error,omitempty"`
}

// Updated reports whether a newer digest of the image's tag was found.
func (b BaseImageState) Updated() bool {
	return !b.Pinned && b.Digest != "" && b.Latest != "" && b.Latest != b.Digest
}

// BaseImages is an app's record.
type BaseImages struct {
	App      string           `json:"app"`
	Build    string           `json:"build"`             // the build the bases come from
	Builder  string           `json:"builder,omitempty"` // dockerfile, railpack or static
	Recorded time.Time        `json:"recorded,omitzero"`
	Bases    []BaseImageState `json:"bases"`
	// Notes: why some (or all) bases are not checked: a variable without
	// a value, a Railpack plan that named none, a Dockerfile too large.
	Notes []string `json:"notes,omitempty"`
	// Notified: the update last announced (base_image_updated), as
	// "<image>@<digest>" lines, and when.
	Notified   string    `json:"notified,omitempty"`
	NotifiedAt time.Time `json:"notified_at,omitzero"`
	Detail     string    `json:"detail,omitempty"` // the event's text
	// Rebuilt: when the last rebuild for an update started (at most one a
	// day), RebuildBuild its build ID; RebuildError why the last one did
	// not start.
	Rebuilt      time.Time `json:"rebuilt,omitzero"`
	RebuildBuild string    `json:"rebuild_build,omitempty"`
	RebuildError string    `json:"rebuild_error,omitempty"`
}

// BaseCheck is the newest digest found for one image.
type BaseCheck struct {
	Digest  string    `json:"digest,omitempty"`
	Checked time.Time `json:"checked"`
	Error   string    `json:"error,omitempty"`
}

func baseImagesPath(appID string) string { return baseImagesPrefix + appID }

// BaseImages is an app's record; nil when none was recorded.
func (s *Store) BaseImages(appID string) (*BaseImages, error) {
	items, err := s.GetVar("default", baseImagesPath(appID))
	if err != nil || items == nil {
		return nil, err
	}
	r := &BaseImages{}
	if err := json.Unmarshal([]byte(items["record"]), r); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) PutBaseImages(r *BaseImages) error {
	b, _ := json.Marshal(r)
	return s.PutVar("default", baseImagesPath(r.App), map[string]string{"record": string(b)})
}

func (s *Store) DeleteBaseImages(appID string) {
	_, _ = s.c.Variables().Delete(baseImagesPath(appID), nil)
}

// ListBaseImages reads every app's record.
func (s *Store) ListBaseImages() ([]*BaseImages, error) {
	metas, _, err := s.c.Variables().PrefixList(baseImagesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*BaseImages
	for _, m := range metas {
		if r, err := s.BaseImages(strings.TrimPrefix(m.Path, baseImagesPrefix)); err == nil && r != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// BaseChecks are the checks by image key (app.ImageKey).
func (s *Store) BaseChecks() (map[string]BaseCheck, error) {
	items, err := s.GetVar("default", baseChecksPath)
	if err != nil {
		return nil, err
	}
	out := map[string]BaseCheck{}
	if items != nil {
		json.Unmarshal([]byte(items["images"]), &out)
	}
	return out, nil
}

func (s *Store) PutBaseChecks(m map[string]BaseCheck) error {
	b, _ := json.Marshal(m)
	return s.PutVar("default", baseChecksPath, map[string]string{"images": string(b)})
}

// TakeBaseChecksLease: one replica at a time records and checks bases.
func (s *Store) TakeBaseChecksLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(baseChecksLease, owner, now, until)
}
