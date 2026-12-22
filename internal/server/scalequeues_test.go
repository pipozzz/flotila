package server

import (
	"strings"
	"testing"
	"time"
)

func TestParseQueueDepths(t *testing.T) {
	m, err := parseRedisQueueDepths("12\n0\n-1\n", []string{"queue:default", "gone", "a-hash"})
	if err != nil || len(m) != 2 || m["queue:default"] != 12 || m["gone"] != 0 {
		t.Fatalf("redis: %v %v", m, err)
	}
	if _, err := parseRedisQueueDepths("1\n", []string{"a", "b"}); err == nil {
		t.Fatal("redis: short answer taken")
	}
	out := rabbitQueueSep + "\n{\"messages\":42}\n" + rabbitQueueSep + "\nnull\n\n" + rabbitQueueSep + "\n{}\n"
	m, err = parseRabbitQueueDepths(out, []string{"orders", "missing", "fresh"})
	if err != nil || len(m) != 2 || m["orders"] != 42 || m["fresh"] != 0 {
		t.Fatalf("rabbitmq: %v %v", m, err)
	}
	if _, err := parseRabbitQueueDepths(rabbitQueueSep+"\n<html>", []string{"x"}); err == nil {
		t.Fatal("rabbitmq: garbage taken")
	}
	if !strings.Contains(rabbitQueueDepthScript(), "queues/$v/$q?columns=messages") || !strings.Contains(redisQueueDepthScript, "LLEN") {
		t.Fatal("scripts")
	}
}

func TestQueueDepthGauge(t *testing.T) {
	now := time.Now()
	setQueueDepth(7, now, "shop--prod--api", "jobs", "cache", "queue:default")
	setQueueDepth(3, now.Add(-2*time.Minute), "shop--prod--old", "jobs", "cache", "q")
	pruneQueueDepths(now)
	var b strings.Builder
	cp.reg.WriteText(&b)
	got := b.String()
	if !strings.Contains(got, `flotila_autoscale_queue_depth{flotila_app="shop--prod--api",flotila_service="jobs",database="cache",queue="queue:default"} 7`) {
		t.Fatalf("depth missing:\n%s", got)
	}
	if strings.Contains(got, "shop--prod--old") {
		t.Fatal("stale depth kept")
	}
	pruneQueueDepths(now.Add(queueDepthTTL + time.Second))
	b.Reset()
	cp.reg.WriteText(&b)
	if strings.Contains(b.String(), "flotila_autoscale_queue_depth{") {
		t.Fatal("expired depth kept")
	}
}
