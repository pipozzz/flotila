package main

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

type config struct {
	Role        string
	Port        string // the web page, or the worker's /metrics
	DatabaseURL string
	RedisURL    string
	Version     string // APP_VERSION, else the build's version
	Image       string // the image flotila deployed (job meta)
	Build       string // flotila's build ID for git builds (job meta)
	Instance    string // short allocation ID, else the host name
	Node        string
	Color       string // a CSS colour; empty: a hue from the version
	Queue       string // the Redis list of jobs
	WorkTime    time.Duration
	KeepFor     time.Duration // cleanup removes older messages
	Started     time.Time
}

func loadConfig(role string) config {
	c := config{
		Role:        role,
		Port:        env("PORT", "8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		RedisURL:    os.Getenv("REDIS_URL"),
		Version:     env("APP_VERSION", version),
		Image:       firstEnv("NOMAD_META_flotila_image", "NOMAD_META_flotila.image"),
		Build:       firstEnv("NOMAD_META_flotila_build", "NOMAD_META_flotila.build"),
		Node:        os.Getenv("NOMAD_NODE_NAME"),
		Color:       os.Getenv("COLOR"),
		Queue:       env("QUEUE", "hello:jobs"),
		WorkTime:    envDuration("WORK_TIME", 300*time.Millisecond),
		KeepFor:     envDuration("KEEP_FOR", 7*24*time.Hour),
		Started:     time.Now(),
	}
	if role == "worker" {
		c.Port = env("METRICS_PORT", "9090")
	}
	c.Instance = os.Getenv("NOMAD_ALLOC_ID")
	if len(c.Instance) > 8 {
		c.Instance = c.Instance[:8]
	}
	if c.Instance == "" {
		c.Instance, _ = os.Hostname()
	}
	return c
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func envDuration(k string, def time.Duration) time.Duration {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 { // milliseconds
		return time.Duration(n) * time.Millisecond
	}
	slog.Warn("ignoring a bad duration", "key", k, "value", v)
	return def
}
