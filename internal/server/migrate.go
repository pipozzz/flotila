package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Version is the build version, set with -ldflags "-X …/server.Version=v1.2.3".
var Version = "dev"

// A migration moves the stored data from version to-1 to version to. It
// must be idempotent: a migration cut short is run again from the start.
type migration struct {
	to   int
	name string
	run  func(*Server) error
}

// migrations, in order. Append only; never change one that was released.
var migrations = []migration{
	{1, "register projects of apps and databases from before projects", (*Server).migrateProjects},
	{2, "store app and database specs in their current form", (*Server).migrateSpecs},
	{3, "allow private networks for outbound kinds that already had private targets", (*Server).migrateOutbound},
	// Nothing to move: an older replica would drop the events' change sets
	// (#827) when it appends to a segment, breaking the hash chain, so it
	// must stop writing (read-only) once the data is at this version.
	{4, "audit events carry change sets", func(*Server) error { return nil }},
	// Nothing to move: this build reads the old keys (app/addonkeys.go), but
	// an older replica does not know "addons" and would save an app without
	// its links, so it must stop writing (#902).
	{5, "records say addons instead of databases", func(*Server) error { return nil }},
	{6, "autoscaling groups count only the servers they made", (*Server).migrateGroupCounts},
}

// SchemaVersion is the data version this build reads and writes.
var SchemaVersion = len(migrations)

const (
	migrationLease = 5 * time.Minute
	keepBackups    = 5
	startupWait    = 10 * time.Minute // for a migration run by another replica
)

// errReadOnly answers writes while this replica must not change the data.
type errReadOnly struct{ reason string }

func (e errReadOnly) Error() string { return "read-only: " + e.reason }

// writable reports whether this replica may change the data now: the
// stored schema is the one it knows and nobody is migrating it.
func (s *Server) writable() error {
	sc, err := s.store.GetSchema()
	if err != nil {
		return err
	}
	ro := readOnlyReason(sc, replicaID)
	cp.noteSchema(sc, ro)
	return ro
}

func readOnlyReason(sc *store.Schema, me string) error {
	switch {
	case sc.Version > SchemaVersion:
		return errReadOnly{fmt.Sprintf("the data is at schema v%d, this flotila (%s) knows v%d; upgrade this replica, or restore a backup to go back", sc.Version, Version, SchemaVersion)}
	case sc.Target != 0 && sc.Owner != me:
		return errReadOnly{fmt.Sprintf("a migration to schema v%d is running", sc.Target)}
	case sc.Version < SchemaVersion && sc.Target == 0:
		return errReadOnly{fmt.Sprintf("the data is at schema v%d and not migrated yet", sc.Version)}
	}
	return nil
}

// Migrate brings the stored data to SchemaVersion. One replica migrates
// under a lease; the others wait. Data newer than this build is left alone:
// the replica then serves reads only.
func (s *Server) Migrate(ctx context.Context, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		sc, err := s.store.GetSchema()
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		switch {
		case sc.Version > SchemaVersion || sc.Target > SchemaVersion:
			slog.Warn("schema: data is newer than this build; serving read-only", "stored", sc.Version, "target", sc.Target, "known", SchemaVersion)
			return nil
		case sc.Version == SchemaVersion && sc.Target == 0:
			return nil
		case sc.Target != 0 && sc.Owner != replicaID && now.Before(sc.LeaseUntil):
			if time.Now().After(deadline) {
				return fmt.Errorf("schema: migration to v%d by %s still running", sc.Target, sc.Owner)
			}
			slog.Info("schema: waiting for migration", "to", sc.Target, "by", sc.Owner)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		// Take (or take over) the migration.
		takeover := sc.Target != 0
		sc.Target, sc.Owner, sc.LeaseUntil = SchemaVersion, replicaID, now.Add(migrationLease)
		if err := s.store.PutSchema(sc); err != nil {
			continue // another replica was faster: look again
		}
		return s.runMigrations(sc, takeover)
	}
}

func (s *Server) runMigrations(sc *store.Schema, takeover bool) error {
	from := sc.Version
	if sc.Backup == "" || !takeover {
		name := fmt.Sprintf("%s-v%d", time.Now().UTC().Format("20060102T150405"), from)
		n, err := s.store.Backup(name)
		if err != nil {
			return fmt.Errorf("schema: backup before migrating: %w", err)
		}
		sc.Backup = name
		slog.Info("schema: backup", "name", name, "records", n)
	}
	if from == 0 {
		if err := s.seedOfficialRegistry(); err != nil {
			return fmt.Errorf("schema: official template registry: %w", err)
		}
	}
	for _, m := range migrations[sc.Version:] {
		slog.Info("schema: migrating", "to", m.to, "step", m.name)
		if err := m.run(s); err != nil {
			return fmt.Errorf("schema: migration to v%d (%s): %w", m.to, m.name, err)
		}
		sc.History = append(sc.History, store.SchemaStep{From: sc.Version, To: m.to, At: time.Now().UTC(), By: Version, Backup: sc.Backup, Note: m.name})
		sc.Version = m.to
		sc.LeaseUntil = time.Now().UTC().Add(migrationLease)
		if err := s.store.PutSchema(sc); err != nil {
			return fmt.Errorf("schema: record v%d (lost the lease?): %w", m.to, err)
		}
	}
	sc.Target, sc.Owner, sc.LeaseUntil, sc.Backup = 0, "", time.Time{}, ""
	if err := s.store.PutSchema(sc); err != nil {
		return err
	}
	slog.Info("schema: migrated", "from", from, "to", sc.Version)
	s.pruneBackups()
	return nil
}

func (s *Server) pruneBackups() {
	names, err := s.store.Backups()
	if err != nil {
		return
	}
	for len(names) > keepBackups {
		if err := s.store.DeleteBackup(names[0]); err != nil {
			slog.Warn("schema: prune backup", "name", names[0], "err", err)
			return
		}
		names = names[1:]
	}
}

// migrateSpecs rewrites app and database records in the form the code
// writes today (Normalize + Defaults), so readers stop depending on the
// compatibility code for old records.
func (s *Server) migrateSpecs() error {
	apps, err := s.store.AppPaths()
	if err != nil {
		return err
	}
	for _, p := range apps {
		if err := s.rewriteSpec(p, func(raw string) (any, error) {
			var a app.App
			if err := json.Unmarshal([]byte(raw), &a); err != nil {
				return nil, err
			}
			id := a.ID
			a.Normalize()
			a.Defaults()
			a.ID = id // as stored (empty for old records: the path is the ID)
			return &a, nil
		}); err != nil {
			return err
		}
	}
	dbs, err := s.store.DBPaths()
	if err != nil {
		return err
	}
	for _, p := range dbs {
		if err := s.rewriteSpec(p, func(raw string) (any, error) {
			var d app.Database
			if err := json.Unmarshal([]byte(raw), &d); err != nil {
				return nil, err
			}
			id := d.ID
			d.Normalize()
			d.ID = id
			return &d, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// rewriteSpec rewrites one record's spec when it changes, retrying if a
// user changes the record at the same moment.
func (s *Server) rewriteSpec(path string, conv func(string) (any, error)) error {
	for range 5 {
		raw, v, err := s.store.RawSpec(path)
		if err != nil {
			return err
		}
		if v == nil || raw == "" {
			return nil
		}
		out, err := conv(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		if equalJSON(raw, string(b)) {
			return nil
		}
		if err := s.store.PutRawSpec(v, string(b)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s keeps changing", path)
}

func equalJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return string(xb) == string(yb)
}

// ---------- API ----------

type systemView struct {
	Version      string             `json:"version"`
	Schema       int                `json:"schema"`
	StoredSchema int                `json:"stored_schema"`
	Migrating    int                `json:"migrating_to,omitempty"`
	ReadOnly     string             `json:"read_only,omitempty"`
	History      []store.SchemaStep `json:"history,omitempty"`
	Backups      []string           `json:"backups,omitempty"`
	// MemoryOversubscription: Nomad honours a service's memory_max_mb
	// (absent: unknown; memorymax.go).
	MemoryOversubscription *bool `json:"memory_oversubscription,omitempty"`
	// DeleteImpact: deletes answer ?dry_run=true with an impact preview
	// (deleteimpact.go); clients check it before sending one, as an older
	// server would delete.
	DeleteImpact bool `json:"delete_impact"`
	// BackupRepository: the primary backup repository is configured
	// (backups fail without one; backuprepo.go).
	BackupRepository bool `json:"backup_repository"`
	// Features: which optional parts are set up (features.go).
	Features sysFeatures `json:"features"`
	// AppsDomain: the cluster's apps domain ("" = off; appsdomain.go), so
	// forms can offer a generated name.
	AppsDomain string `json:"apps_domain"`
	// CLI: the CLI release this control plane asks for (absent on a
	// build that is not a release; cliversions.go).
	CLI *cliVersions `json:"cli,omitempty"`
}

// system: GET /api/system — build and data versions, read-only state.
func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	sc, err := s.store.GetSchema()
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	v := systemView{Version: Version, Schema: SchemaVersion, StoredSchema: sc.Version, Migrating: sc.Target, History: sc.History}
	if err := readOnlyReason(sc, replicaID); err != nil {
		v.ReadOnly = err.(errReadOnly).reason
	}
	if who(r).Role.Allows(auth.Admin) {
		v.Backups, _ = s.store.Backups()
	}
	v.MemoryOversubscription = s.memoryOversubscription()
	if cfg, err := s.repoConfig(render.RepoPrimary); err == nil {
		v.BackupRepository = cfg.repository != ""
	}
	v.Features = featuresFor(who(r), s.featureFacts())
	v.DeleteImpact = true
	v.AppsDomain = s.appsDomain()
	v.CLI = cliVersionsFor(Version)
	writeJSON(w, v)
}

// restoreSystem: POST /api/system/restore {"backup"} — put a backup taken
// before a migration back, to run an older flotila again. Only a build that
// knows exactly the backup's schema version may do it.
func (s *Server) restoreSystem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Backup string `json:"backup"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Backup == "" {
		httpErr(w, 400, errors.New(`body: {"backup": "<name from GET /api/system>"}`))
		return
	}
	_, ver, ok := strings.Cut(body.Backup, "-v")
	var bv int
	if _, err := fmt.Sscan(ver, &bv); !ok || err != nil {
		httpErr(w, 422, errors.New("not a backup name"))
		return
	}
	if bv != SchemaVersion {
		httpErr(w, 409, fmt.Errorf("backup %s is schema v%d; restore it with a flotila that knows v%d (this one knows v%d)", body.Backup, bv, bv, SchemaVersion))
		return
	}
	sc, err := s.store.GetSchema()
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	if sc.Target != 0 && time.Now().Before(sc.LeaseUntil) {
		httpErr(w, 409, fmt.Errorf("a migration to v%d is running", sc.Target))
		return
	}
	n, extra, err := s.store.Restore(body.Backup)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	sc.History = append(sc.History, store.SchemaStep{From: sc.Version, To: bv, At: time.Now().UTC(), By: Version, Backup: body.Backup, Note: "restored by " + who(r).Name})
	sc.Version, sc.Target, sc.Owner, sc.LeaseUntil, sc.Backup = bv, 0, "", time.Time{}, ""
	if err := s.store.PutSchema(sc); err != nil {
		httpErr(w, 409, fmt.Errorf("restored %d records, but the schema changed meanwhile: %w", n, err))
		return
	}
	slog.Info("schema: restored", "backup", body.Backup, "records", n, "kept_newer", len(extra))
	writeJSON(w, map[string]any{"restored": n, "schema": bv, "kept": extra})
}

// readOnlyAllowed: requests that change nothing (or that exist to get out
// of read-only) pass while the data must not change.
func readOnlyAllowed(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/plan", "/api/system/restore", "/api/logout", "/api/import/compose", "/api/import/heroku", "/api/import/render", "/api/import/kubernetes", "/api/import/dotenv", "/api/seal", "/api/as-code":
		return true
	}
	if r.Pattern == "POST /api/apps/{name}/fit" { // a capacity check (capacity.go)
		return true
	}
	return isDryRun(r) // only routes whose handlers honour it (dryrun.go)
}
