package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Database password rotation (app.Rotation). A run:
//
//  1. claims the database's record (check-and-set) with the new password
//     in it (Pending), so a crash leaves enough to finish;
//  2. sets the password in the running database through exec on the
//     primary: postgres ALTER USER; mysql ALTER USER … RETAIN CURRENT
//     PASSWORD and redis ACL SETUSER >new, which keep the old one valid
//     for the grace period; mariadb ALTER USER;
//  3. stores it in the database's variable (the db task's template does
//     not restart it: noop while rotation is on), the backup, WAL and drill
//     variables, and the link variables of the apps (whose template
//     restarts them, with a splay), and redeploys apps whose env references
//     the database (${{db.URL}});
//  4. after the grace period drops the old password (mysql, redis).
//
// The loop (one replica, a lease) runs the schedules, finishes runs a
// crashed replica left and ends grace periods.

const (
	rotationGrace = 5 * time.Minute  // the old password keeps working (mysql, redis)
	rotationLease = 2 * time.Minute  // a run in progress
	rotationRetry = 30 * time.Second // after a failed step of an applied run
)

var errRotationBusy = errors.New("a rotation of this database is in progress; try again in a few minutes")

// Rotations runs scheduled rotations and ends grace periods.
func (s *Server) Rotations(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("rotations", func() { s.rotationsOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) rotationsOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeRotationLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("rotation: list databases", "err", err)
		return
	}
	seen := map[string]bool{}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil {
			continue
		}
		seen[d.ID] = true
		if s.projectArchived(d.Project) {
			continue // its project is archived
		}
		s.rotationStep(d, now)
	}
	// Records of deleted databases (deleteDB removes them; a crash may not).
	recs, _ := s.store.ListRotations()
	for _, id := range recs {
		if !seen[id] {
			if r, err := s.store.GetRotation(id); err == nil && r.Status == "idle" {
				s.store.DeleteRotation(id)
			}
		}
	}
}

// rotationStep moves one database's rotation along.
func (s *Server) rotationStep(d *app.Database, now time.Time) {
	r, err := s.store.GetRotation(d.ID)
	if errors.Is(err, store.ErrNotFound) {
		if d.Rotate == nil || d.Rotate.Interval() == 0 {
			return
		}
		// A new schedule starts now: the first rotation is one interval
		// away, not at once.
		s.store.PutRotation(&store.DBRotation{DB: d.ID, Status: "idle", Last: now})
		return
	} else if err != nil {
		slog.Warn("rotation: read", "db", d.ID, "err", err)
		return
	}
	switch r.Status {
	case "rotating":
		if now.Before(r.LeaseUntil) {
			return // a replica is on it
		}
		r.Owner, r.LeaseUntil = replicaID, now.Add(rotationLease)
		if s.store.PutRotation(r) != nil {
			return
		}
		s.finishRotation(d, r)
	case "grace":
		if now.Before(r.GraceUntil) {
			return
		}
		s.endGrace(d, r)
	default:
		if iv := d.Rotate.Interval(); iv > 0 && !now.Before(r.Last.Add(iv)) {
			if d.Move != nil {
				return // once it has moved
			}
			if err := s.rotate(d, r, "schedule", now); err != nil && !errors.Is(err, errRotationBusy) {
				slog.Warn("rotation: scheduled", "db", d.ID, "err", err)
			}
		}
	}
}

// rotate starts a run (r: the record as read, nil: none yet) and runs it.
func (s *Server) rotate(d *app.Database, r *store.DBRotation, by string, now time.Time) error {
	if err := s.rotationReady(d); err != nil {
		if r != nil && r.Error != err.Error() { // shown on the database
			r.Error = err.Error()
			s.store.PutRotation(r)
		}
		return err
	}
	if r == nil {
		r = &store.DBRotation{DB: d.ID, Status: "idle"}
	}
	if r.Status != "idle" && r.Status != "" {
		return errRotationBusy
	}
	cur, err := s.store.DBPassword(d.ID)
	if err != nil {
		return err
	}
	r.Status, r.Pending, r.Old, r.Applied = "rotating", store.NewPassword(), cur, false
	r.By, r.Started, r.Error = by, now, ""
	r.Owner, r.LeaseUntil = replicaID, now.Add(rotationLease)
	if err := s.store.PutRotation(r); err != nil {
		return errRotationBusy // another replica claimed it
	}
	return s.finishRotation(d, r)
}

// rotationReady: the database can rotate now (rotation on, the template
// that does not restart it deployed, running).
func (s *Server) rotationReady(d *app.Database) error {
	if d.Rotate == nil {
		return errors.New("password rotation is off for this database (rotate in its settings)")
	}
	if d.HA() {
		return errors.New("databases with replicas cannot rotate yet")
	}
	job, _, err := s.nomad.Jobs().Info(d.ID, nil)
	if err != nil {
		return fmt.Errorf("the database's job: %w", err)
	}
	if !noopPassword(job, d.Kind) {
		return errors.New("the database runs a job from before rotation was turned on; it restarts with the new one in a moment, try again then")
	}
	return nil
}

// noopPassword: the database task's password template does not restart it.
func noopPassword(job *api.Job, task string) bool {
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if t.Name != task {
				continue
			}
			for _, tm := range t.Templates {
				if tm.DestPath != nil && *tm.DestPath == "secrets/db.env" {
					return tm.ChangeMode != nil && *tm.ChangeMode == "noop"
				}
			}
		}
	}
	return false
}

// finishRotation runs the claimed run r to the end (or to a recorded
// failure).
func (s *Server) finishRotation(d *app.Database, r *store.DBRotation) error {
	now := time.Now().UTC()
	fail := func(err error) error {
		if r.Applied {
			// The database has the new password: the variables must follow.
			r.Error = "storing the new password: " + err.Error() + " (retrying)"
			r.LeaseUntil = now.Add(rotationRetry)
			s.store.PutRotation(r)
			return err
		}
		r.AddRun(store.RotationRun{Time: now, By: r.By, Error: err.Error()})
		r.Status, r.Pending, r.Old, r.Error, r.Owner, r.LeaseUntil = "idle", "", "", err.Error(), "", time.Time{}
		if d.Rotate.Interval() > 0 {
			r.Last = now // the next scheduled try is one interval away
		}
		s.store.PutRotation(r)
		return err
	}
	if !r.Applied {
		al, err := s.primaryAlloc(d)
		if err != nil {
			return fail(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err = s.setDBPassword(ctx, d, al, r.Old, r.Pending)
		cancel()
		if err != nil {
			return fail(err)
		}
		r.Applied = true
		if err := s.store.PutRotation(r); err != nil {
			return err // lost the record; whoever has it finishes
		}
	}
	if err := s.storeDBPassword(d, r.Pending); err != nil {
		return fail(err)
	}
	// The links' own users follow (dbusers.go); a failure is shown and
	// does not undo the shared password.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := s.rotateLinkUsers(ctx, d)
	cancel()
	r.AddRun(store.RotationRun{Time: now, By: r.By, OK: true})
	r.Last, r.Error, r.Owner, r.LeaseUntil, r.Applied = now, "", "", time.Time{}, false
	if err != nil {
		r.Error = "users of links: " + err.Error()
		slog.Warn("rotation: link users", "db", d.ID, "err", err)
	}
	r.Pending = ""
	if graceKind(d.Kind) {
		r.Status, r.GraceUntil = "grace", now.Add(rotationGrace)
	} else {
		r.Status, r.Old = "idle", ""
	}
	if err := s.store.PutRotation(r); err != nil {
		return err
	}
	slog.Info("rotation: done", "db", d.ID, "by", r.By)
	return nil
}

// graceKind: the engine keeps the old password valid next to the new one.
func graceKind(kind string) bool { return kind == "mysql" || app.RedisLike(kind) }

// endGrace drops the old password (mysql, redis).
func (s *Server) endGrace(d *app.Database, r *store.DBRotation) {
	al, err := s.primaryAlloc(d)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err = s.dropOldPassword(ctx, d, al, r.Old)
		if err == nil {
			err = s.dropOldLinkPasswords(ctx, d, al)
		}
		cancel()
	}
	if err != nil {
		if r.Error != "dropping the old password: "+err.Error() {
			r.Error = "dropping the old password: " + err.Error()
			s.store.PutRotation(r)
		}
		return // next round
	}
	r.Status, r.Old, r.GraceUntil, r.Error = "idle", "", time.Time{}, ""
	s.store.PutRotation(r)
}

// primaryAlloc is the running allocation of the database's primary.
func (s *Server) primaryAlloc(d *app.Database) (*api.Allocation, error) {
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, nil)
	if err != nil {
		return nil, err
	}
	group := app.MemberGroup(d.Primary)
	for _, stub := range allocs {
		if stub.TaskGroup == group && stub.ClientStatus == "running" {
			al, _, err := s.nomad.Allocations().Info(stub.ID, nil)
			return al, err
		}
	}
	return nil, errors.New("the database is not running")
}

// setDBPassword sets next in the running database (old: the current one).
// Passwords are hex (store.NewPassword), safe in SQL and shell. Running it
// again is harmless: it checks next first where a client needs a password.
func (s *Server) setDBPassword(ctx context.Context, d *app.Database, al *api.Allocation, old, next string) error {
	switch d.Kind {
	case "postgres": // the socket trusts the superuser
		_, err := s.psql(ctx, d, al, fmt.Sprintf("ALTER USER %s WITH PASSWORD '%s'", app.DBUser, next))
		return err
	case "mysql", "mariadb":
		cli, retain := "mysql", " RETAIN CURRENT PASSWORD"
		if d.Kind == "mariadb" {
			cli, retain = "mariadb", ""
		}
		if _, err := s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + next, cli, myCharset, "-uroot", "-e", "SELECT 1"}); err == nil {
			return nil // set already (a run finished by another replica)
		}
		var sql strings.Builder
		for _, u := range []string{"'" + app.DBUser + "'@'%'", "'root'@'%'", "'root'@'localhost'"} {
			fmt.Fprintf(&sql, "ALTER USER IF EXISTS %s IDENTIFIED BY '%s'%s;", u, next, retain)
		}
		_, err := s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + old, cli, myCharset, "-uroot", "-e", sql.String()})
		return err
	case "redis", "valkey":
		out, err := s.execOut(ctx, al, d.Kind, []string{"env", "REDISCLI_AUTH=" + old, app.RedisCLI(d.Kind), "--no-auth-warning", "ACL", "SETUSER", "default", "on", ">" + next})
		if err == nil && strings.TrimSpace(out) != "OK" {
			err = fmt.Errorf("redis: %s", strings.TrimSpace(out))
		}
		if err != nil { // set already?
			if out, e := s.execOut(ctx, al, d.Kind, []string{"env", "REDISCLI_AUTH=" + next, app.RedisCLI(d.Kind), "--no-auth-warning", "PING"}); e == nil && strings.TrimSpace(out) == "PONG" {
				return nil
			}
		}
		return err
	}
	return fmt.Errorf("%s cannot rotate its password", d.Kind)
}

// dropOldPassword ends the grace period.
func (s *Server) dropOldPassword(ctx context.Context, d *app.Database, al *api.Allocation, old string) error {
	next, err := s.store.DBPassword(d.ID)
	if err != nil {
		return err
	}
	switch d.Kind {
	case "mysql":
		var sql strings.Builder
		for _, u := range []string{"'" + app.DBUser + "'@'%'", "'root'@'%'", "'root'@'localhost'"} {
			fmt.Fprintf(&sql, "ALTER USER IF EXISTS %s DISCARD OLD PASSWORD;", u)
		}
		_, err = s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + next, "mysql", myCharset, "-uroot", "-e", sql.String()})
	case "redis", "valkey":
		if old == "" || old == next {
			return nil
		}
		var out string
		out, err = s.execOut(ctx, al, d.Kind, []string{"env", "REDISCLI_AUTH=" + next, app.RedisCLI(d.Kind), "--no-auth-warning", "ACL", "SETUSER", "default", "<" + old})
		if err == nil && strings.TrimSpace(out) != "OK" {
			err = fmt.Errorf("redis: %s", strings.TrimSpace(out))
		}
	}
	return err
}

// storeDBPassword puts the new password where it is read from: the
// database's variable, its backup jobs' variables, the apps' link
// variables, and redeploys apps whose env references the database.
func (s *Server) storeDBPassword(d *app.Database, pw string) error {
	if err := s.store.SetDBVars(d.ID, map[string]string{"PASSWORD": pw}); err != nil {
		return err
	}
	if err := s.syncDBBackup(d); err != nil {
		return fmt.Errorf("backup jobs: %w", err)
	}
	// Link variables: nomad/jobs/<job>/<group> with an item named after
	// the database (services, cron, release and run jobs).
	metas, _, err := s.nomad.Variables().PrefixList("nomad/jobs/", &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return err
	}
	for _, m := range metas {
		rest := strings.TrimPrefix(m.Path, "nomad/jobs/")
		if strings.Count(rest, "/") != 1 {
			continue // the job's own variable, or pull credentials
		}
		items, err := s.store.GetVar("default", m.Path)
		if err != nil {
			return err
		}
		if v, ok := items[d.ID]; !ok || v == pw {
			continue
		}
		items[d.ID] = pw
		if err := s.store.PutVar("default", m.Path, items); err != nil {
			return err
		}
	}
	// References (${{db.URL}}) are resolved into the env at deploy.
	id := worker("rotation", "rotation", []string{d.Project})
	if _, err := s.refreshEnv(id, d.Project, "database "+d.Name+" password rotated", ""); err != nil {
		slog.Warn("rotation: env refresh", "db", d.ID, "err", err)
	}
	return nil
}

// rotationView is the record as the API shows it (no passwords).
type rotationView struct {
	Enabled    bool                `json:"enabled"`
	Every      string              `json:"every,omitempty"`
	Status     string              `json:"status"`
	Started    time.Time           `json:"started,omitzero"`
	GraceUntil time.Time           `json:"grace_until,omitzero"`
	Last       time.Time           `json:"last,omitzero"`
	Next       time.Time           `json:"next,omitzero"`
	Error      string              `json:"error,omitempty"`
	Runs       []store.RotationRun `json:"runs"`
}

func viewRotation(d *app.Database, r *store.DBRotation) rotationView {
	v := rotationView{Enabled: d.Rotate != nil, Status: "idle", Runs: []store.RotationRun{}}
	if d.Rotate != nil {
		v.Every = d.Rotate.Every
	}
	if r != nil {
		v.Status, v.Started, v.GraceUntil, v.Last, v.Error = r.Status, r.Started, r.GraceUntil, r.Last, r.Error
		if r.Runs != nil {
			v.Runs = r.Runs
		}
		if iv := d.Rotate.Interval(); iv > 0 && !r.Last.IsZero() {
			v.Next = r.Last.Add(iv)
		}
	}
	return v
}

// getRotation: GET /api/addons/{name}/rotation.
func (s *Server) getRotation(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	rec, err := s.store.GetRotation(d.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewRotation(d, rec))
}

// rotateDBPassword: POST /api/addons/{name}/rotate. Runs the rotation and
// answers when the new password is stored (the apps restart after).
func (s *Server) rotateDBPassword(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !slices.Contains(app.RotationKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("%s databases cannot rotate their password", d.Kind))
		return
	}
	if d.Rotate == nil {
		httpErr(w, 422, errors.New("password rotation is off for this database: set rotate in its settings first"))
		return
	}
	rec, err := s.store.GetRotation(d.ID)
	if errors.Is(err, store.ErrNotFound) {
		rec = nil
	} else if err != nil {
		httpErr(w, 500, err)
		return
	} else if rec.Status != "idle" && rec.Status != "" {
		httpErr(w, 409, errRotationBusy)
		return
	}
	if err := s.rotationReady(d); err != nil {
		httpErr(w, 409, err)
		return
	}
	if err := s.rotate(d, rec, who(r).Name, time.Now().UTC()); err != nil {
		code := 502
		if errors.Is(err, errRotationBusy) {
			code = 409
		}
		httpErr(w, code, err)
		return
	}
	rec, _ = s.store.GetRotation(d.ID)
	writeJSON(w, viewRotation(d, rec))
}

// rotationEvents are the runs that finished since from (db_rotated,
// db_rotation_failed).
func (s *Server) rotationEvents(from time.Time, project map[string]string) []event {
	ids, err := s.store.ListRotations()
	if err != nil {
		return nil
	}
	var out []event
	for _, id := range ids {
		r, err := s.store.GetRotation(id)
		if err != nil {
			continue
		}
		for _, run := range r.Runs {
			if run.Time.Before(from) {
				continue
			}
			e := event{Key: fmt.Sprintf("rotation/%s/%d", id, run.Time.UnixNano()), Event: "db_rotated", Name: id, Project: project[id], Time: run.Time,
				Detail: "the password was rotated (" + run.By + ")"}
			if !run.OK {
				e.Event, e.Detail = "db_rotation_failed", "the password rotation failed ("+run.By+"): "+run.Error
			}
			out = append(out, e)
		}
	}
	return out
}
