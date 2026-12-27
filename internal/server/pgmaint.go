package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Postgres maintenance: per table dead tuples, (auto)vacuum and analyze
// times, estimated bloat of tables and indexes and the transaction ID
// age (GET /api/addons/{id}/maintenance, read with psql through exec like
// the insights); VACUUM (ANALYZE), ANALYZE and REINDEX CONCURRENTLY run
// by a project admin (POST) or on the database's maintenance schedule.
//
// A run is claimed in flotila/db-maintenance/<db> (one at a time per
// database) and runs in the background on the replica that claimed it,
// through exec in the primary: psql with each statement as its own -c, so
// VACUUM and REINDEX CONCURRENTLY run outside a transaction, under a
// statement_timeout. The replica renews the run's lease while it runs; the
// loop (one replica, a lease) records a run whose lease ran out as
// interrupted, starts scheduled runs and measures the transaction ID age
// for the db_wraparound alert and health check.

const (
	maintLimit        = 2 * time.Hour    // a run's statement_timeout and exec limit
	maintLease        = 3 * time.Minute  // renewed every minute while it runs
	maintMeasureEvery = 10 * time.Minute // transaction ID age
	maintMeasureStale = time.Hour        // older measurements are not alerted on
	// The transaction ID space a database must freeze within: postgres
	// stops assigning new IDs shortly before 2^31.
	xidWraparound = 1 << 31
	// Health check thresholds, in percent of xidWraparound (the
	// db_wraparound alert's default threshold is the warning).
	xidWarnPct, xidFailPct = 50.0, 75.0
)

var (
	errMaintBusy        = errors.New("a maintenance run of this database is in progress; wait for it to finish")
	errMaintInterrupted = errors.New("interrupted: the control-plane replica running it stopped (the statement may have finished in postgres)")
)

// maintQuery returns one JSON document. Bloat is an estimate (no
// extension needed) in the style of ioguix/pgsql-bloat-estimation: the
// size the live rows would take at the relation's fill factor, from the
// columns' average widths in pg_stats, against the size on disk; tables
// and btree indexes whose columns have no statistics (never analyzed,
// expression indexes) have none.
const maintQuery = `WITH b AS (SELECT current_setting('block_size')::numeric AS bs),
t AS (SELECT n.nspname AS schema, c.relname AS name, c.reltuples, COALESCE(st.n_live_tup, GREATEST(c.reltuples, 0))::numeric AS tuples,
  COALESCE(substring(array_to_string(c.reloptions, ' ') FROM 'fillfactor=([0-9]+)')::int, 100) AS ff,
  COALESCE(st.n_live_tup, 0) AS live_tuples, COALESCE(st.n_dead_tup, 0) AS dead_tuples, COALESCE(st.n_mod_since_analyze, 0) AS modified_since_analyze,
  st.last_vacuum, st.last_autovacuum, st.last_analyze, st.last_autoanalyze,
  COALESCE(st.vacuum_count, 0) AS vacuum_count, COALESCE(st.autovacuum_count, 0) AS autovacuum_count,
  COALESCE(st.analyze_count, 0) AS analyze_count, COALESCE(st.autoanalyze_count, 0) AS autoanalyze_count,
  age(c.relfrozenxid) AS xid_age, pg_relation_size(c.oid) AS bytes,
  COALESCE(substring(array_to_string(c.reloptions, ' ') FROM 'autovacuum_enabled=(\w+)'), 'true') NOT IN ('false', 'off', '0') AS autovacuum,
  s.n_cols, s.n_stats, s.width, s.nullf
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_stat_user_tables st ON st.relid = c.oid
  LEFT JOIN LATERAL (SELECT count(*) AS n_cols, count(ps.attname) AS n_stats,
    sum((1 - COALESCE(ps.null_frac, 0)) * COALESCE(ps.avg_width, 0))::numeric AS width, max(COALESCE(ps.null_frac, 0)) AS nullf
    FROM pg_attribute a LEFT JOIN pg_stats ps ON ps.schemaname = n.nspname AND ps.tablename = c.relname AND ps.attname = a.attname AND NOT ps.inherited
    WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped) s ON true
  WHERE c.relkind IN ('r', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'),
te AS (SELECT t.*, b.bs, ceil(bytes / b.bs) AS pages, CASE WHEN n_stats = n_cols AND n_cols > 0 AND reltuples >= 0 AND bytes > 0 THEN
  ceil(tuples / GREATEST(floor((b.bs - 24) * ff / 100.0 / (4 + ceil((23 + CASE WHEN nullf > 0 THEN (7 + n_cols) / 8 ELSE 0 END) / 8.0) * 8 + ceil(width / 8.0) * 8)), 1)) END AS est
  FROM t, b),
i AS (SELECT n.nspname AS schema, ct.relname AS "table", ci.relname AS name, ci.reltuples, (CASE WHEN x.indpred IS NULL THEN COALESCE(ut.n_live_tup, GREATEST(ci.reltuples, 0)) ELSE GREATEST(ci.reltuples, 0) END)::numeric AS tuples, pg_relation_size(ci.oid) AS bytes,
  COALESCE(substring(array_to_string(ci.reloptions, ' ') FROM 'fillfactor=([0-9]+)')::int, 90) AS ff,
  x.indnatts, am.amname AS method, x.indisunique AS "unique", x.indisprimary AS "primary", x.indisvalid AS valid, COALESCE(us.idx_scan, 0) AS scans,
  s.n_stats, s.width, s.nullf
  FROM pg_index x JOIN pg_class ci ON ci.oid = x.indexrelid JOIN pg_class ct ON ct.oid = x.indrelid
  JOIN pg_namespace n ON n.oid = ct.relnamespace JOIN pg_am am ON am.oid = ci.relam
  LEFT JOIN pg_stat_user_indexes us ON us.indexrelid = x.indexrelid LEFT JOIN pg_stat_user_tables ut ON ut.relid = ct.oid
  LEFT JOIN LATERAL (SELECT count(ps.attname) AS n_stats, sum((1 - COALESCE(ps.null_frac, 0)) * COALESCE(ps.avg_width, 0))::numeric AS width,
    max(COALESCE(ps.null_frac, 0)) AS nullf
    FROM unnest(x.indkey::int2[]) k(attnum) JOIN pg_attribute a ON a.attrelid = ct.oid AND a.attnum = k.attnum
    LEFT JOIN pg_stats ps ON ps.schemaname = n.nspname AND ps.tablename = ct.relname AND ps.attname = a.attname AND NOT ps.inherited) s ON true
  WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_toast'),
ie AS (SELECT i.*, b.bs, ceil(bytes / b.bs) AS pages, CASE WHEN method = 'btree' AND n_stats = indnatts AND reltuples >= 0 AND bytes > 0 THEN
  1 + ceil(tuples / GREATEST(floor((b.bs - 24 - 16) * ff / 100.0 / (4 + CASE WHEN nullf > 0 THEN 16 ELSE 8 END + ceil(width / 8.0) * 8)), 1)) END AS est
  FROM i, b)
SELECT json_build_object(
 'xid_age', (SELECT max(age(datfrozenxid)) FROM pg_database),
 'xid_percent', (SELECT round(100.0 * max(age(datfrozenxid)) / 2147483648, 2) FROM pg_database),
 'mxid_age', (SELECT max(mxid_age(datminmxid)) FROM pg_database),
 'freeze_max_age', current_setting('autovacuum_freeze_max_age')::bigint,
 'autovacuum', current_setting('autovacuum') = 'on',
 'tables', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT schema, name, live_tuples, dead_tuples,
   CASE WHEN live_tuples + dead_tuples > 0 THEN round(100.0 * dead_tuples / (live_tuples + dead_tuples), 1) END AS dead_pct,
   modified_since_analyze, last_vacuum, last_autovacuum, last_analyze, last_autoanalyze, vacuum_count, autovacuum_count, analyze_count, autoanalyze_count,
   xid_age, autovacuum, bytes,
   CASE WHEN est IS NOT NULL THEN (GREATEST(pages - est, 0) * bs)::bigint END AS bloat_bytes,
   CASE WHEN est IS NOT NULL THEN round(100 * GREATEST(pages - est, 0) / pages, 1) END AS bloat_pct
   FROM te ORDER BY dead_tuples DESC, bytes DESC LIMIT 100) x),
 'indexes', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT schema, "table", name, method, "unique", "primary", valid, scans, bytes,
   CASE WHEN est IS NOT NULL THEN (GREATEST(pages - est, 0) * bs)::bigint END AS bloat_bytes,
   CASE WHEN est IS NOT NULL THEN round(100 * GREATEST(pages - est, 0) / pages, 1) END AS bloat_pct
   FROM ie ORDER BY 10 DESC NULLS LAST, bytes DESC LIMIT 100) x),
 'running', (SELECT COALESCE(json_agg(x), '[]') FROM (SELECT p.pid, 'vacuum' AS command, p.relid::regclass::text AS relation, p.phase,
   p.heap_blks_total AS blocks_total, p.heap_blks_scanned AS blocks_done, a.query_start AS started
   FROM pg_stat_progress_vacuum p LEFT JOIN pg_stat_activity a ON a.pid = p.pid WHERE p.datname = current_database()
   UNION ALL SELECT p.pid, lower(p.command), COALESCE(NULLIF(p.index_relid, 0), p.relid)::regclass::text, p.phase, p.blocks_total, p.blocks_done, a.query_start
   FROM pg_stat_progress_create_index p LEFT JOIN pg_stat_activity a ON a.pid = p.pid WHERE p.datname = current_database()) x)
)`

type maintView struct {
	Kind     string     `json:"kind"`
	Schedule string     `json:"schedule,omitempty"`
	Next     *time.Time `json:"next,omitempty"`
	// Running: the run in progress; Runs: finished ones, newest first.
	Running *store.MaintRun  `json:"running"`
	Runs    []store.MaintRun `json:"runs"`
	// The thresholds the health check uses (percent of wraparound).
	WarnPercent float64 `json:"warn_percent"`
	FailPercent float64 `json:"fail_percent"`
	// Data: the live statistics (null when the database is not running:
	// Error says why).
	Data  json.RawMessage `json:"data"`
	Error string          `json:"error,omitempty"`
}

func (s *Server) maintDB(w http.ResponseWriter, r *http.Request) *app.Database {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return nil
	}
	if d.Kind != "postgres" {
		httpErr(w, 422, errors.New("maintenance is for postgres databases"))
		return nil
	}
	return d
}

// getMaintenance: GET /api/addons/{name}/maintenance.
func (s *Server) getMaintenance(w http.ResponseWriter, r *http.Request) {
	d := s.maintDB(w, r)
	if d == nil {
		return
	}
	m, err := s.store.GetMaint(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := maintView{Kind: d.Kind, Running: m.Running, Runs: m.Runs, WarnPercent: xidWarnPct, FailPercent: xidFailPct, Data: json.RawMessage("null")}
	if v.Runs == nil {
		v.Runs = []store.MaintRun{}
	}
	if d.Maintenance != nil {
		v.Schedule = d.Maintenance.Schedule
		if n := d.Maintenance.Next(time.Now()); !n.IsZero() {
			v.Next = &n
		}
	}
	if al, err := s.primaryAlloc(d); err != nil {
		v.Error = err.Error()
	} else if out, err := s.psql(r.Context(), d, al, maintQuery); err != nil {
		v.Error = err.Error()
	} else if data := json.RawMessage(strings.TrimSpace(out)); !json.Valid(data) {
		v.Error = fmt.Sprintf("unexpected answer from psql: %.200s", out)
	} else {
		v.Data = data
	}
	writeJSON(w, v)
}

// maintRequest is the body of POST /api/addons/{name}/maintenance.
type maintRequest struct {
	Action string `json:"action"` // vacuum (VACUUM (ANALYZE)), analyze, reindex
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table,omitempty"` // vacuum, analyze; empty: the whole database
	Index  string `json:"index,omitempty"` // reindex
}

// quoteIdent and quoteLit quote for SQL (names are checked by validIdent).
func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func quoteLit(s string) string   { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

// validIdent: a postgres name as stored (at most 63 bytes), without
// control characters or backslashes (so quoting cannot be escaped).
func validIdent(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\\' })
}

var systemSchemas = []string{"pg_catalog", "information_schema"}

// maintPlan checks a request: the statement to run, the target
// (schema.name, "" for the whole database) and the relation kinds
// (pg_class.relkind) the target must have.
func maintPlan(req maintRequest) (stmt, target, kinds string, err error) {
	rel := req.Table
	switch req.Action {
	case "vacuum", "analyze":
		if req.Index != "" {
			return "", "", "", errors.New("index: only for reindex")
		}
	case "reindex":
		if req.Table != "" {
			return "", "", "", errors.New("table: reindex takes an index")
		}
		if req.Index == "" {
			return "", "", "", errors.New("index: the index to rebuild")
		}
		rel = req.Index
	default:
		return "", "", "", errors.New("action: vacuum, analyze or reindex")
	}
	if rel == "" {
		if req.Schema != "" {
			return "", "", "", errors.New("schema: give a table too, or neither for the whole database")
		}
		if req.Action == "vacuum" {
			return "VACUUM (ANALYZE)", "", "", nil
		}
		return "ANALYZE", "", "", nil
	}
	schema := req.Schema
	if schema == "" {
		schema = "public"
	}
	if !validIdent(schema) || !validIdent(rel) {
		return "", "", "", errors.New("schema and name: postgres names (at most 63 bytes, no control characters or backslashes)")
	}
	if slices.Contains(systemSchemas, schema) || strings.HasPrefix(schema, "pg_") {
		return "", "", "", errors.New("schema: not a system schema")
	}
	q := quoteIdent(schema) + "." + quoteIdent(rel)
	target = schema + "." + rel
	switch req.Action {
	case "vacuum":
		return "VACUUM (ANALYZE) " + q, target, "rmp", nil
	case "analyze":
		return "ANALYZE " + q, target, "rmp", nil
	}
	return "REINDEX INDEX CONCURRENTLY " + q, target, "iI", nil
}

// relkindQuery reads a relation's kind ("" when there is none).
func relkindQuery(schema, name string) string {
	return "SELECT c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = " +
		quoteLit(schema) + " AND c.relname = " + quoteLit(name)
}

// maintCmd is the psql command of a run: a statement_timeout, then the
// statement on its own (outside a transaction).
func maintCmd(d *app.Database, stmt string) []string {
	conn := fmt.Sprintf("dbname=%s application_name=flotila-maintenance", quoteLit(app.EngineDB(d.Kind, d.Name)))
	return []string{"psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", conn, "-qAt", "-v", "ON_ERROR_STOP=1",
		"-c", fmt.Sprintf("SET statement_timeout = '%ds'", int(maintLimit.Seconds())), "-c", stmt}
}

// postMaintenance: POST /api/addons/{name}/maintenance starts a run in the
// background (202 with the run; GET shows how it went).
func (s *Server) postMaintenance(w http.ResponseWriter, r *http.Request) {
	d := s.maintDB(w, r)
	if d == nil {
		return
	}
	var req maintRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	stmt, target, kinds, err := maintPlan(req)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	if target != "" {
		schema, name, _ := strings.Cut(target, ".")
		out, err := s.psql(r.Context(), d, al, relkindQuery(schema, name))
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		k := strings.TrimSpace(out)
		if k == "" {
			httpErr(w, 404, fmt.Errorf("no relation %s", target))
			return
		}
		if !strings.Contains(kinds, k) {
			what := map[string]string{"vacuum": "a table", "analyze": "a table", "reindex": "an index"}[req.Action]
			httpErr(w, 422, fmt.Errorf("%s is not %s", target, what))
			return
		}
	}
	addAuditNote(r, "maintenance: "+stmt)
	run, err := s.startMaint(d, store.MaintRun{Action: req.Action, Target: target, By: who(r).Name}, maintCmd(d, stmt), nil)
	if errors.Is(err, errMaintBusy) {
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSONCode(w, http.StatusAccepted, run)
}

func maintID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// startMaint claims the database's record for run and runs cmd in the
// background. also changes the record in the same write (the schedule).
func (s *Server) startMaint(d *app.Database, run store.MaintRun, cmd []string, also func(*store.DBMaint)) (*store.MaintRun, error) {
	now := time.Now().UTC()
	run.ID, run.Status, run.Started = maintID(), "running", now
	run.Owner, run.LeaseUntil = replicaID, now.Add(maintLease)
	_, err := s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
		if m.Running != nil && now.Before(m.Running.LeaseUntil) {
			return errMaintBusy
		}
		if m.Running != nil {
			m.Finish(now, errMaintInterrupted)
		}
		r := run
		m.Running = &r
		if also != nil {
			also(m)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	go s.runMaint(d, run, cmd)
	return &run, nil
}

// runMaint runs a claimed run to its end, renewing its lease meanwhile.
func (s *Server) runMaint(d *app.Database, run store.MaintRun, cmd []string) {
	hb, stop := context.WithCancel(context.Background())
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-hb.Done():
				return
			case <-t.C:
				s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
					if m.Running == nil || m.Running.ID != run.ID {
						return store.ErrNoChange
					}
					m.Running.LeaseUntil = time.Now().UTC().Add(maintLease)
					return nil
				})
			}
		}
	}()
	al, err := s.primaryAlloc(d)
	if err == nil {
		// A little longer than the statement_timeout, so postgres's own
		// error is what gets recorded.
		_, err = s.execOutFor(context.Background(), al, d.Kind, cmd, maintLimit+time.Minute)
	}
	stop()
	if _, uerr := s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
		if m.Running == nil || m.Running.ID != run.ID {
			return store.ErrNoChange // recorded as interrupted meanwhile
		}
		m.Finish(time.Now().UTC(), err)
		return nil
	}); uerr != nil {
		slog.Warn("maintenance: record", "db", d.ID, "err", uerr)
	}
	slog.Info("maintenance: done", "db", d.ID, "action", run.Action, "target", run.Target, "by", run.By, "err", err)
}

// DBMaintenance runs the schedules, ends interrupted runs and measures
// the transaction ID age.
func (s *Server) DBMaintenance(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-maintenance", func() { s.maintOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) maintOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeMaintLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("maintenance: list databases", "err", err)
		return
	}
	for _, n := range names {
		if d, err := s.store.GetDB(n); err == nil && d.Kind == "postgres" && !s.projectArchived(d.Project) {
			s.maintStep(ctx, d, now)
		}
	}
	// Records of deleted databases (deleteDB removes them; a crash may not).
	recs, _ := s.store.ListMaint()
	for _, m := range recs {
		if _, err := s.store.GetDB(m.DB); errors.Is(err, store.ErrNotFound) && m.Running == nil {
			s.store.DeleteMaint(m.DB)
		}
	}
}

// maintStep looks after one postgres database.
func (s *Server) maintStep(ctx context.Context, d *app.Database, now time.Time) {
	m, err := s.store.GetMaint(d.ID)
	if err != nil {
		return
	}
	if m.Running != nil && now.After(m.Running.LeaseUntil) {
		m, err = s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
			if m.Running == nil || !now.After(m.Running.LeaseUntil) {
				return store.ErrNoChange
			}
			m.Finish(now, errMaintInterrupted)
			return nil
		})
		if err != nil {
			return
		}
	}
	sched := ""
	if d.Maintenance != nil {
		sched = d.Maintenance.Schedule
	}
	switch due := d.Maintenance.Due(m.LastScheduled, now); {
	case sched != m.Schedule:
		// A new or changed schedule starts now: its first run is the next
		// time it names, not one it would have run in the past.
		m, err = s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
			m.Schedule, m.LastScheduled = sched, now
			if sched == "" {
				m.LastScheduled = time.Time{}
			}
			return nil
		})
		if err != nil {
			return
		}
	case !due.IsZero() && m.Running == nil:
		// A run of the whole database; while another one runs, it waits.
		run := store.MaintRun{Action: "vacuum", By: "schedule"}
		if _, err := s.startMaint(d, run, maintCmd(d, "VACUUM (ANALYZE)"), func(m *store.DBMaint) { m.LastScheduled = due }); err != nil &&
			!errors.Is(err, errMaintBusy) {
			slog.Warn("maintenance: scheduled run", "db", d.ID, "err", err)
		}
	}
	if now.Sub(m.Checked) >= maintMeasureEvery {
		s.measureXID(ctx, d, now)
	}
	s.pgExtStep(ctx, d, m, now)
}

// measureXID records the oldest unfrozen transaction ID's age.
func (s *Server) measureXID(ctx context.Context, d *app.Database, now time.Time) {
	var age int64
	al, err := s.primaryAlloc(d)
	if err == nil {
		var out string
		if out, err = s.psql(ctx, d, al, "SELECT max(age(datfrozenxid)) FROM pg_database"); err == nil {
			age, err = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		}
	}
	s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
		m.Checked, m.MeasureError = now, ""
		if err != nil {
			m.MeasureError = err.Error()
			return nil
		}
		m.XIDAge, m.Measured = age, now
		return nil
	})
}

// xidPercent: how far towards wraparound an age is.
func xidPercent(age int64) float64 { return 100 * float64(age) / xidWraparound }

// wraparoundObservations: the measured transaction ID age of each
// postgres database (the db_wraparound alert).
func wraparoundObservations(recs []*store.DBMaint, refs map[string]workloadRef, now time.Time) []observation {
	var out []observation
	for _, m := range recs {
		ref, ok := refs[m.DB]
		if !ok || m.Measured.IsZero() || now.Sub(m.Measured) > maintMeasureStale {
			continue
		}
		age, pct := m.XIDAge, xidPercent(m.XIDAge)
		out = append(out, observation{kind: "db_wraparound", target: m.DB, name: m.DB, project: ref.project, env: ref.env, ws: ref.name,
			value: pct, detail: func(th float64) string {
				return fmt.Sprintf("the oldest unfrozen transaction ID is %d million transactions old, %.1f%% of the way to wraparound (alert at %g%%); "+
					"postgres stops accepting writes near 100%%: VACUUM the tables with the oldest xid_age (Insights → Maintenance)", age/1_000_000, pct, th)
			}})
	}
	return out
}

// checkWraparound is the health check over the same measurements.
func (s *Server) checkWraparound() healthCheck {
	const id, cat, title = "db_wraparound", "data", "Transaction ID wraparound"
	recs, err := s.store.ListMaint()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	return wraparoundCheck(recs, time.Now())
}

func wraparoundCheck(recs []*store.DBMaint, now time.Time) healthCheck {
	c := healthCheck{ID: "db_wraparound", Category: "data", Title: "Transaction ID wraparound", Status: "ok", Docs: "/guide/database-insights#maintenance"}
	var fails, warns []string
	n := 0
	var worst float64
	for _, m := range recs {
		if m.Measured.IsZero() || now.Sub(m.Measured) > maintMeasureStale {
			continue
		}
		n++
		pct := xidPercent(m.XIDAge)
		worst = max(worst, pct)
		line := fmt.Sprintf("%s (%.1f%%)", m.DB, pct)
		switch {
		case pct >= xidFailPct:
			fails = append(fails, line)
		case pct >= xidWarnPct:
			warns = append(warns, line)
		}
	}
	hint := "VACUUM the tables with the oldest xid_age (the database's Insights → Maintenance, or a maintenance schedule); look for long transactions or abandoned replication slots holding the horizon back"
	switch {
	case len(fails) > 0:
		c.Status, c.Items, c.Hint = "fail", append(fails, warns...), hint
		c.Finding = "postgres databases close to transaction ID wraparound (writes stop near 100%): " + strings.Join(fails, ", ")
	case len(warns) > 0:
		c.Status, c.Items, c.Hint = "warn", warns, hint
		c.Finding = "postgres databases past half the way to transaction ID wraparound: " + strings.Join(warns, ", ")
	case n == 0:
		c.Finding = "no postgres database measured"
	default:
		c.Finding = fmt.Sprintf("%d postgres database(s) measured, the oldest at %.1f%% of the way to wraparound", n, worst)
	}
	return c
}

// maintEvents are the scheduled runs that failed since from
// (db_maintenance_failed).
func (s *Server) maintEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListMaint()
	if err != nil {
		return nil
	}
	var out []event
	for _, m := range recs {
		for _, run := range m.Runs {
			if run.By != "schedule" || run.Status != "failed" || run.Finished.Before(from) {
				continue
			}
			out = append(out, event{Key: "maint/" + m.DB + "/" + run.ID, Event: "db_maintenance_failed", Name: m.DB, Project: project[m.DB],
				Time: run.Finished, Detail: "the scheduled VACUUM (ANALYZE) failed: " + run.Error})
		}
	}
	return out
}
