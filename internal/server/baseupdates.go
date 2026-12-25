package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Base image updates (source.base_updates). Each successful build of a
// git app prints its Dockerfile (or the images of its Railpack plan) into
// the build log; BuildKit prints the digest of every FROM it resolved.
// The base-updates loop, under a lease, records them for the app's newest
// successful build (flotila/base-images/<app>), then every baseCheckEvery
// looks up the digest each image's tag points to now, once per image for
// all apps (flotila/base-checks). A newer digest raises
// base_image_updated once per set of updates; with "rebuild" it also
// starts a build of the app's ref, at most once a day: the build then goes
// the way of a pushed one (freezes, approvals in protected environments,
// signatures, watch paths do not apply).

const (
	baseCheckEvery   = 6 * time.Hour
	baseRebuildEvery = 24 * time.Hour
	baseLease        = 10 * time.Minute
	// baseLogTries: runs that may find a finished build's log empty
	// before the build is recorded without bases.
	baseLogTries = 5
)

var errBaseBusy = errors.New("another replica is checking base images; try again in a minute")

// fromDigestRe: BuildKit's plain progress names each FROM with the
// digest it resolved ("#5 [build 1/4] FROM docker.io/library/golang:1.23@sha256:...").
var fromDigestRe = regexp.MustCompile(`FROM ([^\s@]+)@(sha256:[a-f0-9]{64})`)

// baseState holds what one replica remembers between loop runs.
type baseState struct {
	mu    sync.Mutex
	tries map[string]int // "<app>/<build>": runs that found its log empty
}

// BaseUpdates runs on every replica; the lease holder works.
func (s *Server) BaseUpdates(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("base-updates", func() {
				if err := s.baseUpdatesOnce(ctx, time.Now().UTC(), ""); err != nil && !errors.Is(err, errBaseBusy) {
					slog.Warn("base updates", "err", err)
				}
			})
		}
	}
}

// baseDigestFor is the digest an image's tag points to now (s.baseDigest
// in tests).
func (s *Server) baseDigestFor(ctx context.Context, image string) (string, error) {
	if s.baseDigest != nil {
		return s.baseDigest(ctx, image)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return s.registryClient().Digest(ctx, image)
}

// baseUpdatesOnce records new builds' bases and checks the images that are
// due. only: one app, checked now whatever the time (the API's check).
func (s *Server) baseUpdatesOnce(ctx context.Context, now time.Time, only string) error {
	if err := s.writable(); err != nil {
		return err
	}
	if held, err := s.store.TakeBaseChecksLease(replicaID, now, now.Add(baseLease)); err != nil {
		return err
	} else if !held {
		return errBaseBusy
	}
	ctx, cancel := context.WithTimeout(ctx, baseLease-time.Minute)
	defer cancel()
	ids, err := s.store.List()
	if err != nil {
		return err
	}
	type item struct {
		a   *app.App
		rec *store.BaseImages
	}
	var items []item
	for _, id := range ids {
		if only != "" && id != only {
			continue
		}
		a, err := s.store.Get(id)
		if err != nil || !a.Builds() {
			continue
		}
		rec, err := s.store.BaseImages(id)
		if err != nil {
			slog.Warn("base updates: record", "app", id, "err", err)
			continue
		}
		rec = s.recordBases(ctx, a, rec, now)
		if rec != nil {
			items = append(items, item{a, rec})
		}
	}

	checks, err := s.store.BaseChecks()
	if err != nil {
		return err
	}
	// The images due, once each; only those of apps with a policy.
	used := map[string]bool{}
	due := map[string]string{}
	for _, it := range items {
		if it.a.Source.BasePolicy() == app.BaseUpdatesOff && only == "" {
			continue
		}
		for _, b := range it.rec.Bases {
			if b.Pinned || b.Digest == "" {
				continue
			}
			k := app.ImageKey(b.Image)
			used[k] = true
			if c, ok := checks[k]; only != "" || !ok || now.Sub(c.Checked) >= baseCheckEvery {
				due[k] = b.Image
			}
		}
	}
	for k, img := range due {
		d, err := s.baseDigestFor(ctx, img)
		c := store.BaseCheck{Digest: d, Checked: now}
		if err != nil {
			c = checks[k] // keep the last digest found
			c.Checked, c.Error = now, err.Error()
		}
		checks[k] = c
	}
	if only == "" {
		for k := range checks {
			if !used[k] {
				delete(checks, k) // no app checks it any more
			}
		}
	}
	if len(due) > 0 || only == "" {
		if err := s.store.PutBaseChecks(checks); err != nil {
			return err
		}
	}
	for _, it := range items {
		before := fmt.Sprint(*it.rec)
		applyBaseChecks(it.rec, checks)
		if it.a.Source.BasePolicy() != app.BaseUpdatesOff {
			s.actOnBases(it.a, it.rec, now)
		}
		if fmt.Sprint(*it.rec) != before {
			if err := s.store.PutBaseImages(it.rec); err != nil {
				slog.Warn("base updates: store", "app", it.a.ID, "err", err)
			}
		}
	}
	return nil
}

// applyBaseChecks copies the checks' results into an app's bases.
func applyBaseChecks(rec *store.BaseImages, checks map[string]store.BaseCheck) {
	for i := range rec.Bases {
		b := &rec.Bases[i]
		c, ok := checks[app.ImageKey(b.Image)]
		if b.Pinned || !ok || c.Checked.Before(rec.Recorded) {
			continue
		}
		b.Checked, b.Error = c.Checked, c.Error
		if c.Digest != "" {
			b.Latest = c.Digest
		}
	}
}

// recordBases records the bases of the app's newest successful build when
// the record is of another one; the old record's notification and rebuild
// times carry over. It returns the record to work with (nil: none).
func (s *Server) recordBases(ctx context.Context, a *app.App, rec *store.BaseImages, now time.Time) *store.BaseImages {
	bs, err := s.builds(a.ID)
	if err != nil {
		return rec
	}
	var b *buildView
	for i := range bs {
		if bs[i].Status == "succeeded" {
			b = &bs[i]
			break
		}
	}
	if b == nil || (rec != nil && rec.Build == b.ID) {
		return rec
	}
	var stdout, stderr []byte
	if al, _, err := s.nomad.Allocations().Info(b.allocID, sysQ); err == nil {
		stdout = s.logFiles(al, "build", "stdout", 512<<10)
		stderr = s.logFiles(al, "build", "stderr", 4<<20)
	}
	if len(stdout) == 0 {
		// Not readable (yet): tried again in the next runs, then the build
		// is recorded without bases.
		s.baseState.mu.Lock()
		if s.baseState.tries == nil {
			s.baseState.tries = map[string]int{}
		}
		k := a.ID + "/" + b.ID
		s.baseState.tries[k]++
		n := s.baseState.tries[k]
		if n >= baseLogTries {
			delete(s.baseState.tries, k)
		}
		s.baseState.mu.Unlock()
		if n < baseLogTries {
			return rec
		}
	}
	nr := parseBuildBases(stdout, stderr, a.Source.BuildArgs)
	nr.App, nr.Build, nr.Recorded = a.ID, b.ID, now
	for i := range nr.Bases {
		x := &nr.Bases[i]
		if x.Pinned {
			_, x.Digest, _ = strings.Cut(x.Image, "@")
			continue
		}
		if x.Digest == "" { // not in the log: what the tag is now
			d, err := s.baseDigestFor(ctx, x.Image)
			if err != nil {
				x.Error = err.Error()
			}
			x.Digest = d
		}
	}
	if rec != nil {
		nr.Notified, nr.NotifiedAt, nr.Detail = rec.Notified, rec.NotifiedAt, rec.Detail
		nr.Rebuilt, nr.RebuildBuild = rec.Rebuilt, rec.RebuildBuild
	}
	if err := s.store.PutBaseImages(nr); err != nil {
		slog.Warn("base updates: record", "app", a.ID, "err", err)
		return rec
	}
	slog.Info("base images recorded", "app", a.ID, "build", b.ID, "bases", len(nr.Bases))
	return nr
}

// parseBuildBases reads a build's log: the builder, the Dockerfile's
// bases (or the Railpack plan's images) and the digests BuildKit used.
func parseBuildBases(stdout, stderr []byte, args map[string]string) *store.BaseImages {
	rec := &store.BaseImages{Bases: []store.BaseImageState{}}
	var df []byte
	var railpack []string
	hasDF := false
	for _, line := range bytes.Split(stdout, []byte("\n")) {
		l := string(bytes.TrimRight(line, "\r"))
		switch {
		case strings.HasPrefix(l, "flotila: builder "):
			rec.Builder = strings.TrimPrefix(l, "flotila: builder ")
		case strings.HasPrefix(l, render.DockerfileMark):
			b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(l, render.DockerfileMark))
			if err == nil {
				df, hasDF = b, true
			}
		case strings.HasPrefix(l, render.BaseImageMark):
			if img := strings.TrimSpace(strings.TrimPrefix(l, render.BaseImageMark)); img != "" && len(railpack) < app.MaxBaseImages {
				railpack = append(railpack, img)
			}
		case strings.HasPrefix(l, "flotila: ") && strings.HasSuffix(l, "too large to record its base images"):
			rec.Notes = append(rec.Notes, strings.TrimPrefix(l, "flotila: "))
		}
	}
	var bases []app.BaseImage
	switch {
	case hasDF:
		var notes []string
		bases, notes = app.DockerfileBases(df, args)
		rec.Notes = append(rec.Notes, notes...)
	case len(railpack) > 0:
		for _, img := range railpack {
			if !slices.ContainsFunc(bases, func(b app.BaseImage) bool { return b.Image == app.NormalizeImage(img) }) {
				bases = append(bases, app.BaseImage{Image: app.NormalizeImage(img), Stages: []string{"railpack"}})
			}
		}
	case rec.Builder == app.BuilderRailpack:
		rec.Notes = append(rec.Notes, "the Railpack plan names no images: base images are not checked")
	case len(rec.Notes) == 0:
		rec.Notes = append(rec.Notes, "the build log has no Dockerfile (a build from before base image updates, or the log is gone): rebuild to record the base images")
	}
	used := map[string]string{}
	for _, m := range fromDigestRe.FindAllSubmatch(stderr, -1) {
		used[app.ImageKey(string(m[1]))] = string(m[2])
	}
	for _, b := range bases {
		st := store.BaseImageState{Image: b.Image, Stages: b.Stages, Pinned: b.Pinned}
		if !b.Pinned {
			st.Digest = used[app.ImageKey(b.Image)]
		}
		rec.Bases = append(rec.Bases, st)
	}
	return rec
}

// updatedBases are the updated bases of a record, as "<image>@<digest>"
// lines (sorted, the notification's identity) and a text.
func updatedBases(rec *store.BaseImages) (key, text string) {
	var keys, texts []string
	for _, b := range rec.Bases {
		if b.Updated() {
			keys = append(keys, b.Image+"@"+b.Latest)
			texts = append(texts, fmt.Sprintf("%s (%s → %s)", b.Image, shortDigest(b.Digest), shortDigest(b.Latest)))
		}
	}
	slices.Sort(keys)
	return strings.Join(keys, "\n"), strings.Join(texts, ", ")
}

func shortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	return d
}

// actOnBases notifies a new set of updates and, with "rebuild", starts a
// build when the last one for an update is a day old.
func (s *Server) actOnBases(a *app.App, rec *store.BaseImages, now time.Time) {
	key, text := updatedBases(rec)
	if key == "" {
		rec.RebuildError = ""
		return
	}
	detail := "newer base image: " + text
	if a.Source.BasePolicy() == app.BaseUpdatesRebuild {
		if msg := s.baseRebuild(a, rec, now); msg != "" {
			detail += "; " + msg
		}
	}
	if key != rec.Notified {
		rec.Notified, rec.NotifiedAt, rec.Detail = key, now, detail
		slog.Info("base image updated", "app", a.ID, "updates", text)
	}
}

// baseRebuild starts a rebuild unless one ran in the last day, a build is
// under way, the app is paused or a freeze holds its environment. It
// returns what it did for the event ("" when nothing new).
func (s *Server) baseRebuild(a *app.App, rec *store.BaseImages, now time.Time) string {
	if !rec.Rebuilt.IsZero() && now.Sub(rec.Rebuilt) < baseRebuildEvery {
		return ""
	}
	if a.Source.Upload {
		rec.RebuildError = "built from uploads: deploy again with flotila deploy -dir"
		return ""
	}
	if a.IsPaused() {
		rec.RebuildError = "the app is paused"
		return ""
	}
	if f := s.frozenIn(a.Project, a.Environment, now); f != nil {
		rec.RebuildError = "a deploy freeze holds the environment; rebuilt when it ends"
		return ""
	}
	if bs, err := s.builds(a.ID); err == nil && len(bs) > 0 && (bs[0].Status == "queued" || bs[0].Status == "running") {
		rec.RebuildError = "waits for build " + bs[0].ID
		return ""
	}
	id, err := s.startPushedBuild(a, a.Source.Ref)
	if err != nil {
		rec.RebuildError = err.Error()
		slog.Warn("base updates: rebuild", "app", a.ID, "err", err)
		return ""
	}
	rec.Rebuilt, rec.RebuildBuild, rec.RebuildError = now, id, ""
	slog.Info("base updates: rebuild started", "app", a.ID, "build", id)
	return "rebuild started: build " + id
}

// baseEvents are the base_image_updated events since from.
func (s *Server) baseEvents(from time.Time) []event {
	recs, err := s.store.ListBaseImages()
	if err != nil {
		return nil
	}
	var out []event
	for _, r := range recs {
		if r.Notified == "" || r.NotifiedAt.Before(from) {
			continue
		}
		h := sha256.Sum256([]byte(r.Notified))
		p, _, _ := strings.Cut(r.App, app.Sep)
		out = append(out, event{Key: "base/" + r.App + "/" + hex.EncodeToString(h[:8]), Event: "base_image_updated", Name: r.App,
			Project: p, Time: r.NotifiedAt, Detail: r.Detail})
	}
	return out
}

// baseView is GET /api/apps/{id}/base-images.
type baseView struct {
	App    string `json:"app"`
	Policy string `json:"policy"` // off, notify or rebuild
	// From: the app whose builds these are (a follower's source).
	From      string          `json:"from,omitempty"`
	Recorded  bool            `json:"recorded"` // a build's bases were recorded
	Build     string          `json:"build,omitempty"`
	Builder   string          `json:"builder,omitempty"`
	At        time.Time       `json:"recorded_at,omitzero"`
	Bases     []baseImageView `json:"bases"`
	Notes     []string        `json:"notes,omitempty"`
	Updates   int             `json:"updates"`
	Notified  time.Time       `json:"notified_at,omitzero"`
	Detail    string          `json:"detail,omitempty"`
	Rebuilt   time.Time       `json:"rebuilt_at,omitzero"`
	RebuildID string          `json:"rebuild_build,omitempty"`
	RebuildEr string          `json:"rebuild_error,omitempty"`
	NextCheck time.Time       `json:"next_check,omitzero"`
}

type baseImageView struct {
	store.BaseImageState
	Update bool `json:"update"` // a newer digest of the tag exists
}

func (s *Server) baseImagesView(id string) (*baseView, int, error) {
	a, err := s.store.Get(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, 404, err
	} else if err != nil {
		return nil, 500, err
	}
	if a.Source == nil {
		return nil, 422, errors.New("app has no git source")
	}
	v := &baseView{App: a.ID, Policy: a.Source.BasePolicy(), Bases: []baseImageView{}}
	from := a.ID
	if f := a.FollowsApp(); f != "" {
		v.From, from = f, f
		if src, err := s.store.Get(f); err == nil {
			v.Policy = src.Source.BasePolicy()
		}
	}
	rec, err := s.store.BaseImages(from)
	if err != nil {
		return nil, 500, err
	}
	if rec == nil {
		return v, 200, nil
	}
	v.Recorded, v.Build, v.Builder, v.At, v.Notes = true, rec.Build, rec.Builder, rec.Recorded, rec.Notes
	v.Notified, v.Detail, v.Rebuilt, v.RebuildID, v.RebuildEr = rec.NotifiedAt, rec.Detail, rec.Rebuilt, rec.RebuildBuild, rec.RebuildError
	var last time.Time
	for _, b := range rec.Bases {
		v.Bases = append(v.Bases, baseImageView{BaseImageState: b, Update: b.Updated()})
		if b.Updated() {
			v.Updates++
		}
		if !b.Pinned && b.Digest != "" && (last.IsZero() || b.Checked.Before(last)) {
			last = b.Checked
		}
	}
	if v.Policy != app.BaseUpdatesOff && len(v.Bases) > 0 {
		if last.IsZero() {
			last = rec.Recorded
		}
		v.NextCheck = last.Add(baseCheckEvery)
	}
	return v, 200, nil
}

func (s *Server) getBaseImages(w http.ResponseWriter, r *http.Request) {
	v, code, err := s.baseImagesView(r.PathValue("name"))
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, v)
}

// checkBaseImages: POST /api/apps/{id}/base-images/check looks up the
// app's base images now (recording its newest build's first), and acts
// by its policy like the loop.
func (s *Server) checkBaseImages(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !a.Builds() {
		httpErr(w, 422, errors.New("only an app that builds its own image (a git source, not source.from_app) has base images"))
		return
	}
	if err := s.baseUpdatesOnce(r.Context(), time.Now().UTC(), a.ID); errors.Is(err, errBaseBusy) {
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	s.getBaseImages(w, r)
}
