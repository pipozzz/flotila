// Package store persists platform state in Nomad Variables, so the control
// plane itself is stateless and inherits Nomad's Raft replication.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const appPrefix = "flotila/apps/"

var ErrNotFound = errors.New("not found")

// Stale lets reads be served by any server, so listing and status keep
// working while the cluster has no leader (writes still need quorum).
// Never pass it to Variables().PrefixList: that sets Prefix on the options
// it is given, which would then filter every later call sharing them.
var Stale = &api.QueryOptions{AllowStale: true}

type Store struct {
	c *api.Client
	// leaseHook hears each lease taken or missed (OnLease).
	leaseHook func(path string, held bool, until time.Time)
	// specs caches the job drift records (jobdrift.go).
	specs *jobSpecCache
	// image, when set, gives the name an image is pulled by now (OnImage).
	image func(ref string) string
	// unproven tells whether an app's stored spec never took over
	// (OnUnproven).
	unproven func(id string) bool
}

// OnUnproven sets f to tell whether the version an app's record describes
// waits for a promotion or was rolled back: a change of such a record keeps
// the PreviousSpec it has. Set it before the loops start.
func (s *Store) OnUnproven(f func(id string) bool) { s.unproven = f }

// OnImage sets f to be applied to the image names of app and deploy
// records as they are read: the build registry's images change their host
// when it moves (server/registry_float.go). Set it before the loops start.
func (s *Store) OnImage(f func(ref string) string) { s.image = f }

// currentImages applies OnImage to every image name of a's record.
func (s *Store) currentImages(a *app.App) {
	if s.image == nil {
		return
	}
	a.Image, a.Released = s.image(a.Image), s.image(a.Released)
	if a.Signature != nil {
		a.Signature.Image = s.image(a.Signature.Image)
	}
	for i := range a.Services {
		for j := range a.Services[i].Sidecars {
			a.Services[i].Sidecars[j].Image = s.image(a.Services[i].Sidecars[j].Image)
		}
	}
}

func New(c *api.Client) *Store {
	return &Store{c: c, specs: &jobSpecCache{recs: map[string]*JobSpec{}}}
}

// OnLease sets f to be called after each attempt to take a loop's lease:
// whether this replica holds it, and until when (the control plane's
// metrics). Set it before the loops start.
func (s *Store) OnLease(f func(path string, held bool, until time.Time)) { s.leaseHook = f }

// Get returns the app record. Env is loaded from the app's job variable.
func (s *Store) Get(id string) (*app.App, error) {
	return orLeader(func(q *api.QueryOptions) (*app.App, error) { return s.getApp(id, q) })
}

// orLeader reads from any server; "not found" there may only mean that it
// has not caught up with a record written a moment ago, so the leader is
// asked before it is believed. Without a leader the first answer stands.
func orLeader[T any](read func(q *api.QueryOptions) (T, error)) (T, error) {
	v, err := read(Stale)
	if !errors.Is(err, ErrNotFound) {
		return v, err
	}
	if f, ferr := read(nil); ferr == nil {
		return f, nil
	}
	return v, err
}

// GetFresh is Get from the leader: a record written a moment ago (the
// audit log's change sets).
func (s *Store) GetFresh(id string) (*app.App, error) { return s.getApp(id, nil) }

func (s *Store) getApp(id string, q *api.QueryOptions) (*app.App, error) {
	v, _, err := s.c.Variables().Peek(appPrefix+id, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var a app.App
	if err := json.Unmarshal([]byte(v.Items["spec"]), &a); err != nil {
		return nil, fmt.Errorf("decode %s: %w", id, err)
	}
	a.ID = id
	a.Normalize()
	s.currentImages(&a)
	if err := s.loadFiles(&a, q); err != nil {
		return nil, err
	}
	env, _, err := s.c.Variables().Peek(EnvPath(id), q)
	if err != nil {
		return nil, err
	}
	if env != nil {
		a.Env = map[string]string(env.Items)
		a.EnvVersion = env.ModifyIndex
	}
	if err := s.loadServiceEnv(&a, q); err != nil {
		return nil, err
	}
	return &a, nil
}

// GetSpec is the app record alone, without env and config file contents
// (one read; for listings that need names, services and domains only).
func (s *Store) GetSpec(id string) (*app.App, error) {
	return orLeader(func(q *api.QueryOptions) (*app.App, error) { return s.getSpec(id, q) })
}

func (s *Store) getSpec(id string, q *api.QueryOptions) (*app.App, error) {
	v, _, err := s.c.Variables().Peek(appPrefix+id, q)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var a app.App
	if err := json.Unmarshal([]byte(v.Items["spec"]), &a); err != nil {
		return nil, fmt.Errorf("decode %s: %w", id, err)
	}
	a.ID = id
	a.Normalize()
	s.currentImages(&a)
	return &a, nil
}

// PreviousSpec is the app's spec before its last change (nil if none),
// without env: the last one that took over (OnUnproven).
func (s *Store) PreviousSpec(id string) (*app.App, error) {
	v, _, err := s.c.Variables().Peek(appPrefix+id, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	if v.Items["previous"] == "" {
		return nil, nil
	}
	var a app.App
	if err := json.Unmarshal([]byte(v.Items["previous"]), &a); err != nil {
		return nil, fmt.Errorf("decode previous %s: %w", id, err)
	}
	a.ID = id
	a.Normalize()
	s.currentImages(&a)
	return &a, nil
}

// awaitsRelease: a stored spec whose release command has not run for its
// image yet, so no job was made from it.
func awaitsRelease(spec string) bool {
	var a app.App
	return json.Unmarshal([]byte(spec), &a) == nil && a.NeedsRelease()
}

// Put stores the app spec and its env. Env goes to nomad/jobs/<id>, which
// Nomad workload identity lets the app's own tasks read — and nobody else.
// envVersion is what EnvVersion (the job's flotila.env meta) is after a
// Put of env over the env variable cur (nil: none): 0 without env, cur's
// index while the env is the same, else a new index (changed) that only
// the write knows; cur's index + 1 stands for it.
func envVersion(cur *api.Variable, env map[string]string) (v uint64, changed bool) {
	switch {
	case len(env) == 0:
		return 0, cur != nil
	case cur != nil && maps.Equal(map[string]string(cur.Items), env):
		return cur.ModifyIndex, false
	case cur != nil:
		return cur.ModifyIndex + 1, true
	}
	return 1, true
}

// PlannedEnvVersion is the EnvVersion a Put of a would leave, without
// writing (a dry run's plan, server/dryrun.go): the job it renders then
// differs from the running one only where the save's would.
func (s *Store) PlannedEnvVersion(a *app.App) (uint64, error) {
	cur, _, err := s.c.Variables().Peek(EnvPath(a.ID), nil)
	if err != nil {
		return 0, err
	}
	v, _ := envVersion(cur, a.Env)
	return v, nil
}

func (s *Store) Put(a *app.App) error {
	env := a.Env
	// An If-Match write: nothing is written when the record moved on.
	if err := s.expectIndex(appPrefix+a.ID, a.Expect); err != nil {
		return err
	}
	// File contents first: putFiles fills a kept one and sets the hashes
	// the record keeps.
	if err := s.putFiles(a); err != nil {
		return fmt.Errorf("write files: %w", err)
	}
	spec := *a
	spec.Env = nil
	spec.Services = stripFiles(a.Services)
	svcEnv := a.ServiceEnv()
	for i := range spec.Services {
		spec.Services[i].Env = nil // in app.ServiceEnvPath
	}
	if a.Source != nil {
		src := *a.Source
		src.Token = "" // write-only, lives in the build job's variable
		spec.Source = &src
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	items := api.VariableItems{"spec": string(b)}
	old, _, err := s.c.Variables().Peek(appPrefix+a.ID, nil)
	if err != nil {
		return err
	}
	// The spec this one replaces (PreviousSpec): what aborting a canary
	// deployment puts back. One still waiting for its release command was
	// never deployed, and one whose version waits for a promotion or was
	// rolled back never took over: the one before it stays.
	if old != nil && old.Items["spec"] != "" && old.Items["spec"] != string(b) && !awaitsRelease(old.Items["spec"]) &&
		(old.Items["previous"] == "" || s.unproven == nil || !s.unproven(a.ID)) {
		items["previous"] = old.Items["spec"]
	} else if old != nil && old.Items["previous"] != "" {
		items["previous"] = old.Items["previous"]
	}
	// Keep (or mint) the per-app webhook secret alongside the spec.
	if old != nil && old.Items["webhook_secret"] != "" {
		items["webhook_secret"] = old.Items["webhook_secret"]
	} else if a.Builds() {
		buf := make([]byte, 24)
		rand.Read(buf)
		items["webhook_secret"] = hex.EncodeToString(buf)
	}
	if err := s.writeRecord(&api.Variable{
		Path:  appPrefix + a.ID,
		Items: items,
	}, a.Expect); err != nil {
		if errors.Is(err, ErrConflict) {
			return err
		}
		return fmt.Errorf("write spec: %w", err)
	}
	a.Expect = 0 // checked once: later writes of this request are its own
	oldSvc, err := s.putServiceEnv(a.ID, svcEnv)
	if err != nil {
		return fmt.Errorf("write service env: %w", err)
	}
	// Only write the env when it changed, so EnvVersion (and with it the job
	// version) moves only on a real change.
	cur, _, err := s.c.Variables().Peek(EnvPath(a.ID), nil)
	if err != nil {
		return err
	}
	var before map[string]string
	var created int64
	if cur != nil {
		before, created = cur.Items, cur.CreateTime
	}
	v, changed := envVersion(cur, env)
	switch {
	case len(env) == 0:
		a.EnvVersion = v
		if cur != nil {
			if _, err := s.c.Variables().Delete(EnvPath(a.ID), nil); err != nil {
				return err
			}
		}
	case !changed:
		a.EnvVersion = v
	default:
		v, _, err := s.c.Variables().Create(&api.Variable{
			Path:  EnvPath(a.ID),
			Items: api.VariableItems(env),
		}, nil)
		if err != nil {
			return err
		}
		a.EnvVersion = v.ModifyIndex
	}
	// The history records the app's keys and the services' (as
	// "<service>:<KEY>") as one env.
	s.noteEnv(a, app.FlatEnv(before, oldSvc), app.FlatEnv(env, svcEnv), created)
	return nil
}

// noteEnv records an env change in the history; a failure there does not
// fail the change (the env is already written). created: when the env's
// variable was created (unix nanoseconds, 0: now), the estimate for keys
// whose last change no record has.
func (s *Store) noteEnv(a *app.App, old, cur map[string]string, created int64) {
	by := a.EnvBy
	if by == "" {
		by = "flotila"
	}
	if err := s.recordEnv(a.ID, old, cur, by, a.EnvRestored, a.EnvRotated, nanoTime(created)); err != nil {
		slog.Warn("env history", "app", a.ID, "err", err)
	}
}

func (s *Store) Delete(id string) error {
	if _, err := s.c.Variables().Delete(EnvPath(id), nil); err != nil {
		return err
	}
	if _, err := s.c.Variables().Delete(app.ServiceEnvPath(id), nil); err != nil {
		return err
	}
	if err := s.DeleteEnvHistory(id); err != nil {
		return err
	}
	if err := s.deleteFiles(id); err != nil {
		return err
	}
	if err := s.DeleteNote(id); err != nil {
		return err
	}
	_, err := s.c.Variables().Delete(appPrefix+id, nil)
	return err
}

func (s *Store) List() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(appPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(metas))
	for _, m := range metas {
		names = append(names, strings.TrimPrefix(m.Path, appPrefix))
	}
	sort.Strings(names)
	return names, nil
}

// EnvPath is the variable Nomad exposes to the job's tasks automatically.
func EnvPath(jobID string) string { return "nomad/jobs/" + jobID }

// PutBackupSource stores the backup source (e.g. a DSN) where only the app's
// backup job can read it: nomad/jobs/<backup job> in the system namespace.
func (s *Store) PutBackupSource(ns, jobID, source string) error {
	_, _, err := s.c.Variables().Create(&api.Variable{
		Namespace: ns,
		Path:      EnvPath(jobID),
		Items:     api.VariableItems{"SOURCE": source},
	}, &api.WriteOptions{Namespace: ns})
	return err
}

func (s *Store) DeleteBackupSource(ns, jobID string) error {
	_, err := s.c.Variables().Delete(EnvPath(jobID), &api.WriteOptions{Namespace: ns})
	return err
}

// WebhookSecret returns the app's webhook HMAC secret ("" if none).
func (s *Store) WebhookSecret(name string) (string, error) {
	v, _, err := s.c.Variables().Peek(appPrefix+name, Stale)
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["webhook_secret"], nil
}

// PutGitToken stores a git token for the app's build job. An empty token
// leaves the stored one in place (write-only field).
func (s *Store) PutGitToken(ns, jobID, token string) error {
	if token == "" {
		return nil
	}
	_, _, err := s.c.Variables().Create(&api.Variable{
		Namespace: ns,
		Path:      EnvPath(jobID),
		Items:     api.VariableItems{"GIT_TOKEN": token},
	}, &api.WriteOptions{Namespace: ns})
	return err
}

// GitToken reads the stored git token of a build job ("" if none).
func (s *Store) GitToken(ns, jobID string) (string, error) {
	v, _, err := s.c.Variables().Peek(EnvPath(jobID), &api.QueryOptions{Namespace: ns})
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["GIT_TOKEN"], nil
}
