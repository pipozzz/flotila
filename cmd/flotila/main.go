// Command flotila runs the stateless control plane. Run several replicas;
// all state lives in Nomad.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/server"
)

func main() {
	if ran, err := runStorage(os.Args); ran {
		if err != nil {
			slog.Error("shared storage", "err", err)
			os.Exit(1)
		}
		return
	}
	if isCLI(os.Args) {
		os.Exit(runCLI(os.Args))
	}
	server.CountLogs() // warnings and errors in the control plane's metrics
	addr := flag.String("listen", envOr("FLOTILA_LISTEN", ":8080"), "listen address")
	flag.Parse()

	token := os.Getenv("FLOTILA_TOKEN")
	dev, warning, err := server.CheckStartup(token, os.Getenv("FLOTILA_DEV"))
	if err != nil {
		slog.Error("refusing to start", "err", err)
		os.Exit(1)
	}
	if warning != "" {
		slog.Warn(warning)
	}
	if v := os.Getenv("FLOTILA_HETZNER_ENDPOINT"); v != "" { // tests: a fake Hetzner API
		autoscale.HetznerEndpoint = v
	}
	if v := os.Getenv("FLOTILA_TEST_DIGITALOCEAN_ENDPOINT"); v != "" { // tests only: a fake DigitalOcean API
		slog.Warn("DigitalOcean API overridden for tests: cloud account tokens go to it", "endpoint", v)
		autoscale.DigitalOceanEndpoint = v
	}
	if v := os.Getenv("FLOTILA_CLOUDFLARE_ENDPOINT"); v != "" { // tests: a fake Cloudflare API
		edgedns.CloudflareEndpoint = v
	}
	if v := os.Getenv("FLOTILA_GITHUB_API"); v != "" { // GitHub Enterprise (https://host/api/v3) or tests
		github.API = v
	}
	if v := os.Getenv("FLOTILA_GITHUB_URL"); v != "" { // GitHub Enterprise web (https://host)
		github.Web = v
	}
	if v := os.Getenv("FLOTILA_PROMETHEUS"); v != "" { // a Prometheus of your own (host:port)
		server.PrometheusAddr = v
	}
	// Sigstore's TUF repository for keyless signatures: a mirror's URL, or
	// "off" for the trust root built into this release.
	server.SigstoreTUF = os.Getenv("FLOTILA_SIGSTORE_TUF")
	server.TrustedProxies = os.Getenv("FLOTILA_TRUSTED_PROXIES") // token IP allowlists (clientaddr.go)
	if v := os.Getenv("FLOTILA_CROWDSEC_IMAGE"); v != "" {
		server.CrowdSecImage = v
	}
	if v := os.Getenv("FLOTILA_LOGS"); v != "" { // a VictoriaLogs of your own (host:port)
		server.LogsAddr = v
	}
	if v := os.Getenv("FLOTILA_TRACES"); v != "" { // a VictoriaTraces of your own (host:port)
		server.TracesAddr = v
	}
	if v := os.Getenv("FLOTILA_PROFILES"); v != "" { // a Pyroscope of your own (host:port)
		server.ProfilesAddr = v
	}
	// NOMAD_ADDR / NOMAD_TOKEN / TLS settings come from the standard env vars.
	// The control plane's own traces (FLOTILA_OTEL_ENDPOINT: an OTLP/HTTP
	// endpoint instead of the node's collector, "off" for none).
	server.OTelEndpoint = os.Getenv("FLOTILA_OTEL_ENDPOINT")
	server.OTelHost = os.Getenv("FLOTILA_OTEL_HOST")
	ncfg := api.DefaultConfig()
	if err := server.NomadClient(ncfg); err != nil { // spans of the Nomad API calls
		slog.Error("nomad client", "err", err)
		os.Exit(1)
	}
	nc, err := api.NewClient(ncfg)
	if err != nil {
		slog.Error("nomad client", "err", err)
		os.Exit(1)
	}
	build := render.BuildOpts{
		Registry:    os.Getenv("FLOTILA_REGISTRY"),
		Insecure:    os.Getenv("FLOTILA_REGISTRY_INSECURE") == "true",
		HostNetwork: os.Getenv("FLOTILA_BUILD_HOST_NETWORK") == "true",
	}
	if build.Registry == "" {
		slog.Info("FLOTILA_REGISTRY not set: git builds use the managed registry when it is set up")
	}
	srv := server.New(nc, token, build)
	srv.SetDev(dev)
	// The daily update check (GitHub releases): off in dev mode and with
	// FLOTILA_UPDATE_CHECK_URL=off; another URL serves a mirror.
	if u := os.Getenv("FLOTILA_UPDATE_CHECK_URL"); u == "off" || (dev && u == "") {
		srv.SetUpdateCheckURL("")
	} else if u != "" {
		srv.SetUpdateCheckURL(u)
	} else {
		srv.SetUpdateCheckURL(server.UpdateCheckURL)
	}
	// The bearer token of GET /metrics; empty: one generated and stored.
	srv.SetMetricsToken(os.Getenv("FLOTILA_METRICS_TOKEN"))
	// Uploaded sources (flotila deploy -dir): builds download them from this
	// replica, at its address in the cluster (the job's http port).
	if u := os.Getenv("FLOTILA_SOURCE_URL"); u != "" {
		srv.SetSourceURL(u)
	} else if a := os.Getenv("NOMAD_ADDR_http"); a != "" {
		srv.SetSourceURL("http://" + a)
	}
	for i := 0; ; i++ {
		if err = srv.Bootstrap(); err == nil {
			break
		}
		if i == 10 {
			slog.Error("bootstrap", "err", err)
			os.Exit(1)
		}
		time.Sleep(2 * time.Second)
	}

	hs := &http.Server{Addr: *addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go srv.ControlPlaneTracing(ctx)
	go srv.Reconcile(ctx, 10*time.Second)
	go srv.Notify(ctx, 20*time.Second)
	go srv.Rollouts(ctx, 5*time.Second)
	go srv.Verifications(ctx, 2*time.Second)
	go srv.PreviewData(ctx, 10*time.Second)
	go srv.Watches(ctx, time.Minute)
	go srv.Uptime(ctx, 10*time.Second)
	go srv.StatusSubscriptions(ctx, 20*time.Second)
	go srv.TempCredentials(ctx, 30*time.Second)
	go srv.Oncall(ctx, 20*time.Second)
	go srv.SecretRefresh(ctx, time.Minute)
	go srv.LogDrainSync(ctx, time.Minute)
	go srv.Canary(ctx, 10*time.Second)
	go srv.DBFailover(ctx, 10*time.Second)
	go srv.MongoSets(ctx, 10*time.Second)
	go srv.Rotations(ctx, 30*time.Second)
	go srv.DBMaintenance(ctx, 30*time.Second)
	go srv.DBHealth(ctx, 30*time.Second)
	go srv.TokenUsage(ctx, 5*time.Minute)
	go srv.DBRefresh(ctx, 15*time.Second)
	go srv.DBImports(ctx, 10*time.Second)
	go srv.DBUpdates(ctx, 30*time.Second)
	go srv.DBMoves(ctx, 5*time.Second)
	go srv.GitOps(ctx, 30*time.Second)
	go srv.Ephemeral(ctx, 30*time.Second)
	go srv.Trash(ctx, time.Minute)
	go srv.NodeMaintenance(ctx, 30*time.Second)
	go srv.NetworkIsolation(ctx, 5*time.Second)
	go srv.GeoDB(ctx, time.Hour)
	go srv.SharedStorage(ctx, time.Second)
	go srv.ScheduledDeploys(ctx, 30*time.Second)
	go srv.CronRunsRecord(ctx, 30*time.Second)
	go srv.BackupStatsRecord(ctx, time.Minute)
	go srv.AutoscaleQueues(ctx, 20*time.Second)
	go srv.Digests(ctx, time.Minute)
	go srv.CostReports(ctx, 10*time.Minute)
	go srv.IdleApps(ctx, 10*time.Minute)
	go srv.AutoSizes(ctx, time.Minute)
	go srv.ErrorTracking(ctx, 30*time.Second)
	go srv.Shares(ctx, 10*time.Minute)
	go srv.DomainExpiry(ctx, 10*time.Minute)
	go srv.TemplateUpdates(ctx, 15*time.Minute)
	go srv.Dormancy(ctx, 10*time.Minute)
	go srv.HealthChecks(ctx, time.Hour)
	go srv.UpdateCheck(ctx, 10*time.Minute)
	go srv.Sleep(ctx, time.Minute)
	go srv.Schedules(ctx, 30*time.Second)
	go srv.EnvSchedules(ctx, 30*time.Second)
	go srv.ProjectArchives(ctx, 15*time.Second)
	go srv.Pipelines(ctx, 30*time.Second)
	go srv.SecretRotations(ctx, 5*time.Minute)
	go srv.Webhooks(ctx, 5*time.Second)
	go srv.AuditStream(ctx, 10*time.Second)
	go srv.Anomalies(ctx, 20*time.Second)
	go srv.Autoscaling(ctx, 30*time.Second)
	go srv.EdgeDNS(ctx, 30*time.Second)
	go srv.ManagedDNS(ctx, time.Minute)
	go srv.Upgrades(ctx, 5*time.Second)
	go srv.Scans(ctx, 30*time.Second)
	go srv.VolumeUsage(ctx, time.Minute)
	go srv.ImageRetention(ctx, 5*time.Minute)
	go srv.BaseUpdates(ctx, time.Minute)
	go srv.TemplateRegistries(ctx, 5*time.Minute)
	go srv.MetricsToken(ctx, 10*time.Minute)
	go srv.Rerender(ctx, 5*time.Minute)
	go srv.BackupRepos(ctx, 15*time.Second)
	go srv.JobDrift(ctx, time.Minute)
	go srv.SpreadReplicas(ctx, time.Minute)
	go srv.Rebalancing(ctx, 5*time.Second)
	go srv.ManagedRegistry(ctx, 15*time.Second)
	go srv.IdempotencyKeys(ctx, 10*time.Minute)
	go func() {
		<-ctx.Done()
		srv.ReleaseFailover()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hs.Shutdown(sctx)
	}()
	slog.Info("flotila listening", "addr", *addr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("serve", "err", err)
		os.Exit(1)
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
