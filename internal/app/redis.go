package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// RedisLike: the kinds that speak the Redis protocol and share redis's
// code paths (render, backups, insights, key browser, console, rotation).
// Valkey is the Redis fork; only its image and binaries differ.
func RedisLike(kind string) bool { return kind == "redis" || kind == "valkey" }

// RedisCLI is the command-line client of a RedisLike kind (valkey's image
// also links redis-cli, but its own name does not depend on that).
func RedisCLI(kind string) string {
	if kind == "valkey" {
		return "valkey-cli"
	}
	return "redis-cli"
}

// RedisServer is the server binary of a RedisLike kind (valkey's
// entrypoint only drops root for "valkey-server").
func RedisServer(kind string) string {
	if kind == "valkey" {
		return "valkey-server"
	}
	return "redis-server"
}

// RedisSettings are the redis server's memory limit and what it does when
// the limit is reached, rendered onto redis-server's command line
// (changing them restarts redis; the data stays in the append-only file).
type RedisSettings struct {
	// MaxMemory: redis's own limit, in redis's notation (bytes, or a
	// number with k/kb/m/mb/g/gb; k = 1000, kb = 1024). Empty:
	// a part of memory_mb (RedisLimit).
	MaxMemory string `json:"maxmemory,omitempty"`
	// MaxMemoryPolicy: one of RedisPolicies (redis's default: noeviction).
	MaxMemoryPolicy string `json:"maxmemory_policy,omitempty"`
}

// The part of the container's memory that is the data limit of a redis
// without its own: a full one then refuses writes (or evicts, by its
// policy) instead of being killed. The rest is for redis itself and the
// copy-on-write of a background save: an evicting one goes on changing its
// memory meanwhile, so it needs more. Measured with valkey-benchmark on
// 256 MB: at 75 % both were killed, at 60 % only the evicting one.
const (
	RedisAutoPercent      = 60
	RedisAutoPercentEvict = 50
)

// RedisLimit is the maxmemory the server starts with; "" when the memory is
// not known.
func (d *Database) RedisLimit() string {
	switch {
	case d.Redis != nil && d.Redis.MaxMemory != "":
		return d.Redis.MaxMemory
	case d.MemoryMB <= 0:
		return ""
	}
	p := RedisAutoPercent
	if d.Redis != nil && d.Redis.MaxMemoryPolicy != "" && d.Redis.MaxMemoryPolicy != "noeviction" {
		p = RedisAutoPercentEvict
	}
	return fmt.Sprintf("%dmb", max(1, d.MemoryMB*p/100))
}

// RedisPolicies are the maxmemory-policy values redis accepts.
var RedisPolicies = []string{"noeviction", "allkeys-lru", "allkeys-lfu", "allkeys-random",
	"volatile-lru", "volatile-lfu", "volatile-random", "volatile-ttl"}

var redisMemRe = regexp.MustCompile(`^([0-9]{1,15})(b|k|kb|m|mb|g|gb)?$`)

// RedisBytes reads redis's memory notation ("256mb", "1gb", "1000000").
func RedisBytes(s string) (int64, error) {
	m := redisMemRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, fmt.Errorf("%q: bytes or a number with k, kb, m, mb, g or gb (e.g. 200mb)", s)
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	mult := map[string]int64{"": 1, "b": 1, "k": 1000, "kb": 1024, "m": 1000 * 1000, "mb": 1 << 20, "g": 1000 * 1000 * 1000, "gb": 1 << 30}[m[2]]
	return n * mult, nil
}

// normalizeRedis lowercases the settings; empty ones are no settings.
func (d *Database) normalizeRedis() {
	r := d.Redis
	if r == nil {
		return
	}
	r.MaxMemory = strings.ToLower(strings.TrimSpace(r.MaxMemory))
	r.MaxMemoryPolicy = strings.ToLower(strings.TrimSpace(r.MaxMemoryPolicy))
	if *r == (RedisSettings{}) {
		d.Redis = nil
	}
}

func (d *Database) validateRedis() []error {
	r := d.Redis
	if r == nil {
		return nil
	}
	if !RedisLike(d.Kind) {
		return []error{errors.New("redis: only for redis and valkey databases")}
	}
	var errs []error
	if r.MaxMemory != "" {
		n, err := RedisBytes(r.MaxMemory)
		switch {
		case err != nil:
			errs = append(errs, errors.New("redis.maxmemory: "+err.Error()))
		case n < 1<<20:
			errs = append(errs, errors.New("redis.maxmemory: at least 1mb"))
		case d.MemoryMB > 0 && n > int64(d.MemoryMB)<<20:
			errs = append(errs, fmt.Errorf("redis.maxmemory: %s is more than the database's memory_mb (%d); redis would be killed before it evicts", r.MaxMemory, d.MemoryMB))
		}
	}
	if r.MaxMemoryPolicy != "" && !slices.Contains(RedisPolicies, r.MaxMemoryPolicy) {
		errs = append(errs, fmt.Errorf("redis.maxmemory_policy %q: one of %s", r.MaxMemoryPolicy, strings.Join(RedisPolicies, ", ")))
	}
	return errs
}

// RedisArgs are the redis-server options of the settings and the params
// (shell-safe: validated values only).
func (d *Database) RedisArgs() string {
	r := d.Redis
	if !RedisLike(d.Kind) {
		return ""
	}
	if r == nil {
		r = &RedisSettings{}
	}
	var out []string
	if l := d.RedisLimit(); l != "" {
		out = append(out, "--maxmemory "+l)
	}
	if r.MaxMemoryPolicy != "" {
		out = append(out, "--maxmemory-policy "+r.MaxMemoryPolicy)
	}
	out = append(out, d.redisParamArgs()...)
	return strings.Join(out, " ")
}
