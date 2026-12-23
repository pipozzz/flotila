// Command hello is flotila's demo app: a guestbook that shows what the
// platform does. One binary, four roles:
//
//	hello web      the page and the API (default)
//	hello worker   takes jobs from the Redis queue and answers messages
//	hello migrate  creates or updates the tables (the release command)
//	hello cleanup  removes old messages (the cron job)
//
// Settings come from the environment, the way flotila gives them:
// DATABASE_URL and REDIS_URL from the linked databases, PORT, APP_VERSION,
// the OTEL_* variables while tracing runs, NOMAD_* from Nomad.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

// Set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	role := "web"
	if len(os.Args) > 1 {
		role = os.Args[1]
	}
	cfg := loadConfig(role)
	setupLogging(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tracer := newTracer(cfg)
	defer tracer.Shutdown(context.Background())

	var err error
	switch role {
	case "web":
		err = runWeb(ctx, cfg, tracer)
	case "worker":
		err = runWorker(ctx, cfg, tracer)
	case "migrate":
		err = runMigrate(ctx, cfg)
	case "cleanup":
		err = runCleanup(ctx, cfg)
	case "version":
		fmt.Println(cfg.Version)
	default:
		err = fmt.Errorf("unknown command %q (web, worker, migrate, cleanup, version)", role)
	}
	if err != nil {
		slog.Error("exit", "role", role, "err", err)
		os.Exit(1)
	}
}
