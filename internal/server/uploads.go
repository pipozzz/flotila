package server

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Uploaded sources (flotila deploy -dir): the CLI sends the build context as
// a tar.gz; the replica that takes it keeps it in a temporary file and
// starts a build that downloads it from this replica (GET /api/sources/
// <token>, the token in the build job's spec, one download, expiring after
// sourceTTL). Nothing shared stores it: a build that cannot reach the
// replica, or a replica that restarts first, fails the build, and the
// deploy is simply run again.

const (
	// MaxSourceBytes is the largest upload (compressed).
	MaxSourceBytes = 100 << 20
	sourceTTL      = 30 * time.Minute
)

var sourceTokenRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SetSourceURL sets the base URL builds reach this replica at (its own
// address in the cluster, e.g. http://10.0.0.5:24312); "" disables uploads.
func (s *Server) SetSourceURL(u string) { s.sourceURL = strings.TrimRight(u, "/") }

func (s *Server) sourceDir() string { return filepath.Join(os.TempDir(), "flotila-sources") }

// uploadSource: POST /api/apps/{name}/source with a tar.gz of the build
// context → {"app","build_id"}. The app builds it with its builder and
// settings (context, Dockerfile) instead of cloning its repository.
func (s *Server) uploadSource(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	switch {
	case a.Source == nil:
		httpErr(w, 409, errors.New("the app deploys an image: give it a git source (its builder settings) to build uploads"))
		return
	case a.FollowsApp() != "":
		httpErr(w, 409, followerError(a.FollowsApp()))
		return
	case s.buildOpts().Registry == "":
		httpErr(w, 409, errNoRegistry)
		return
	case s.sourceURL == "":
		httpErr(w, 409, errors.New("uploads are off on this replica: no address builds can reach it at (FLOTILA_SOURCE_URL)"))
		return
	}
	if err := os.MkdirAll(s.sourceDir(), 0o700); err != nil {
		httpErr(w, 500, err)
		return
	}
	tok := make([]byte, 32)
	rand.Read(tok)
	token := hex.EncodeToString(tok)
	path := filepath.Join(s.sourceDir(), token+".tar.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), http.MaxBytesReader(w, r.Body, MaxSourceBytes))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpErr(w, 413, fmt.Errorf("the source is over %d MiB (compressed): leave out what the build does not need (.dockerignore)", MaxSourceBytes>>20))
			return
		}
		httpErr(w, 400, err)
		return
	}
	if err := checkSourceArchive(path); err != nil {
		os.Remove(path)
		httpErr(w, 400, err)
		return
	}
	sum := hex.EncodeToString(h.Sum(nil))
	ref := "upload:" + sum[:12]
	id := newBuildID()
	if err := s.syncBuildSecrets(a); err != nil {
		os.Remove(path)
		httpErr(w, 422, err)
		return
	}
	if err := s.syncBuildPushAuthFor(a.ID, a.Project); err != nil {
		os.Remove(path)
		httpErr(w, 502, err)
		return
	}
	o, conf, err := s.buildOptsFor(a)
	o.By = starter(r)
	if err != nil {
		os.Remove(path)
		httpErr(w, 422, err)
		return
	}
	job := render.UploadBuildJob(a, id, ref, s.sourceURL+"/api/sources/"+token, o)
	if err := s.submitBuild(a, job, o, conf, token); err != nil {
		os.Remove(path)
		httpErr(w, 502, err)
		return
	}
	slog.Info("build started", "app", a.ID, "build", id, "ref", ref, "bytes", n, "user", who(r).Name)
	writeJSON(w, map[string]string{"app": a.ID, "build_id": id, "ref": ref})
}

// checkSourceArchive reads the archive through: a gzip of a tar, with
// relative paths that stay inside the context.
func checkSourceArchive(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("not a tar.gz: %w", err)
	}
	tr := tar.NewReader(zr)
	files := 0
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("not a tar.gz: %w", err)
		}
		name := filepath.ToSlash(filepath.Clean(hd.Name))
		if filepath.IsAbs(hd.Name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("archive entry %q leaves the context", hd.Name)
		}
		files++
	}
	if files == 0 {
		return errors.New("the archive is empty")
	}
	return nil
}

// serveSource: GET /api/sources/{token}, for the build job (no user: the
// token is the credential). Served once, then removed.
func (s *Server) serveSource(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !sourceTokenRe.MatchString(token) {
		httpErr(w, 404, store.ErrNotFound)
		return
	}
	path := filepath.Join(s.sourceDir(), token+".tar.gz")
	// Claim it: a second download finds nothing.
	claimed := path + ".serving"
	if err := os.Rename(path, claimed); err != nil {
		httpErr(w, 404, errors.New("no such upload (served already, expired, or on another replica)"))
		return
	}
	defer os.Remove(claimed)
	f, err := os.Open(claimed)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/gzip")
	if st, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	}
	io.Copy(w, f)
}

// sweepSources removes uploads nobody downloaded within sourceTTL.
func (s *Server) sweepSources() {
	entries, err := os.ReadDir(s.sourceDir())
	if err != nil {
		return
	}
	if len(entries) > 0 {
		s.keepQueuedSources(func(token string) {
			now := time.Now()
			os.Chtimes(filepath.Join(s.sourceDir(), token+".tar.gz"), now, now)
		})
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > sourceTTL {
			os.Remove(filepath.Join(s.sourceDir(), e.Name()))
		}
	}
}
