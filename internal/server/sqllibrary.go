package server

import "github.com/pipozzz/flotila/internal/store"

// The built-in library of saved queries per kind: read-only diagnostics
// every database of the kind lists in the SQL console's sidebar. IDs
// "builtin-<slug>"; they cannot be changed or deleted.

func lib(slug, name, desc, sql string, params ...store.QueryParam) store.SavedQuery {
	return store.SavedQuery{ID: "builtin-" + slug, Name: name, Description: desc, SQL: sql, Params: params, Builtin: true}
}

var limitParam = store.QueryParam{Name: "limit", Type: "int", Default: "20", Help: "rows to show"}

var postgresLibrary = []store.SavedQuery{
	lib("largest-tables", "Largest tables", "Tables and materialized views by total size (table, TOAST and indexes) with the planner's row estimate.",
		`SELECT n.nspname AS schema, c.relname AS "table",
  pg_size_pretty(pg_total_relation_size(c.oid)) AS total,
  pg_size_pretty(pg_relation_size(c.oid)) AS table_size,
  pg_size_pretty(pg_indexes_size(c.oid)) AS indexes,
  c.reltuples::bigint AS rows_estimate
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'm', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
ORDER BY pg_total_relation_size(c.oid) DESC
LIMIT :limit`, limitParam),
	lib("blocking-locks", "Blocking locks", "Sessions waiting for a lock and the sessions holding it. Statement texts of other users show as <insufficient privilege> to the read-only role.",
		`SELECT blocked.pid AS blocked_pid, blocked.usename AS blocked_user, now() - blocked.query_start AS waiting,
  left(blocked.query, 200) AS blocked_query,
  blocking.pid AS blocking_pid, blocking.usename AS blocking_user, blocking.state AS blocking_state,
  left(blocking.query, 200) AS blocking_query
FROM pg_stat_activity blocked
JOIN LATERAL unnest(pg_blocking_pids(blocked.pid)) AS b(pid) ON true
JOIN pg_stat_activity blocking ON blocking.pid = b.pid
ORDER BY waiting DESC`),
	lib("slow-queries", "Slow queries", "Statements by total execution time from pg_stat_statements (postgres 13 and newer, with query insights on). Texts of statements other users ran show as <insufficient privilege> to the read-only role; the Insights tab shows them all.",
		`SELECT round(total_exec_time::numeric, 1) AS total_ms, calls,
  round(mean_exec_time::numeric, 2) AS mean_ms, rows, left(query, 300) AS query
FROM pg_stat_statements
ORDER BY total_exec_time DESC
LIMIT :limit`, limitParam),
	lib("long-running", "Long-running statements", "Sessions whose current statement has run longer than the given seconds.",
		`SELECT pid, usename AS "user", state, now() - query_start AS running, wait_event_type, wait_event, left(query, 300) AS query
FROM pg_stat_activity
WHERE state <> 'idle' AND pid <> pg_backend_pid() AND query_start < now() - make_interval(secs => :seconds)
ORDER BY query_start`, store.QueryParam{Name: "seconds", Type: "int", Default: "60", Help: "running at least this long"}),
	lib("replication-status", "Replication status", "Replicas streaming from the primary, their state and how far behind they replay.",
		`SELECT application_name, client_addr, state, sync_state,
  pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn)) AS replay_behind,
  replay_lag
FROM pg_stat_replication
ORDER BY application_name`),
	lib("index-usage", "Index usage", "Indexes by how often they were scanned, least used first, with their size: candidates to drop.",
		`SELECT schemaname AS schema, relname AS "table", indexrelname AS index, idx_scan AS scans,
  pg_size_pretty(pg_relation_size(indexrelid)) AS size
FROM pg_stat_user_indexes
ORDER BY idx_scan ASC, pg_relation_size(indexrelid) DESC
LIMIT :limit`, limitParam),
}

func mysqlLibrary(kind string) []store.SavedQuery {
	out := []store.SavedQuery{
		lib("largest-tables", "Largest tables", "Tables of this database by data and index size with the row estimate.",
			"SELECT TABLE_NAME AS `table`, ENGINE AS engine, TABLE_ROWS AS rows_estimate,\n"+
				"  ROUND(DATA_LENGTH / 1048576, 1) AS data_mb, ROUND(INDEX_LENGTH / 1048576, 1) AS index_mb,\n"+
				"  ROUND((DATA_LENGTH + INDEX_LENGTH) / 1048576, 1) AS total_mb\n"+
				"FROM information_schema.TABLES\nWHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'\n"+
				"ORDER BY DATA_LENGTH + INDEX_LENGTH DESC\nLIMIT :limit", limitParam),
		lib("index-usage", "Index usage", "Indexes of this database by how often they were read since the start, least used first (performance_schema).",
			"SELECT OBJECT_NAME AS `table`, INDEX_NAME AS `index`, COUNT_READ AS read_count, COUNT_WRITE AS write_count\n"+
				"FROM performance_schema.table_io_waits_summary_by_index_usage\n"+
				"WHERE OBJECT_SCHEMA = DATABASE() AND INDEX_NAME IS NOT NULL AND INDEX_NAME <> 'PRIMARY'\n"+
				"ORDER BY COUNT_READ ASC\nLIMIT :limit", limitParam),
	}
	if kind == "mysql" {
		out = append(out,
			lib("blocking-locks", "Blocking locks", "InnoDB lock waits: the waiting and the blocking transaction and thread, the table and index (performance_schema).",
				"SELECT w.REQUESTING_ENGINE_TRANSACTION_ID AS waiting_trx, w.REQUESTING_THREAD_ID AS waiting_thread,\n"+
					"  w.BLOCKING_ENGINE_TRANSACTION_ID AS blocking_trx, w.BLOCKING_THREAD_ID AS blocking_thread,\n"+
					"  l.OBJECT_SCHEMA AS `schema`, l.OBJECT_NAME AS `table`, l.INDEX_NAME AS `index`, l.LOCK_MODE AS waiting_mode\n"+
					"FROM performance_schema.data_lock_waits w\n"+
					"JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID = w.REQUESTING_ENGINE_LOCK_ID"),
			lib("replication-status", "Replication position", "The primary's server ID and executed GTID set: replicas that have applied the same set are caught up.",
				"SELECT @@hostname AS host, @@server_id AS server_id, @@read_only AS read_only, @@gtid_executed AS gtid_executed"))
	} else {
		out = append(out,
			lib("slow-queries", "Slow queries", "Statement digests by total time from performance_schema (needs it on: query insights).",
				"SELECT ROUND(SUM_TIMER_WAIT / 1e9, 1) AS total_ms, COUNT_STAR AS calls,\n"+
					"  ROUND(AVG_TIMER_WAIT / 1e9, 2) AS mean_ms, SUM_ROWS_EXAMINED AS rows_examined, LEFT(DIGEST_TEXT, 300) AS query\n"+
					"FROM performance_schema.events_statements_summary_by_digest\nWHERE SCHEMA_NAME = DATABASE()\n"+
					"ORDER BY SUM_TIMER_WAIT DESC\nLIMIT :limit", limitParam),
			lib("replication-status", "Replication position", "The primary's server ID and GTID positions: replicas at the same position are caught up.",
				"SELECT @@hostname AS host, @@server_id AS server_id, @@read_only AS read_only,\n  @@gtid_binlog_pos AS gtid_binlog_pos, @@gtid_current_pos AS gtid_current_pos"))
	}
	return out
}

var keyParam = store.QueryParam{Name: "key", Type: "string", Help: "the key"}

var redisLibrary = []store.SavedQuery{
	lib("memory", "Memory", "Used and peak memory, fragmentation, maxmemory and its policy.", "INFO memory"),
	lib("replication-status", "Replication status", "Role, connected replicas and their offsets.", "INFO replication"),
	lib("keyspace", "Key space", "Keys, keys with a TTL and the average TTL per database.", "INFO keyspace"),
	lib("clients", "Clients", "Connected and blocked clients.", "INFO clients"),
	lib("stats", "Stats", "Commands, hits and misses, evictions and expired keys since the start.", "INFO stats"),
	lib("key-memory", "Memory of a key", "Bytes a key and its value take.", "MEMORY USAGE :key", keyParam),
	lib("key-ttl", "TTL of a key", "Seconds until the key expires (-1: never, -2: no such key).", "TTL :key", keyParam),
}

// queryLibrary is the built-in queries of a database kind.
func queryLibrary(kind string) []store.SavedQuery {
	var src []store.SavedQuery
	switch kind {
	case "postgres":
		src = postgresLibrary
	case "mysql", "mariadb":
		src = mysqlLibrary(kind)
	case "redis", "valkey":
		src = redisLibrary
	}
	out := make([]store.SavedQuery, len(src))
	for i, q := range src {
		q.Kind = kind
		q.Params = append([]store.QueryParam(nil), q.Params...)
		out[i] = q
	}
	return out
}
