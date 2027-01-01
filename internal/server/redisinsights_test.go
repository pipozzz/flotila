package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func TestParseRedisInsights(t *testing.T) {
	out := strings.Join([]string{
		"# Server\r\nredis_version:7.4.1\r\nuptime_in_seconds:3600\r\n\r\n# Clients\r\nconnected_clients:3\r\nblocked_clients:1\r\nmaxclients:10000\r\n",
		"# Memory\r\nused_memory:1048576\r\nused_memory_rss:4194304\r\nused_memory_peak:2097152\r\nmaxmemory:209715200\r\nmaxmemory_policy:allkeys-lru\r\nmem_fragmentation_ratio:4.00\r\n",
		"# Persistence\r\nloading:0\r\nrdb_changes_since_last_save:12\r\nrdb_bgsave_in_progress:0\r\nrdb_last_save_time:1766200000\r\nrdb_last_bgsave_status:ok\r\naof_enabled:1\r\naof_rewrite_in_progress:0\r\naof_last_write_status:ok\r\n",
		"# Stats\r\ntotal_connections_received:40\r\ntotal_commands_processed:900\r\ninstantaneous_ops_per_sec:15\r\nrejected_connections:0\r\nexpired_keys:5\r\nevicted_keys:2\r\nkeyspace_hits:75\r\nkeyspace_misses:25\r\n",
		"# Replication\r\nrole:master\r\n\r\n# Keyspace\r\ndb3:keys=2,expires=0,avg_ttl=0\r\ndb0:keys=120,expires=10,avg_ttl=5000,subexpiry=0\r\n",
		redisInsightsSep + "\n",
		"id=5 addr=10.0.0.4:40112 laddr=10.0.0.9:6379 fd=9 name=worker age=300 idle=2 flags=N db=0 sub=0 psub=0 ssub=0 multi=-1 qbuf=0 tot-mem=22400 cmd=get user=default\n",
		"id=9 addr=127.0.0.1:50188 laddr=127.0.0.1:6379 fd=10 name= age=0 idle=0 flags=N db=0 cmd=client|list user=default\n",
		"id=7 addr=10.0.0.5:40000 fd=11 name= age=10 idle=10 flags=b db=3 cmd=blpop user=default\n",
		redisInsightsSep + "\n",
		`[[12,1766200100,25000,["KEYS","*"],"10.0.0.4:40112","worker"],[11,1766200000,12000,["HGETALL","big"]]]` + "\n",
	}, "")
	v, err := parseRedisInsights(out)
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != "7.4.1" || v.UptimeS != 3600 || v.Role != "master" || v.Memory.Used != 1<<20 || v.Memory.MaxMemory != 200<<20 ||
		v.Memory.Policy != "allkeys-lru" || v.Memory.Fragmentation != 4 || v.Memory.Peak != 2<<20 || v.Memory.RSS != 4<<20 {
		t.Fatalf("memory %+v", v)
	}
	if v.Stats.HitRate == nil || *v.Stats.HitRate != 0.75 || v.Stats.Evicted != 2 || v.Stats.OpsPerSec != 15 || v.Stats.Connected != 3 || v.Stats.MaxClients != 10000 {
		t.Fatalf("stats %+v", v.Stats)
	}
	if p := v.Persistence; !p.AOF || p.AOFStatus != "ok" || p.RDBStatus != "ok" || p.ChangesSinceSave != 12 || p.LastSave == nil || p.LastSave.Unix() != 1766200000 {
		t.Fatalf("persistence %+v", p)
	}
	if len(v.Keyspace) != 2 || v.Keyspace[0] != (redisKeyspace{DB: 0, Keys: 120, Expires: 10, AvgTTLMS: 5000}) || v.Keyspace[1].DB != 3 {
		t.Fatalf("keyspace %+v", v.Keyspace)
	}
	if len(v.Clients) != 2 || v.Clients[0].ID != 5 || v.Clients[0].Name != "worker" || v.Clients[0].MemBytes != 22400 || v.Clients[1].Cmd != "blpop" || v.Clients[1].DB != 3 {
		t.Fatalf("clients %+v", v.Clients)
	}
	if len(v.Slowlog) != 2 || v.Slowlog[0].ID != 12 || v.Slowlog[0].DurationUS != 25000 || strings.Join(v.Slowlog[0].Command, " ") != "KEYS *" ||
		v.Slowlog[0].Name != "worker" || v.Slowlog[1].Client != "" || v.Slowlog[1].Time.Unix() != 1766200000 {
		t.Fatalf("slowlog %+v", v.Slowlog)
	}

	// No lookups yet, no clients, a redis-cli without --json.
	v, err = parseRedisInsights("redis_version:6.2.14\n" + redisInsightsSep + "\n\n" + redisInsightsSep + "\nnull\n")
	if err != nil || v.Stats.HitRate != nil || len(v.Clients) != 0 || v.Clients == nil || v.Slowlog != nil || len(v.Keyspace) != 0 {
		t.Fatalf("empty: %+v %v", v, err)
	}
	if _, err := parseRedisInsights("NOAUTH Authentication required.\n"); err == nil || !strings.Contains(err.Error(), "NOAUTH") {
		t.Fatalf("error answer: %v", err)
	}
}

func TestParseRedisScan(t *testing.T) {
	cur, n, keys, total, err := parseRedisScan(`["1792",500,[["user:1",72,"string",-1],["queue",90112,"list",60000]],12000]` + "\n")
	if err != nil || cur != "1792" || n != 500 || total != 12000 || len(keys) != 2 || keys[1] != (redisKey{Key: "queue", Type: "list", Bytes: 90112, TTLMS: 60000}) {
		t.Fatalf("%q %d %+v %d %v", cur, n, keys, total, err)
	}
	// cjson encodes an empty table as an object.
	if cur, n, keys, _, err := parseRedisScan(`["0",0,{},0]`); err != nil || cur != "0" || n != 0 || len(keys) != 0 {
		t.Fatalf("empty: %q %d %v %v", cur, n, keys, err)
	}
	if _, _, _, _, err := parseRedisScan("ERR Error running script"); err == nil {
		t.Fatal("error answer accepted")
	}
}

func TestTopRedisKeys(t *testing.T) {
	keys := []redisKey{{Key: "a", Bytes: 10}, {Key: "b", Bytes: 30}, {Key: "c", Bytes: 20}, {Key: "b", Bytes: 30}, {Key: "d", Bytes: 20}}
	got := topRedisKeys(keys, 3)
	if len(got) != 3 || got[0].Key != "b" || got[1].Key != "c" || got[2].Key != "d" {
		t.Fatalf("%+v", got)
	}
}

// Valkey answers INFO with redis_version (the protocol it speaks) and its
// own valkey_version; its client is valkey-cli.
func TestValkeyInsights(t *testing.T) {
	v, err := parseRedisInsights("redis_version:7.2.4\r\nvalkey_version:9.2.2\r\nserver_name:valkey\r\n" + redisInsightsSep + "\n\n" + redisInsightsSep + "\nnull\n")
	if err != nil || v.Version != "9.2.2" {
		t.Fatalf("valkey version: %+v %v", v, err)
	}
	args := redisCLIArgs("valkey", []string{"redis-cli", "--no-auth-warning", "-n", "0", "--raw", "EVAL", "redis.call('PING') -- redis-cli", "0", "redis-cli"})
	if args[0] != "valkey-cli" || args[6] != "redis.call('PING') -- redis-cli" || args[8] != "redis-cli" {
		t.Fatalf("command: %q", args)
	}
	sh := redisCLIArgs("valkey", redisInsightsScript())
	if strings.Contains(sh[2], "redis-cli") || !strings.Contains(sh[2], "valkey-cli --no-auth-warning --json SLOWLOG") {
		t.Fatalf("script: %s", sh[2])
	}
	if got := redisCLIArgs("redis", redisInsightsScript()); got[2] != redisInsightsScript()[2] {
		t.Fatal("redis changed")
	}
}

func TestRunningRedisLimit(t *testing.T) {
	d := &app.Database{ID: "p--prod--c", Project: "p", Environment: "prod", Name: "c", Kind: "valkey", MemoryMB: 256}
	d.Defaults()
	job := render.DBJob(d)
	if l := runningRedisLimit(job); l != "153mb" {
		t.Errorf("automatic: %q", l)
	}
	job.TaskGroups[0].Tasks[0].Config["args"] = []any{`exec docker-entrypoint.sh valkey-server --appendonly yes`}
	if l := runningRedisLimit(job); l != "" {
		t.Errorf("old job: %q", l)
	}
}
