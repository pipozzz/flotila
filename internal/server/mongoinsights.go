package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// MongoDB insights: a serverStatus summary (connections, opcounters,
// memory, the WiredTiger cache), the databases and their collections with
// sizes and index sizes ($collStats, $indexStats), the client operations
// in progress ($currentOp, killed by an admin with killOp) and the slowest
// operations the profiler wrote to each database's system.profile (the
// database's profile option turns the profiler on for the whole server,
// app/mongo.go). Read with mongosh through exec in the database's task,
// like the other insights: one script prints one EJSON document after a
// marker. mongosh connects without credentials and authenticates inside
// the script with the stored password from its environment, so the
// password is not on mongosh's command line.

const (
	mongoInsightsSep  = "@@flotila-insights@@ "
	mongoMaxColls     = 200 // collections measured, over all databases
	mongoSlowTop      = 30
	mongoCommandChars = 2000
)

// mongoSystemDBs are MongoDB's own databases: listed, not measured.
var mongoSystemDBs = []string{"admin", "config", "local"}

// mongoInsightsView is GET /api/addons/{name}/insights for mongodb.
type mongoInsightsView struct {
	Kind string `json:"kind"` // mongodb
	// Enabled: the database's profile option is set; SlowMS: its
	// threshold. The data says what the running server does.
	Enabled bool              `json:"enabled"`
	SlowMS  int               `json:"slowms,omitempty"`
	Data    mongoInsightsData `json:"data"`
}

type mongoInsightsData struct {
	Version     string           `json:"version"`
	UptimeS     int64            `json:"uptime_s"`
	Connections mongoConns       `json:"connections"`
	Opcounters  mongoOpcounters  `json:"opcounters"`
	Memory      mongoMemory      `json:"memory"`
	Cache       mongoCache       `json:"cache"`
	Profile     int              `json:"profile_level"` // 0 off, 1 slow operations, 2 all
	SlowMS      int64            `json:"slowms"`        // the running server's threshold
	Databases   []mongoDatabase  `json:"databases"`
	Collections []mongoColl      `json:"collections"`
	Operations  []mongoOperation `json:"operations"`
	Slow        []mongoSlowOp    `json:"slow"` // slowest first
	// Truncated: more collections than were measured (mongoMaxColls).
	Truncated bool `json:"truncated,omitempty"`
}

type mongoConns struct {
	Current      int64 `json:"current"`
	Available    int64 `json:"available"`
	TotalCreated int64 `json:"total_created"`
	Active       int64 `json:"active"`
}

// mongoOpcounters count operations since the server started.
type mongoOpcounters struct {
	Insert  int64 `json:"insert"`
	Query   int64 `json:"query"`
	Update  int64 `json:"update"`
	Delete  int64 `json:"delete"`
	Getmore int64 `json:"getmore"`
	Command int64 `json:"command"`
}

type mongoMemory struct {
	ResidentMB int64 `json:"resident_mb"`
	VirtualMB  int64 `json:"virtual_mb"`
}

// mongoCache is the WiredTiger cache.
type mongoCache struct {
	Bytes        int64 `json:"bytes"`
	MaxBytes     int64 `json:"max_bytes"`
	DirtyBytes   int64 `json:"dirty_bytes"`
	ReadBytes    int64 `json:"read_bytes"`    // into the cache, since the start
	WrittenBytes int64 `json:"written_bytes"` // from the cache
}

type mongoDatabase struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"` // on disk
	Empty     bool   `json:"empty"`
	System    bool   `json:"system"`
}

type mongoColl struct {
	Database     string       `json:"database"`
	Name         string       `json:"name"`
	Count        int64        `json:"count"`
	SizeBytes    int64        `json:"size_bytes"`    // the documents, uncompressed
	StorageBytes int64        `json:"storage_bytes"` // on disk
	IndexBytes   int64        `json:"index_bytes"`
	AvgObjBytes  int64        `json:"avg_obj_bytes"`
	Capped       bool         `json:"capped"`
	Indexes      []mongoIndex `json:"indexes"`
	Error        string       `json:"error,omitempty"`
}

type mongoIndex struct {
	Name  string `json:"name"`
	Keys  string `json:"keys"` // the key pattern as JSON
	Bytes int64  `json:"bytes"`
	// Ops: uses since Since ($indexStats, counted since the server
	// started or the index was built); null when unknown.
	Ops   *int64 `json:"ops"`
	Since string `json:"since,omitempty"`
}

type mongoOperation struct {
	OpID          int64  `json:"opid"`
	Client        string `json:"client"`
	App           string `json:"app,omitempty"`
	User          string `json:"user,omitempty"`
	NS            string `json:"ns,omitempty"`
	Op            string `json:"op"`
	SecsRunning   int64  `json:"secs_running"`
	MicrosRunning int64  `json:"micros_running"`
	Waiting       bool   `json:"waiting_for_lock"`
	Plan          string `json:"plan,omitempty"`
	Command       string `json:"command,omitempty"` // JSON, cut
}

type mongoSlowOp struct {
	TS           string `json:"ts"`
	Database     string `json:"database"`
	NS           string `json:"ns"`
	Op           string `json:"op"`
	Millis       int64  `json:"millis"`
	DocsExamined int64  `json:"docs_examined"`
	KeysExamined int64  `json:"keys_examined"`
	Returned     int64  `json:"returned"`
	Plan         string `json:"plan,omitempty"`
	App          string `json:"app,omitempty"`
	Client       string `json:"client,omitempty"`
	Command      string `json:"command,omitempty"`
}

// mongoPrelude authenticates and defines the helpers the scripts use.
// num reads numbers that mongosh keeps as Long; cmd is a command as cut
// JSON without the driver's session fields; client() leaves out
// mongosh's own connection and drivers' awaitable hello (monitoring).
func mongoPrelude() string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return `const admin = db.getSiblingDB('admin');
admin.auth(` + q(app.DBUser) + `, process.env.FLOTILA_PW);
const num = x => { if (x == null) return 0; const n = typeof x.toNumber === 'function' ? x.toNumber() : Number(x); return isFinite(n) ? n : 0; };
const iso = x => x && typeof x.toISOString === 'function' ? x.toISOString() : '';
const cut = s => s.length > ` + strconv.Itoa(mongoCommandChars) + ` ? s.slice(0, ` + strconv.Itoa(mongoCommandChars) + `) + '…' : s;
const cmd = c => { if (!c) return ''; const o = Object.assign({}, c); for (const k of ['lsid', '$clusterTime', '$db', '$readPreference', 'txnNumber', 'autocommit', 'startTransaction']) delete o[k]; return cut(EJSON.stringify(o)); };
const me = admin.runCommand({whatsmyuri: 1}).you;
const clientOps = match => admin.aggregate([{$currentOp: {allUsers: true, idleConnections: false}}, {$match: Object.assign({client: {$exists: true}}, match)}]).toArray()
  .filter(op => op.client !== me && !(op.command && (op.command.hello || op.command.isMaster || op.command.ismaster)));
const say = x => print(` + q(mongoInsightsSep) + ` + EJSON.stringify(x));
`
}

// mongoInsightsScript prints the whole mongoInsightsData.
func mongoInsightsScript() string {
	sys, _ := json.Marshal(mongoSystemDBs)
	return mongoPrelude() + `const ss = admin.runCommand({serverStatus: 1});
const c = ss.connections || {}, o = ss.opcounters || {}, m = ss.mem || {}, wt = (ss.wiredTiger || {}).cache || {};
const prof = admin.runCommand({profile: -1});
const out = {version: ss.version, uptime_s: num(ss.uptime),
  connections: {current: num(c.current), available: num(c.available), total_created: num(c.totalCreated), active: num(c.active)},
  opcounters: {insert: num(o.insert), query: num(o.query), update: num(o.update), delete: num(o['delete']), getmore: num(o.getmore), command: num(o.command)},
  memory: {resident_mb: num(m.resident), virtual_mb: num(m.virtual)},
  cache: {bytes: num(wt['bytes currently in the cache']), max_bytes: num(wt['maximum bytes configured']), dirty_bytes: num(wt['tracked dirty bytes in the cache']),
    read_bytes: num(wt['bytes read into cache']), written_bytes: num(wt['bytes written from cache'])},
  profile_level: num(prof.was), slowms: num(prof.slowms), databases: [], collections: [], operations: [], slow: []};
const sys = ` + string(sys) + `;
for (const d of admin.runCommand({listDatabases: 1}).databases || []) {
  const system = sys.includes(d.name);
  out.databases.push({name: d.name, size_bytes: num(d.sizeOnDisk), empty: !!d.empty, system});
  if (system) continue;
  const s = db.getSiblingDB(d.name);
  for (const ci of s.getCollectionInfos({type: 'collection'})) {
    if (ci.name.startsWith('system.')) continue;
    if (out.collections.length >= ` + strconv.Itoa(mongoMaxColls) + `) { out.truncated = true; break; }
    const row = {database: d.name, name: ci.name, count: 0, size_bytes: 0, storage_bytes: 0, index_bytes: 0, avg_obj_bytes: 0,
      capped: !!(ci.options || {}).capped, indexes: []};
    try {
      const coll = s.getCollection(ci.name);
      const st = (coll.aggregate([{$collStats: {storageStats: {}}}]).toArray()[0] || {}).storageStats || {};
      row.count = num(st.count); row.size_bytes = num(st.size); row.storage_bytes = num(st.storageSize);
      row.index_bytes = num(st.totalIndexSize); row.avg_obj_bytes = num(st.avgObjSize);
      const use = {};
      try { for (const u of coll.aggregate([{$indexStats: {}}]).toArray()) use[u.name] = u; } catch (e) {}
      const sizes = st.indexSizes || {};
      for (const n of Object.keys(sizes)) {
        const u = use[n], a = (u && u.accesses) || null;
        row.indexes.push({name: n, keys: u ? EJSON.stringify(u.key) : '', bytes: num(sizes[n]), ops: a ? num(a.ops) : null, since: a ? iso(a.since) : ''});
      }
    } catch (e) { row.error = String(e.message || e); }
    out.collections.push(row);
  }
  try {
    for (const p of s.getCollection('system.profile').find({ns: {$ne: d.name + '.system.profile'}}).sort({millis: -1}).limit(` + strconv.Itoa(mongoSlowTop) + `).toArray()) {
      out.slow.push({ts: iso(p.ts), database: d.name, ns: p.ns || '', op: p.op || '', millis: num(p.millis), docs_examined: num(p.docsExamined),
        keys_examined: num(p.keysExamined), returned: num(p.nreturned), plan: p.planSummary || '', app: p.appName || '', client: p.client || '',
        command: cmd(p.command || p.query)});
    }
  } catch (e) {}
}
out.slow.sort((a, b) => b.millis - a.millis);
out.slow = out.slow.slice(0, ` + strconv.Itoa(mongoSlowTop) + `);
for (const op of clientOps({})) {
  out.operations.push({opid: num(op.opid), client: op.client || '', app: op.appName || '', user: ((op.effectiveUsers || [])[0] || {}).user || '',
    ns: op.ns || '', op: op.op || '', secs_running: num(op.secs_running), micros_running: num(op.microsecs_running),
    waiting_for_lock: !!op.waitingForLock, plan: op.planSummary || '', command: cmd(op.command)});
}
out.operations.sort((a, b) => b.micros_running - a.micros_running);
say(out);
`
}

// mongoKillScript kills a client operation: {killed: true} or {killed:
// false} when there is no such client operation.
func mongoKillScript(opid int) string {
	return mongoPrelude() + fmt.Sprintf(`const ops = clientOps({opid: %d});
if (ops.length) admin.runCommand({killOp: 1, op: ops[0].opid});
say({killed: ops.length > 0});
`, opid)
}

// mongoResetScript empties system.profile of every database (with the
// profiler off for a moment, then back at its level and threshold).
func mongoResetScript() string {
	sys, _ := json.Marshal(mongoSystemDBs)
	return mongoPrelude() + `const sys = ` + string(sys) + `;
let n = 0;
for (const d of admin.runCommand({listDatabases: 1}).databases || []) {
  if (sys.includes(d.name)) continue;
  const s = db.getSiblingDB(d.name);
  const p = s.runCommand({profile: -1});
  s.runCommand({profile: 0});
  if (s.getCollectionNames().includes('system.profile')) { s.getCollection('system.profile').drop(); n++; }
  s.runCommand({profile: num(p.was), slowms: num(p.slowms)});
}
say({reset: n});
`
}

// parseMongoOut decodes the document after the marker into v.
func parseMongoOut(out string, v any) error {
	for _, l := range strings.Split(out, "\n") {
		if doc, ok := strings.CutPrefix(strings.TrimSpace(l), strings.TrimSpace(mongoInsightsSep)); ok {
			if err := json.Unmarshal([]byte(strings.TrimSpace(doc)), v); err != nil {
				return fmt.Errorf("unexpected answer from mongosh: %v", err)
			}
			return nil
		}
	}
	return fmt.Errorf("unexpected answer from mongosh: %.300s", strings.TrimSpace(out))
}

// mongosh runs a script in the database's task as the platform's user
// (a root user in the admin database).
func (s *Server) mongosh(ctx context.Context, d *app.Database, al *api.Allocation, limit time.Duration, script string, v any) error {
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return err
	}
	uri := fmt.Sprintf("mongodb://127.0.0.1:%d/admin?directConnection=true", app.Kinds["mongodb"].Port)
	out, err := s.execOutFor(ctx, al, d.Kind, []string{"env", "FLOTILA_PW=" + pw, "mongosh", "--quiet", "--norc", uri, "--eval", script}, limit)
	if err != nil {
		return fmt.Errorf("mongosh: %s", truncate(err.Error(), 500))
	}
	return parseMongoOut(out, v)
}

func (s *Server) getMongoInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	v := mongoInsightsView{Kind: d.Kind, Enabled: d.Profile != nil}
	if d.Profile != nil {
		v.SlowMS = d.Profile.SlowMS
	}
	if err := s.mongosh(r.Context(), d, al, 30*time.Second, mongoInsightsScript(), &v.Data); err != nil {
		httpErr(w, 502, err)
		return
	}
	if v.Data.Databases == nil { // never null
		v.Data.Databases = []mongoDatabase{}
	}
	if v.Data.Collections == nil {
		v.Data.Collections = []mongoColl{}
	}
	if v.Data.Operations == nil {
		v.Data.Operations = []mongoOperation{}
	}
	if v.Data.Slow == nil {
		v.Data.Slow = []mongoSlowOp{}
	}
	writeJSON(w, v)
}

// resetMongoInsights empties the profiler's collections.
func (s *Server) resetMongoInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	if d.Profile == nil {
		httpErr(w, 409, errors.New("the profiler is off for this database (set profile.slowms)"))
		return
	}
	var res struct {
		Reset int `json:"reset"`
	}
	if err := s.mongosh(r.Context(), d, al, 20*time.Second, mongoResetScript(), &res); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(204)
}

// killMongoOp stops a client operation (POST .../connections/{opid}/kill).
func (s *Server) killMongoOp(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation, opid int) {
	if r.PathValue("action") != "kill" {
		httpErr(w, 404, errors.New("mongodb operations: kill"))
		return
	}
	var res struct {
		Killed bool `json:"killed"`
	}
	if err := s.mongosh(r.Context(), d, al, 15*time.Second, mongoKillScript(opid), &res); err != nil {
		httpErr(w, 502, err)
		return
	}
	if !res.Killed {
		httpErr(w, 404, fmt.Errorf("no client operation %d", opid))
		return
	}
	addAuditNote(r, fmt.Sprintf("killOp %d", opid))
	writeJSON(w, map[string]any{"pid": opid, "action": "kill"})
}
