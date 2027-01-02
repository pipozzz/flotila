package store

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Builds that wait for their turn: with a limit on builds running at once,
// or while the node pool they go to has no ready node, a build's Nomad job
// is kept in flotila/build-queue/<app> and registered later by one replica
// (server/buildqueue.go). One entry per app: a newer build replaces it.

const (
	buildConfigPath  = "flotila/build-settings"
	buildQueuePrefix = "flotila/build-queue/"
	buildQueueLease  = "flotila/build-queue-lease"
)

// BuildConfig is the cluster's build setting.
type BuildConfig struct {
	// Pool: the node pool builds run in ("": the default one).
	Pool string `json:"pool,omitempty"`
	// MaxRunning: builds at once in the cluster (0: no limit).
	MaxRunning int `json:"max_running,omitempty"`
}

// BuildConfig reads the setting (zero when none is stored).
func (s *Store) BuildConfig() (BuildConfig, error) {
	var c BuildConfig
	v, _, err := s.c.Variables().Peek(buildConfigPath, nil)
	if err != nil || v == nil {
		return c, err
	}
	err = json.Unmarshal([]byte(v.Items["settings"]), &c)
	return c, err
}

// PutBuildConfig stores it (a zero one is removed).
func (s *Store) PutBuildConfig(c BuildConfig) error {
	if c == (BuildConfig{}) {
		_, err := s.c.Variables().Delete(buildConfigPath, nil)
		return err
	}
	raw, _ := json.Marshal(c)
	_, _, err := s.c.Variables().Update(&api.Variable{Path: buildConfigPath, Items: api.VariableItems{"settings": string(raw)}}, nil)
	return err
}

// QueuedBuild is a build waiting for its turn.
type QueuedBuild struct {
	App     string    `json:"app"`
	Project string    `json:"project"`
	Build   string    `json:"build"`
	Ref     string    `json:"ref"`
	Image   string    `json:"image"`
	Cache   string    `json:"cache,omitempty"`
	By      string    `json:"by,omitempty"`
	Pool    string    `json:"pool"`
	Time    time.Time `json:"time"`
	// Since: when the app began to wait (kept by a newer build that
	// replaces this one, so an app that is pushed to often has its turn).
	Since time.Time `json:"since"`
	// Upload: the uploaded source's token ("": cloned from git).
	Upload string `json:"upload,omitempty"`

	Job   *api.Job `json:"-"`
	index uint64
}

func buildQueuePath(appID string) string { return buildQueuePrefix + appID }

// QueueBuild stores b, or replaces the app's entry, which it returns.
func (s *Store) QueueBuild(b *QueuedBuild) (replaced *QueuedBuild, err error) {
	job, err := json.Marshal(b.Job)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(job)
	zw.Close()
	for range 10 {
		old, err := s.QueuedBuild(b.App)
		if err != nil {
			return nil, err
		}
		var idx uint64
		if old != nil {
			idx, b.Since = old.index, old.Since
		}
		raw, _ := json.Marshal(b)
		err = s.checkedPut(&api.Variable{Path: buildQueuePath(b.App), ModifyIndex: idx,
			Items: api.VariableItems{"build": string(raw), "job": base64.StdEncoding.EncodeToString(buf.Bytes())}})
		if err == nil {
			return old, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("the app's waiting build changed too often")
}

// QueuedBuild is the app's waiting build (nil: none).
func (s *Store) QueuedBuild(appID string) (*QueuedBuild, error) {
	v, _, err := s.c.Variables().Peek(buildQueuePath(appID), nil)
	if err != nil || v == nil {
		return nil, err
	}
	b := &QueuedBuild{index: v.ModifyIndex}
	if err := json.Unmarshal([]byte(v.Items["build"]), b); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(v.Items["job"])
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if raw, err = io.ReadAll(zr); err != nil {
		return nil, err
	}
	return b, json.Unmarshal(raw, &b.Job)
}

// QueuedBuilds lists the waiting builds, in no order; one that cannot be
// read is left out with the last error.
func (s *Store) QueuedBuilds() ([]*QueuedBuild, error) {
	paths, err := s.paths(buildQueuePrefix)
	if err != nil {
		return nil, err
	}
	var out []*QueuedBuild
	for _, p := range paths {
		b, e := s.QueuedBuild(strings.TrimPrefix(p, buildQueuePrefix))
		if e != nil {
			err = e
		} else if b != nil {
			out = append(out, b)
		}
	}
	return out, err
}

// HasQueuedBuilds: whether any build waits.
func (s *Store) HasQueuedBuilds() (bool, error) {
	metas, _, err := s.c.Variables().PrefixList(buildQueuePrefix, &api.QueryOptions{PerPage: 1})
	return len(metas) > 0, err
}

// DropQueuedBuild removes b, unless a newer build took its place.
func (s *Store) DropQueuedBuild(b *QueuedBuild) error {
	_, err := s.c.Variables().CheckedDelete(buildQueuePath(b.App), b.index, nil)
	if errors.As(err, new(api.ErrCASConflict)) {
		return nil
	}
	return err
}

// DeleteQueuedBuild removes the waiting build of an app.
func (s *Store) DeleteQueuedBuild(appID string) error {
	_, err := s.c.Variables().Delete(buildQueuePath(appID), nil)
	return err
}

// TakeBuildQueueLease: one replica at a time starts waiting builds.
func (s *Store) TakeBuildQueueLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(buildQueueLease, owner, now, until)
}
