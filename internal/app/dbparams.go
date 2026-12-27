package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Database configuration parameters (Database.Params): engine settings
// from an allow list per kind, rendered onto the server's command line
// after the options the platform sets itself (PGArgs, MyArgs, MongoArgs,
// RedisArgs). The platform's own options (shared_preload_libraries,
// performance_schema, maxmemory, replication, ports) are not on the
// lists: ManagedParams says which setting covers each one. Changing a
// parameter restarts the database, like any change of its command line.

// DBParams maps a parameter's name to its value. JSON numbers and
// booleans are read as strings (flotila.yaml and Terraform send them).
type DBParams map[string]string

// UnmarshalJSON accepts string, number and boolean values.
func (p *DBParams) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw == nil {
		*p = nil
		return nil
	}
	out := DBParams{}
	for k, v := range raw {
		v = bytes.TrimSpace(v)
		switch {
		case len(v) > 0 && v[0] == '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return err
			}
			out[k] = s
		case string(v) == "null":
			out[k] = ""
		case string(v) == "true" || string(v) == "false":
			out[k] = string(v)
		default:
			var n json.Number
			if err := json.Unmarshal(v, &n); err != nil {
				return fmt.Errorf("params.%s: a string, number or boolean", k)
			}
			out[k] = n.String()
		}
	}
	*p = out
	return nil
}

// ParamDef is one parameter of an allow list.
type ParamDef struct {
	Name string `json:"name"`
	// Type: int, float, bytes (a size: postgres kB/MB/GB/TB, mysql
	// K/M/G, redis's notation), duration (postgres: ms/s/min/h/d), bool,
	// enum, or chars (redis keyspace event classes).
	Type string `json:"type"`
	// Unit: what a bare number means (bytes and durations), e.g. "8kB",
	// "kB", "MB", "B", "ms", "s".
	Unit string `json:"unit,omitempty"`
	// Min and Max bound the value in Unit (ints, floats, sizes, durations).
	Min    float64  `json:"min"`
	Max    float64  `json:"max"`
	Values []string `json:"values,omitempty"` // enum
	Help   string   `json:"help"`
	// Memory: the value is a cache inside the container, so it must stay
	// below the database's memory_mb.
	Memory bool `json:"memory,omitempty"`
	// SetParameter (mongodb): --setParameter name=value instead of
	// --name=value.
	SetParameter bool `json:"set_parameter,omitempty"`
	// MinMajor (postgres): the parameter exists from this major on.
	MinMajor int `json:"min_major,omitempty"`
}

// MaxDBParams caps a database's parameters.
const MaxDBParams = 50

const maxInt32 = 2147483647

// pgParams: postgres's allow list (-c name=value).
var pgParams = []ParamDef{
	{Name: "max_connections", Type: "int", Min: 20, Max: 10000, Help: "Concurrent connections (default 100). Each takes memory; replicas need at least the primary's value."},
	{Name: "shared_buffers", Type: "bytes", Unit: "8kB", Min: 16, Max: maxInt32, Memory: true, Help: "Postgres's buffer cache (default 128MB); about a quarter of memory_mb is usual."},
	{Name: "effective_cache_size", Type: "bytes", Unit: "8kB", Min: 1, Max: maxInt32, Help: "The planner's estimate of the cache available to a query (default 4GB); about three quarters of memory_mb."},
	{Name: "work_mem", Type: "bytes", Unit: "kB", Min: 64, Max: maxInt32, Help: "Memory per sort or hash before it spills to disk (default 4MB), per operation and connection."},
	{Name: "maintenance_work_mem", Type: "bytes", Unit: "kB", Min: 1024, Max: maxInt32, Help: "Memory for VACUUM, CREATE INDEX and similar (default 64MB)."},
	{Name: "temp_buffers", Type: "bytes", Unit: "8kB", Min: 100, Max: 1073741823, Help: "Memory per session for temporary tables (default 8MB)."},
	{Name: "wal_buffers", Type: "bytes", Unit: "8kB", Min: -1, Max: 262143, Help: "WAL not yet written to disk (default -1: 1/32 of shared_buffers)."},
	{Name: "max_wal_size", Type: "bytes", Unit: "MB", Min: 2, Max: maxInt32, Help: "WAL between automatic checkpoints (default 1GB)."},
	{Name: "min_wal_size", Type: "bytes", Unit: "MB", Min: 2, Max: maxInt32, Help: "WAL kept for reuse (default 80MB)."},
	{Name: "checkpoint_timeout", Type: "duration", Unit: "s", Min: 30, Max: 86400, Help: "Time between automatic checkpoints (default 5min)."},
	{Name: "checkpoint_completion_target", Type: "float", Min: 0, Max: 1, Help: "Fraction of the interval a checkpoint spreads its writes over (default 0.9)."},
	{Name: "statement_timeout", Type: "duration", Unit: "ms", Min: 0, Max: maxInt32, Help: "Cancels statements running longer (default 0: none)."},
	{Name: "lock_timeout", Type: "duration", Unit: "ms", Min: 0, Max: maxInt32, Help: "Cancels statements waiting longer for a lock (default 0: none)."},
	{Name: "idle_in_transaction_session_timeout", Type: "duration", Unit: "ms", Min: 0, Max: maxInt32, Help: "Ends sessions idle inside a transaction for longer (default 0: none)."},
	{Name: "idle_session_timeout", Type: "duration", Unit: "ms", Min: 0, Max: maxInt32, MinMajor: 14, Help: "Ends sessions idle outside a transaction for longer (default 0: none; Postgres 14+)."},
	{Name: "deadlock_timeout", Type: "duration", Unit: "ms", Min: 1, Max: maxInt32, Help: "Wait on a lock before checking for a deadlock (default 1s)."},
	{Name: "log_min_duration_statement", Type: "duration", Unit: "ms", Min: -1, Max: maxInt32, Help: "Logs statements running at least this long (default -1: off)."},
	{Name: "log_statement", Type: "enum", Values: []string{"none", "ddl", "mod", "all"}, Help: "Which statements are logged (default none)."},
	{Name: "log_connections", Type: "bool", Help: "Logs each connection (default off)."},
	{Name: "log_disconnections", Type: "bool", Help: "Logs each session's end with its duration (default off)."},
	{Name: "log_lock_waits", Type: "bool", Help: "Logs lock waits longer than deadlock_timeout (default off)."},
	{Name: "random_page_cost", Type: "float", Min: 0, Max: 1000, Help: "The planner's cost of a random page read (default 4; 1.1 suits SSDs)."},
	{Name: "seq_page_cost", Type: "float", Min: 0, Max: 1000, Help: "The planner's cost of a sequential page read (default 1)."},
	{Name: "effective_io_concurrency", Type: "int", Min: 0, Max: 1000, Help: "Concurrent disk reads Postgres expects to be served (default 1; 200 suits SSDs)."},
	{Name: "default_statistics_target", Type: "int", Min: 1, Max: 10000, Help: "Detail of ANALYZE's statistics (default 100)."},
	{Name: "max_worker_processes", Type: "int", Min: 0, Max: 1024, Help: "Background processes (default 8); replicas need at least the primary's value."},
	{Name: "max_parallel_workers", Type: "int", Min: 0, Max: 1024, Help: "Workers for parallel queries in all (default 8)."},
	{Name: "max_parallel_workers_per_gather", Type: "int", Min: 0, Max: 1024, Help: "Workers one parallel query may use (default 2)."},
	{Name: "max_parallel_maintenance_workers", Type: "int", Min: 0, Max: 1024, Help: "Workers one CREATE INDEX or VACUUM may use (default 2)."},
	{Name: "max_locks_per_transaction", Type: "int", Min: 10, Max: 100000, Help: "Locks per transaction in the shared lock table (default 64); replicas need at least the primary's value."},
	{Name: "max_prepared_transactions", Type: "int", Min: 0, Max: 10000, Help: "Two-phase transactions at once (default 0: none)."},
	{Name: "autovacuum", Type: "bool", Help: "The autovacuum launcher (default on). Off lets tables bloat and risks XID wraparound."},
	{Name: "autovacuum_max_workers", Type: "int", Min: 1, Max: 100, Help: "Concurrent autovacuum workers (default 3)."},
	{Name: "autovacuum_naptime", Type: "duration", Unit: "s", Min: 1, Max: 2147483, Help: "Time between autovacuum runs on a database (default 1min)."},
	{Name: "autovacuum_vacuum_scale_factor", Type: "float", Min: 0, Max: 100, Help: "Fraction of a table's rows changed before it is vacuumed (default 0.2)."},
	{Name: "autovacuum_analyze_scale_factor", Type: "float", Min: 0, Max: 100, Help: "Fraction of a table's rows changed before it is analyzed (default 0.1)."},
	{Name: "autovacuum_vacuum_cost_limit", Type: "int", Min: -1, Max: 10000, Help: "Autovacuum's I/O budget per round (default -1: vacuum_cost_limit, 200)."},
	{Name: "jit", Type: "bool", Help: "JIT compilation of expensive queries (default on)."},
	{Name: "synchronous_commit", Type: "enum", Values: []string{"on", "off", "local", "remote_write", "remote_apply"}, Help: "Whether a commit waits for its WAL to be flushed (default on; off risks the last commits on a crash, not consistency)."},
	{Name: "tcp_keepalives_idle", Type: "duration", Unit: "s", Min: 0, Max: maxInt32, Help: "Idle time before TCP keepalives on client connections (default 0: the system's)."},
}

// myParams: MySQL's and MariaDB's shared allow list (--name=value).
var myParams = []ParamDef{
	{Name: "max_connections", Type: "int", Min: 10, Max: 100000, Help: "Concurrent client connections (default 151)."},
	{Name: "innodb_buffer_pool_size", Type: "bytes", Unit: "B", Min: 5 << 20, Max: 1 << 50, Memory: true, Help: "InnoDB's cache of data and indexes (default 128M); up to about 70 % of memory_mb."},
	{Name: "innodb_log_buffer_size", Type: "bytes", Unit: "B", Min: 256 << 10, Max: 4294967295, Help: "Redo log written before a commit flushes it (default 16M)."},
	{Name: "innodb_flush_log_at_trx_commit", Type: "enum", Values: []string{"1", "2", "0"}, Help: "1 (default): flush the redo log at each commit; 2 and 0 risk the last second of commits on a crash."},
	{Name: "innodb_io_capacity", Type: "int", Min: 100, Max: 4294967295, Help: "I/O operations per second for background work (default 200)."},
	{Name: "innodb_lock_wait_timeout", Type: "int", Unit: "s", Min: 1, Max: 1073741824, Help: "Seconds a transaction waits for a row lock (default 50)."},
	{Name: "lock_wait_timeout", Type: "int", Unit: "s", Min: 1, Max: 31536000, Help: "Seconds a statement waits for a metadata lock (default a year)."},
	{Name: "wait_timeout", Type: "int", Unit: "s", Min: 1, Max: 31536000, Help: "Seconds before an idle connection is closed (default 28800)."},
	{Name: "interactive_timeout", Type: "int", Unit: "s", Min: 1, Max: 31536000, Help: "wait_timeout for interactive clients (default 28800)."},
	{Name: "max_allowed_packet", Type: "bytes", Unit: "B", Min: 1 << 10, Max: 1 << 30, Help: "The largest packet or row (default 64M; MariaDB 16M)."},
	{Name: "tmp_table_size", Type: "bytes", Unit: "B", Min: 1 << 10, Max: 1 << 50, Help: "In-memory temporary tables before they go to disk (default 16M)."},
	{Name: "max_heap_table_size", Type: "bytes", Unit: "B", Min: 16 << 10, Max: 1 << 50, Help: "Largest MEMORY table (default 16M); also caps tmp_table_size."},
	{Name: "sort_buffer_size", Type: "bytes", Unit: "B", Min: 32 << 10, Max: 1 << 40, Help: "Memory per sort, per session (default 256K)."},
	{Name: "join_buffer_size", Type: "bytes", Unit: "B", Min: 128, Max: 1 << 40, Help: "Memory per join without an index, per session (default 256K)."},
	{Name: "table_open_cache", Type: "int", Min: 1, Max: 524288, Help: "Open tables for all threads (default 4000; MariaDB 2000)."},
	{Name: "thread_cache_size", Type: "int", Min: 0, Max: 16384, Help: "Threads kept for reuse (default sized from max_connections)."},
	{Name: "long_query_time", Type: "float", Unit: "s", Min: 0, Max: 31536000, Help: "Statements slower than this go to the slow query log (default 10)."},
	{Name: "slow_query_log", Type: "bool", Help: "The slow query log, in the server's output (default OFF)."},
	{Name: "transaction_isolation", Type: "enum", Values: []string{"REPEATABLE-READ", "READ-COMMITTED", "READ-UNCOMMITTED", "SERIALIZABLE"}, Help: "The default isolation level (default REPEATABLE-READ)."},
	{Name: "sync_binlog", Type: "int", Min: 0, Max: 4294967295, Help: "Commits between binary log flushes (default 1; 0: the system's)."},
	{Name: "group_concat_max_len", Type: "int", Min: 4, Max: 4294967295, Help: "GROUP_CONCAT's longest result (default 1024)."},
}

// mysqlParams and mariadbParams add each server's own to myParams.
var mysqlParams = append(slices.Clone(myParams),
	ParamDef{Name: "max_execution_time", Type: "int", Unit: "ms", Min: 0, Max: 4294967295, Help: "Cancels SELECT statements running longer (default 0: none)."})

var mariadbParams = append(slices.Clone(myParams),
	ParamDef{Name: "max_statement_time", Type: "float", Unit: "s", Min: 0, Max: 31536000, Help: "Cancels statements running longer (default 0: none)."},
	ParamDef{Name: "innodb_log_file_size", Type: "bytes", Unit: "B", Min: 1 << 20, Max: 1 << 39, Help: "The redo log's size (default 96M); larger writes faster, recovers slower."})

// mongoParams: mongod's options and server parameters.
var mongoParams = []ParamDef{
	{Name: "wiredTigerCacheSizeGB", Type: "float", Unit: "GB", Min: 0.25, Max: 10000, Memory: true, Help: "WiredTiger's cache (default the larger of 256 MB and half of (memory - 1 GB))."},
	{Name: "maxConns", Type: "int", Min: 10, Max: 1000000, Help: "Concurrent connections (default 1000000, bounded by the system's limits)."},
	{Name: "cursorTimeoutMillis", Type: "int", Unit: "ms", Min: 1, Max: math.MaxInt32, SetParameter: true, Help: "Idle cursors are closed after this (default 600000)."},
	{Name: "transactionLifetimeLimitSeconds", Type: "int", Unit: "s", Min: 1, Max: math.MaxInt32, SetParameter: true, Help: "Transactions running longer are aborted (default 60)."},
	{Name: "maxTransactionLockRequestTimeoutMillis", Type: "int", Unit: "ms", Min: -1, Max: math.MaxInt32, SetParameter: true, Help: "A transaction's wait for a lock before it aborts (default 5)."},
	{Name: "notablescan", Type: "bool", SetParameter: true, Help: "Refuses queries that need a collection scan (default false)."},
	{Name: "ttlMonitorSleepSecs", Type: "int", Unit: "s", Min: 1, Max: math.MaxInt32, SetParameter: true, Help: "Interval of the TTL index deletions (default 60)."},
	{Name: "maxIndexBuildMemoryUsageMegabytes", Type: "int", Unit: "MB", Min: 50, Max: 1 << 20, SetParameter: true, Help: "Memory for index builds (default 200)."},
	{Name: "logLevel", Type: "int", Min: 0, Max: 5, SetParameter: true, Help: "Log verbosity (default 0)."},
	{Name: "diagnosticDataCollectionEnabled", Type: "bool", SetParameter: true, Help: "Full-time diagnostic data capture in the data directory (default true)."},
}

// redisParams: redis-server's and valkey-server's (--name value).
var redisParams = []ParamDef{
	{Name: "maxclients", Type: "int", Min: 1, Max: 1000000, Help: "Concurrent clients (default 10000)."},
	{Name: "timeout", Type: "int", Unit: "s", Min: 0, Max: maxInt32, Help: "Closes clients idle this long (default 0: never)."},
	{Name: "tcp-keepalive", Type: "int", Unit: "s", Min: 0, Max: maxInt32, Help: "TCP keepalive interval for clients (default 300)."},
	{Name: "maxmemory-samples", Type: "int", Min: 1, Max: 64, Help: "Keys sampled per eviction (default 5)."},
	{Name: "appendfsync", Type: "enum", Values: []string{"everysec", "always", "no"}, Help: "When the append-only file is flushed (default everysec)."},
	{Name: "lazyfree-lazy-eviction", Type: "bool", Help: "Frees evicted keys in the background."},
	{Name: "lazyfree-lazy-expire", Type: "bool", Help: "Frees expired keys in the background."},
	{Name: "lazyfree-lazy-server-del", Type: "bool", Help: "Frees keys deleted by the server (RENAME, SET over a key) in the background."},
	{Name: "lazyfree-lazy-user-del", Type: "bool", Help: "Makes DEL behave like UNLINK."},
	{Name: "slowlog-log-slower-than", Type: "int", Unit: "us", Min: -1, Max: math.MaxInt64 / 2, Help: "Commands slower than this (microseconds) go to the slow log (default 10000; -1: off)."},
	{Name: "slowlog-max-len", Type: "int", Min: 0, Max: 1000000, Help: "Entries in the slow log (default 128)."},
	{Name: "latency-monitor-threshold", Type: "int", Unit: "ms", Min: 0, Max: maxInt32, Help: "Latency monitor threshold (default 0: off)."},
	{Name: "hz", Type: "int", Min: 1, Max: 500, Help: "Background tasks per second (default 10)."},
	{Name: "notify-keyspace-events", Type: "chars", Help: "Keyspace notifications: event classes as letters (KEg$lshzxetmdnA), e.g. Ex for expired keys (default: none)."},
}

// ParamDefs are the allow lists per kind.
var ParamDefs = map[string][]ParamDef{
	"postgres": pgParams,
	"mysql":    mysqlParams,
	"mariadb":  mariadbParams,
	"mongodb":  mongoParams,
	"redis":    redisParams,
	"valkey":   redisParams,
}

// ManagedParams are, per kind, parameters the platform sets itself (or
// that would break it), with the setting to use instead.
var ManagedParams = map[string]map[string]string{
	"postgres": {
		"shared_preload_libraries":    "set by flotila from insights and the extension",
		"pg_stat_statements.track":    "set by flotila with insights",
		"pg_stat_statements.max":      "set by flotila with insights",
		"track_io_timing":             "set by flotila with insights",
		"timescaledb.telemetry_level": "set by flotila with the timescaledb extension",
		"wal_level":                   "managed by flotila (replicas, point-in-time recovery)",
		"max_wal_senders":             "managed by flotila (replicas, point-in-time recovery)",
		"max_replication_slots":       "managed by flotila (replicas)",
		"hot_standby":                 "managed by flotila (replicas)",
		"primary_conninfo":            "managed by flotila (replicas)",
		"primary_slot_name":           "managed by flotila (replicas)",
		"archive_mode":                "managed by flotila (point-in-time recovery)",
		"archive_command":             "managed by flotila (point-in-time recovery)",
		"restore_command":             "managed by flotila (point-in-time recovery)",
		"port":                        "managed by flotila (the job's port)",
		"listen_addresses":            "managed by flotila (the job's port)",
		"data_directory":              "managed by flotila (the volume)",
		"hba_file":                    "managed by flotila (the image's authentication)",
		"unix_socket_directories":     "managed by flotila (exec uses the socket)",
	},
	"mysql":   myManaged,
	"mariadb": myManaged,
	"mongodb": {
		"profile":           "use profile.slowms",
		"slowms":            "use profile.slowms",
		"slowOpThresholdMs": "use profile.slowms",
		"auth":              "managed by flotila (the image's authentication)",
		"bind_ip":           "managed by flotila (the job's port)",
		"bind_ip_all":       "managed by flotila (the job's port)",
		"port":              "managed by flotila (the job's port)",
		"dbpath":            "managed by flotila (the volume)",
		"replSet":           "managed by flotila",
	},
	"redis":  redisManaged,
	"valkey": redisManaged,
}

var myManaged = map[string]string{
	"performance_schema":         "use insights",
	"server_id":                  "managed by flotila (replicas)",
	"log_bin":                    "managed by flotila (replicas)",
	"gtid_mode":                  "managed by flotila (replicas)",
	"enforce_gtid_consistency":   "managed by flotila (replicas)",
	"log_replica_updates":        "managed by flotila (replicas)",
	"log_slave_updates":          "managed by flotila (replicas)",
	"binlog_format":              "managed by flotila (replicas)",
	"binlog_expire_logs_seconds": "managed by flotila (replicas)",
	"expire_logs_days":           "managed by flotila (replicas)",
	"relay_log":                  "managed by flotila (replicas)",
	"skip_replica_start":         "managed by flotila (replicas)",
	"skip_slave_start":           "managed by flotila (replicas)",
	"read_only":                  "managed by flotila (replicas)",
	"port":                       "managed by flotila (the job's port)",
	"bind_address":               "managed by flotila (the job's port)",
	"datadir":                    "managed by flotila (the volume)",
	"socket":                     "managed by flotila (exec uses the socket)",
}

var redisManaged = map[string]string{
	"maxmemory":        "use redis.maxmemory",
	"maxmemory-policy": "use redis.maxmemory_policy",
	"requirepass":      "managed by flotila (the database's password)",
	"appendonly":       "managed by flotila (the append-only file holds the data)",
	"dir":              "managed by flotila (the volume)",
	"port":             "managed by flotila (the job's port)",
	"bind":             "managed by flotila (the job's port)",
	"protected-mode":   "managed by flotila",
}

// paramFold makes names comparable: case and - versus _ do not matter
// (mysqld and redis accept both spellings; postgres and mongod names are
// matched without case).
func paramFold(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
}

// ParamDef finds a parameter of the database's kind by any spelling.
func (d *Database) ParamDef(name string) (ParamDef, bool) {
	f := paramFold(name)
	for _, p := range ParamDefs[d.Kind] {
		if paramFold(p.Name) == f {
			return p, true
		}
	}
	return ParamDef{}, false
}

// managedParam: the setting that covers a managed parameter ("" if none).
func managedParam(kind, name string) (string, string) {
	f := paramFold(name)
	for n, why := range ManagedParams[kind] {
		if paramFold(n) == f {
			return n, why
		}
	}
	return "", ""
}

// normalizeParams: names in their canonical spelling, values trimmed and
// in the engine's own form (units, booleans, enums); an empty value is no
// parameter. Values that do not parse are kept for Validate to report.
func (d *Database) normalizeParams() {
	if len(d.Params) == 0 {
		d.Params = nil
		return
	}
	out := DBParams{}
	for k, v := range d.Params {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		name := strings.TrimSpace(k)
		if p, ok := d.ParamDef(k); ok {
			name = p.Name
			if c, err := p.canon(d.Kind, v); err == nil {
				v = c
			}
		}
		out[name] = v
	}
	d.Params = out
	if len(out) == 0 {
		d.Params = nil
	}
}

var (
	paramNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
	intRe       = regexp.MustCompile(`^-?[0-9]{1,19}$`)
	floatRe     = regexp.MustCompile(`^-?[0-9]{1,15}(\.[0-9]{1,6})?$`)
	pgSizeRe    = regexp.MustCompile(`^(?i)(-?[0-9]{1,15})(kb|mb|gb|tb)?$`)
	pgTimeRe    = regexp.MustCompile(`^(?i)(-?[0-9]{1,15})(ms|s|min|h|d)?$`)
	mySizeRe    = regexp.MustCompile(`^(?i)([0-9]{1,15})([kmg])?$`)
	redisChars  = regexp.MustCompile(`^[KEg$lshzxetmdnA]{1,20}$`)
)

var pgSizeUnits = map[string]float64{"": 0, "kb": 1 << 10, "mb": 1 << 20, "gb": 1 << 30, "tb": 1 << 40}
var pgSizeCanon = map[string]string{"kb": "kB", "mb": "MB", "gb": "GB", "tb": "TB"}
var pgTimeUnits = map[string]float64{"ms": 1, "s": 1000, "min": 60000, "h": 3600000, "d": 86400000}

// unitBytes: bytes of a size parameter's Unit.
func unitBytes(u string) float64 {
	return map[string]float64{"B": 1, "kB": 1 << 10, "8kB": 8 << 10, "MB": 1 << 20, "GB": 1 << 30}[u]
}

// canon is v in the engine's form, or why v is not a valid value.
func (p ParamDef) canon(kind, v string) (string, error) {
	switch p.Type {
	case "bool":
		var on bool
		switch strings.ToLower(v) {
		case "on", "true", "yes", "1":
			on = true
		case "off", "false", "no", "0":
		default:
			return "", errors.New("on or off")
		}
		vals := map[string][2]string{"postgres": {"on", "off"}, "mysql": {"ON", "OFF"}, "mariadb": {"ON", "OFF"}, "mongodb": {"true", "false"}, "redis": {"yes", "no"}, "valkey": {"yes", "no"}}[kind]
		if on {
			return vals[0], nil
		}
		return vals[1], nil
	case "enum":
		for _, e := range p.Values {
			if strings.EqualFold(e, v) {
				return e, nil
			}
		}
		return "", fmt.Errorf("one of %s", strings.Join(p.Values, ", "))
	case "chars":
		if !redisChars.MatchString(v) {
			return "", errors.New("event class letters (KEg$lshzxetmdnA), e.g. Ex")
		}
		return v, nil
	case "int", "float":
		re := intRe
		if p.Type == "float" {
			re = floatRe
		}
		if !re.MatchString(v) {
			return "", fmt.Errorf("a number (%s)", p.rangeText())
		}
		return v, nil
	case "bytes":
		switch kind {
		case "postgres":
			m := pgSizeRe.FindStringSubmatch(v)
			if m == nil {
				return "", fmt.Errorf("a number with kB, MB, GB or TB, e.g. 256MB (%s)", p.rangeText())
			}
			return m[1] + pgSizeCanon[strings.ToLower(m[2])], nil
		case "redis", "valkey":
			if _, err := RedisBytes(v); err != nil {
				return "", err
			}
			return strings.ToLower(v), nil
		default:
			m := mySizeRe.FindStringSubmatch(v)
			if m == nil {
				return "", fmt.Errorf("bytes, or a number with K, M or G, e.g. 512M (%s)", p.rangeText())
			}
			return m[1] + strings.ToUpper(m[2]), nil
		}
	case "duration":
		m := pgTimeRe.FindStringSubmatch(v)
		if m == nil {
			return "", fmt.Errorf("a number with ms, s, min, h or d, e.g. 30s (%s)", p.rangeText())
		}
		return m[1] + strings.ToLower(m[2]), nil
	}
	return "", errors.New("unknown type")
}

// amount is a canonical value in the parameter's Unit (numbers, sizes and
// durations).
func (p ParamDef) amount(kind, v string) float64 {
	switch p.Type {
	case "bytes":
		var b float64
		switch kind {
		case "postgres":
			m := pgSizeRe.FindStringSubmatch(v)
			n, _ := strconv.ParseFloat(m[1], 64)
			if m[2] == "" {
				return n
			}
			b = n * pgSizeUnits[strings.ToLower(m[2])]
		case "redis", "valkey":
			n, _ := RedisBytes(v)
			b = float64(n)
		default:
			m := mySizeRe.FindStringSubmatch(v)
			n, _ := strconv.ParseFloat(m[1], 64)
			b = n * map[string]float64{"": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30}[strings.ToLower(m[2])]
		}
		return b / unitBytes(p.Unit)
	case "duration":
		m := pgTimeRe.FindStringSubmatch(v)
		n, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "" {
			return n
		}
		ms := n * pgTimeUnits[strings.ToLower(m[2])]
		if p.Unit == "s" {
			return ms / 1000
		}
		return ms
	}
	n, _ := strconv.ParseFloat(v, 64)
	return n
}

// rangeText says the bounds in the parameter's unit.
func (p ParamDef) rangeText() string {
	u := p.Unit
	if u != "" {
		u = " " + u
	}
	f := func(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }
	return f(p.Min) + " to " + f(p.Max) + u
}

// memoryBytes: the bytes a Memory parameter's value takes.
func (p ParamDef) memoryBytes(kind, v string) float64 {
	if p.Type == "float" && p.Unit == "GB" {
		n, _ := strconv.ParseFloat(v, 64)
		return n * (1 << 30)
	}
	return p.amount(kind, v) * unitBytes(p.Unit)
}

func (d *Database) validateParams() []error {
	if len(d.Params) == 0 {
		return nil
	}
	defs, ok := ParamDefs[d.Kind]
	if !ok || len(defs) == 0 {
		return []error{fmt.Errorf("params: not available for %s (postgres, mysql, mariadb, mongodb, redis and valkey)", d.Kind)}
	}
	if len(d.Params) > MaxDBParams {
		return []error{fmt.Errorf("params: at most %d", MaxDBParams)}
	}
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(d.Params)) {
		v := d.Params[k]
		if !paramNameRe.MatchString(k) {
			errs = append(errs, fmt.Errorf("params: invalid name %q", truncName(k)))
			continue
		}
		if n, why := managedParam(d.Kind, k); n != "" {
			errs = append(errs, fmt.Errorf("params.%s: %s", k, why))
			continue
		}
		p, ok := d.ParamDef(k)
		if !ok {
			errs = append(errs, fmt.Errorf("params.%s: not on the allow list for %s (GET /api/addons/{id}/params lists it)", k, d.Kind))
			continue
		}
		c, err := p.canon(d.Kind, v)
		if err != nil {
			errs = append(errs, fmt.Errorf("params.%s: %s", k, err))
			continue
		}
		if p.MinMajor > 0 {
			if m := PostgresMajor(d.Version); m > 0 && m < p.MinMajor {
				errs = append(errs, fmt.Errorf("params.%s: needs Postgres %d or newer (version %q)", k, p.MinMajor, d.Version))
				continue
			}
		}
		if p.Type == "int" || p.Type == "float" || p.Type == "bytes" || p.Type == "duration" {
			if n := p.amount(d.Kind, c); n < p.Min || n > p.Max {
				errs = append(errs, fmt.Errorf("params.%s: %s is out of range (%s)", k, v, p.rangeText()))
				continue
			}
		}
		if p.Memory && d.MemoryMB > 0 && p.memoryBytes(d.Kind, c) >= float64(d.MemoryMB)*(1<<20) {
			errs = append(errs, fmt.Errorf("params.%s: %s is not below the database's memory_mb (%d); the server would be killed", k, v, d.MemoryMB))
		}
	}
	return errs
}

func truncName(s string) string {
	if len(s) > 64 {
		return s[:64] + "…"
	}
	return s
}

// PGMaxConnections: the max_connections parameter (100, postgres's
// default, when unset).
func (d *Database) PGMaxConnections() int {
	if v, ok := d.Params["max_connections"]; ok && d.Kind == "postgres" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return 100
}

type paramValue struct {
	Def   ParamDef
	Value string
}

// sortedParams: the database's parameters in name order with their
// definitions (valid ones only: Validate refused the others).
func (d *Database) sortedParams() []paramValue {
	var out []paramValue
	for _, k := range slices.Sorted(maps.Keys(d.Params)) {
		p, ok := d.ParamDef(k)
		if !ok {
			continue
		}
		if n, _ := managedParam(d.Kind, k); n != "" {
			continue
		}
		c, err := p.canon(d.Kind, d.Params[k])
		if err != nil {
			continue
		}
		out = append(out, paramValue{p, c})
	}
	return out
}

// pgParamArgs: -c name=value per parameter.
func (d *Database) pgParamArgs() []string {
	var out []string
	for _, p := range d.sortedParams() {
		out = append(out, "-c", p.Def.Name+"="+p.Value)
	}
	return out
}

// myParamArgs: --name=value per parameter.
func (d *Database) myParamArgs() []string {
	var out []string
	for _, p := range d.sortedParams() {
		out = append(out, "--"+strings.ReplaceAll(p.Def.Name, "_", "-")+"="+p.Value)
	}
	return out
}

// mongoParamArgs: --name=value for options, --setParameter name=value for
// server parameters.
func (d *Database) mongoParamArgs() []string {
	var out []string
	for _, p := range d.sortedParams() {
		if p.Def.SetParameter {
			out = append(out, "--setParameter", p.Def.Name+"="+p.Value)
		} else {
			out = append(out, "--"+p.Def.Name+"="+p.Value)
		}
	}
	return out
}

// redisParamArgs: --name 'value' per parameter (inside sh -c; values are
// validated and never hold a quote).
func (d *Database) redisParamArgs() []string {
	var out []string
	for _, p := range d.sortedParams() {
		out = append(out, "--"+p.Def.Name+" '"+p.Value+"'")
	}
	return out
}
