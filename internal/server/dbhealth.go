package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Database health alerts: a loop (one replica, a lease) measures each
// postgres, mysql and mariadb database at most once a minute through exec
// in its members, the way the insights read them: client connections
// against max_connections, the oldest open transaction or running
// statement, and each replica's lag. The latest measurement is kept in
// flotila/db-health/<db>; the alert loop turns it into the observations
// db_connections, db_long_transaction and db_replication_lag (rules with
// thresholds and scopes like the other kinds), and the database page
// shows it with the thresholds in force (GET /api/addons/{id}/health).

const (
	dbHealthEvery = time.Minute     // per database
	dbHealthStale = 5 * time.Minute // older measurements are not alerted on
	dbHealthLease = 2 * time.Minute
	dbHealthLimit = 10 * time.Second // one exec
	dbHealthPar   = 4                // databases measured at once
	dbQueryChars  = 200              // of a long transaction's statement
)

// dbHealthKinds are the alert kinds read from the measurements.
var dbHealthKinds = []string{"db_connections", "db_long_transaction", "db_replication_lag"}

// dbHealthDB: the kinds measured.
func dbHealthDB(kind string) bool {
	return kind == "postgres" || kind == "mysql" || kind == "mariadb"
}

// pgHealthQuery returns one JSON document: client connections, the
// limit, and the client session with the oldest open transaction (or
// running statement outside one). Backups' pg_dump (one long
// transaction by design) and maintenance statements are left out.
const pgHealthQuery = `SELECT json_build_object(
 'old_slots', (SELECT count(*) FROM pg_replication_slots WHERE slot_name LIKE 'flotila\_db%' AND NOT active),
 'connections', (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend'),
 'max_connections', current_setting('max_connections')::int,
 'longest', (SELECT row_to_json(x) FROM (SELECT pid, usename AS "user", datname AS database, state,
   EXTRACT(EPOCH FROM now() - COALESCE(xact_start, query_start))::numeric(14,1) AS seconds, left(query, 200) AS query
   FROM pg_stat_activity
   WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND (xact_start IS NOT NULL OR state = 'active')
     AND COALESCE(application_name, '') NOT IN ('pg_dump', 'pg_dumpall') AND query !~* '^\s*(vacuum|analyze|reindex)\M'
   ORDER BY COALESCE(xact_start, query_start) LIMIT 1) x))`

// myHealthSQL is one batch with a marker row before each result (mysql
// -N -B): the limit, the connected threads (SHOW prints name and value),
// and the client thread with the oldest InnoDB transaction or running
// statement. mysqldump's (backups) are left out by its marker comment.
func myHealthSQL() string {
	section := func(name, sql string) string {
		return fmt.Sprintf("SELECT '%s%s';\n%s;\n", myInsightsSep, name, sql)
	}
	return section("max", "SELECT @@max_connections") +
		section("conn", "SHOW GLOBAL STATUS LIKE 'Threads_connected'") +
		section("longest", `SELECT p.ID, p.USER, IFNULL(p.DB, ''), p.COMMAND,
 GREATEST(IFNULL(TIMESTAMPDIFF(SECOND, t.trx_started, NOW()), 0), IF(p.COMMAND = 'Sleep', 0, IFNULL(p.TIME, 0))) AS secs,
 LEFT(IFNULL(IFNULL(p.INFO, t.trx_query), ''), 200)
 FROM information_schema.PROCESSLIST p LEFT JOIN information_schema.INNODB_TRX t ON t.trx_mysql_thread_id = p.ID
 WHERE p.`+myClientFilter+` AND (t.trx_id IS NOT NULL OR p.COMMAND <> 'Sleep')
   AND IFNULL(p.INFO, '') NOT LIKE 'SELECT /*!40001 SQL_NO_CACHE */%'
 ORDER BY secs DESC LIMIT 1`)
}

// parsePGHealth reads pgHealthQuery's answer into h.
func parsePGHealth(out string, h *store.DBHealth) error {
	var v struct {
		Connections    int            `json:"connections"`
		MaxConnections int            `json:"max_connections"`
		Longest        *store.LongTxn `json:"longest"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		return fmt.Errorf("unexpected answer from psql: %.200s", strings.TrimSpace(out))
	}
	h.Connections, h.MaxConnections, h.Longest = v.Connections, v.MaxConnections, v.Longest
	return nil
}

// pgOldSlots is how many unused replication slots of members the answer
// counts.
func pgOldSlots(out string) int {
	var v struct {
		N int `json:"old_slots"`
	}
	json.Unmarshal([]byte(strings.TrimSpace(out)), &v)
	return v.N
}

// dropOldSlots drops the slots of the former replicas of a database that
// has none any more: they would hold its WAL until the disk is full.
func (s *Server) dropOldSlots(ctx context.Context, id string, al *api.Allocation) {
	d, err := s.store.GetDBFresh(id)
	if err != nil || d.HA() {
		return // it got replicas a moment ago
	}
	if _, err := s.psql(ctx, d, al, `SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name LIKE 'flotila\_db%' AND NOT active`); err != nil {
		slog.Warn("db health: drop the former replicas' slots", "db", id, "err", err)
		return
	}
	slog.Info("dropped the replication slots of former replicas", "db", id)
}

// parseMyHealth reads myHealthSQL's answer into h.
func parseMyHealth(out string, h *store.DBHealth) error {
	sec := mySections(out, myInsightsSep)
	mx, conn := sec["max"], sec["conn"]
	if len(mx) == 0 || len(conn) == 0 || len(conn[0]) < 2 {
		return fmt.Errorf("unexpected answer from the client: %.200s", strings.TrimSpace(out))
	}
	h.MaxConnections, _ = strconv.Atoi(mx[0][0])
	h.Connections, _ = strconv.Atoi(conn[0][1])
	h.Longest = nil
	if l := sec["longest"]; len(l) > 0 && len(l[0]) >= 6 {
		r := l[0]
		pid, _ := strconv.ParseInt(r[0], 10, 64)
		secs, _ := strconv.ParseFloat(r[4], 64)
		h.Longest = &store.LongTxn{PID: pid, User: r[1], Database: r[2], State: r[3], Seconds: secs, Query: r[5]}
	}
	return nil
}

// replicaLags: the replica members of dbMembers' answer. A postgres
// replica that applied all it received is caught up (its seconds since
// the last applied transaction grow while the primary is idle).
func replicaLags(kind string, members []dbMember) []store.ReplicaLag {
	var out []store.ReplicaLag
	for _, m := range members {
		if m.Primary || m.Role == "primary" || m.Status != "running" {
			continue // a stopped member is service_down's
		}
		r := store.ReplicaLag{Member: m.Member, Group: m.Group, Streaming: m.Streaming, Seconds: m.LagSeconds, Bytes: m.LagBytes, Error: m.Error}
		if kind == "postgres" && m.Streaming && m.LagBytes == 0 {
			r.Seconds = 0
		}
		out = append(out, r)
	}
	return out
}

// dbFirstStart: how long a new database may take to answer.
const dbFirstStart = 3 * time.Minute

// measureDBHealth measures one database (the record's values stay when it
// cannot: Error says why).
func (s *Server) measureDBHealth(ctx context.Context, d *app.Database, prev *store.DBHealth, now time.Time) *store.DBHealth {
	h := &store.DBHealth{DB: d.ID, Kind: d.Kind}
	if prev != nil {
		*h = *prev
	}
	h.DB, h.Kind, h.Checked, h.Error = d.ID, d.Kind, now, ""
	young := false // its first start: not answering yet is no error
	err := func() error {
		al, err := s.primaryAlloc(d)
		if err != nil {
			return err
		}
		if h.Measured.IsZero() && time.Since(time.Unix(0, al.CreateTime)) < dbFirstStart {
			young = true
		}
		ctx, cancel := context.WithTimeout(ctx, dbHealthLimit)
		defer cancel()
		m := *h
		if d.Kind == "postgres" {
			out, err := s.psql(ctx, d, al, pgHealthQuery)
			if err != nil {
				return err
			}
			if err := parsePGHealth(out, &m); err != nil {
				return err
			}
			if !d.HA() && pgOldSlots(out) > 0 {
				s.dropOldSlots(ctx, d.ID, al)
			}
		} else {
			out, err := s.myRoot(ctx, d, al, dbHealthLimit, myHealthSQL())
			if err != nil {
				return err
			}
			if err := parseMyHealth(out, &m); err != nil {
				return err
			}
		}
		m.Replicas = nil
		if d.Members() > 1 && d.Move == nil { // a move's copies are behind for a while
			m.Replicas = replicaLags(d.Kind, s.dbMembers(ctx, d))
		}
		m.Measured = now
		*h = m
		return nil
	}()
	if err != nil && !young {
		h.Error = truncate(err.Error(), 500)
	}
	return h
}

// DBHealth measures the databases' health for the alerts.
func (s *Server) DBHealth(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-health", func() { s.dbHealthOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) dbHealthOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeDBHealthLease(replicaID, now, now.Add(dbHealthLease)); err != nil || !held {
		return
	}
	recs, err := s.store.ListDBHealth()
	if err != nil {
		slog.Warn("db health: list", "err", err)
		return
	}
	prev := map[string]*store.DBHealth{}
	for _, h := range recs {
		prev[h.DB] = h
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("db health: list databases", "err", err)
		return
	}
	var due []*app.Database
	seen := map[string]bool{}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || !dbHealthDB(d.Kind) {
			continue
		}
		seen[n] = true
		if s.dbArchived(d) {
			continue // stopped by its project's archive
		}
		// A little early: the ticks drift around the minute.
		if p := prev[n]; p == nil || now.Sub(p.Checked) >= dbHealthEvery-5*time.Second {
			due = append(due, d)
		}
	}
	for db := range prev { // records of deleted databases
		if !seen[db] {
			s.store.DeleteDBHealth(db)
		}
	}
	sem := make(chan struct{}, dbHealthPar)
	var wg sync.WaitGroup
	for _, d := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			h := s.measureDBHealth(ctx, d, prev[d.ID], now)
			if err := s.store.PutDBHealth(h); err != nil {
				slog.Warn("db health: record", "db", d.ID, "err", err)
			}
		}()
	}
	wg.Wait()
}

// fmtSeconds is a duration for an alert's detail: "45 s", "12 min", "3.5 h".
func fmtSeconds(s float64) string {
	switch {
	case s < 120:
		return fmt.Sprintf("%.0f s", s)
	case s < 2*3600:
		return fmt.Sprintf("%.0f min", s/60)
	default:
		return fmt.Sprintf("%.1f h", s/3600)
	}
}

// dbHealthObservations: the latest measurements of the databases.
func dbHealthObservations(recs []*store.DBHealth, refs map[string]workloadRef, now time.Time) []observation {
	var out []observation
	for _, h := range recs {
		ref, ok := refs[h.DB]
		if !ok || h.Measured.IsZero() || now.Sub(h.Measured) > dbHealthStale {
			continue
		}
		obs := func(kind, target string, value float64, detail func(float64) string) {
			out = append(out, observation{kind: kind, target: target, name: h.DB, project: ref.project, env: ref.env, ws: ref.name,
				value: value, detail: detail})
		}
		if h.MaxConnections > 0 {
			n, mx := h.Connections, h.MaxConnections
			pct := 100 * float64(n) / float64(mx)
			obs("db_connections", h.DB, pct, func(th float64) string {
				return fmt.Sprintf("%d of %d connections in use (%.0f%%, alert at %g%%); new connections are refused at the limit: "+
					"close idle ones, use a connection pooler or raise max_connections (params)", n, mx, pct, th)
			})
		}
		if l := h.Longest; l != nil {
			obs("db_long_transaction", h.DB, l.Seconds, func(th float64) string {
				what := "transaction"
				if l.State == "active" || l.State == "Query" {
					what = "statement or transaction"
				}
				who := fmt.Sprintf("session %d", l.PID)
				if l.User != "" {
					who += " of user " + l.User
				}
				if l.State != "" {
					who += ", " + l.State
				}
				return fmt.Sprintf("the oldest open %s (%s) has run for %s (alert at %s); it holds locks and keeps old row versions from being cleaned up: "+
					"cancel or terminate it under the database's Insights → Connections", what, who, fmtSeconds(l.Seconds), fmtSeconds(th))
			})
		}
		for _, r := range h.Replicas {
			if r.Error != "" {
				continue // unknown, not lagging
			}
			v, msg := r.Seconds, fmt.Sprintf("replica %s is %s behind the primary", r.Group, fmtSeconds(r.Seconds))
			if !r.Streaming {
				v, msg = math.MaxFloat64, fmt.Sprintf("replica %s is not replicating from the primary", r.Group)
			}
			obs("db_replication_lag", h.DB+"/"+r.Group, v, func(th float64) string {
				return fmt.Sprintf("%s (alert at %s); reads from %s--ro may be stale and a failover would lose the difference: "+
					"see the database's Replicas card (resync it if it stopped)", msg, fmtSeconds(th), h.DB)
			})
		}
	}
	return out
}

// dbHealthView is GET /api/addons/{name}/health.
type dbHealthView struct {
	*store.DBHealth // measured missing: not measured yet
	// Thresholds: per kind the lowest threshold of the enabled rules that
	// look at this database (missing: none does).
	Thresholds map[string]dbHealthRule `json:"thresholds"`
	// Alerts: this database's alerts of the three kinds, firing or
	// pending.
	Alerts []dbHealthAlert `json:"alerts"`
	// EverySeconds: how often it is measured.
	EverySeconds int `json:"every_seconds"`
}

type dbHealthRule struct {
	Rule       string  `json:"rule"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int     `json:"for_seconds"`
}

type dbHealthAlert struct {
	Kind   string    `json:"kind"`
	Rule   string    `json:"rule"`
	State  string    `json:"state"` // firing, pending
	Detail string    `json:"detail,omitempty"`
	Since  time.Time `json:"since"`
	// Silenced: a firing alert a silence keeps from being sent.
	Silenced bool `json:"silenced,omitempty"`
	// Runbook: a firing alert's runbook link (runbooks.go).
	Runbook string `json:"runbook,omitempty"`
	// target: the alert key's target (the job ID, "<id>/<group>", …).
	target string
}

// dbHealthThresholds: per kind the enabled rule with the lowest threshold
// in the database's scope.
func dbHealthThresholds(rules []*store.AlertRule, d *app.Database) map[string]dbHealthRule {
	if rules == nil {
		return map[string]dbHealthRule{}
	}
	return scopeThresholds(rules, dbHealthKinds, d.Project, d.Environment, d.Name)
}

// dbAlerts: the notify state's alerts of the kinds about database id.
func dbAlerts(st *store.NotifyState, id string) []dbHealthAlert {
	return alertsAbout(st, id, func(kind string) bool { return slices.Contains(dbHealthKinds, kind) })
}

// alertsAbout: the notify state's alerts about job id (its key's target
// is the ID or starts with "<id>/") of the kinds kinds accepts, firing
// first. Silenced firing ones carry Silenced.
func alertsAbout(st *store.NotifyState, id string, kinds func(string) bool) []dbHealthAlert {
	out := []dbHealthAlert{}
	about := func(key string) (kind, rule, target string, ok bool) {
		kind, rest, _ := strings.Cut(key, "/")
		if !kinds(kind) {
			return "", "", "", false
		}
		target, r, named := strings.Cut(rest, "#")
		if target != id && !strings.HasPrefix(target, id+"/") {
			return "", "", "", false
		}
		if rule = kind; named {
			rule = r
		}
		return kind, rule, target, true
	}
	for k, a := range st.Firing {
		if kind, rule, target, ok := about(k); ok {
			out = append(out, dbHealthAlert{Kind: kind, Rule: rule, State: "firing", Detail: a.Detail, Since: a.Since, Silenced: a.Silenced, Runbook: a.Runbook, target: target})
		}
	}
	for k, t := range st.Pending {
		if _, f := st.Firing[k]; f {
			continue
		}
		if kind, rule, target, ok := about(k); ok {
			out = append(out, dbHealthAlert{Kind: kind, Rule: rule, State: "pending", Since: t, target: target})
		}
	}
	slices.SortFunc(out, func(a, b dbHealthAlert) int {
		if a.State != b.State {
			return strings.Compare(a.State, b.State) // firing first
		}
		return a.Since.Compare(b.Since)
	})
	return out
}

// getDBHealth: GET /api/addons/{name}/health. The statement of the longest
// transaction only for the project's deployers with the addons scope (like
// the insights).
func (s *Server) getDBHealth(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if !dbHealthDB(d.Kind) {
		httpErr(w, 422, errors.New("health measurements are for postgres, mysql and mariadb databases"))
		return
	}
	h, err := s.store.GetDBHealth(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := dbHealthView{DBHealth: h, EverySeconds: int(dbHealthEvery.Seconds()), Alerts: []dbHealthAlert{}}
	if h == nil {
		v.DBHealth = &store.DBHealth{DB: d.ID, Kind: d.Kind}
	}
	if l := v.DBHealth.Longest; l != nil && l.Query != "" {
		id := who(r)
		deployer := d.Project != "" && id.roleIn(d.Project).Allows(auth.Deployer) || d.Project == "" && id.global().Allows(auth.Deployer)
		if !deployer || !id.can(scopeDB) {
			c := *l
			c.Query = ""
			v.DBHealth.Longest = &c
		}
	}
	if rules, err := s.alertRules(); err == nil {
		v.Thresholds = dbHealthThresholds(rules, d)
	} else {
		v.Thresholds = map[string]dbHealthRule{}
	}
	if st, _, err := s.store.NotifyState(); err == nil {
		v.Alerts = dbAlerts(st, d.ID)
	}
	writeJSON(w, v)
}
