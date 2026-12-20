package app

import (
	"strings"
	"testing"
)

func TestRedisBytes(t *testing.T) {
	for in, want := range map[string]int64{"1000": 1000, "100b": 100, "2k": 2000, "2kb": 2048, "200mb": 200 << 20, "1M": 1000000, "1gb": 1 << 30, " 3G ": 3000000000} {
		if n, err := RedisBytes(in); err != nil || n != want {
			t.Errorf("%q: %d %v, want %d", in, n, err, want)
		}
	}
	for _, in := range []string{"", "mb", "-1mb", "1.5gb", "1tb", "1 mb", "10mib"} {
		if _, err := RedisBytes(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestRedisSettingsValidate(t *testing.T) {
	db := func(kind string, r *RedisSettings) *Database {
		d := &Database{ID: "p--prod--c", Project: "p", Environment: "prod", Name: "c", Kind: kind, MemoryMB: 256, Redis: r}
		d.Defaults()
		return d
	}
	if d := db("redis", &RedisSettings{MaxMemory: " 200MB ", MaxMemoryPolicy: "AllKeys-LRU"}); d.Validate() != nil || d.Redis.MaxMemory != "200mb" || d.Redis.MaxMemoryPolicy != "allkeys-lru" ||
		d.RedisArgs() != "--maxmemory 200mb --maxmemory-policy allkeys-lru" {
		t.Fatalf("valid settings: %v %+v %q", d.Validate(), d.Redis, d.RedisArgs())
	}
	if d := db("redis", &RedisSettings{}); d.Redis != nil || d.RedisArgs() != "" {
		t.Fatalf("empty settings kept: %+v", d.Redis)
	}
	if d := db("redis", &RedisSettings{MaxMemoryPolicy: "volatile-ttl"}); d.Validate() != nil || d.RedisArgs() != "--maxmemory-policy volatile-ttl" {
		t.Fatalf("policy alone: %v %q", d.Validate(), d.RedisArgs())
	}
	for _, c := range []struct {
		kind string
		r    RedisSettings
		want string
	}{
		{"postgres", RedisSettings{MaxMemory: "100mb"}, "only for redis"},
		{"redis", RedisSettings{MaxMemory: "lots"}, "redis.maxmemory"},
		{"redis", RedisSettings{MaxMemory: "1000"}, "at least 1mb"},
		{"redis", RedisSettings{MaxMemory: "300mb"}, "more than the database's memory_mb"},
		{"redis", RedisSettings{MaxMemoryPolicy: "lru"}, "maxmemory_policy"},
		{"redis", RedisSettings{MaxMemory: "1gb; rm -rf /"}, "redis.maxmemory"},
	} {
		err := db(c.kind, &c.r).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %+v: %v, want %q", c.kind, c.r, err, c.want)
		}
	}
}
