// Package app defines the platform's App model.
package app

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
)

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}[a-z0-9]$`)
var repoRe = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~%+-]+)+/?$`)
var refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
var pathRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)

// App is the desired state of one application: one image (prebuilt or
// built from git), one set of env variables, deployed together as one Nomad
// job whose task groups are its Services (web, worker, ...).
type App struct {
	// ID is the Nomad job ID and the storage key: <project>--<environment>--<name>.
	// Apps created before projects existed keep their old ID (their name).
	ID          string `json:"id"`
	Name        string `json:"name"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	// Image is either set by the user, or, for apps with Source, set by the
	// platform to the last successful build.
	Image  string     `json:"image"`
	Source *GitSource `json:"source,omitempty"`
	// Build is the last build the reconciler acted on. A rollback changes
	// Image but not Build, so the reconciler does not undo it.
	Build string `json:"build,omitempty"`
	// Env is stored in the Nomad variable nomad/jobs/<id>, never in the job
	// spec; every service of the app gets it.
	Env        map[string]string `json:"env,omitempty"`
	EnvVersion uint64            `json:"-"` // modify index of the env variable
	// EnvBy and EnvRestored describe an env change for its history
	// (store/envhistory.go): who made it, and the version it restores.
	EnvBy       string `json:"-"`
	EnvRestored int    `json:"-"`
	// EnvRotated: the keys (flat, app.FlatEnv) the change rotated (#792).
	EnvRotated []string `json:"-"`
	// DeployBy: the user whose request deploys this record (deploy
	// history, personal notifications of one's own deploys).
	DeployBy string `json:"-"`
	// Expect: the modify index the app's record must still have when it
	// is written (an If-Match write, store/etag.go); 0: no check.
	Expect uint64 `json:"-"`
	// EnvGroups are shared env groups of the project (EnvGroup) merged
	// under Env, in order: a later group wins, the app's own Env wins over
	// all. Values in either may reference other apps and databases of the
	// environment: ${{api.URL}}, ${{db.DATABASE_URL}}.
	EnvGroups []string `json:"env_groups,omitempty"`
	// SecretKeys and NotSecretKeys override which env keys are secrets
	// (credentials.go): a key ("KEY" for every service, "<service>:KEY"
	// for one service's own env) in SecretKeys always is one (masked,
	// stale secret reminders), one in NotSecretKeys never is, whatever
	// the project's patterns or the credential detection say.
	SecretKeys    []string `json:"secret_keys,omitempty"`
	NotSecretKeys []string `json:"not_secret_keys,omitempty"`
	// EnvSchema says which env keys the app needs and their formats
	// (envschema.go), checked on every save.
	EnvSchema map[string]*EnvSchemaKey `json:"env_schema,omitempty"`
	// Resolved is the env as of this deploy, set by the control plane.
	Resolved *ResolvedEnv `json:"-"`
	// FilesResolved are the services' config files as of this deploy, set
	// by the control plane (files.go).
	FilesResolved *ResolvedFiles `json:"-"`
	// Tracing: the cluster runs the trace collector, so the services get
	// the OpenTelemetry env (set by the control plane for each deploy).
	Tracing bool `json:"-"`
	// Profiling: the address of the cluster's Pyroscope (http://host:port)
	// while it runs, so the services get the profiling env (set by the
	// control plane for each deploy; "" = none).
	Profiling string `json:"-"`
	// ShellEntrypoint: the image's entrypoint is a shell with -c, so a
	// command is one string (set by the control plane before each render,
	// server/shellentry.go).
	ShellEntrypoint bool `json:"-"`
	// ImageArchs: the node architectures the image runs on, read from its
	// registry by the control plane for each deploy; nil: any, or unknown
	// (Archs, platforms.go).
	ImageArchs []string `json:"-"`
	// FirstVersion: the app has no job yet (set by the control plane for
	// each deploy); its services get at least FirstStartTimeout.
	FirstVersion bool `json:"-"`
	// GlobalNodes: how many nodes each global service runs on, by service
	// name (set by the control plane for quotas; none counts as one;
	// global.go).
	GlobalNodes map[string]int `json:"-"`
	// WaitLinks: linked databases (names in the environment) whose job is
	// still starting when the app deploys (set by the control plane for
	// each deploy). Every service waits for them like a depends_on, so the
	// link's template does not render before the database registers.
	WaitLinks []string `json:"-"`
	// WaitApps: services of other apps of the environment whose address
	// the app's env references (${{api.HOSTPORT}}) and whose job is still
	// starting when the app deploys (set by the control plane, Consul
	// filled). A service referencing one waits for it like a depends_on.
	WaitApps []Dependency `json:"-"`
	Backup   *Backup      `json:"backup,omitempty"`
	// Databases are injected as connection URLs (env) into every service.
	Databases []DBLink  `json:"addons,omitempty"`
	Services  []Service `json:"services"`
	// Labels select apps for rollouts: {"template":"ghost","tier":"customer"}.
	Labels map[string]string `json:"labels,omitempty"`
	// Cron are scheduled commands run with the app's image, env and links.
	Cron []Cron `json:"cron,omitempty"`
	// Release runs once for each new image before it is deployed (e.g.
	// database migrations): a one-off job with the app's image, env and
	// links. A failed release stops that deploy; the old version keeps
	// running.
	Release []string `json:"release,omitempty"`
	// Released is the image the release command last succeeded for. Set by
	// the control plane; a deploy of another image runs the release first.
	Released string `json:"released,omitempty"`
	// RepoConfig: what the repository's config file (source.config_path)
	// last set, or why it could not. Set by the control plane; a PUT
	// without it keeps it.
	RepoConfig *RepoConfigState `json:"repo_config,omitempty"`
	// Signature: the signature check of Image when the project requires
	// signed images (set by the control plane; tasks run ImageRef).
	Signature *ImageCheck `json:"signature,omitempty"`
	// Sleeping are the services asleep (scaled to 0) and since when;
	// Woken when each one last woke. Set by the platform, never by a PUT.
	Sleeping map[string]time.Time `json:"sleeping,omitempty"`
	Woken    map[string]time.Time `json:"woken,omitempty"`
	// Slept is when each service last fell asleep, kept after it wakes
	// (the app_sleep event must survive a quick wake).
	Slept map[string]time.Time `json:"slept,omitempty"`
	// Scheduled is the schedule entry in force per service (schedule.go),
	// set by the control plane.
	Scheduled map[string]Scheduled `json:"scheduled,omitempty"`
	// Restoring is a volume restore in progress: its service runs no
	// instance until the restore job ends (server/volumebackup.go). Set by
	// the platform, never by a PUT.
	Restoring *VolumeRestore `json:"restoring,omitempty"`
	// VolumeMove is the last move of a service's volumes between a node and
	// shared storage (volumestorage.go); its service runs no instance while
	// it copies. Set by the platform, never by a PUT.
	VolumeMove *VolumeMove `json:"volume_move,omitempty"`
	// Restarted: a new value replaces every instance (a new job version,
	// rolled out like any change; an image tagged latest is pulled again).
	// Deploy hooks set it; a write without it keeps the stored one.
	Restarted string `json:"restarted,omitempty"`
	// Filling: services of a copy (preview, environment copy) held without
	// instances until their volumes are filled from the source app's
	// backup (server/volumedata.go). Set by the platform, never by a PUT.
	Filling []string `json:"filling,omitempty"`
	// Paused: the app is paused (pause.go): every service runs no
	// instance, the edge shows a maintenance page. PausedCounts are the
	// services' counts when it was paused; Resumed is the last pause that
	// ended. Set by the platform, never by a PUT.
	Paused       *Pause         `json:"paused,omitempty"`
	PausedCounts map[string]int `json:"paused_counts,omitempty"`
	Resumed      *Pause         `json:"resumed,omitempty"`
	// ResumeCounts: the counts a resume deploys autoscaled services with
	// (set by the control plane for that deploy).
	ResumeCounts map[string]int `json:"-"`

	// Single-service fields of older records and older API clients. Normalize
	// folds them into Services[0] ("web") and clears them.
	Port     int      `json:"port,omitempty"`
	Domains  []string `json:"domains,omitempty"`
	Count    int      `json:"count,omitempty"`
	CPU      int      `json:"cpu,omitempty"`
	MemoryMB int      `json:"memory_mb,omitempty"`
	Health   string   `json:"health_path,omitempty"`
	Volumes  []Volume `json:"volumes,omitempty"`
}

// Service is one process type of an app: a Nomad task group running the
// app's image, optionally with its own command.
type Service struct {
	Name string `json:"name"`
	// Command replaces the image's CMD (the entrypoint stays):
	// ["bundle", "exec", "sidekiq"]. Empty = the image's own.
	Command []string `json:"command,omitempty"`
	// Entrypoint replaces the image's ENTRYPOINT (Docker then drops the
	// image's CMD too, so Command is all the arguments): ["sh", "-c"].
	// Nil = the image's own.
	Entrypoint []string `json:"entrypoint,omitempty"`
	// Mode: replicated (default, Count instances) or global (one instance
	// on every eligible node, a Nomad system job; global.go).
	Mode string `json:"mode,omitempty"`
	// Port the service listens on for HTTP; 0 = no traffic (a worker).
	Port    int      `json:"port,omitempty"`
	Domains []string `json:"domains,omitempty"`
	// Path: a prefix (/api) the service gets of its domains, which other
	// services may share with other paths; StripPrefix removes it before
	// the request reaches the service (paths.go).
	Path        string `json:"path,omitempty"`
	StripPrefix bool   `json:"strip_prefix,omitempty"`
	Health      string `json:"health_path,omitempty"`
	// Check: the service's own health check (type, timing, restarts;
	// health.go). Without one: HTTP GET on health_path.
	Check    *HealthCheck `json:"health,omitempty"`
	Count    int          `json:"count"`
	CPU      int          `json:"cpu,omitempty"`
	MemoryMB int          `json:"memory_mb,omitempty"`
	// MemoryMaxMB lets an instance use more memory than MemoryMB, which
	// stays its reservation for scheduling, quotas and costs (Nomad's
	// memory oversubscription, memory_max on the task; memory.go). 0 = the
	// reservation is the limit.
	MemoryMaxMB int `json:"memory_max_mb,omitempty"`
	// AutoSize lets flotila set MemoryMB and CPU between bounds
	// (autosize.go); the values here are the current ones.
	AutoSize *AutoSize `json:"auto_size,omitempty"`
	// GPU: devices the app task asks Nomad for; DiskMB: the group's
	// ephemeral disk, 0 = Nomad's default (gpu.go).
	GPU    *GPU `json:"gpu,omitempty"`
	DiskMB int  `json:"disk_mb,omitempty"`
	// Shutdown: how an instance stops (signal, timeout, delay after it
	// leaves the edge; shutdown.go).
	Shutdown *Shutdown `json:"shutdown,omitempty"`
	// Volumes are persistent directories. They pin the service to one node
	// and to a single instance (one writer), like a database.
	Volumes []Volume `json:"volumes,omitempty"`
	// ConcurrentVolumes: several instances may use the volumes at once, on
	// any nodes; only on shared storage (volumestorage.go).
	ConcurrentVolumes bool `json:"concurrent_volumes,omitempty"`
	// Autoscale lets the Nomad Autoscaler set the instance count between
	// Min and Max (Count is then only the first deploy's count).
	Autoscale *Autoscale `json:"autoscale,omitempty"`
	// Edge rules for the service's domains (edge.go): HTTP basic auth, an
	// IP allowlist, and domains that redirect to the first domain.
	BasicAuth    []BasicAuth `json:"basic_auth,omitempty"`
	AllowIPs     []string    `json:"allow_ips,omitempty"`
	RedirectFrom []string    `json:"redirect_from,omitempty"`
	// Maintenance makes the edge answer with a maintenance page (503)
	// instead of proxying, except for its allow_ips; ErrorPages replace the
	// edge's own 502/503/504 pages (keyed by the status code) with a
	// message (edge.go).
	Maintenance *Maintenance      `json:"maintenance,omitempty"`
	ErrorPages  map[string]string `json:"error_pages,omitempty"`
	// TCPPort publishes Port as plain TCP on every edge node instead of
	// HTTP (SSH, MQTT, a database): TCPPortMin-TCPPortMax, unique in the
	// cluster. allow_ips applies; domains and basic auth do not. "auto"
	// takes a free port of the range at save (extraports.go).
	TCPPort EdgePortNum `json:"tcp_port,omitempty"`
	// UDPPort publishes Port as UDP on every edge node (game servers, DNS,
	// WireGuard): the same range, unique in the cluster and never a port
	// a TCP service holds. allow_ips applies; domains and basic auth do
	// not. Without a health check of its own the service has none.
	UDPPort EdgePortNum `json:"udp_port,omitempty"`
	// ExtraPorts: more ports the app task listens on, each its own Consul
	// service, optionally at the edge (extraports.go).
	ExtraPorts []ExtraPort `json:"extra_ports,omitempty"`
	// Deploy: rolling (default), canary or blue_green (deploy.go).
	Deploy *DeployStrategy `json:"deploy,omitempty"`
	// SleepAfter (a service with domains): scale it to 0 after this long
	// without requests at the edge ("30m", 5m-168h); a request to one of
	// its domains wakes it (sleep.go).
	SleepAfter string `json:"sleep_after,omitempty"`
	// StartTimeout is how long an instance may take to become healthy
	// ("5m", 1m-30m; default 3m, at least 10m for a job's first version).
	StartTimeout string `json:"start_timeout,omitempty"`
	// Schedule changes the instance count (or the autoscale bounds) at
	// times given as cron expressions in ScheduleTZ (default UTC).
	Schedule   []ScaleEntry `json:"schedule,omitempty"`
	ScheduleTZ string       `json:"schedule_time_zone,omitempty"`
	// RateLimit caps requests per client IP at the edge (ratelimit.go).
	RateLimit *RateLimit `json:"rate_limit,omitempty"`
	// WAF filters requests at the edge with the OWASP Core Rule Set (waf.go).
	WAF *WAF `json:"waf,omitempty"`
	// Headers: response headers the edge sets or removes (headers.go).
	Headers *Headers `json:"headers,omitempty"`
	// CORS: cross-origin requests answered at the edge (cors.go).
	CORS *CORS `json:"cors,omitempty"`
	// Limits: request body limit and proxy timeouts at the edge (limits.go).
	Limits *Limits `json:"limits,omitempty"`
	// Cache: HTTP caching of responses at the edge (cache.go).
	Cache *Cache `json:"cache,omitempty"`
	// ClientAuth: TLS client certificates the edge asks for and verifies
	// (clientauth.go).
	ClientAuth *ClientAuth `json:"client_auth,omitempty"`
	// Geo: countries the edge serves or refuses (geo.go).
	Geo *Geo `json:"geo,omitempty"`
	// Redirects and Rewrites: path rules at the edge (redirects.go).
	Redirects []EdgeRedirect `json:"redirects,omitempty"`
	Rewrites  []EdgeRewrite  `json:"rewrites,omitempty"`
	// Placement: node pool and spread (placement.go).
	Placement *Placement `json:"placement,omitempty"`
	// Verify: HTTP checks after a deploy turns healthy, with a rollback
	// when they fail (verify.go).
	Verify *Verify `json:"verify,omitempty"`
	// SLO: objectives measured at the edge, with burn-rate alerts (slo.go).
	SLO *SLO `json:"slo,omitempty"`
	// SignIn: only flotila users get through the edge (signin.go).
	SignIn *SignIn `json:"sign_in,omitempty"`
	// DependsOn: services, other apps' services and linked databases the
	// service waits for before it starts (depends.go, render/depends.go).
	DependsOn []Dependency `json:"depends_on,omitempty"`
	// Metrics: a Prometheus endpoint the cluster's Prometheus scrapes
	// (metrics.go).
	Metrics *Metrics `json:"metrics,omitempty"`
	// Files: config files written into the containers (files.go).
	Files []File `json:"files,omitempty"`
	// Sidecars: extra tasks in the service's group, next to the app,
	// before it (init) or after it (post_stop) (sidecars.go).
	Sidecars []Sidecar `json:"sidecars,omitempty"`
	// Env: the service's own env over the app's env and groups (a
	// worker's QUEUE). Stored with the app's env, never in the record,
	// write-only like it (svcenv.go).
	Env map[string]string `json:"env,omitempty"`
	// Container: Docker options of the app task: user, working directory,
	// init, hostname, /dev/shm, tmpfs, ulimits, extra hosts (container.go).
	Container *Container `json:"container,omitempty"`
}

// The range bootstrap.sh opens on edge nodes for TCP and UDP services: below
// Nomad's dynamic ports (20000-32000) and clear of the system's own.
const (
	TCPPortMin = 10000
	TCPPortMax = 10999
)

// Autoscale targets: the autoscaler keeps each one near its value per
// instance and picks the largest count any of them asks for.
type Autoscale struct {
	Min int `json:"min"`
	Max int `json:"max"`
	// Average CPU / memory use as % of what an instance reserves.
	CPU    int `json:"cpu_percent,omitempty"`
	Memory int `json:"memory_percent,omitempty"`
	// Requests per second per instance through the edge (needs domains).
	RPS float64 `json:"requests_per_second,omitempty"`
	// Metric: a custom app metric or a queue's depth (scalemetric.go).
	Metric *AutoscaleMetric `json:"metric,omitempty"`
	// Seconds between changes (default 120).
	Cooldown int `json:"cooldown_seconds,omitempty"`
}

func (as *Autoscale) validate(pre string, sv *Service) []error {
	var errs []error
	pre += "autoscale: "
	if as.Min < 1 || as.Max < as.Min || as.Max > 100 {
		errs = append(errs, errors.New(pre+"1 <= min <= max <= 100"))
	}
	if as.CPU == 0 && as.Memory == 0 && as.RPS == 0 && as.Metric == nil {
		errs = append(errs, errors.New(pre+"set at least one target: cpu_percent, memory_percent, requests_per_second or metric"))
	}
	if as.Metric != nil {
		errs = append(errs, as.Metric.validate(pre)...)
	}
	if as.CPU < 0 || as.CPU > 100 || as.Memory < 0 || as.Memory > 100 {
		errs = append(errs, errors.New(pre+"cpu_percent and memory_percent: 1-100"))
	}
	if as.RPS < 0 || as.RPS > 1e6 {
		errs = append(errs, errors.New(pre+"requests_per_second: above 0"))
	}
	if as.RPS > 0 && len(sv.Domains) == 0 {
		errs = append(errs, errors.New(pre+"requests_per_second counts requests to the service's domains: add a domain"))
	}
	if as.Cooldown != 0 && (as.Cooldown < 30 || as.Cooldown > 86400) {
		errs = append(errs, errors.New(pre+"cooldown_seconds: 30-86400"))
	}
	if sv.OneWriter() {
		errs = append(errs, errors.New(pre+"a service with volumes runs as one instance and cannot autoscale"+concurrentHint))
	}
	return errs
}

// Cron is a scheduled command of an app: a Nomad periodic batch job running
// the app's image with its env and database links (CronJobID).
type Cron struct {
	Name string `json:"name"`
	// Schedule: cron, 5 fields: "*/15 * * * *". Empty only with After
	// (the entry then runs only after its upstream entries).
	Schedule string `json:"schedule"`
	TimeZone string `json:"time_zone,omitempty"` // IANA name; default UTC
	// Command runs instead of the image's CMD (the entrypoint stays).
	Command []string `json:"command"`
	// Entrypoint replaces the image's ENTRYPOINT for this entry; nil =
	// the first service's entrypoint, or the image's (App.BatchEntrypoint).
	Entrypoint []string `json:"entrypoint,omitempty"`
	CPU        int      `json:"cpu,omitempty"`
	MemoryMB   int      `json:"memory_mb,omitempty"`
	// Suspended keeps the definition but starts no runs (also not "run now").
	Suspended bool `json:"suspended,omitempty"`
	// MaxDuration (a Go duration, "30m"): a run taking longer raises the
	// cron_slow alert. Grace ("10m"): no run started within this after a
	// scheduled time raises cron_missed. Empty: no such alert.
	MaxDuration string `json:"max_duration,omitempty"`
	Grace       string `json:"grace,omitempty"`
	// After: run this entry once after each run of another entry of the
	// app ends (cron chains, app/cronchain.go).
	After []CronAfter `json:"after,omitempty"`
}

// Cron alert bounds (validate).
const (
	CronMinDuration = 10 * time.Second
	CronMinGrace    = time.Minute
	CronMaxAlert    = 7 * 24 * time.Hour
)

// MaxRun is MaxDuration parsed (0: none).
func (c *Cron) MaxRun() time.Duration { d, _ := time.ParseDuration(c.MaxDuration); return d }

// GraceTime is Grace parsed (0: none).
func (c *Cron) GraceTime() time.Duration { d, _ := time.ParseDuration(c.Grace); return d }

// CronJobID is the Nomad job of an app's cron entry. IDs of apps have
// exactly two separators (legacy ones none), so "<id>--cron-<name>" can be
// neither an app nor another app's cron.
func CronJobID(appID, name string) string { return appID + Sep + "cron-" + name }

// ReleaseJobID is the Nomad job that runs an app's release command
// ("<id>--release": neither an app nor a cron entry).
func ReleaseJobID(appID string) string { return appID + Sep + "release" }

// RunJobID is the Nomad job of a one-off run of an app ("<id>--run-<run>":
// neither an app, a cron entry nor the release).
func RunJobID(appID, run string) string { return appID + Sep + "run-" + run }

// NeedsRelease: the app has a release command that has not yet succeeded
// for its current image.
func (a *App) NeedsRelease() bool {
	return len(a.Release) > 0 && a.Image != "" && a.Image != a.Released
}

func (c *Cron) validate() []error {
	var errs []error
	pre := "cron " + c.Name + ": "
	if !segRe.MatchString(c.Name) || len(c.Name) > 30 {
		errs = append(errs, fmt.Errorf("cron name %q: lowercase letters, digits and single dashes, at most 30 characters", c.Name))
	}
	if c.Schedule == "" && len(c.After) > 0 {
		// runs only after its upstream entries
	} else if len(strings.Fields(c.Schedule)) != 5 {
		errs = append(errs, errors.New(pre+`schedule: five fields (minute hour day month weekday), e.g. "0 3 * * *"`))
	} else if e, err := cronexpr.Parse(c.Schedule); err != nil {
		errs = append(errs, fmt.Errorf(pre+"schedule: %v", err))
	} else if e.Next(time.Now()).IsZero() {
		// e.g. "1-0 * * * *": parses, never runs (and every look for
		// its next run scans the years up to 2099).
		errs = append(errs, fmt.Errorf(pre+"schedule %q never matches", c.Schedule))
	}
	if c.TimeZone != "" {
		if _, err := time.LoadLocation(c.TimeZone); err != nil || c.TimeZone == "Local" {
			errs = append(errs, fmt.Errorf(pre+"unknown time_zone %q (IANA name, e.g. Europe/Bratislava)", c.TimeZone))
		}
	}
	if len(c.Command) == 0 || len(c.Command) > 64 {
		errs = append(errs, errors.New(pre+"command: 1 to 64 arguments, e.g. [\"bin/rails\", \"cleanup\"]"))
	}
	for _, a := range c.Command {
		if strings.ContainsRune(a, 0) || len(a) > 4096 {
			errs = append(errs, errors.New(pre+"invalid command"))
		}
	}
	if err := validEntrypoint(c.Entrypoint); err != nil {
		errs = append(errs, errors.New(pre+err.Error()))
	}
	if c.MemoryMB < 16 || c.CPU < 10 {
		errs = append(errs, errors.New(pre+"memory_mb >= 16 and cpu >= 10"))
	}
	if c.MaxDuration != "" {
		if d, err := time.ParseDuration(c.MaxDuration); err != nil || d < CronMinDuration || d > CronMaxAlert {
			errs = append(errs, errors.New(pre+`max_duration: a duration from 10s to 168h, e.g. "30m"`))
		}
	}
	if c.Grace != "" {
		if d, err := time.ParseDuration(c.Grace); err != nil || d < CronMinGrace || d > CronMaxAlert {
			errs = append(errs, errors.New(pre+`grace: a duration from 1m to 168h, e.g. "10m"`))
		}
	}
	return errs
}

var labelKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,62}$`)
var labelValRe = regexp.MustCompile(`^[A-Za-z0-9._-]{0,63}$`)

// ValidLabels checks label keys and values (also used for selectors).
func ValidLabels(l map[string]string) error {
	if len(l) > 20 {
		return errors.New("labels: at most 20")
	}
	for k, v := range l {
		if !labelKeyRe.MatchString(k) {
			return fmt.Errorf("label key %q: lowercase letters, digits and . _ / -", k)
		}
		if !labelValRe.MatchString(v) {
			return fmt.Errorf("label %s: value %q: letters, digits and . _ -, at most 63", k, v)
		}
	}
	return nil
}

// Matches reports whether the app carries every label of sel.
func (a *App) Matches(sel map[string]string) bool {
	for k, v := range sel {
		if a.Labels[k] != v {
			return false
		}
	}
	return true
}

// Sep joins project, environment and name into IDs. Names cannot contain
// it, so IDs never collide.
const Sep = "--"

// MakeID is the Nomad job ID of an app or database.
func MakeID(project, env, name string) string { return project + Sep + env + Sep + name }

// Legacy reports an ID from before projects (no separator).
func Legacy(id string) bool { return !strings.Contains(id, Sep) }

// Normalize upgrades older records and request bodies: ID from the name,
// project "default" / environment "production", single-service fields into
// a "web" service.
func (a *App) Normalize() {
	a.normalizeSecretKeys()
	a.normalizeEnvSchema()
	if a.ID == "" {
		a.ID = a.Name // a record from before projects
	}
	if a.Project == "" {
		a.Project = "default"
	}
	if a.Environment == "" {
		a.Environment = "production"
	}
	if len(a.Services) == 0 && (a.Port != 0 || len(a.Domains) > 0 || a.Count != 0 || len(a.Volumes) > 0) {
		count := a.Count
		if count == 0 {
			count = -1 // filled by Defaults
		}
		a.Services = []Service{{Name: "web", Port: a.Port, Domains: a.Domains, Health: a.Health,
			Count: count, CPU: a.CPU, MemoryMB: a.MemoryMB, Volumes: a.Volumes}}
	}
	a.Port, a.Domains, a.Count, a.CPU, a.MemoryMB, a.Health, a.Volumes = 0, nil, 0, 0, 0, "", nil
	a.normalizeDepends()
}

// CronEntry returns the named cron entry.
func (a *App) CronEntry(name string) *Cron {
	for i := range a.Cron {
		if a.Cron[i].Name == name {
			return &a.Cron[i]
		}
	}
	return nil
}

// HasCron reports whether the app has a cron entry of that name.
func (a *App) HasCron(name string) bool { return a.CronEntry(name) != nil }

// Service returns the named service.
func (a *App) Service(name string) *Service {
	for i := range a.Services {
		if a.Services[i].Name == name {
			return &a.Services[i]
		}
	}
	return nil
}

// ConsulName is the Consul service of an app service. The "web" service of
// an app from before projects keeps the app's ID, so routes stay stable.
func (a *App) ConsulName(svc string) string {
	if svc == "web" && Legacy(a.ID) {
		return a.ID
	}
	return a.ID + "-" + svc
}

// AllDomains lists every domain of every service.
func (a *App) AllDomains() []string {
	var out []string
	for _, s := range a.Services {
		out = append(out, s.Domains...)
	}
	return out
}

// Volume is a persistent directory mounted into a service's container.
type Volume struct {
	Name string `json:"name"`          // lowercase, unique per service
	Path string `json:"path"`          // absolute path in the container
	UID  int    `json:"uid,omitempty"` // owner of the directory (default root); for images running as non-root
	// Seed fills the volume with the image's files at Path whenever it is
	// empty when an instance starts, as Docker does for a named volume
	// (render.SeedTask).
	Seed bool `json:"seed,omitempty"`
	// From: another service of the app whose volume of the same name this
	// service mounts (at its own Path) instead of a volume of its own
	// (sharedvolumes.go).
	From string `json:"from,omitempty"`
	// Storage: where the data is: on one node ("" or "node") or on shared
	// storage ("shared"), from where any node can mount it (volumestorage.go).
	Storage string `json:"storage,omitempty"`
	// ReadOnly: the service cannot write to it (one that shares it with From
	// still may, and a seed still fills it).
	ReadOnly bool `json:"read_only,omitempty"`
	// SizeGB: the most it may hold, on shared storage only (0: no limit).
	SizeGB int `json:"size_gb,omitempty"`
}

// VolumeName is the dynamic host volume behind a service volume. "." cannot
// appear in names, so two apps never share a volume name. ("web" keeps the
// shorter name volumes had before services existed.)
func (a *App) VolumeName(svc, vol string) string {
	if svc == "web" {
		return a.ID + "." + vol + "-data"
	}
	return a.ID + "." + svc + "." + vol + "-data"
}

func (sv *Service) validate() []error {
	var errs []error
	pre := "service " + sv.Name + ": "
	errs = append(errs, sv.Placement.validate(pre, true)...)
	if !segRe.MatchString(sv.Name) {
		errs = append(errs, fmt.Errorf("service name %q: lowercase letters, digits and single dashes, at most 30 characters", sv.Name))
	}
	if sv.Port < 0 || sv.Port > 65535 {
		errs = append(errs, errors.New(pre+"port must be 1-65535 (or 0 for a worker)"))
	}
	if sv.Port == 0 && len(sv.Domains) > 0 {
		errs = append(errs, errors.New(pre+"domains need a port"))
	}
	for _, d := range sv.Domains {
		if !domainRe.MatchString(d) {
			errs = append(errs, fmt.Errorf(pre+"invalid domain %q", d))
		}
	}
	if sv.TCPPort != 0 {
		switch {
		case validEdgePort(pre, "tcp_port", sv.TCPPort) != nil:
			errs = append(errs, validEdgePort(pre, "tcp_port", sv.TCPPort))
		case sv.Port == 0:
			errs = append(errs, errors.New(pre+"tcp_port needs a port"))
		case len(sv.Domains) > 0 || len(sv.BasicAuth) > 0 || len(sv.RedirectFrom) > 0:
			errs = append(errs, errors.New(pre+"a TCP service has no domains, basic_auth or redirect_from"))
		case sv.Autoscale != nil && sv.Autoscale.RPS > 0:
			errs = append(errs, errors.New(pre+"requests_per_second needs domains"))
		}
	}
	if sv.UDPPort != 0 {
		switch {
		case validEdgePort(pre, "udp_port", sv.UDPPort) != nil:
			errs = append(errs, validEdgePort(pre, "udp_port", sv.UDPPort))
		case sv.Port == 0:
			errs = append(errs, errors.New(pre+"udp_port needs a port"))
		case sv.UDPPort > 0 && sv.UDPPort == sv.TCPPort:
			errs = append(errs, errors.New(pre+"udp_port and tcp_port must differ"))
		case len(sv.Domains) > 0 || len(sv.BasicAuth) > 0 || len(sv.RedirectFrom) > 0:
			errs = append(errs, errors.New(pre+"a UDP service has no domains, basic_auth or redirect_from"))
		case sv.Autoscale != nil && sv.Autoscale.RPS > 0:
			errs = append(errs, errors.New(pre+"requests_per_second needs domains"))
		}
	}
	errs = append(errs, sv.validateExtraPorts(pre)...)
	errs = append(errs, sv.validateHealth(pre)...)
	errs = append(errs, sv.validateMode(pre)...)
	if sv.Count < 0 || sv.Count > 100 {
		errs = append(errs, errors.New(pre+"count must be 0-100"))
	}
	if sv.MemoryMB < 16 || sv.CPU < 10 {
		errs = append(errs, errors.New(pre+"memory_mb >= 16 and cpu >= 10"))
	}
	if err := sv.validateMemoryMax(); err != nil {
		errs = append(errs, errors.New(pre+err.Error()))
	}
	if len(sv.Command) > 64 {
		errs = append(errs, errors.New(pre+"command: at most 64 arguments"))
	}
	for _, c := range sv.Command {
		if strings.ContainsRune(c, 0) || len(c) > 4096 {
			errs = append(errs, errors.New(pre+"invalid command"))
		}
	}
	if err := validEntrypoint(sv.Entrypoint); err != nil {
		errs = append(errs, errors.New(pre+err.Error()))
	}
	seenVol := map[string]bool{}
	for _, v := range sv.Volumes {
		switch {
		case !volNameRe.MatchString(v.Name):
			errs = append(errs, fmt.Errorf(pre+"volume name %q: lowercase letters, digits and dashes", v.Name))
		case !HostPathRe.MatchString(v.Path):
			errs = append(errs, fmt.Errorf(pre+"volume %s: path must be absolute, e.g. /data", v.Name))
		case seenVol[v.Name] || seenVol[v.Path]:
			errs = append(errs, fmt.Errorf(pre+"volume %s: duplicate name or path", v.Name))
		case v.UID < 0 || v.UID > 65535:
			errs = append(errs, fmt.Errorf(pre+"volume %s: uid must be 0-65535", v.Name))
		}
		seenVol[v.Name], seenVol[v.Path] = true, true
	}
	if sv.Autoscale != nil {
		errs = append(errs, sv.Autoscale.validate(pre, sv)...)
	}
	errs = append(errs, sv.validateStorage(pre)...)
	errs = append(errs, sv.validateAutoSize(pre)...)
	errs = append(errs, sv.validateGPU(pre)...)
	errs = append(errs, sv.validateShutdown(pre)...)
	errs = append(errs, sv.validateContainer(pre)...)
	errs = append(errs, sv.validateEdge(pre)...)
	errs = append(errs, sv.validatePath(pre)...)
	errs = append(errs, sv.validateSignIn(pre)...)
	errs = append(errs, sv.validateRateLimit(pre)...)
	errs = append(errs, sv.validateWAF(pre)...)
	errs = append(errs, sv.validateHeaders(pre)...)
	errs = append(errs, sv.validateCORS(pre)...)
	errs = append(errs, sv.validateLimits(pre)...)
	errs = append(errs, sv.validateCache(pre)...)
	errs = append(errs, sv.validateClientAuth(pre)...)
	errs = append(errs, sv.validateGeo(pre)...)
	errs = append(errs, sv.validateRouteRules(pre)...)
	errs = append(errs, sv.validateDeploy(pre)...)
	errs = append(errs, sv.validateSleep(pre)...)
	errs = append(errs, sv.validateStart(pre)...)
	errs = append(errs, sv.validateSchedule(pre)...)
	errs = append(errs, sv.validateVerify(pre)...)
	errs = append(errs, sv.validateSLO(pre)...)
	errs = append(errs, sv.validateMetrics(pre)...)
	errs = append(errs, sv.validateFiles(pre)...)
	errs = append(errs, sv.validateEnv(pre)...)
	if sv.OneWriter() && sv.Count > 1 {
		errs = append(errs, errors.New(pre+"a service with volumes runs as one instance (one writer): set instances to 1"+concurrentHint))
	}
	return errs
}

// GitSource builds the app's image from a git repository with BuildKit.
type GitSource struct {
	Repo       string `json:"repo"`                 // https URL, or an SSH address (gitssh.go)
	Ref        string `json:"ref,omitempty"`        // branch, tag or commit; default "main"
	Dockerfile string `json:"dockerfile,omitempty"` // path in the context; default "Dockerfile"
	Context    string `json:"context,omitempty"`    // subdirectory; default repo root
	// Builder: "auto" (default) uses the Dockerfile when the context has
	// one and Railpack (language detection, no Dockerfile) otherwise;
	// "dockerfile" or "railpack" force one; "static" serves files
	// (source.static).
	Builder string `json:"builder,omitempty"`
	// Static: the builder "static" (set with it) serves files with Caddy.
	Static *StaticSite `json:"static,omitempty"`
	// Token for private repos. Write-only: stored in the build job's variable.
	Token string `json:"token,omitempty"`
	// KnownHosts: the SSH repository's host keys (known_hosts lines, as
	// ssh-keyscan prints them). Empty: the control plane pins the key it
	// sees at the first fetch (gitssh.go). Public, not a secret.
	KnownHosts string `json:"known_hosts,omitempty"`
	// GitHub is the name of a GitHub App connection: builds get a short-lived
	// token for the repository, pushes and pull requests arrive through the
	// app's webhook, and commit statuses go back to GitHub. No Token then.
	GitHub string `json:"github,omitempty"`
	// Git is the name of a GitLab or Gitea/Forgejo connection: builds clone
	// with its token, flotila adds the repository's webhook, and commit
	// statuses go back to the forge. No Token then.
	Git string `json:"git,omitempty"`
	// ConfigPath is a file in the repository (from its root) with the app's
	// own config: services, cron, release and plain env, applied with each
	// build (RepoFile). Empty: the app's config lives only in flotila.
	ConfigPath string `json:"config_path,omitempty"`
	// Upload: no repository; the app builds only from directories
	// uploaded with flotila deploy -dir (flotila init without a git remote).
	Upload bool `json:"upload,omitempty"`
	// FromApp: the ID of a git app of the same project whose builds this
	// app deploys (a follower): no repository and no builds of its own,
	// every other source field empty (app/fromapp.go).
	FromApp string `json:"from_app,omitempty"`
	// Cache: false stops builds from exporting and importing the BuildKit
	// cache in the build registry (<registry>/<app>:buildcache). Nil or
	// true: on.
	Cache *bool `json:"cache,omitempty"`
	// KeepImages: how many of the newest build images the registry
	// retention keeps (images in use are kept too). 0: the cluster default
	// (DefaultKeepImages unless set in the registry settings).
	KeepImages int `json:"keep_images,omitempty"`
	// WatchPaths: glob patterns ("!" excludes) a push's changed files must
	// match to start a build (monorepos); empty: every push builds. Manual
	// builds and deploy hooks always build (watchpaths.go).
	WatchPaths []string `json:"watch_paths,omitempty"`
	// BuildArgs are plain build arguments (name -> value): --build-arg for
	// a Dockerfile, env of the Railpack plan (app/buildargs.go).
	BuildArgs map[string]string `json:"build_args,omitempty"`
	// BuildSecrets are names of the app's env keys given to the build as
	// BuildKit secrets (RUN --mount=type=secret,id=NAME), never as values
	// in the record, the job spec, the build log or the image.
	BuildSecrets []string `json:"build_secrets,omitempty"`
	// Platforms: build a multi-platform image (an index) for these
	// platforms, e.g. linux/amd64 and linux/arm64 (app/platforms.go); the
	// app then runs only on nodes of their architectures. Empty: the
	// build node's platform, any node.
	Platforms []string `json:"platforms,omitempty"`
	// BaseUpdates: what a newer digest of a base image (a FROM of the
	// Dockerfile, recorded by each build) does: "off" (default), "notify"
	// (the base_image_updated event) or "rebuild" (also starts a build of
	// the ref, at most once a day; app/baseimages.go).
	BaseUpdates string `json:"base_updates,omitempty"`
	// SecretScan: credentials in the checked-out tree, found by a step of
	// the build job before it builds: warn (default), block or off, and
	// paths and findings to ignore (app/secretscan.go). Nil: warn.
	SecretScan *SecretScan `json:"secret_scan,omitempty"`
}

// Build image retention: the default and the bounds of keep_images.
const (
	DefaultKeepImages = 20
	MaxKeepImages     = 1000
)

// CacheOn reports whether builds use the registry cache.
func (g *GitSource) CacheOn() bool { return g != nil && (g.Cache == nil || *g.Cache) }

// Builders of a git source.
const (
	BuilderAuto       = "auto"
	BuilderDockerfile = "dockerfile"
	BuilderRailpack   = "railpack"
)

var Builders = []string{BuilderAuto, BuilderDockerfile, BuilderRailpack, BuilderStatic}

// CloneURL is the repository URL ending in .git (BuildKit only treats a
// context as git then; some hosts need it for plain clones too).
func (g *GitSource) CloneURL() string {
	if IsSSHRepo(g.Repo) {
		return g.Repo // an SSH path is used as given (servers never strip a suffix)
	}
	repo := strings.TrimSuffix(g.Repo, "/")
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	return repo
}

var volNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// HostPathRe keeps a volume source a plain path: it ends up in a docker
// volume spec, where ":" would add mount options.
var HostPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)

// Backup configures a periodic backup job for the app.
type Backup struct {
	// Kind: "volumes" (the services' volumes), "postgres" (an external
	// database at Source) or "volume" (a host path at Source, from before
	// service volumes).
	Kind      string `json:"kind"`
	Schedule  string `json:"schedule"`             // cron, e.g. "0 3 * * *"
	Source    string `json:"source,omitempty"`     // DSN for postgres, host path for volume
	KeepDaily int    `json:"keep_daily,omitempty"` // restic retention
	// Drill (kind volumes) restores the latest snapshot of each service's
	// volumes into a throwaway directory on its own schedule and compares
	// it with the snapshot (voldrill.go).
	Drill *VolumeDrill `json:"drill,omitempty"`
}

// BackupVolumes backs up every volume of every service.
const BackupVolumes = "volumes"

// VolumeRestore is a restore of a service's volumes from a snapshot.
type VolumeRestore struct {
	Service  string    `json:"service"`
	Snapshot string    `json:"snapshot"`
	Restore  string    `json:"restore"` // the restore job's ID (flotila.restore)
	Started  time.Time `json:"started"`
	By       string    `json:"by,omitempty"`
}

// Restoring reports whether the service waits for a volume restore.
func (a *App) RestoringService(svc string) bool {
	if a.Restoring != nil && (a.Restoring.Service == svc || a.borrowsFrom(svc, a.Restoring.Service)) {
		return true // also a service sharing a volume of the one restored
	}
	if m := a.VolumeMove; m.Active() && (m.Service == svc || a.borrowsFrom(svc, m.Service)) {
		return true
	}
	return slices.ContainsFunc(a.Filling, func(o string) bool { return o == svc || a.borrowsFrom(svc, o) })
}

// HasVolumes reports whether any service has a volume.
func (a *App) HasVolumes() bool {
	for _, sv := range a.Services {
		if len(sv.Volumes) > 0 {
			return true
		}
	}
	return false
}

// A service's reservation when it sets none.
const (
	DefaultCPU      = 200 // MHz
	DefaultMemoryMB = 256
)

// Defaults fills unset fields with HA-friendly defaults.
func (a *App) Defaults() {
	for i := range a.Services {
		sv := &a.Services[i]
		sv.normalizeEdge()
		sv.normalizePath()
		sv.normalizeGPU()
		sv.normalizeShutdown()
		normalizeContainer(&sv.Container)
		for j := range sv.Sidecars {
			normalizeContainer(&sv.Sidecars[j].Container)
		}
		if sv.SignIn != nil {
			sv.SignIn.normalize()
		}
		sv.normalizeMode()
		if sv.Count < 0 {
			sv.Count = 2 // HA, unless volumes pin it to one instance
			if sv.OneWriter() {
				sv.Count = 1
			}
		}
		if sv.CPU == 0 {
			sv.CPU = DefaultCPU
		}
		if sv.MemoryMB == 0 {
			sv.MemoryMB = DefaultMemoryMB
		}
		if sv.Layer4() {
			sv.Health = "" // a TCP check, or none for UDP only
		} else if sv.Health == "" && sv.Port > 0 {
			sv.Health = "/"
		}
		sv.normalizeHealth()
		sv.defaultSidecars()
		if as := sv.Autoscale; as != nil {
			if as.Cooldown == 0 {
				as.Cooldown = 120
			}
			// The first deploy's count; later ones keep the live count.
			sv.Count = max(as.Min, min(sv.Count, as.Max))
		}
	}
	if g := a.Source; g != nil && g.FromApp == "" {
		if g.Ref == "" {
			g.Ref = "main"
		}
		if g.Dockerfile == "" {
			g.Dockerfile = "Dockerfile"
		}
		if g.Cache != nil && *g.Cache {
			g.Cache = nil // the default
		}
		if g.Static != nil && g.Builder == "" {
			g.Builder = BuilderStatic
		}
		if g.Builder == "" {
			g.Builder = BuilderAuto
		}
		if g.Builder == BuilderStatic {
			if g.Static == nil {
				g.Static = &StaticSite{}
			}
			g.Static.normalize()
		} else {
			g.Static = nil
		}
	}
	for i := range a.Cron {
		c := &a.Cron[i]
		if c.CPU == 0 {
			c.CPU = 200
		}
		if c.MemoryMB == 0 {
			c.MemoryMB = 256
		}
		c.normalizeCronAfter()
	}
	if a.Backup != nil && a.Backup.KeepDaily == 0 {
		a.Backup.KeepDaily = 14
	}
}

// Validate checks the app is deployable.
func (a *App) Validate() error {
	var errs []error
	if err := validIDs(a.ID, a.Project, a.Environment, a.Name); err != nil {
		errs = append(errs, err)
	}
	if len(a.EnvGroups) > MaxEnvGroups {
		errs = append(errs, fmt.Errorf("env_groups: at most %d", MaxEnvGroups))
	}
	if err := a.validSecretKeys(); err != nil {
		errs = append(errs, err)
	}
	if err := a.validEnvSchema(); err != nil {
		errs = append(errs, err)
	}
	for i, g := range a.EnvGroups {
		if err := ValidSegment("env group", g); err != nil {
			errs = append(errs, err)
		} else if slices.Contains(a.EnvGroups[:i], g) {
			errs = append(errs, fmt.Errorf("env group %q twice", g))
		}
	}
	seen := map[string]bool{}
	for _, l := range a.Databases {
		if err := l.ValidateRole(); err != nil {
			errs = append(errs, err)
		}
		names := []string{l.Env}
		for part, n := range l.EnvParts {
			if !slices.Contains(LinkParts, part) && !slices.Contains(KindParts["clickhouse"], part) {
				errs = append(errs, fmt.Errorf("database %q: env_parts: unknown part %q (%s)", l.DB, part, strings.Join(LinkParts, ", ")))
			}
			names = append(names, n)
		}
		for _, n := range names {
			if !ValidEnvName(n) {
				errs = append(errs, fmt.Errorf("invalid env name %q for database %q", n, l.DB))
			}
			if seen[n] {
				errs = append(errs, fmt.Errorf("env %q linked twice", n))
			}
			if _, ok := a.Env[n]; ok {
				errs = append(errs, fmt.Errorf("env %q is both set and linked to database %q", n, l.DB))
			}
			for _, sv := range a.Services {
				if _, ok := sv.Env[n]; ok {
					errs = append(errs, fmt.Errorf("service %s: env %q is both set and linked to database %q", sv.Name, n, l.DB))
				}
			}
			seen[n] = true
		}
	}
	if a.Image == "" && a.Source == nil {
		errs = append(errs, errors.New("image or source is required"))
	}
	if g := a.Source; g != nil && g.FromApp != "" {
		errs = append(errs, a.validateFromApp()...)
	} else if g != nil {
		if g.Upload {
			if g.Repo != "" || g.Token != "" || g.GitHub != "" || g.Git != "" || g.ConfigPath != "" {
				errs = append(errs, errors.New("source.upload: builds come from flotila deploy -dir; no repo, token, github, git or config_path"))
			}
		} else if !repoRe.MatchString(g.Repo) && !IsSSHRepo(g.Repo) {
			errs = append(errs, errors.New("source.repo must be a plain https git URL (no credentials; use token), an SSH address (git@host:org/repo.git, cloned with the app's deploy key), or source.upload for an app built from uploads"))
		}
		if !refRe.MatchString(g.Ref) || strings.Contains(g.Ref, "..") {
			errs = append(errs, fmt.Errorf("invalid source.ref %q", g.Ref))
		}
		if !slices.Contains(Builders, g.Builder) {
			errs = append(errs, fmt.Errorf("source.builder must be one of %s", strings.Join(Builders, ", ")))
		}
		if g.Static != nil {
			errs = append(errs, g.Static.validate()...)
			for _, sv := range a.Services {
				if len(sv.Command) > 0 || sv.Entrypoint != nil {
					errs = append(errs, fmt.Errorf("service %s: a static site runs Caddy; no command or entrypoint", sv.Name))
				}
			}
		}
		if g.GitHub != "" && g.Token != "" {
			errs = append(errs, errors.New("source.token: not with source.github (the GitHub App gives builds their token)"))
		}
		if g.Git != "" && g.Token != "" {
			errs = append(errs, errors.New("source.token: not with source.git (the connection's token is used)"))
		}
		if g.Git != "" && g.GitHub != "" {
			errs = append(errs, errors.New("source: github or git, not both"))
		}
		for _, p := range []string{g.Dockerfile, g.Context, g.ConfigPath} {
			if p != "" && (!pathRe.MatchString(p) || strings.Contains(p, "..")) {
				errs = append(errs, fmt.Errorf("invalid path %q", p))
			}
		}
		errs = append(errs, validateWatchPaths(g.WatchPaths)...)
		if g.Upload && len(g.WatchPaths) > 0 {
			errs = append(errs, errors.New("source.watch_paths: an app built from uploads has no pushes"))
		}
		if g.KeepImages < 0 || g.KeepImages > MaxKeepImages {
			errs = append(errs, fmt.Errorf("source.keep_images: 1 to %d (0 or omitted: the cluster default)", MaxKeepImages))
		}
		errs = append(errs, g.validateSSH()...)
		errs = append(errs, g.validateBuildArgs()...)
		errs = append(errs, g.validatePlatforms()...)
		errs = append(errs, g.validateBaseUpdates()...)
		errs = append(errs, g.validateSecretScan()...)
	}
	if len(a.Release) > 64 || (len(a.Release) > 0 && a.Release[0] == "") {
		errs = append(errs, errors.New(`release: 1 to 64 arguments, e.g. ["bin/rails", "db:migrate"]`))
	}
	for _, c := range a.Release {
		if strings.ContainsRune(c, 0) || len(c) > 4096 {
			errs = append(errs, errors.New("release: invalid command"))
		}
	}
	if len(a.Services) == 0 {
		errs = append(errs, errors.New("an app needs at least one service"))
	}
	if err := ValidLabels(a.Labels); err != nil {
		errs = append(errs, err)
	}
	seenSvc := map[string]bool{}
	seenTCP := map[int]bool{}
	for _, sv := range a.Services {
		errs = append(errs, sv.validate()...)
		errs = append(errs, sv.validateSidecars("service "+sv.Name+": ", a.ID)...)
		if seenSvc[sv.Name] {
			errs = append(errs, fmt.Errorf("service %q twice", sv.Name))
		}
		seenSvc[sv.Name] = true
		// One edge port, one service: TCP and UDP ports share the range.
		for _, p := range sv.EdgePorts() {
			if seenTCP[p.Port] {
				errs = append(errs, fmt.Errorf("%s %d twice", p.Field(), p.Port))
			}
			seenTCP[p.Port] = true
		}
	}
	errs = append(errs, a.validateModes()...)
	errs = append(errs, a.validateRoutes()...)
	errs = append(errs, a.validateClientAuthDomains()...)
	errs = append(errs, a.validateDepends()...)
	errs = append(errs, a.validateSharedVolumes()...)
	errs = append(errs, a.validateScaleMetrics()...)
	if len(a.Cron) > 20 {
		errs = append(errs, errors.New("cron: at most 20 entries"))
	}
	seenCron := map[string]bool{}
	for _, c := range a.Cron {
		errs = append(errs, c.validate()...)
		if seenCron[c.Name] {
			errs = append(errs, fmt.Errorf("cron %q twice", c.Name))
		}
		seenCron[c.Name] = true
	}
	errs = append(errs, a.validateCronChains()...)
	if b := a.Backup; b != nil {
		switch b.Kind {
		case "postgres", "volume":
			if b.Source == "" {
				errs = append(errs, fmt.Errorf("backup kind %s needs source", b.Kind))
			}
		case BackupVolumes:
			if b.Source != "" {
				errs = append(errs, errors.New("backup kind volumes takes no source: it backs up the services' volumes"))
			}
			if !a.HasVolumes() {
				errs = append(errs, errors.New("backup kind volumes: no service has a volume"))
			}
		default:
			errs = append(errs, fmt.Errorf("backup kind %q unsupported (volumes, postgres or volume)", b.Kind))
		}
		if b.Schedule == "" {
			errs = append(errs, errors.New("backup needs a schedule"))
		}
		errs = append(errs, b.validateDrill()...)
		if b.Kind == "volume" && (!HostPathRe.MatchString(b.Source) || path.Clean(b.Source) != b.Source) {
			errs = append(errs, errors.New("backup source must be an absolute, clean host path (letters, digits, . _ - /; no . or .. segments)"))
		}
	}
	return errors.Join(errs...)
}
