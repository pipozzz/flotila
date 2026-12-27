package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Redis insights: memory, hit rate, evictions, persistence and key space
// from INFO, the clients (CLIENT LIST, killed by an admin), the slow log
// and a sampled scan for the biggest keys, read with redis-cli through
// exec in the database's task (like the postgres insights). redis-cli
// authenticates with the stored password (REDISCLI_AUTH), which is the
// current one also after a rotation.

const (
	redisSlowlogMax  = 50
	redisScanBudget  = 2 * time.Second // the biggest-keys scan stops after this
	redisScanMax     = 20000           // or after this many keys
	redisScanBatch   = 500             // keys per EVAL (redis is busy for one batch)
	redisScanTop     = 50
	redisInsightsSep = "@@flotila-insights@@"
)

// redisScanScript scans up to ARGV[2] keys from cursor ARGV[1] and
// measures each (MEMORY USAGE with SAMPLES 0: every element of a
// collection). It answers [cursor, keys scanned, [[key, bytes, type,
// pttl], ...], dbsize] as JSON.
const redisScanScript = `local cur, want = ARGV[1], tonumber(ARGV[2])
local keys, n, rounds = {}, 0, 0
repeat
  local r = redis.call('SCAN', cur, 'COUNT', 100)
  cur = r[1]
  for _, k in ipairs(r[2]) do
    n = n + 1
    local b = redis.call('MEMORY', 'USAGE', k, 'SAMPLES', '0')
    if b then
      keys[#keys + 1] = {k, b, redis.call('TYPE', k)['ok'], redis.call('PTTL', k)}
    end
  end
  rounds = rounds + 1
until cur == '0' or n >= want or rounds >= 100
return cjson.encode({cur, n, keys, redis.call('DBSIZE')})`

// redisInsightsView is GET /api/addons/{name}/insights for redis.
type redisInsightsView struct {
	Kind string            `json:"kind"` // redis or valkey
	Data redisInsightsData `json:"data"`
}

type redisInsightsData struct {
	Version     string           `json:"version"`
	UptimeS     int64            `json:"uptime_s"`
	Role        string           `json:"role,omitempty"`
	Memory      redisMemory      `json:"memory"`
	Stats       redisStats       `json:"stats"`
	Persistence redisPersistence `json:"persistence"`
	Keyspace    []redisKeyspace  `json:"keyspace"`
	Clients     []redisClient    `json:"clients"`
	// Slowlog: the newest entries first; null where redis-cli cannot
	// print JSON (before redis 7).
	Slowlog []redisSlow `json:"slowlog"`
}

type redisMemory struct {
	Used          int64   `json:"used"`
	Peak          int64   `json:"peak"`
	RSS           int64   `json:"rss"`
	Fragmentation float64 `json:"fragmentation"`
	MaxMemory     int64   `json:"maxmemory"` // 0: no limit
	Policy        string  `json:"policy"`
}

type redisStats struct {
	OpsPerSec int64 `json:"ops_per_sec"`
	Commands  int64 `json:"commands"`
	Hits      int64 `json:"hits"`
	Misses    int64 `json:"misses"`
	// HitRate: hits / (hits + misses), null before the first lookup.
	HitRate    *float64 `json:"hit_rate"`
	Evicted    int64    `json:"evicted"`
	Expired    int64    `json:"expired"`
	Connected  int64    `json:"connected_clients"`
	Blocked    int64    `json:"blocked_clients"`
	MaxClients int64    `json:"max_clients,omitempty"`
	Received   int64    `json:"connections_received"`
	Rejected   int64    `json:"connections_rejected"`
}

type redisPersistence struct {
	AOF              bool       `json:"aof"`
	AOFStatus        string     `json:"aof_status,omitempty"` // last write: ok or err
	AOFRewriting     bool       `json:"aof_rewriting"`
	RDBStatus        string     `json:"rdb_status,omitempty"` // last background save: ok or err
	RDBSaving        bool       `json:"rdb_saving"`
	LastSave         *time.Time `json:"last_save,omitempty"`
	ChangesSinceSave int64      `json:"changes_since_save"`
	Loading          bool       `json:"loading"`
}

type redisKeyspace struct {
	DB       int   `json:"db"`
	Keys     int64 `json:"keys"`
	Expires  int64 `json:"expires"`
	AvgTTLMS int64 `json:"avg_ttl_ms"`
}

type redisClient struct {
	ID       int64  `json:"id"`
	Addr     string `json:"addr"`
	Name     string `json:"name,omitempty"`
	User     string `json:"user,omitempty"`
	AgeS     int64  `json:"age_s"`
	IdleS    int64  `json:"idle_s"`
	DB       int    `json:"db"`
	Cmd      string `json:"cmd"`
	Flags    string `json:"flags"`
	MemBytes int64  `json:"mem_bytes,omitempty"`
}

type redisSlow struct {
	ID         int64     `json:"id"`
	Time       time.Time `json:"time"`
	DurationUS int64     `json:"duration_us"`
	Command    []string  `json:"command"`
	Client     string    `json:"client,omitempty"`
	Name       string    `json:"name,omitempty"`
}

// redisCLI runs a command (redis-cli, or sh -c with redis-cli calls) in
// the database's task. A non-zero exit is an error with redis's message.
// redis-cli becomes the kind's own client (valkey-cli for valkey), which
// also reads REDISCLI_AUTH.
func (s *Server) redisCLI(ctx context.Context, d *app.Database, al *api.Allocation, limit time.Duration, args ...string) (string, error) {
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := append([]string{"env", "REDISCLI_AUTH=" + pw}, redisCLIArgs(d.Kind, args)...)
	var out, errOut bytes.Buffer
	code, err := s.nomad.Allocations().Exec(ctx, al, d.Kind, false, cmd, strings.NewReader(""), &out, &errOut, nil, nil)
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(errOut.String() + "\n" + out.String())
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", code)
		}
		return "", fmt.Errorf("redis: %s", truncate(msg, 500))
	}
	return out.String(), nil
}

// redisCLIArgs names the kind's client in a redis-cli command or in the
// script of an sh -c one (other arguments, such as Lua scripts, stay).
func redisCLIArgs(kind string, args []string) []string {
	cli := app.RedisCLI(kind)
	out := slices.Clone(args)
	for i, a := range out {
		switch {
		case i == 0 && a == "redis-cli":
			out[i] = cli
		case i == 2 && out[0] == "sh" && out[1] == "-c":
			out[i] = strings.ReplaceAll(a, "redis-cli ", cli+" ")
		}
	}
	return out
}

// redisInsightsScript prints INFO, CLIENT LIST and the slow log as JSON
// (redis-cli 7 and newer; null before), separated by redisInsightsSep.
func redisInsightsScript() []string {
	cli := "redis-cli --no-auth-warning"
	return []string{"sh", "-c", fmt.Sprintf(`%[1]s INFO || exit 1
echo %[2]s
%[1]s CLIENT LIST
echo %[2]s
%[1]s --json SLOWLOG GET %[3]d 2>/dev/null || echo null`, cli, redisInsightsSep, redisSlowlogMax)}
}

func (s *Server) getRedisInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	out, err := s.redisCLI(r.Context(), d, al, 15*time.Second, redisInsightsScript()...)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	data, err := parseRedisInsights(out)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, redisInsightsView{Kind: d.Kind, Data: *data})
}

// parseRedisInsights reads the output of redisInsightsScript.
func parseRedisInsights(out string) (*redisInsightsData, error) {
	parts := strings.SplitN(strings.ReplaceAll(out, "\r", ""), redisInsightsSep+"\n", 3)
	info := parseRedisInfo(parts[0])
	if info["redis_version"] == "" {
		return nil, fmt.Errorf("unexpected answer from redis-cli: %.300s", strings.TrimSpace(parts[0]))
	}
	num := func(k string) int64 { n, _ := strconv.ParseInt(info[k], 10, 64); return n }
	v := &redisInsightsData{
		Version: cmp.Or(info["valkey_version"], info["redis_version"]), UptimeS: num("uptime_in_seconds"), Role: info["role"],
		Memory: redisMemory{Used: num("used_memory"), Peak: num("used_memory_peak"), RSS: num("used_memory_rss"),
			MaxMemory: num("maxmemory"), Policy: info["maxmemory_policy"]},
		Stats: redisStats{OpsPerSec: num("instantaneous_ops_per_sec"), Commands: num("total_commands_processed"),
			Hits: num("keyspace_hits"), Misses: num("keyspace_misses"), Evicted: num("evicted_keys"), Expired: num("expired_keys"),
			Connected: num("connected_clients"), Blocked: num("blocked_clients"), MaxClients: num("maxclients"),
			Received: num("total_connections_received"), Rejected: num("rejected_connections")},
		Persistence: redisPersistence{AOF: info["aof_enabled"] == "1", AOFStatus: info["aof_last_write_status"],
			AOFRewriting: info["aof_rewrite_in_progress"] == "1", RDBStatus: info["rdb_last_bgsave_status"],
			RDBSaving: info["rdb_bgsave_in_progress"] == "1", ChangesSinceSave: num("rdb_changes_since_last_save"), Loading: info["loading"] == "1"},
		Keyspace: parseRedisKeyspace(info),
		Clients:  []redisClient{},
	}
	v.Memory.Fragmentation, _ = strconv.ParseFloat(info["mem_fragmentation_ratio"], 64)
	if t := num("rdb_last_save_time"); t > 0 {
		ts := time.Unix(t, 0).UTC()
		v.Persistence.LastSave = &ts
	}
	if n := v.Stats.Hits + v.Stats.Misses; n > 0 {
		rate := float64(v.Stats.Hits) / float64(n)
		v.Stats.HitRate = &rate
	}
	if len(parts) > 1 {
		v.Clients = parseRedisClients(parts[1])
	}
	if len(parts) > 2 {
		v.Slowlog = parseRedisSlowlog(parts[2])
	}
	return v, nil
}

// parseRedisInfo reads INFO's key:value lines (sections and blanks skipped).
func parseRedisInfo(s string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			m[k] = v
		}
	}
	return m
}

// parseRedisKeyspace reads db<N>:keys=..,expires=..,avg_ttl=.. lines.
func parseRedisKeyspace(info map[string]string) []redisKeyspace {
	out := []redisKeyspace{}
	for k, v := range info {
		n, ok := strings.CutPrefix(k, "db")
		db, err := strconv.Atoi(n)
		if !ok || err != nil || !strings.Contains(v, "keys=") {
			continue
		}
		ks := redisKeyspace{DB: db}
		for _, f := range strings.Split(v, ",") {
			name, val, _ := strings.Cut(f, "=")
			x, _ := strconv.ParseInt(val, 10, 64)
			switch name {
			case "keys":
				ks.Keys = x
			case "expires":
				ks.Expires = x
			case "avg_ttl":
				ks.AvgTTLMS = x
			}
		}
		out = append(out, ks)
	}
	slices.SortFunc(out, func(a, b redisKeyspace) int { return a.DB - b.DB })
	return out
}

// parseRedisClients reads CLIENT LIST (one client per line, k=v fields),
// leaving out the redis-cli that asked.
func parseRedisClients(s string) []redisClient {
	out := []redisClient{}
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		f := map[string]string{}
		for _, kv := range strings.Fields(l) {
			if k, v, ok := strings.Cut(kv, "="); ok {
				f[k] = v
			}
		}
		id, err := strconv.ParseInt(f["id"], 10, 64)
		if err != nil {
			continue
		}
		if (f["cmd"] == "client|list" || f["cmd"] == "client") && f["idle"] == "0" {
			continue // this request's own connection
		}
		num := func(k string) int64 { n, _ := strconv.ParseInt(f[k], 10, 64); return n }
		out = append(out, redisClient{ID: id, Addr: f["addr"], Name: f["name"], User: f["user"], AgeS: num("age"), IdleS: num("idle"),
			DB: int(num("db")), Cmd: f["cmd"], Flags: f["flags"], MemBytes: num("tot-mem")})
	}
	return out
}

// parseRedisSlowlog reads SLOWLOG GET printed by redis-cli --json:
// [[id, unix time, microseconds, [args], client, name], ...]; null (an
// older redis-cli) is nil.
func parseRedisSlowlog(s string) []redisSlow {
	var raw [][]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &raw); err != nil || raw == nil {
		return nil
	}
	out := []redisSlow{}
	for _, e := range raw {
		if len(e) < 4 {
			continue
		}
		var sl redisSlow
		var ts int64
		json.Unmarshal(e[0], &sl.ID)
		json.Unmarshal(e[1], &ts)
		json.Unmarshal(e[2], &sl.DurationUS)
		json.Unmarshal(e[3], &sl.Command)
		if len(e) > 5 {
			json.Unmarshal(e[4], &sl.Client)
			json.Unmarshal(e[5], &sl.Name)
		}
		sl.Time = time.Unix(ts, 0).UTC()
		out = append(out, sl)
	}
	return out
}

// resetRedisInsights starts the statistics (hits, misses, evictions,
// commands) and the slow log over.
func (s *Server) resetRedisInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	if _, err := s.redisCLI(r.Context(), d, al, 10*time.Second, "sh", "-c",
		"redis-cli --no-auth-warning CONFIG RESETSTAT | grep -qx OK && redis-cli --no-auth-warning SLOWLOG RESET | grep -qx OK"); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(204)
}

// killRedisClient closes a client connection by its ID.
func (s *Server) killRedisClient(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation, id int) {
	if r.PathValue("action") != "kill" {
		httpErr(w, 404, errors.New("redis clients: kill"))
		return
	}
	out, err := s.redisCLI(r.Context(), d, al, 10*time.Second, "redis-cli", "--no-auth-warning", "CLIENT", "KILL", "ID", strconv.Itoa(id))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if strings.TrimSpace(out) != "1" {
		httpErr(w, 404, fmt.Errorf("no client %d", id))
		return
	}
	writeJSON(w, map[string]any{"pid": id, "action": "kill"})
}

// redisKey is one key of the biggest-keys scan.
type redisKey struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Bytes int64  `json:"bytes"`
	TTLMS int64  `json:"ttl_ms"` // -1: no expiry
}

// redisKeysView is GET /api/addons/{name}/insights/keys: the biggest keys
// among those the scan reached within its budget.
type redisKeysView struct {
	DB      int        `json:"db"`
	Keys    []redisKey `json:"keys"`
	Scanned int        `json:"scanned"`
	Total   int64      `json:"total"`   // keys in the database
	Sampled bool       `json:"sampled"` // the scan stopped before the end (time or key budget)
	MS      int64      `json:"ms"`
}

func (s *Server) redisBigKeys(w http.ResponseWriter, r *http.Request) {
	d, al := s.insightsDB(w, r)
	if d == nil {
		return
	}
	if !app.RedisLike(d.Kind) {
		httpErr(w, 422, errors.New("the keys scan is for redis and valkey databases"))
		return
	}
	db := 0
	if q := r.URL.Query().Get("db"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 0 || n > 255 {
			httpErr(w, 400, errors.New("db: a database number (0-255)"))
			return
		}
		db = n
	}
	start := time.Now()
	v := redisKeysView{DB: db, Keys: []redisKey{}}
	cursor := "0"
	for {
		out, err := s.redisCLI(r.Context(), d, al, 10*time.Second, "redis-cli", "--no-auth-warning", "-n", strconv.Itoa(db), "--raw",
			"EVAL", redisScanScript, "0", cursor, strconv.Itoa(redisScanBatch))
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		next, n, keys, total, err := parseRedisScan(out)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		v.Scanned += n
		v.Total = total
		v.Keys = topRedisKeys(append(v.Keys, keys...), redisScanTop)
		cursor = next
		if cursor == "0" {
			break
		}
		if v.Scanned >= redisScanMax || time.Since(start) >= redisScanBudget {
			v.Sampled = true
			break
		}
	}
	v.MS = time.Since(start).Milliseconds()
	writeJSON(w, v)
}

// parseRedisScan reads redisScanScript's answer.
func parseRedisScan(out string) (cursor string, scanned int, keys []redisKey, total int64, err error) {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &raw); err != nil || len(raw) < 4 {
		return "", 0, nil, 0, fmt.Errorf("unexpected answer from the keys scan: %.300s", strings.TrimSpace(out))
	}
	if json.Unmarshal(raw[0], &cursor) != nil || json.Unmarshal(raw[1], &scanned) != nil {
		return "", 0, nil, 0, fmt.Errorf("unexpected answer from the keys scan: %.300s", strings.TrimSpace(out))
	}
	json.Unmarshal(raw[3], &total)
	var list [][]json.RawMessage // cjson encodes an empty table as {}: no keys
	if json.Unmarshal(raw[2], &list) == nil {
		for _, e := range list {
			if len(e) < 4 {
				continue
			}
			var k redisKey
			json.Unmarshal(e[0], &k.Key)
			json.Unmarshal(e[1], &k.Bytes)
			json.Unmarshal(e[2], &k.Type)
			json.Unmarshal(e[3], &k.TTLMS)
			keys = append(keys, k)
		}
	}
	return cursor, scanned, keys, total, nil
}

// topRedisKeys keeps the n biggest keys, biggest first (SCAN may return
// a key twice: once).
func topRedisKeys(keys []redisKey, n int) []redisKey {
	seen := map[string]bool{}
	keys = slices.DeleteFunc(keys, func(k redisKey) bool { d := seen[k.Key]; seen[k.Key] = true; return d })
	slices.SortStableFunc(keys, func(a, b redisKey) int {
		if a.Bytes != b.Bytes {
			if a.Bytes > b.Bytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Key, b.Key)
	})
	if len(keys) > n {
		keys = keys[:n]
	}
	return keys
}
