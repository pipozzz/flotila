package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Config in the repository (source.config_path): the build prints the
// file into its log (render.RepoConfigMark), and deploying the build first
// applies it to the app through the normal save path (putApp: validation,
// quotas, links, env history, cron, release), then deploys the build's
// image with it. An invalid file marks the build failed and nothing is
// deployed; the previous version keeps running.

// buildConfigTries: right after a build task finishes, its log can still
// be empty or short (the logs are read from the node while the task's
// last output is being written); a log without the config line is read
// again before the build counts as failed.
var buildConfigTries, buildConfigWait = 5, time.Second

// buildConfig reads the config file a finished build printed. none: the
// repository has no file at that path.
func (s *Server) buildConfig(allocID string) (raw []byte, none bool, err error) {
	al, _, err := s.nomad.Allocations().Info(allocID, sysQ)
	if err != nil {
		return nil, false, fmt.Errorf("build log: %w", err)
	}
	for try := 1; ; try++ {
		var found []byte
		out := s.logFiles(al, "build", "stdout", 4*app.MaxRepoConfig)
		found, none = configLine(out)
		switch {
		case none:
			return nil, true, nil
		case found != nil:
			raw, err = base64.StdEncoding.DecodeString(string(found))
			if err != nil {
				return nil, false, fmt.Errorf("build log: config: %w", err)
			}
			return raw, false, nil
		case try >= buildConfigTries:
			return nil, false, fmt.Errorf("the build log has no config line (alloc %.8s, %d bytes read; rebuild)", al.ID, len(out))
		}
		time.Sleep(buildConfigWait)
	}
}

// configLine finds the last config line of a build log: the file
// (base64) or none.
func configLine(out []byte) (found []byte, none bool) {
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		switch {
		case bytes.HasPrefix(line, []byte(render.RepoConfigMark)):
			found, none = bytes.TrimPrefix(line, []byte(render.RepoConfigMark)), false
		case bytes.Equal(line, []byte(render.RepoConfigNone)):
			found, none = nil, true
		}
	}
	return found, none
}

// buildRequest is the identity a pushed build's config is applied as: a
// deployer in the app's project, named after the build in the env history.
func buildRequest(a *app.App, buildID string) *http.Request {
	id := worker("build:"+buildID, "build", []string{a.Project})
	return httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(context.Background(), idKey{}, id))
}

// deployWithConfig applies build b's repository config to a and deploys
// b's image with it. On an error the build counts as handled (a.Build) and
// the error is kept in a.RepoConfig for the builds list and notifications.
// handled is the newest build the reconciler should consider acted on.
func (s *Server) deployWithConfig(r *http.Request, a *app.App, b buildView, handled string) error {
	st := &app.RepoConfigState{Build: b.ID, Path: b.config}
	// a may carry the new image's signature check (prepareBuild); a
	// build that is not deployed keeps the stored one.
	prevSig := a.Signature
	if cur, err := s.store.Get(a.ID); err == nil {
		prevSig = cur.Signature
	}
	merged := a
	raw, none, err := s.buildConfig(b.allocID)
	switch {
	case err != nil:
	case none:
		st.None = true
	default:
		var applied *app.RepoConfigState
		if merged, applied, err = app.ApplyRepoConfig(a, raw); err == nil {
			merged.KeepAutoSize(a)
			applied.Build, applied.Path = b.ID, b.config
			st = applied
		}
	}
	if err == nil {
		for _, k := range st.Declared {
			if _, ok := merged.Env[k]; !ok {
				st.Missing = append(st.Missing, k)
			}
		}
		var body map[string]any
		if body, err = appBody(merged); err == nil {
			prevImage := a.Image
			// putApp keeps a git app's image, build and config state from
			// the stored record: store the new ones first.
			a.Image, a.Build, a.RepoConfig = b.Image, handled, st
			if err = s.store.Put(a); err != nil {
				return err
			}
			msg := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", a.ID, "", body)
			if msg == "" {
				slog.Info("deployed build with repository config", "app", a.ID, "build", b.ID, "managed", len(st.Managed))
				return nil
			}
			err = errors.New(msg)
			cur, gerr := s.store.Get(a.ID)
			if gerr != nil {
				return gerr
			}
			a = cur
			a.Image = prevImage
		}
	}
	st.Error = err.Error()
	a.Build, a.RepoConfig, a.Signature = handled, st, prevSig
	if perr := s.store.Put(a); perr != nil {
		return perr
	}
	slog.Warn("build not deployed: repository config", "app", a.ID, "build", b.ID, "err", err)
	return err
}

// appBody is a's PUT body: everything stored (env values included), with
// services whose count is the default left without one.
func appBody(a *app.App) (map[string]any, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	svcs, _ := doc["services"].([]any)
	for i, sv := range svcs {
		m, _ := sv.(map[string]any)
		if c, ok := m["count"].(float64); ok && c < 0 && i < len(a.Services) {
			delete(m, "count")
		}
	}
	for _, k := range []string{"repo_config", "scheduled", "sleeping", "released"} {
		delete(doc, k)
	}
	return doc, nil
}
