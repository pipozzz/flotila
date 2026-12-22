package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Queue depths for autoscaling (a service's autoscale.metric.queue,
// app/scalemetric.go). The replica holding the lease reads each queue
// every tick through exec in the database's primary task, the way the
// insights do (redis-cli in redis/valkey, the management API on
// 127.0.0.1 in rabbitmq), and sets the gauge
// flotila_autoscale_queue_depth{flotila_app, flotila_service, database,
// queue} on its /metrics. The autoscaler's Prometheus scrapes every
// replica (job flotila) and the scaling check takes the max over them.
// A replica drops a value it has not refreshed for queueDepthTTL, so a
// replica that lost the lease stops exporting a stale depth.

const queueDepthTTL = 90 * time.Second

// queueDepths holds this replica's exported depths and when each was read.
var queueDepths = struct {
	sync.Mutex
	gauge interface {
		Set(float64, ...string)
		Delete(...string)
	}
	seen map[string]queueSeen
}{gauge: cp.reg.Gauge(render.QueueDepthMetric,
	"Messages waiting in a queue a service autoscales on (redis/valkey key length, rabbitmq queue messages), read by the replica holding the lease.",
	app.MetricLabelApp, app.MetricLabelService, "database", "queue"), seen: map[string]queueSeen{}}

type queueSeen struct {
	labels []string
	at     time.Time
}

func setQueueDepth(v float64, at time.Time, labels ...string) {
	queueDepths.Lock()
	defer queueDepths.Unlock()
	queueDepths.gauge.Set(v, labels...)
	queueDepths.seen[strings.Join(labels, "\xff")] = queueSeen{labels: labels, at: at}
}

// pruneQueueDepths drops the values older than queueDepthTTL.
func pruneQueueDepths(now time.Time) {
	queueDepths.Lock()
	defer queueDepths.Unlock()
	for k, s := range queueDepths.seen {
		if now.Sub(s.at) > queueDepthTTL {
			queueDepths.gauge.Delete(s.labels...)
			delete(queueDepths.seen, k)
		}
	}
}

// AutoscaleQueues reads the queue depths every tick.
func (s *Server) AutoscaleQueues(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("autoscale-queues", func() { s.autoscaleQueuesOnce(ctx, time.Now().UTC()) })
		}
	}
}

// scaleQueue is a service that scales on a queue.
type scaleQueue struct {
	app, service, database, queue string
}

func (s *Server) autoscaleQueuesOnce(ctx context.Context, now time.Time) {
	pruneQueueDepths(now)
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeScaleQueuesLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.List()
	if err != nil {
		slog.Warn("autoscale queues: apps", "err", err)
		return
	}
	byDB := map[string][]scaleQueue{}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || a.IsPaused() {
			continue
		}
		for _, sv := range a.Services {
			if sv.Autoscale == nil || sv.Autoscale.Metric == nil || sv.Autoscale.Metric.Queue == nil {
				continue
			}
			q := sv.Autoscale.Metric.Queue
			if l := a.QueueLink(q); l != nil {
				byDB[l.DB] = append(byDB[l.DB], scaleQueue{app: a.ID, service: sv.Name, database: q.Database, queue: q.Name})
			}
		}
	}
	for dbID, qs := range byDB {
		var keys []string
		for _, q := range qs {
			if !slices.Contains(keys, q.queue) {
				keys = append(keys, q.queue)
			}
		}
		depths, err := s.queueDepthsOf(ctx, dbID, keys)
		if err != nil {
			// A stopped database or a missing queue: no value, so the
			// check has no data and the autoscaler leaves the count.
			slog.Debug("autoscale queues: read", "db", dbID, "err", err)
			continue
		}
		for _, q := range qs {
			if v, ok := depths[q.queue]; ok {
				setQueueDepth(float64(v), now, q.app, q.service, q.database, q.queue)
			}
		}
	}
}

// queueDepthsOf reads the depths of keys in the database dbID; a queue
// that does not exist (rabbitmq) is left out, a redis key that does not
// exist is 0 (an empty list is removed).
func (s *Server) queueDepthsOf(ctx context.Context, dbID string, keys []string) (map[string]int64, error) {
	d, err := s.store.GetDB(dbID)
	if err != nil {
		return nil, err
	}
	if !app.QueueKind(d.Kind) {
		return nil, fmt.Errorf("%s is %s", d.ID, d.Kind)
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		return nil, err
	}
	if app.RedisLike(d.Kind) {
		args := append([]string{"redis-cli", "--no-auth-warning", "--raw", "EVAL", redisQueueDepthScript, strconv.Itoa(len(keys))}, keys...)
		out, err := s.redisCLI(ctx, d, al, 10*time.Second, args...)
		if err != nil {
			return nil, err
		}
		return parseRedisQueueDepths(out, keys)
	}
	args := []string{"sh", "-c", rabbitQueueDepthScript(), "sh", url.PathEscape(d.Name)}
	for _, k := range keys {
		args = append(args, url.PathEscape(k))
	}
	out, err := s.execOutFor(ctx, al, d.Kind, args, 15*time.Second)
	if err != nil {
		return nil, err
	}
	return parseRabbitQueueDepths(out, keys)
}

// redisQueueDepthScript returns each key's size by its type: a list's
// length (sidekiq, bull, celery, rq), a sorted set's, set's or stream's
// size; 0 for a missing key, -1 for another type.
const redisQueueDepthScript = `local out = {}
for i, k in ipairs(KEYS) do
  local t = redis.call('TYPE', k)['ok']
  local n = -1
  if t == 'none' then n = 0
  elseif t == 'list' then n = redis.call('LLEN', k)
  elseif t == 'zset' then n = redis.call('ZCARD', k)
  elseif t == 'set' then n = redis.call('SCARD', k)
  elseif t == 'stream' then n = redis.call('XLEN', k) end
  out[i] = n
end
return out`

func parseRedisQueueDepths(out string, keys []string) (map[string]int64, error) {
	lines := strings.Fields(out)
	if len(lines) != len(keys) {
		return nil, fmt.Errorf("redis: %d values for %d keys", len(lines), len(keys))
	}
	m := map[string]int64{}
	for i, l := range lines {
		n, err := strconv.ParseInt(l, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("redis: %q", truncate(l, 100))
		}
		if n >= 0 {
			m[keys[i]] = n
		}
	}
	return m, nil
}

const rabbitQueueSep = "@@flotila-queue@@"

// rabbitQueueDepthScript prints each queue ($2…, path-escaped) of the
// vhost $1 as {"messages": N} after a separator, or null when it is
// missing.
func rabbitQueueDepthScript() string {
	return `U=http://127.0.0.1:` + strconv.Itoa(app.RabbitMQManagementPort) + `/api
A="Authorization: Basic $(printf '%s' "$RABBITMQ_DEFAULT_USER:$RABBITMQ_DEFAULT_PASS" | base64 | tr -d '\n')"
get() { if command -v wget >/dev/null 2>&1; then wget -qO- --header "$A" "$U/$1"; else curl -fsS -H "$A" "$U/$1"; fi; }
v=$1; shift
for q in "$@"; do echo ` + rabbitQueueSep + `; get "queues/$v/$q?columns=messages" 2>/dev/null || echo null; echo; done`
}

func parseRabbitQueueDepths(out string, keys []string) (map[string]int64, error) {
	parts := strings.Split(out, rabbitQueueSep)
	if len(parts) != len(keys)+1 {
		return nil, fmt.Errorf("rabbitmq: %d answers for %d queues", len(parts)-1, len(keys))
	}
	m := map[string]int64{}
	for i, p := range parts[1:] {
		var q *struct {
			Messages int64 `json:"messages"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(p)), &q); err != nil {
			return nil, errors.New("rabbitmq: " + truncate(strings.TrimSpace(p), 100))
		}
		if q != nil {
			m[keys[i]] = q.Messages
		}
	}
	return m, nil
}
