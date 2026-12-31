package provider

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type appResource struct{ c *client }

func newAppResource() resource.Resource { return &appResource{} }

type sourceModel struct {
	Repo         types.String `tfsdk:"repo"`
	Ref          types.String `tfsdk:"ref"`
	Dockerfile   types.String `tfsdk:"dockerfile"`
	Context      types.String `tfsdk:"context"`
	ConfigPath   types.String `tfsdk:"config_path"`
	Token        types.String `tfsdk:"token"`
	GitHub       types.String `tfsdk:"github"`
	Git          types.String `tfsdk:"git"`
	Upload       types.Bool   `tfsdk:"upload"`
	Cache        types.Bool   `tfsdk:"cache"`
	KeepImages   types.Int64  `tfsdk:"keep_images"`
	BuildArgs    types.Map    `tfsdk:"build_args"`
	BuildSecrets types.List   `tfsdk:"build_secrets"`
	Platforms    types.List   `tfsdk:"platforms"`
	WatchPaths   types.List   `tfsdk:"watch_paths"`
	FromApp      types.String `tfsdk:"from_app"`
	BaseUpdates  types.String `tfsdk:"base_updates"`
	SecretScan   types.String `tfsdk:"secret_scan"`
	ScanIgnore   types.List   `tfsdk:"secret_scan_ignore"`
	KnownHosts   types.String `tfsdk:"known_hosts"`
}

type linkModel struct {
	DB       types.String `tfsdk:"addon"`
	Env      types.String `tfsdk:"env"`
	EnvParts types.Map    `tfsdk:"env_parts"`
	Replica  types.Bool   `tfsdk:"replica"`
	Pooled   types.Bool   `tfsdk:"pooled"`
	Role     types.String `tfsdk:"role"`
	Database types.String `tfsdk:"database"`
}

type volumeModel struct {
	Name     types.String `tfsdk:"name"`
	Path     types.String `tfsdk:"path"`
	UID      types.Int64  `tfsdk:"uid"`
	Seed     types.Bool   `tfsdk:"seed"`
	From     types.String `tfsdk:"from"`
	Storage  types.String `tfsdk:"storage"`
	ReadOnly types.Bool   `tfsdk:"read_only"`
	SizeGB   types.Int64  `tfsdk:"size_gb"`
}

type serviceModel struct {
	Name         types.String      `tfsdk:"name"`
	Command      types.List        `tfsdk:"command"`
	Entrypoint   types.List        `tfsdk:"entrypoint"`
	Port         types.Int64       `tfsdk:"port"`
	Domains      types.List        `tfsdk:"domains"`
	Path         types.String      `tfsdk:"path"`
	Concurrent   types.Bool        `tfsdk:"concurrent_volumes"`
	StripPrefix  types.Bool        `tfsdk:"strip_prefix"`
	HealthPath   types.String      `tfsdk:"health_path"`
	Count        types.Int64       `tfsdk:"count"`
	CPU          types.Int64       `tfsdk:"cpu"`
	MemoryMB     types.Int64       `tfsdk:"memory_mb"`
	MemoryMaxMB  types.Int64       `tfsdk:"memory_max_mb"`
	GPU          *gpuModel         `tfsdk:"gpu"`
	DiskMB       types.Int64       `tfsdk:"disk_mb"`
	AutoSize     *autoSizeModel    `tfsdk:"auto_size"`
	Shutdown     *shutdownModel    `tfsdk:"shutdown"`
	Volumes      []volumeModel     `tfsdk:"volumes"`
	Autoscale    *autoscaleModel   `tfsdk:"autoscale"`
	BasicAuth    []basicAuthModel  `tfsdk:"basic_auth"`
	AllowIPs     types.List        `tfsdk:"allow_ips"`
	RedirectFrom types.List        `tfsdk:"redirect_from"`
	TCPPort      types.Int64       `tfsdk:"tcp_port"`
	UDPPort      types.Int64       `tfsdk:"udp_port"`
	Maintenance  *maintenanceModel `tfsdk:"maintenance"`
	ErrorPages   types.Map         `tfsdk:"error_pages"`
	SleepAfter   types.String      `tfsdk:"sleep_after"`
	Mode         types.String      `tfsdk:"mode"`
	StartTimeout types.String      `tfsdk:"start_timeout"`
	Schedule     []scheduleModel   `tfsdk:"schedule"`
	ScheduleTZ   types.String      `tfsdk:"schedule_time_zone"`
	RateLimit    *rateLimitModel   `tfsdk:"rate_limit"`
	WAF          *wafModel         `tfsdk:"waf"`
	Headers      *headersModel     `tfsdk:"headers"`
	CORS         *corsModel        `tfsdk:"cors"`
	Cache        *cacheModel       `tfsdk:"cache"`
	Geo          *geoModel         `tfsdk:"geo"`
	Limits       *limitsModel      `tfsdk:"limits"`
	ClientAuth   *clientAuthModel  `tfsdk:"client_auth"`
	Redirects    []redirectModel   `tfsdk:"redirects"`
	Rewrites     []rewriteModel    `tfsdk:"rewrites"`
	SignIn       *signInModel      `tfsdk:"sign_in"`
	Placement    *placementModel   `tfsdk:"placement"`
	Verify       *verifyModel      `tfsdk:"verify"`
	SLO          *sloModel         `tfsdk:"slo"`
	DependsOn    []dependsModel    `tfsdk:"depends_on"`
	Metrics      *metricsModel     `tfsdk:"metrics"`
	Files        []fileModel       `tfsdk:"files"`
	Health       *healthModel      `tfsdk:"health"`
	Sidecars     []sidecarModel    `tfsdk:"sidecars"`
	ExtraPorts   []extraPortModel  `tfsdk:"extra_ports"`
	Env          types.Map         `tfsdk:"env"`
	Container    *containerModel   `tfsdk:"container"`
}

// fileModel: a config file written into the service's containers.
type fileModel struct {
	Path    types.String `tfsdk:"path"`
	Content types.String `tfsdk:"content"`
	Mode    types.String `tfsdk:"mode"`
	Secret  types.Bool   `tfsdk:"secret"`
}

type apiFile struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
}

func filesBody(fs []fileModel) []map[string]any {
	var out []map[string]any
	for _, f := range fs {
		m := map[string]any{"path": f.Path.ValueString(), "content": f.Content.ValueString()}
		if f.Mode.ValueString() != "" {
			m["mode"] = f.Mode.ValueString()
		}
		if f.Secret.ValueBool() {
			m["secret"] = true
		}
		out = append(out, m)
	}
	return out
}

// filesState: a secret file's content is never returned, so the
// configured one stays in the state.
func filesState(as []apiFile, prior []fileModel) []fileModel {
	var out []fileModel
	for i, f := range as {
		p := fileModel{Content: types.StringNull(), Mode: types.StringNull(), Secret: types.BoolNull()}
		if i < len(prior) && prior[i].Path.ValueString() == f.Path {
			p = prior[i]
		}
		fm := fileModel{Path: types.StringValue(f.Path), Content: optString(f.Content, p.Content),
			Mode: optString(f.Mode, p.Mode), Secret: optBool(f.Secret, p.Secret)}
		if f.Secret {
			fm.Content = p.Content
		}
		out = append(out, fm)
	}
	if len(out) == 0 && prior != nil {
		out = []fileModel{}
	}
	return out
}

// metricsModel: a Prometheus endpoint the cluster's Prometheus scrapes.
type metricsModel struct {
	Port     types.Int64  `tfsdk:"port"`
	Path     types.String `tfsdk:"path"`
	Interval types.String `tfsdk:"interval"`
}

type apiMetrics struct {
	Port     int64  `json:"port,omitempty"`
	Path     string `json:"path,omitempty"`
	Interval string `json:"interval,omitempty"`
}

func metricsBody(m *metricsModel) map[string]any {
	out := map[string]any{}
	if m.Port.ValueInt64() != 0 {
		out["port"] = m.Port.ValueInt64()
	}
	for k, x := range map[string]types.String{"path": m.Path, "interval": m.Interval} {
		if x.ValueString() != "" {
			out[k] = x.ValueString()
		}
	}
	return out
}

// metricsState keeps the prior spelling of unset optional fields.
func metricsState(a *apiMetrics, prior *metricsModel) *metricsModel {
	if a == nil {
		return nil
	}
	p := prior
	if p == nil {
		p = &metricsModel{Port: types.Int64Null(), Path: types.StringNull(), Interval: types.StringNull()}
	}
	return &metricsModel{Port: optInt(a.Port, p.Port), Path: optString(a.Path, p.Path), Interval: optString(a.Interval, p.Interval)}
}

// dependsModel: a service, another app's service or a linked database
// the service waits for.
type dependsModel struct {
	App       types.String `tfsdk:"app"`
	Service   types.String `tfsdk:"service"`
	Database  types.String `tfsdk:"addon"`
	Condition types.String `tfsdk:"condition"`
}

type apiDepends struct {
	App       string `json:"app,omitempty"`
	Service   string `json:"service,omitempty"`
	Database  string `json:"addon,omitempty"`
	Condition string `json:"condition,omitempty"`
}

func dependsBody(ds []dependsModel) []map[string]any {
	var out []map[string]any
	for _, d := range ds {
		m := map[string]any{}
		for k, x := range map[string]types.String{"app": d.App, "service": d.Service, "addon": d.Database, "condition": d.Condition} {
			if x.ValueString() != "" {
				m[k] = x.ValueString()
			}
		}
		out = append(out, m)
	}
	return out
}

// dependsState keeps the prior spelling of unset optional fields.
func dependsState(as []apiDepends, prior []dependsModel) []dependsModel {
	var out []dependsModel
	for i, d := range as {
		p := dependsModel{App: types.StringNull(), Service: types.StringNull(), Database: types.StringNull(), Condition: types.StringNull()}
		if i < len(prior) {
			p = prior[i]
		}
		out = append(out, dependsModel{App: optString(d.App, p.App), Service: optString(d.Service, p.Service), Database: optString(d.Database, p.Database), Condition: optString(d.Condition, p.Condition)})
	}
	if len(out) == 0 && prior != nil {
		out = []dependsModel{}
	}
	return out
}

// sloModel: service level objectives measured at the edge.
type sloModel struct {
	Window            types.String  `tfsdk:"window"`
	Availability      types.Float64 `tfsdk:"availability"`
	LatencyPercentile types.Float64 `tfsdk:"latency_percentile"`
	LatencyMs         types.Int64   `tfsdk:"latency_ms"`
}

type apiSLO struct {
	Window       string  `json:"window,omitempty"`
	Availability float64 `json:"availability,omitempty"`
	Latency      *struct {
		Percentile float64 `json:"percentile"`
		Ms         int64   `json:"ms"`
	} `json:"latency,omitempty"`
}

func sloBody(o *sloModel) map[string]any {
	m := map[string]any{}
	if o.Window.ValueString() != "" {
		m["window"] = o.Window.ValueString()
	}
	if o.Availability.ValueFloat64() != 0 {
		m["availability"] = o.Availability.ValueFloat64()
	}
	if o.LatencyMs.ValueInt64() != 0 || o.LatencyPercentile.ValueFloat64() != 0 {
		m["latency"] = map[string]any{"percentile": o.LatencyPercentile.ValueFloat64(), "ms": o.LatencyMs.ValueInt64()}
	}
	return m
}

// sloState keeps the prior spelling of unset optional fields.
func sloState(a *apiSLO, prior *sloModel) *sloModel {
	if a == nil {
		return nil
	}
	p := prior
	if p == nil {
		p = &sloModel{Window: types.StringNull(), Availability: types.Float64Null(), LatencyPercentile: types.Float64Null(), LatencyMs: types.Int64Null()}
	}
	m := &sloModel{Window: optString(a.Window, p.Window), Availability: types.Float64Null(), LatencyPercentile: types.Float64Null(), LatencyMs: types.Int64Null()}
	if a.Availability != 0 {
		m.Availability = types.Float64Value(a.Availability)
	}
	if a.Latency != nil {
		m.LatencyPercentile = types.Float64Value(a.Latency.Percentile)
		m.LatencyMs = types.Int64Value(a.Latency.Ms)
	}
	return m
}

// verifyModel: checks after a deploy, with a rollback when they fail.
type verifyModel struct {
	Path      types.String       `tfsdk:"path"`
	Status    types.Int64        `tfsdk:"status"`
	Body      types.String       `tfsdk:"body"`
	For       types.String       `tfsdk:"for"`
	Every     types.String       `tfsdk:"every"`
	Failures  types.Int64        `tfsdk:"failures"`
	OnFailure types.String       `tfsdk:"on_failure"`
	Alerts    *verifyAlertsModel `tfsdk:"alerts"`
}

// verifyAlertsModel: roll back when the app's alerts fire after a deploy.
type verifyAlertsModel struct {
	Window types.String `tfsdk:"window"`
	Kinds  types.List   `tfsdk:"kinds"`
	Action types.String `tfsdk:"action"`
}

type apiVerifyAlerts struct {
	Window string   `json:"window,omitempty"`
	Kinds  []string `json:"kinds,omitempty"`
	Action string   `json:"action,omitempty"`
}

type apiVerify struct {
	Path      string           `json:"path,omitempty"`
	Status    int64            `json:"status,omitempty"`
	Body      string           `json:"body,omitempty"`
	For       string           `json:"for,omitempty"`
	Every     string           `json:"every,omitempty"`
	Failures  int64            `json:"failures,omitempty"`
	OnFailure string           `json:"on_failure,omitempty"`
	Alerts    *apiVerifyAlerts `json:"alerts,omitempty"`
}

func verifyBody(v *verifyModel) map[string]any {
	m := map[string]any{}
	if va := v.Alerts; va != nil {
		am := map[string]any{}
		for k, x := range map[string]types.String{"window": va.Window, "action": va.Action} {
			if x.ValueString() != "" {
				am[k] = x.ValueString()
			}
		}
		if l := strList(context.Background(), va.Kinds); len(l) > 0 {
			am["kinds"] = l
		}
		m["alerts"] = am
	}
	for k, x := range map[string]types.String{"path": v.Path, "body": v.Body, "for": v.For, "every": v.Every, "on_failure": v.OnFailure} {
		if x.ValueString() != "" {
			m[k] = x.ValueString()
		}
	}
	for k, x := range map[string]types.Int64{"status": v.Status, "failures": v.Failures} {
		if x.ValueInt64() != 0 {
			m[k] = x.ValueInt64()
		}
	}
	return m
}

// verifyState keeps the prior spelling of unset optional fields.
func verifyState(a *apiVerify, prior *verifyModel) *verifyModel {
	if a == nil {
		return nil
	}
	p := prior
	if p == nil {
		p = &verifyModel{Path: types.StringNull(), Status: types.Int64Null(), Body: types.StringNull(), For: types.StringNull(), Every: types.StringNull(), Failures: types.Int64Null(), OnFailure: types.StringNull()}
	}
	return &verifyModel{Path: optString(a.Path, p.Path), Status: optInt(a.Status, p.Status), Body: optString(a.Body, p.Body),
		For: optString(a.For, p.For), Every: optString(a.Every, p.Every), Failures: optInt(a.Failures, p.Failures), OnFailure: optString(a.OnFailure, p.OnFailure),
		Alerts: verifyAlertsState(a.Alerts, p.Alerts)}
}

func verifyAlertsState(a *apiVerifyAlerts, prior *verifyAlertsModel) *verifyAlertsModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &verifyAlertsModel{Window: types.StringNull(), Kinds: types.ListNull(types.StringType), Action: types.StringNull()}
	}
	return &verifyAlertsModel{Window: optString(a.Window, prior.Window), Kinds: listOf(a.Kinds, prior.Kinds), Action: optString(a.Action, prior.Action)}
}

// placementModel: the node pool a service (or database) runs in.
type placementModel struct {
	Pool   types.String `tfsdk:"pool"`
	Prefer types.Bool   `tfsdk:"prefer"`
	Spread types.String `tfsdk:"spread"`
}

type apiPlacement struct {
	Pool   string `json:"pool,omitempty"`
	Prefer bool   `json:"prefer,omitempty"`
	Spread string `json:"spread,omitempty"`
}

func placementBody(p *placementModel) map[string]any {
	m := map[string]any{"pool": p.Pool.ValueString(), "prefer": p.Prefer.ValueBool()}
	if v := p.Spread.ValueString(); v != "" {
		m["spread"] = v
	}
	return m
}

// placementState keeps the prior spelling of unset optional fields.
func placementState(a *apiPlacement, prior *placementModel) *placementModel {
	if a == nil {
		return nil
	}
	m := &placementModel{Pool: optString(a.Pool, types.StringNull()), Prefer: types.BoolNull(), Spread: optString(a.Spread, types.StringNull())}
	if prior != nil {
		m.Pool, m.Spread = optString(a.Pool, prior.Pool), optString(a.Spread, prior.Spread)
		m.Prefer = prior.Prefer
	}
	if a.Prefer || !m.Prefer.IsNull() {
		m.Prefer = types.BoolValue(a.Prefer)
	}
	return m
}

func placementSchema(spread bool) schema.SingleNestedAttribute {
	attrs := map[string]schema.Attribute{
		"pool":   schema.StringAttribute{Optional: true, Description: "A Nomad node pool (bootstrap.sh --node-pool, autoscaling groups); default: the default pool."},
		"prefer": schema.BoolAttribute{Optional: true, Description: "Run in the pool when it has room, else in the default pool (instead of requiring it)."},
	}
	attrs["spread"] = schema.StringAttribute{Optional: true, Description: "How instances spread: over nodes (default), \"none\", or a node meta key such as zone."}
	if !spread {
		attrs["spread"] = schema.StringAttribute{Optional: true, Description: "Not for databases (members each have their node)."}
	}
	return schema.SingleNestedAttribute{Optional: true, Description: "Where it runs (docs: Placement).", Attributes: attrs}
}

// scheduleModel: an entry of a service's scaling schedule.
type scheduleModel struct {
	Cron  types.String `tfsdk:"cron"`
	Count types.Int64  `tfsdk:"count"`
	Min   types.Int64  `tfsdk:"min"`
	Max   types.Int64  `tfsdk:"max"`
}

// rateLimitModel: requests per client IP at the edge.
type rateLimitModel struct {
	Requests types.Int64  `tfsdk:"requests"`
	Per      types.String `tfsdk:"per"`
	Paths    types.List   `tfsdk:"paths"`
}

// signInModel: flotila's own sign-in in front of the service.
type signInModel struct {
	Teams types.List `tfsdk:"teams"`
	Users types.List `tfsdk:"users"`
}

type apiSignIn struct {
	Teams []string `json:"teams,omitempty"`
	Users []string `json:"users,omitempty"`
}

func signInBody(ctx context.Context, m *signInModel) map[string]any {
	out := map[string]any{}
	if t := strList(ctx, m.Teams); len(t) > 0 {
		out["teams"] = t
	}
	if u := strList(ctx, m.Users); len(u) > 0 {
		out["users"] = u
	}
	return out
}

func signInState(a *apiSignIn, prior *signInModel) *signInModel {
	if a == nil {
		return nil
	}
	m := &signInModel{Teams: listOf(a.Teams, types.ListNull(types.StringType)), Users: listOf(a.Users, types.ListNull(types.StringType))}
	if prior != nil {
		m.Teams, m.Users = listOf(a.Teams, prior.Teams), listOf(a.Users, prior.Users)
	}
	return m
}

// wafModel: the OWASP Core Rule Set at the edge.
type wafModel struct {
	Mode     types.String `tfsdk:"mode"`
	Paranoia types.Int64  `tfsdk:"paranoia"`
	Exclude  types.List   `tfsdk:"exclude"`
}

type apiWAF struct {
	Mode     string  `json:"mode"`
	Paranoia int64   `json:"paranoia,omitempty"`
	Exclude  []int64 `json:"exclude,omitempty"`
}

func wafBody(ctx context.Context, w *wafModel) map[string]any {
	m := map[string]any{"mode": w.Mode.ValueString()}
	if w.Paranoia.ValueInt64() != 0 {
		m["paranoia"] = w.Paranoia.ValueInt64()
	}
	var ids []int64
	if !w.Exclude.IsNull() && !w.Exclude.IsUnknown() {
		w.Exclude.ElementsAs(ctx, &ids, false)
	}
	if len(ids) > 0 {
		m["exclude"] = ids
	}
	return m
}

// wafState keeps the prior spelling: unset paranoia, and the excluded
// rules in the configured order (the API sorts them).
func wafState(ctx context.Context, a *apiWAF, prior *wafModel) *wafModel {
	if a == nil {
		return nil
	}
	m := &wafModel{Mode: types.StringValue(a.Mode), Paranoia: types.Int64Null(), Exclude: types.ListNull(types.Int64Type)}
	if prior != nil && strings.EqualFold(prior.Mode.ValueString(), a.Mode) {
		m.Mode = prior.Mode
	}
	if a.Paranoia != 0 {
		m.Paranoia = types.Int64Value(a.Paranoia)
	} else if prior != nil && prior.Paranoia.ValueInt64() == 1 {
		m.Paranoia = prior.Paranoia
	}
	if len(a.Exclude) > 0 {
		var had []int64
		if prior != nil && !prior.Exclude.IsNull() {
			prior.Exclude.ElementsAs(ctx, &had, false)
		}
		got := slices.Clone(a.Exclude)
		if want := slices.Compact(slices.Sorted(slices.Values(had))); slices.Equal(want, got) {
			m.Exclude = prior.Exclude
		} else {
			m.Exclude, _ = types.ListValueFrom(ctx, types.Int64Type, got)
		}
	} else if prior != nil && !prior.Exclude.IsNull() {
		m.Exclude = prior.Exclude // [] stays []
	}
	return m
}

// maintenanceModel: the edge answers with a maintenance page while enabled.
type maintenanceModel struct {
	Enabled  types.Bool   `tfsdk:"enabled"`
	Message  types.String `tfsdk:"message"`
	AllowIPs types.List   `tfsdk:"allow_ips"`
}

// basicAuthModel: the password stays in the state as configured; the API
// keeps only its bcrypt hash (the same password keeps the same hash).
type basicAuthModel struct {
	User         types.String `tfsdk:"user"`
	Password     types.String `tfsdk:"password"`
	PasswordHash types.String `tfsdk:"password_hash"`
}

// autoscaleModel: the Nomad Autoscaler sets the count between min and max.
type autoscaleModel struct {
	Min      types.Int64       `tfsdk:"min"`
	Max      types.Int64       `tfsdk:"max"`
	CPU      types.Int64       `tfsdk:"cpu_percent"`
	Memory   types.Int64       `tfsdk:"memory_percent"`
	RPS      types.Float64     `tfsdk:"requests_per_second"`
	Cooldown types.Int64       `tfsdk:"cooldown_seconds"`
	Metric   *scaleMetricModel `tfsdk:"metric"`
}

// scaleMetricModel: a target on one of the app's metrics or a queue's depth.
type scaleMetricModel struct {
	Target types.Float64    `tfsdk:"target"`
	Query  *scaleQueryModel `tfsdk:"query"`
	Queue  *scaleQueueModel `tfsdk:"queue"`
}

type scaleQueryModel struct {
	Metric   types.String  `tfsdk:"metric"`
	Func     types.String  `tfsdk:"func"`
	Quantile types.Float64 `tfsdk:"quantile"`
	Window   types.Int64   `tfsdk:"window_seconds"`
	Service  types.String  `tfsdk:"service"`
	Labels   types.Map     `tfsdk:"labels"`
}

type scaleQueueModel struct {
	Database types.String `tfsdk:"addon"`
	Name     types.String `tfsdk:"name"`
}

// scaleMetricJSON is autoscale.metric in the API.
type scaleMetricJSON struct {
	Target float64 `json:"target"`
	Query  *struct {
		Metric   string            `json:"metric"`
		Func     string            `json:"func"`
		Quantile float64           `json:"quantile,omitempty"`
		Window   int64             `json:"window_seconds,omitempty"`
		Service  string            `json:"service,omitempty"`
		Labels   map[string]string `json:"labels,omitempty"`
	} `json:"query,omitempty"`
	Queue *struct {
		Database string `json:"addon"`
		Name     string `json:"name"`
	} `json:"queue,omitempty"`
}

// scaleMetricBody is a metric target for the API.
func scaleMetricBody(ctx context.Context, m *scaleMetricModel) map[string]any {
	out := map[string]any{"target": m.Target.ValueFloat64()}
	if q := m.Query; q != nil {
		qm := map[string]any{"metric": q.Metric.ValueString(), "func": q.Func.ValueString()}
		if !q.Quantile.IsNull() && !q.Quantile.IsUnknown() {
			qm["quantile"] = q.Quantile.ValueFloat64()
		}
		if p := intPtr(q.Window); p != nil {
			qm["window_seconds"] = *p
		}
		if v := q.Service.ValueString(); v != "" {
			qm["service"] = v
		}
		if v := strMap(ctx, q.Labels); len(v) > 0 {
			qm["labels"] = v
		}
		out["query"] = qm
	}
	if q := m.Queue; q != nil {
		out["queue"] = map[string]any{"addon": q.Database.ValueString(), "name": q.Name.ValueString()}
	}
	return out
}

// scaleMetricModelOf reads a metric target back (prior: the plan's).
func scaleMetricModelOf(m *scaleMetricJSON, prior *scaleMetricModel) *scaleMetricModel {
	if m == nil {
		return nil
	}
	out := &scaleMetricModel{Target: types.Float64Value(m.Target)}
	if q := m.Query; q != nil {
		pq := &scaleQueryModel{Quantile: types.Float64Null(), Window: types.Int64Null(), Service: types.StringNull(), Labels: types.MapNull(types.StringType)}
		if prior != nil && prior.Query != nil {
			pq = prior.Query
		}
		qm := &scaleQueryModel{Metric: types.StringValue(q.Metric), Func: types.StringValue(q.Func), Quantile: types.Float64Null(),
			Window: optInt(q.Window, pq.Window), Service: optString(q.Service, pq.Service), Labels: mapOf(q.Labels, pq.Labels)}
		if q.Quantile != 0 {
			qm.Quantile = types.Float64Value(q.Quantile)
		}
		out.Query = qm
	}
	if q := m.Queue; q != nil {
		out.Queue = &scaleQueueModel{Database: types.StringValue(q.Database), Name: types.StringValue(q.Name)}
	}
	return out
}

type appModel struct {
	ID             types.String              `tfsdk:"id"`
	Project        types.String              `tfsdk:"project"`
	Environment    types.String              `tfsdk:"environment"`
	Name           types.String              `tfsdk:"name"`
	Image          types.String              `tfsdk:"image"`
	Source         *sourceModel              `tfsdk:"source"`
	Env            types.Map                 `tfsdk:"env"`
	Labels         types.Map                 `tfsdk:"labels"`
	EnvGroups      types.List                `tfsdk:"env_groups"`
	SecretKeys     types.List                `tfsdk:"secret_keys"`
	NotSecretKeys  types.List                `tfsdk:"not_secret_keys"`
	EnvSchema      map[string]envSchemaModel `tfsdk:"env_schema"`
	Databases      []linkModel               `tfsdk:"addons"`
	Services       []serviceModel            `tfsdk:"services"`
	WaitForHealthy types.Bool                `tfsdk:"wait_for_healthy"`
	Backup         *backupModel              `tfsdk:"backup"`
	DeployKey      types.String              `tfsdk:"deploy_key"`
}

type backupModel struct {
	Kind      types.String `tfsdk:"kind"`
	Schedule  types.String `tfsdk:"schedule"`
	KeepDaily types.Int64  `tfsdk:"keep_daily"`
	Source    types.String `tfsdk:"source"`
	Drill     types.String `tfsdk:"drill_schedule"`
}

type apiApp struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Image       string `json:"image"`
	Source      *struct {
		Repo         string            `json:"repo"`
		Ref          string            `json:"ref,omitempty"`
		Dockerfile   string            `json:"dockerfile,omitempty"`
		Context      string            `json:"context,omitempty"`
		ConfigPath   string            `json:"config_path,omitempty"`
		GitHub       string            `json:"github,omitempty"`
		Git          string            `json:"git,omitempty"`
		Upload       bool              `json:"upload,omitempty"`
		Cache        *bool             `json:"cache,omitempty"`
		KeepImages   int64             `json:"keep_images,omitempty"`
		BuildArgs    map[string]string `json:"build_args,omitempty"`
		BuildSecrets []string          `json:"build_secrets,omitempty"`
		Platforms    []string          `json:"platforms,omitempty"`
		WatchPaths   []string          `json:"watch_paths,omitempty"`
		FromApp      string            `json:"from_app,omitempty"`
		BaseUpdates  string            `json:"base_updates,omitempty"`
		SecretScan   *struct {
			Mode   string   `json:"mode,omitempty"`
			Ignore []string `json:"ignore,omitempty"`
		} `json:"secret_scan,omitempty"`
		KnownHosts string `json:"known_hosts,omitempty"`
	} `json:"source,omitempty"`
	Labels        map[string]string           `json:"labels,omitempty"`
	EnvGroups     []string                    `json:"env_groups,omitempty"`
	SecretKeys    []string                    `json:"secret_keys,omitempty"`
	NotSecretKeys []string                    `json:"not_secret_keys,omitempty"`
	EnvSchema     map[string]*apiEnvSchemaKey `json:"env_schema,omitempty"`
	Backup        *struct {
		Kind      string `json:"kind"`
		Schedule  string `json:"schedule"`
		KeepDaily int64  `json:"keep_daily"`
		Drill     *struct {
			Schedule string `json:"schedule"`
		} `json:"drill,omitempty"`
	} `json:"backup,omitempty"`
	Databases []struct {
		DB       string            `json:"addon"`
		Env      string            `json:"env,omitempty"`
		EnvParts map[string]string `json:"env_parts,omitempty"`
		Replica  bool              `json:"replica,omitempty"`
		Pooled   bool              `json:"pooled,omitempty"`
		Role     string            `json:"role,omitempty"`
		Database string            `json:"database,omitempty"`
	} `json:"addons,omitempty"`
	Services []struct {
		Name       string        `json:"name"`
		Command    []string      `json:"command,omitempty"`
		Entrypoint []string      `json:"entrypoint,omitempty"`
		Port       int64         `json:"port,omitempty"`
		Domains    []string      `json:"domains,omitempty"`
		Health     string        `json:"health_path,omitempty"`
		Count      int64         `json:"count"`
		CPU        int64         `json:"cpu,omitempty"`
		MemoryMB   int64         `json:"memory_mb,omitempty"`
		MemMaxMB   int64         `json:"memory_max_mb,omitempty"`
		GPU        *apiGPU       `json:"gpu,omitempty"`
		DiskMB     int64         `json:"disk_mb,omitempty"`
		AutoSize   *apiAutoSize  `json:"auto_size,omitempty"`
		Shutdown   *apiShutdown  `json:"shutdown,omitempty"`
		Container  *apiContainer `json:"container,omitempty"`
		Volumes    []struct {
			Name     string `json:"name"`
			Path     string `json:"path"`
			UID      int64  `json:"uid,omitempty"`
			Seed     bool   `json:"seed,omitempty"`
			From     string `json:"from,omitempty"`
			Storage  string `json:"storage,omitempty"`
			ReadOnly bool   `json:"read_only,omitempty"`
			SizeGB   int64  `json:"size_gb,omitempty"`
		} `json:"volumes,omitempty"`
		BasicAuth []struct {
			User string `json:"user"`
			Hash string `json:"password_hash"`
		} `json:"basic_auth,omitempty"`
		AllowIPs     []string `json:"allow_ips,omitempty"`
		RedirectFrom []string `json:"redirect_from,omitempty"`
		TCPPort      int64    `json:"tcp_port,omitempty"`
		UDPPort      int64    `json:"udp_port,omitempty"`
		SleepAfter   string   `json:"sleep_after,omitempty"`
		Mode         string   `json:"mode,omitempty"`
		Path         string   `json:"path,omitempty"`
		Concurrent   bool     `json:"concurrent_volumes,omitempty"`
		StripPrefix  bool     `json:"strip_prefix,omitempty"`
		StartTimeout string   `json:"start_timeout,omitempty"`
		Schedule     []struct {
			Cron  string `json:"cron"`
			Count *int64 `json:"count,omitempty"`
			Min   int64  `json:"min,omitempty"`
			Max   int64  `json:"max,omitempty"`
		} `json:"schedule,omitempty"`
		ScheduleTZ string         `json:"schedule_time_zone,omitempty"`
		Placement  *apiPlacement  `json:"placement,omitempty"`
		Verify     *apiVerify     `json:"verify,omitempty"`
		SLO        *apiSLO        `json:"slo,omitempty"`
		DependsOn  []apiDepends   `json:"depends_on,omitempty"`
		Metrics    *apiMetrics    `json:"metrics,omitempty"`
		Files      []apiFile      `json:"files,omitempty"`
		Sidecars   []apiSidecar   `json:"sidecars,omitempty"`
		ExtraPorts []apiExtraPort `json:"extra_ports,omitempty"`
		Check      *apiHealth     `json:"health,omitempty"`
		WAF        *apiWAF        `json:"waf,omitempty"`
		Headers    *apiHeaders    `json:"headers,omitempty"`
		CORS       *apiCORS       `json:"cors,omitempty"`
		Cache      *apiCache      `json:"cache,omitempty"`
		Geo        *apiGeo        `json:"geo,omitempty"`
		Limits     *apiLimits     `json:"limits,omitempty"`
		ClientAuth *apiClientAuth `json:"client_auth,omitempty"`
		Redirects  []apiRedirect  `json:"redirects,omitempty"`
		Rewrites   []apiRewrite   `json:"rewrites,omitempty"`
		SignIn     *apiSignIn     `json:"sign_in,omitempty"`
		RateLimit  *struct {
			Requests int64    `json:"requests"`
			Per      string   `json:"per"`
			Paths    []string `json:"paths,omitempty"`
		} `json:"rate_limit,omitempty"`
		Maintenance *struct {
			Enabled  bool     `json:"enabled"`
			Message  string   `json:"message"`
			AllowIPs []string `json:"allow_ips"`
		} `json:"maintenance,omitempty"`
		ErrorPages map[string]string `json:"error_pages,omitempty"`
		Autoscale  *struct {
			Min      int64            `json:"min"`
			Max      int64            `json:"max"`
			CPU      int64            `json:"cpu_percent,omitempty"`
			Memory   int64            `json:"memory_percent,omitempty"`
			RPS      float64          `json:"requests_per_second,omitempty"`
			Cooldown int64            `json:"cooldown_seconds,omitempty"`
			Metric   *scaleMetricJSON `json:"metric,omitempty"`
		} `json:"autoscale,omitempty"`
	} `json:"services"`
}

func (r *appResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app"
}

func (r *appResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepInt := []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
	keepStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	attrs := idAttrs("App")
	attrs["image"] = schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepStr,
		Description: "Image to run, e.g. ghost:5.120-alpine. With source, flotila builds it and this is the last build."}
	attrs["deploy_key"] = schema.StringAttribute{Computed: true,
		Description: "Git over SSH (source.repo git@host:org/repo.git): the app's deploy key, an ed25519 public key to add to the repository with read access (e.g. a github_repository_deploy_key). The private half never leaves the build job's variable. Empty for other sources."}
	attrs["source"] = schema.SingleNestedAttribute{Optional: true, Description: "Build from a git repository (needs FLOTILA_REGISTRY).",
		Attributes: map[string]schema.Attribute{
			"repo":        schema.StringAttribute{Optional: true, Description: "https URL, or an SSH address (git@host:org/repo.git or ssh://git@host:port/path) cloned with the app's own deploy key (the deploy_key attribute) (required unless upload or from_app)."},
			"known_hosts": schema.StringAttribute{Optional: true, Description: "SSH repositories: the git host's keys as known_hosts lines (ssh-keyscan host). Unset: the first fetch pins the key the host presents. Host key checking is always strict."},
			"upload":      schema.BoolAttribute{Optional: true, Description: "No repository: the app is built only from directories uploaded with flotila deploy -dir."},
			"from_app":    schema.StringAttribute{Optional: true, Description: "The ID of a git app of the same project (<project>--<environment>--<name>) whose builds this app deploys: no repository and no builds of its own, every other source attribute left out. Each successful build of that app is deployed here too (freezes and approvals apply)."},
			"ref":         schema.StringAttribute{Optional: true, Description: "Branch, tag or commit (default main)."},
			"cache":       schema.BoolAttribute{Optional: true, Description: "Builds reuse the BuildKit cache stored in the build registry (default true); false builds every layer each time."},
			"keep_images": schema.Int64Attribute{Optional: true, Description: "Newest build images kept in the build registry (1-1000; default: the cluster's, 20). Images in use (the current one, deploys of the rollback window, running allocations) are always kept."},
			"watch_paths": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Glob patterns relative to the repository root (`**` for any directories, `!` in front excludes, e.g. [\"services/api/**\", \"!**/*.md\"]): a push builds only when one of its changed files matches. Empty: every push builds. Manual builds and deploy hooks always build."},
			"build_args": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				Description: "Plain build arguments (name = value): --build-arg for a Dockerfile, variables of the Railpack plan. Shown in deploy diffs; use build_secrets for credentials."},
			"build_secrets": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Names of the app's env keys given to the build as BuildKit secrets (RUN --mount=type=secret,id=NAME): never in the image, the job or the build log."},
			"platforms": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Build a multi-platform image (an image index) for these platforms, at most 4 of linux/amd64, linux/arm64, linux/arm/v7, linux/arm/v6, linux/386, linux/ppc64le, linux/s390x, linux/riscv64; the app then runs only on nodes of their architectures. Platforms the build node does not run natively need QEMU binfmt handlers on it. Empty: the build node's platform."},
			"dockerfile":  schema.StringAttribute{Optional: true},
			"context":     schema.StringAttribute{Optional: true, Description: "Subdirectory."},
			"secret_scan": schema.StringAttribute{Optional: true, Description: "Secret scanning of each build (the checked-out tree, before it builds): warn (default: findings reported, the secrets_found event), block (a finding fails the build) or off. Findings show a hash and the first 4 characters, never the value."},
			"secret_scan_ignore": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Paths (globs: `**`, `*`, `?`; without `/` in any directory, `dir/` a directory's files) left out of the secret scan, and findings' hashes (16 hex digits) that are not reported. At most 100."},
			"base_updates": schema.StringAttribute{Optional: true, Description: "What a newer digest of a base image (a FROM of the Dockerfile, recorded by each build) does: off (default), notify (the base_image_updated event) or rebuild (also starts a build of ref, at most once a day)."},
			"config_path":  schema.StringAttribute{Optional: true, Description: "A file in the repository (e.g. flotila.yaml) whose services, cron, release and env are applied with each build. Leave what it sets out of this resource, or plans will show the difference."},
			"token":        schema.StringAttribute{Optional: true, Sensitive: true, Description: "For private repositories; write-only. Not with github."},
			"github":       schema.StringAttribute{Optional: true, Description: "Name of a GitHub App connection (System → GitHub): builds get a short-lived token for the repository, pushes build and pull requests get previews without a webhook per app."},
			"git":          schema.StringAttribute{Optional: true, Description: "Name of a GitLab or Gitea/Forgejo connection (System → Git connections): builds clone with its token, flotila adds the repository's webhook, merge/pull requests get previews."},
		}}
	attrs["env"] = schema.MapAttribute{Optional: true, Sensitive: true, ElementType: types.StringType,
		Description: "Environment variables. flotila never returns values: a refresh detects added or removed keys, not changed values."}
	attrs["backup"] = schema.SingleNestedAttribute{Optional: true, Description: "Periodic restic backup of the app's data into the cluster's backup repository.",
		Attributes: map[string]schema.Attribute{
			"kind":       schema.StringAttribute{Required: true, Description: "volumes (every service volume), postgres (an external database at source) or volume (a host path at source)."},
			"schedule":   schema.StringAttribute{Required: true, Description: "Cron expression, e.g. 0 3 * * *."},
			"keep_daily": schema.Int64Attribute{Optional: true, Computed: true, Description: "Daily snapshots to keep (default 14).", PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"source":     schema.StringAttribute{Optional: true, Sensitive: true, Description: "postgres: the database URL; volume: the host path. Write-only. Not with volumes."},
			"drill_schedule": schema.StringAttribute{Optional: true,
				Description: "kind volumes: cron for restore drills (restore each service's latest snapshot into a scratch directory and compare it with the snapshot)."},
		}}
	attrs["env_groups"] = schema.ListAttribute{Optional: true, ElementType: types.StringType,
		Description: "Env groups the app takes (flotila_env_group names), merged under its own env in this order; the environment's own group wins over a project-wide one of the same name."}
	attrs["secret_keys"] = schema.ListAttribute{Optional: true, ElementType: types.StringType,
		Description: "Env keys that are secrets whatever the project's secret patterns say (masked in output, stale secret reminders): KEY, or <service>:KEY for a service's own env."}
	attrs["not_secret_keys"] = schema.ListAttribute{Optional: true, ElementType: types.StringType,
		Description: "Env keys that are not secrets although the project's patterns name them or their value looks like a credential (no warning, not masked)."}
	attrs["env_schema"] = envSchemaSchema()
	attrs["labels"] = schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "Select apps for rollouts and watches."}
	attrs["addons"] = schema.ListNestedAttribute{Optional: true, Description: "Linked add-ons (databases, s3, nats, ...) of the same environment.",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"addon":     schema.StringAttribute{Required: true, Description: "Add-on ID (flotila_addon.x.id)."},
			"env":       schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepStr, Description: "URL variable (default DATABASE_URL / REDIS_URL)."},
			"env_parts": schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "Parts as variables: host, port, hostport, user, password, database → name."},
			"role": schema.StringAttribute{Optional: true,
				Description: "A database user of the app's own with these rights: owner (creates and changes tables; one per database), readwrite or readonly (postgres, mysql, mariadb; not with pooled). Unset: the database's shared user, or owner with database."},
			"database": schema.StringAttribute{Optional: true,
				Description: "A database of the app's own inside the add-on instead of its main one, made on the app's save (postgres, mysql, mariadb): lowercase letters, digits and _. Backups of the add-on hold it too."},
			"pooled": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Connect through the database's pooler (PgBouncer; a postgres database with pooler)."},
			"replica": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Connect to the database's streaming replicas (read-only; a postgres database with replicas) instead of the primary. Link the same database twice for both, e.g. env DATABASE_REPLICA_URL."},
		}}}
	attrs["services"] = schema.ListNestedAttribute{Required: true, Description: "One Nomad task group each: web with a port, or workers without.",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"name":          schema.StringAttribute{Required: true},
			"command":       schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Overrides the image's command."},
			"entrypoint":    schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Replaces the image's ENTRYPOINT (the image's CMD is dropped too, so command is all its arguments), e.g. [\"sh\", \"-c\"]. Release, runs and cron entries take the first service's."},
			"port":          schema.Int64Attribute{Optional: true, Description: "Container port; none for a worker."},
			"domains":       schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Domains the edge routes to the service. auto: a name under the cluster's apps domain, made by flotila."},
			"path":          schema.StringAttribute{Optional: true, Description: "A path prefix (e.g. /api) the service gets of its domains, which other services of the app or other apps of the project share at other paths; the longest matching prefix wins, a service without a path gets the rest. Not with sign_in, sleep_after, slo, redirect_from or autoscale requests_per_second."},
			"strip_prefix":  schema.BoolAttribute{Optional: true, Description: "Remove the path prefix before the request reaches the service (/api/users becomes /users; the prefix in X-Forwarded-Prefix)."},
			"health_path":   schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepStr, Description: "HTTP check path (default /); the short form of health. With health set it is ignored."},
			"health":        healthSchema(),
			"count":         schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt, Description: "Instances (default 2, or 1 with volumes). With autoscale: only the first deploy's."},
			"redirect_from": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Domains that redirect (308) to the first domain."},
			"allow_ips":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "IP addresses or CIDR ranges allowed at the edge; others get 403 (TCP: the connection is closed)."},
			"mode":          schema.StringAttribute{Optional: true, Description: "replicated (default: count instances spread over nodes) or global: one instance on every eligible node of the service's pool (a Nomad system job; log shippers, node exporters). Every service of an app has the same mode. A global service takes no count above 1, autoscale, schedule, sleep_after, canary or blue_green, verify, volumes, placement prefer or spread; it gets no host access."},
			"sleep_after":   schema.StringAttribute{Optional: true, Description: "Scale the service to 0 after this long without requests at the edge (e.g. 30m, 5m-168h); a request to one of its domains wakes it. Needs domains."},
			"start_timeout": schema.StringAttribute{Optional: true, Description: "How long an instance may take to become healthy, 1m-30m (default 3m; a first deploy gets at least 10m)."},
			"schedule": schema.ListNestedAttribute{Optional: true,
				Description: "Change the instance count at set times (cron, five fields); the entry whose time passed last is in force. With autoscale an entry sets min and max, or count 0 for no instance.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"cron":  schema.StringAttribute{Required: true, Description: "When the entry starts, e.g. \"0 20 * * 1-5\"."},
					"count": schema.Int64Attribute{Optional: true, Description: "Instances (without autoscale); with autoscale only 0."},
					"min":   schema.Int64Attribute{Optional: true, Description: "Autoscale minimum while the entry is in force."},
					"max":   schema.Int64Attribute{Optional: true, Description: "Autoscale maximum while the entry is in force."},
				}}},
			"schedule_time_zone": schema.StringAttribute{Optional: true, Description: "IANA time zone of the schedule (default UTC)."},
			"placement":          placementSchema(true),
			"depends_on": schema.ListNestedAttribute{Optional: true,
				Description: "Services of this app (with a port), services of other apps of the environment and linked databases this service waits for before it starts: a prestart task waits for their Consul service, up to the service's start_timeout (docs: Start order).",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"app":       schema.StringAttribute{Optional: true, Description: "Another app of the same environment, by name: the service then names one of its services (default: its first service with a port)."},
					"service":   schema.StringAttribute{Optional: true, Description: "A service of this app, or of app; set service, app or addon."},
					"addon":     schema.StringAttribute{Optional: true, Description: "A linked add-on, by its name in the environment (not the full ID)."},
					"condition": schema.StringAttribute{Optional: true, Description: "healthy (default: an instance passes its checks) or started (an instance is registered)."},
				}}},
			"sidecars":    sidecarsSchema(),
			"extra_ports": extraPortsSchema(),
			"env": schema.MapAttribute{Optional: true, Sensitive: true, ElementType: types.StringType,
				Description: "The service's own environment variables, over the app's env and env groups for this service only (e.g. a worker's QUEUE). Values may reference ${{app.KEY}}, ${{db.URL}} and ${{secret:store:path#key}}. flotila never returns values: a refresh detects added or removed keys, not changed values."},
			"files": schema.ListNestedAttribute{Optional: true,
				Description: "Config files written into the service's containers, read-only at their paths (at most 20, 32 KiB each, 48 KiB together). Content may reference ${{app.KEY}}, ${{db.URL}} and ${{secret:store:path#key}}; a change is a new deploy (docs: Config files).",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"path":    schema.StringAttribute{Required: true, Description: "Absolute path in the container, e.g. /etc/nginx/nginx.conf."},
					"content": schema.StringAttribute{Optional: true, Description: "The file's text. For a secret file write-only (the API never returns it): pass a sensitive value."},
					"mode":    schema.StringAttribute{Optional: true, Description: "Octal permissions (default 0644)."},
					"secret":  schema.BoolAttribute{Optional: true, Description: "The content is never shown again (API, exports, deploy diffs)."},
				}}},
			"metrics": schema.SingleNestedAttribute{Optional: true,
				Description: "A Prometheus endpoint of the service that the cluster's Prometheus scrapes, for charts and metric alert rules (docs: Custom app metrics).",
				Attributes: map[string]schema.Attribute{
					"port":     schema.Int64Attribute{Optional: true, Description: "The container port of the metrics; default the service's port (required for a worker)."},
					"path":     schema.StringAttribute{Optional: true, Description: "The path of the metrics; default /metrics."},
					"interval": schema.StringAttribute{Optional: true, Description: "Time between scrapes, 10s-5m (default 30s)."},
				}},
			"verify": schema.SingleNestedAttribute{Optional: true,
				Description: "After a deploy turns healthy, request a path on every new instance, round after round, for a window, and/or watch the app's alerts; too many failed rounds in a row, or an alert that fires, roll the app back to its previous config (docs: Deploy verification). A path needs port.",
				Attributes: map[string]schema.Attribute{
					"path":       schema.StringAttribute{Optional: true, Description: "The path to request, e.g. /healthz. Without it (alerts only) no requests are made."},
					"status":     schema.Int64Attribute{Optional: true, Description: "The status the response must have; default any 2xx or 3xx."},
					"body":       schema.StringAttribute{Optional: true, Description: "Text the response body must contain."},
					"for":        schema.StringAttribute{Optional: true, Description: "The verification window, 10s-30m (default 1m)."},
					"every":      schema.StringAttribute{Optional: true, Description: "Time between rounds, 2s-5m (default 10s)."},
					"failures":   schema.Int64Attribute{Optional: true, Description: "Failed rounds in a row that fail the deploy, 1-20 (default 3)."},
					"on_failure": schema.StringAttribute{Optional: true, Description: "rollback (default) or notify."},
					"alerts": schema.SingleNestedAttribute{Optional: true,
						Description: "Watch the app's alerts for a window after the deployment is healthy: one about the app or this service that starts firing in it, and was not pending or firing before the deploy, fails the deploy.",
						Attributes: map[string]schema.Attribute{
							"window": schema.StringAttribute{Optional: true, Description: "How long to watch, 1m-2h (default 10m)."},
							"kinds": schema.ListAttribute{Optional: true, ElementType: types.StringType,
								Description: "Alert kinds or rule names to watch (default error_rate, latency_high, crash_loop, service_down)."},
							"action": schema.StringAttribute{Optional: true, Description: "rollback (default) or notify."},
						}},
				}},
			"slo": schema.SingleNestedAttribute{Optional: true,
				Description: "Service level objectives measured at the edge, with error budget burn alerts slo_fast_burn and slo_slow_burn (docs: Service level objectives). Needs domains; availability, latency or both.",
				Attributes: map[string]schema.Attribute{
					"window":             schema.StringAttribute{Optional: true, Description: "The rolling window: 7d (default) or 28d."},
					"availability":       schema.Float64Attribute{Optional: true, Description: "Percent of requests not answered with 5xx, e.g. 99.9."},
					"latency_percentile": schema.Float64Attribute{Optional: true, Description: "The latency objective's percentile, e.g. 95 (with latency_ms)."},
					"latency_ms":         schema.Int64Attribute{Optional: true, Description: "The percentile's bound in ms: 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000 or 10000."},
				}},
			"waf": schema.SingleNestedAttribute{Optional: true,
				Description: "Web application firewall at the edge: the OWASP Core Rule Set through Coraza (docs: Edge, Web application firewall). Needs domains and edge image 2.11-5 or later.",
				Attributes: map[string]schema.Attribute{
					"mode":     schema.StringAttribute{Required: true, Description: "detect (log matches only) or block (403 once the anomaly score reaches the threshold)."},
					"paranoia": schema.Int64Attribute{Optional: true, Description: "The CRS paranoia level, 1 (default) to 4."},
					"exclude":  schema.ListAttribute{Optional: true, ElementType: types.Int64Type, Description: "Rule IDs to remove for this service, e.g. [942100]."},
				}},
			"headers":            headersSchema(),
			"cors":               corsSchema(),
			"cache":              cacheSchema(),
			"geo":                geoSchema(),
			"limits":             limitsSchema(),
			"client_auth":        clientAuthSchema(),
			"gpu":                gpuSchema(),
			"auto_size":          autoSizeSchema(),
			"shutdown":           shutdownSchema(),
			"container":          containerSchema(),
			"concurrent_volumes": schema.BoolAttribute{Optional: true, Description: "Several instances may use the service's volumes at once, on any nodes, so it can have a count above 1, autoscaling and canary deploys. Only with volumes on shared storage, and not for an app that keeps a database (SQLite) in them."},
			"disk_mb":            schema.Int64Attribute{Optional: true, Description: "MB of ephemeral disk per instance (Nomad's ephemeral_disk: scratch space and logs, lost when the instance moves), 10-1048576; default Nomad's 300."},
			"redirects":          redirectsSchema(),
			"rewrites":           rewritesSchema(),
			"sign_in": schema.SingleNestedAttribute{Optional: true,
				Description: "Only flotila users who can see the project get through the edge (flotila's sign-in, with 2FA and SSO); the app gets X-Flotila-User. An empty block lets every user of the project in. Not with basic_auth; needs domains (docs: Edge, Sign-in with flotila).",
				Attributes: map[string]schema.Attribute{
					"teams": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Only members of these teams (with users: either). Admins always pass."},
					"users": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Only these users (with teams: either)."},
				}},
			"rate_limit": schema.SingleNestedAttribute{Optional: true,
				Description: "Requests per client IP at the edge (each edge node counts on its own); over the limit: 429 with Retry-After. Needs domains.",
				Attributes: map[string]schema.Attribute{
					"requests": schema.Int64Attribute{Required: true, Description: "1-1000000."},
					"per":      schema.StringAttribute{Required: true, Description: "The window, whole seconds from 1s to 24h (e.g. 10s, 1m, 1h)."},
					"paths":    schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Only these path patterns (/api/*, /login, *.php); default every path."},
				}},
			"tcp_port": schema.Int64Attribute{Optional: true, Description: "Publish port as plain TCP on every edge node at this port (10000-10999, unique in the cluster) instead of HTTP: no domains or basic_auth."},
			"udp_port": schema.Int64Attribute{Optional: true, Description: "Publish port as UDP on every edge node at this port (10000-10999, unique in the cluster, never another service's tcp_port) instead of HTTP: no domains or basic_auth. Without a health check of its own the service has none."},
			"maintenance": schema.SingleNestedAttribute{Optional: true,
				Description: "While enabled, the edge answers every request with a maintenance page (503) instead of proxying (needs domains); instances keep running.",
				Attributes: map[string]schema.Attribute{
					"enabled":   schema.BoolAttribute{Required: true},
					"message":   schema.StringAttribute{Optional: true, Description: "Plain text on the page, up to 300 characters (default: a generic message)."},
					"allow_ips": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "IP addresses or CIDR ranges that still reach the service."},
				}},
			"error_pages": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				Description: "Messages on the edge's own pages when it gets no answer from the service, by status: 502, 503, 504 (plain text, up to 300 characters)."},
			"basic_auth": schema.ListNestedAttribute{Optional: true, Description: "HTTP basic auth at the edge.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"user":          schema.StringAttribute{Required: true},
					"password":      schema.StringAttribute{Optional: true, Sensitive: true, Description: "8 to 72 characters; or set password_hash."},
					"password_hash": schema.StringAttribute{Optional: true, Computed: true, Description: "bcrypt hash of the password."},
				}}},
			"autoscale": schema.SingleNestedAttribute{Optional: true,
				Description: "The Nomad Autoscaler keeps the instances between min and max; targets are per instance, the busiest wins.",
				Attributes: map[string]schema.Attribute{
					"min":                 schema.Int64Attribute{Required: true},
					"max":                 schema.Int64Attribute{Required: true},
					"cpu_percent":         schema.Int64Attribute{Optional: true, Description: "Average CPU use, % of the reserved."},
					"memory_percent":      schema.Int64Attribute{Optional: true, Description: "Average memory use, % of the reserved."},
					"requests_per_second": schema.Float64Attribute{Optional: true, Description: "Requests per second per instance at the edge (needs domains)."},
					"cooldown_seconds":    schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt, Description: "Between changes (default 120)."},
					"metric": schema.SingleNestedAttribute{Optional: true,
						Description: "A target on one of the app's own metrics (query) or the depth of a queue in a linked redis, valkey or rabbitmq database (queue). Totals (a queue, rate, sum) are divided by the running instances (docs: App autoscaling).",
						Attributes: map[string]schema.Attribute{
							"target": schema.Float64Attribute{Required: true, Description: "The value per instance the autoscaler keeps the metric near."},
							"query": schema.SingleNestedAttribute{Optional: true, Description: "One of the app's metrics (a service's metrics block).",
								Attributes: map[string]schema.Attribute{
									"metric":         schema.StringAttribute{Required: true, Description: "The Prometheus metric name."},
									"func":           schema.StringAttribute{Required: true, Description: "rate, avg, sum, max, min or histogram_quantile."},
									"quantile":       schema.Float64Attribute{Optional: true, Description: "For histogram_quantile: above 0 and below 1."},
									"window_seconds": schema.Int64Attribute{Optional: true, Description: "60-86400 (default 120)."},
									"service":        schema.StringAttribute{Optional: true, Description: "Only this service's instances."},
									"labels":         schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "Label values the series must have."},
								}},
							"queue": schema.SingleNestedAttribute{Optional: true, Description: "A queue the control plane reads every 20 seconds.",
								Attributes: map[string]schema.Attribute{
									"addon": schema.StringAttribute{Required: true, Description: "The name of a linked redis, valkey or rabbitmq add-on."},
									"name":  schema.StringAttribute{Required: true, Description: "The redis key (a list, sorted set, set or stream) or the rabbitmq queue."},
								}},
						}},
				}},
			"cpu":       schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt, Description: "MHz per instance."},
			"memory_mb": schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt, Description: "MB reserved per instance (scheduling, quotas, costs)."},
			"memory_max_mb": schema.Int64Attribute{Optional: true, Description: "MB an instance may use above memory_mb (at least memory_mb, up to 65536): Nomad's memory oversubscription, " +
				"which must be on in the scheduler configuration (nomad operator scheduler set-config -memory-oversubscription=true)."},
			"volumes": schema.ListNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{Required: true},
				"path": schema.StringAttribute{Required: true},
				"uid":  schema.Int64Attribute{Optional: true, Description: "Owner of the directory, for images running as non-root."},
				"seed": schema.BoolAttribute{Optional: true, Description: "Fill the volume with the image's files at its path whenever it is empty when an instance starts (as Docker does for a named volume). The image needs sh and cp."},
				"from": schema.StringAttribute{Optional: true, Description: "Another service of the app whose volume of the same name this service mounts (at its own path) instead of a volume of its own. " +
					"Both services run on the volume's node; the owner keeps backups and volume usage."},
				"read_only": schema.BoolAttribute{Optional: true, Description: "The service cannot write to the volume."},
				"size_gb":   schema.Int64Attribute{Optional: true, Description: "The most the volume may hold, only on shared storage (default: no limit)."},
				"storage": schema.StringAttribute{Optional: true, Description: "shared: on shared storage, not tied to a node (the cluster's shared storage must be set up); node: on a node's disk. " +
					"Without it, a new service's volumes are on shared storage when the cluster has it. All volumes of a service are of one kind; data is moved with flotila apps move-volumes, not by changing this."},
			}}},
		}}}
	resp.Schema = schema.Schema{Description: "An app: one Nomad job with one task group per service.", Attributes: attrs}
}

func (r *appResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *appResource) body(ctx context.Context, m *appModel) map[string]any {
	b := map[string]any{
		"project": m.Project.ValueString(), "environment": m.Environment.ValueString(), "name": m.Name.ValueString(),
		// Sent even when empty: the API keeps omitted env and links.
		"env": map[string]string{}, "addons": []any{}, "labels": strMap(ctx, m.Labels),
		"env_groups":  strList(ctx, m.EnvGroups),
		"secret_keys": strList(ctx, m.SecretKeys), "not_secret_keys": strList(ctx, m.NotSecretKeys),
	}
	if env := strMap(ctx, m.Env); env != nil {
		b["env"] = env
	}
	if m.EnvSchema != nil { // omitted keeps the stored schema
		b["env_schema"] = envSchemaBody(ctx, m.EnvSchema)
	}
	if bk := m.Backup; bk != nil {
		v := map[string]any{"kind": bk.Kind.ValueString(), "schedule": bk.Schedule.ValueString()}
		if p := intPtr(bk.KeepDaily); p != nil {
			v["keep_daily"] = *p
		}
		if p := strPtr(bk.Source); p != nil && *p != "" {
			v["source"] = *p
		}
		if p := strPtr(bk.Drill); p != nil && *p != "" {
			v["drill"] = map[string]any{"schedule": *p}
		}
		b["backup"] = v
	}
	if m.Source != nil {
		src := map[string]any{}
		if p := strPtr(m.Source.Repo); p != nil && *p != "" {
			src["repo"] = *p
		}
		if m.Source.Upload.ValueBool() {
			src["upload"] = true
		}
		if !m.Source.Cache.IsNull() && !m.Source.Cache.IsUnknown() {
			src["cache"] = m.Source.Cache.ValueBool()
		}
		if !m.Source.KeepImages.IsNull() && !m.Source.KeepImages.IsUnknown() && m.Source.KeepImages.ValueInt64() > 0 {
			src["keep_images"] = m.Source.KeepImages.ValueInt64()
		}
		if wp := strList(ctx, m.Source.WatchPaths); len(wp) > 0 {
			src["watch_paths"] = wp
		}
		if v := strMap(ctx, m.Source.BuildArgs); len(v) > 0 {
			src["build_args"] = v
		}
		if v := strList(ctx, m.Source.BuildSecrets); len(v) > 0 {
			src["build_secrets"] = v
		}
		if v := strList(ctx, m.Source.Platforms); len(v) > 0 {
			src["platforms"] = v
		}
		if mode, ign := strPtr(m.Source.SecretScan), strList(ctx, m.Source.ScanIgnore); (mode != nil && *mode != "") || len(ign) > 0 {
			ss := map[string]any{}
			if mode != nil && *mode != "" {
				ss["mode"] = *mode
			}
			if len(ign) > 0 {
				ss["ignore"] = ign
			}
			src["secret_scan"] = ss
		}
		for k, v := range map[string]types.String{"ref": m.Source.Ref, "dockerfile": m.Source.Dockerfile, "context": m.Source.Context, "config_path": m.Source.ConfigPath, "token": m.Source.Token, "github": m.Source.GitHub, "git": m.Source.Git, "from_app": m.Source.FromApp, "base_updates": m.Source.BaseUpdates, "known_hosts": m.Source.KnownHosts} {
			if p := strPtr(v); p != nil && *p != "" {
				src[k] = *p
			}
		}
		b["source"] = src
	} else if p := strPtr(m.Image); p != nil {
		b["image"] = *p
	}
	var links []any
	for _, l := range m.Databases {
		lm := map[string]any{"addon": l.DB.ValueString()}
		if p := strPtr(l.Env); p != nil && *p != "" {
			lm["env"] = *p
		}
		if parts := strMap(ctx, l.EnvParts); len(parts) > 0 {
			lm["env_parts"] = parts
		}
		if l.Replica.ValueBool() {
			lm["replica"] = true
		}
		if l.Pooled.ValueBool() {
			lm["pooled"] = true
		}
		if r := l.Role.ValueString(); r != "" {
			lm["role"] = r
		}
		if n := l.Database.ValueString(); n != "" {
			lm["database"] = n
		}
		links = append(links, lm)
	}
	if links != nil {
		b["addons"] = links
	}
	var svcs []any
	for _, s := range m.Services {
		// Sent even when empty: the API keeps a service's omitted env.
		sm := map[string]any{"name": s.Name.ValueString(), "env": map[string]string{}}
		if env := strMap(ctx, s.Env); env != nil {
			sm["env"] = env
		}
		if c := strList(ctx, s.Entrypoint); len(c) > 0 {
			sm["entrypoint"] = c
		}
		if c := strList(ctx, s.Command); len(c) > 0 {
			sm["command"] = c
		}
		if d := strList(ctx, s.Domains); len(d) > 0 {
			sm["domains"] = d
		}
		for k, v := range map[string]types.Int64{"port": s.Port, "tcp_port": s.TCPPort, "udp_port": s.UDPPort, "count": s.Count, "cpu": s.CPU, "memory_mb": s.MemoryMB, "memory_max_mb": s.MemoryMaxMB, "disk_mb": s.DiskMB} {
			if p := intPtr(v); p != nil {
				sm[k] = *p
			}
		}
		if p := strPtr(s.HealthPath); p != nil {
			sm["health_path"] = *p
		}
		if p := strPtr(s.SleepAfter); p != nil && *p != "" {
			sm["sleep_after"] = *p
		}
		if p := strPtr(s.Mode); p != nil && *p != "" {
			sm["mode"] = *p
		}
		if p := strPtr(s.Path); p != nil && *p != "" {
			sm["path"] = *p
		}
		if s.Concurrent.ValueBool() {
			sm["concurrent_volumes"] = true
		}
		if s.StripPrefix.ValueBool() {
			sm["strip_prefix"] = true
		}
		if p := strPtr(s.StartTimeout); p != nil && *p != "" {
			sm["start_timeout"] = *p
		}
		if len(s.Schedule) > 0 {
			var entries []map[string]any
			for _, en := range s.Schedule {
				em := map[string]any{"cron": en.Cron.ValueString()}
				for k, v := range map[string]types.Int64{"count": en.Count, "min": en.Min, "max": en.Max} {
					if p := intPtr(v); p != nil {
						em[k] = *p
					}
				}
				entries = append(entries, em)
			}
			sm["schedule"] = entries
		}
		if p := strPtr(s.ScheduleTZ); p != nil && *p != "" {
			sm["schedule_time_zone"] = *p

		}
		if rl := s.RateLimit; rl != nil {
			rm := map[string]any{"requests": rl.Requests.ValueInt64(), "per": rl.Per.ValueString()}
			if ps := strList(ctx, rl.Paths); len(ps) > 0 {
				rm["paths"] = ps
			}
			sm["rate_limit"] = rm
		}
		if s.WAF != nil {
			sm["waf"] = wafBody(ctx, s.WAF)
		}
		if s.Headers != nil {
			sm["headers"] = headersBody(ctx, s.Headers)
		}
		if s.CORS != nil {
			sm["cors"] = corsBody(ctx, s.CORS)
		}
		if s.Cache != nil {
			sm["cache"] = cacheBody(ctx, s.Cache)
		}
		if s.Geo != nil {
			sm["geo"] = geoBody(ctx, s.Geo)
		}
		if s.GPU != nil {
			sm["gpu"] = gpuBody(s.GPU)
		}
		if s.AutoSize != nil {
			sm["auto_size"] = autoSizeBody(s.AutoSize)
		}
		if s.Shutdown != nil && !shutdownBodyEmpty(s.Shutdown) {
			sm["shutdown"] = shutdownBody(s.Shutdown)
		}
		if s.Container != nil {
			if c := containerBody(ctx, s.Container); len(c) > 0 {
				sm["container"] = c
			}
		}
		if s.Limits != nil {
			sm["limits"] = limitsBody(s.Limits)
		}
		if s.ClientAuth != nil {
			sm["client_auth"] = clientAuthBody(s.ClientAuth)
		}
		if len(s.Redirects) > 0 {
			sm["redirects"] = redirectsBody(s.Redirects)
		}
		if len(s.Rewrites) > 0 {
			sm["rewrites"] = rewritesBody(s.Rewrites)
		}
		if s.SignIn != nil {
			sm["sign_in"] = signInBody(ctx, s.SignIn)
		}
		if s.Placement != nil {
			sm["placement"] = placementBody(s.Placement)
		}
		if s.Verify != nil {
			sm["verify"] = verifyBody(s.Verify)
		}
		if s.Health != nil {
			sm["health"] = healthBody(ctx, s.Health)
		}
		if s.Metrics != nil {
			sm["metrics"] = metricsBody(s.Metrics)
		}
		if s.SLO != nil {
			sm["slo"] = sloBody(s.SLO)
		}
		if len(s.DependsOn) > 0 {
			sm["depends_on"] = dependsBody(s.DependsOn)
		}
		if len(s.Files) > 0 {
			sm["files"] = filesBody(s.Files)
		}
		if len(s.Sidecars) > 0 {
			sm["sidecars"] = sidecarsBody(ctx, s.Sidecars)
		}
		if len(s.ExtraPorts) > 0 {
			sm["extra_ports"] = extraPortsBody(s.ExtraPorts)
		}
		var vols []any
		for _, v := range s.Volumes {
			vm := map[string]any{"name": v.Name.ValueString(), "path": v.Path.ValueString()}
			if p := intPtr(v.UID); p != nil {
				vm["uid"] = *p
			}
			if v.Seed.ValueBool() {
				vm["seed"] = true
			}
			if f := v.From.ValueString(); f != "" {
				vm["from"] = f
			}
			if s := v.Storage.ValueString(); s != "" {
				vm["storage"] = s
			}
			if v.ReadOnly.ValueBool() {
				vm["read_only"] = true
			}
			if p := intPtr(v.SizeGB); p != nil {
				vm["size_gb"] = *p
			}
			vols = append(vols, vm)
		}
		if vols != nil {
			sm["volumes"] = vols
		}
		for k, l := range map[string]types.List{"redirect_from": s.RedirectFrom, "allow_ips": s.AllowIPs} {
			if v := strList(ctx, l); len(v) > 0 {
				sm[k] = v
			}
		}
		if mt := s.Maintenance; mt != nil {
			mm := map[string]any{"enabled": mt.Enabled.ValueBool()}
			if p := strPtr(mt.Message); p != nil {
				mm["message"] = *p
			}
			if v := strList(ctx, mt.AllowIPs); len(v) > 0 {
				mm["allow_ips"] = v
			}
			sm["maintenance"] = mm
		}
		if v := strMap(ctx, s.ErrorPages); len(v) > 0 {
			sm["error_pages"] = v
		}
		var users []any
		for _, u := range s.BasicAuth {
			um := map[string]any{"user": u.User.ValueString()}
			if p := strPtr(u.Password); p != nil && *p != "" {
				um["password"] = *p
			} else if h := strPtr(u.PasswordHash); h != nil {
				um["password_hash"] = *h
			}
			users = append(users, um)
		}
		if users != nil {
			sm["basic_auth"] = users
		}
		if as := s.Autoscale; as != nil {
			am := map[string]any{"min": as.Min.ValueInt64(), "max": as.Max.ValueInt64()}
			for k, v := range map[string]types.Int64{"cpu_percent": as.CPU, "memory_percent": as.Memory, "cooldown_seconds": as.Cooldown} {
				if p := intPtr(v); p != nil {
					am[k] = *p
				}
			}
			if !as.RPS.IsNull() && !as.RPS.IsUnknown() {
				am["requests_per_second"] = as.RPS.ValueFloat64()
			}
			if as.Metric != nil {
				am["metric"] = scaleMetricBody(ctx, as.Metric)
			}
			sm["autoscale"] = am
		}
		svcs = append(svcs, sm)
	}
	b["services"] = svcs
	return b
}

func appID(m *appModel) string {
	if !m.ID.IsNull() && !m.ID.IsUnknown() {
		return m.ID.ValueString()
	}
	return m.Project.ValueString() + "--" + m.Environment.ValueString() + "--" + m.Name.ValueString()
}

func (r *appResource) write(ctx context.Context, m *appModel) error {
	id := appID(m)
	before := r.c.jobVersion(ctx, "apps", id)
	var put struct {
		Waiting string `json:"waiting"`
	}
	if err := r.c.do(ctx, "PUT", "/api/apps/"+url.PathEscape(id), r.body(ctx, m), &put); err != nil {
		return err
	}
	var werr error
	// Nothing deploys yet while the app waits: for an upload, or (a new
	// SSH repository) for its deploy key on the git host.
	if m.WaitForHealthy.ValueBool() && put.Waiting == "" {
		werr = r.c.waitHealthy(ctx, "apps", id, before, 15*time.Minute)
	}
	if err := r.read(ctx, id, m); err != nil {
		return err
	}
	return werr
}

// read fills m from the API, keeping what the API never returns (env
// values, git token) and the prior null/empty shape of lists and maps.
func (r *appResource) read(ctx context.Context, id string, m *appModel) error {
	var out struct {
		App            apiApp              `json:"app"`
		EnvKeys        []string            `json:"env_keys"`
		ServiceEnvKeys map[string][]string `json:"service_env_keys"`
	}
	if err := r.c.do(ctx, "GET", "/api/apps/"+url.PathEscape(id), nil, &out); err != nil {
		return err
	}
	a := out.App
	m.ID, m.Project, m.Environment, m.Name = types.StringValue(a.ID), types.StringValue(a.Project), types.StringValue(a.Environment), types.StringValue(a.Name)
	m.Image = types.StringValue(a.Image)

	if a.Source == nil {
		m.Source = nil
	} else {
		prior := m.Source
		m.Source = &sourceModel{Token: types.StringNull()}
		var pr sourceModel
		if prior != nil {
			pr = *prior
			m.Source.Token = prior.Token
		} else {
			pr = sourceModel{Repo: types.StringNull(), Ref: types.StringNull(), Dockerfile: types.StringNull(), Context: types.StringNull(), ConfigPath: types.StringNull(), BaseUpdates: types.StringNull(), KnownHosts: types.StringNull(), GitHub: types.StringNull(), Git: types.StringNull(), Upload: types.BoolNull(), Cache: types.BoolNull(), KeepImages: types.Int64Null(),
				BuildArgs: types.MapNull(types.StringType), BuildSecrets: types.ListNull(types.StringType), Platforms: types.ListNull(types.StringType), WatchPaths: types.ListNull(types.StringType), FromApp: types.StringNull(),
				SecretScan: types.StringNull(), ScanIgnore: types.ListNull(types.StringType)}
		}
		m.Source.Repo = optString(a.Source.Repo, pr.Repo)
		m.Source.Upload = pr.Upload
		if a.Source.Upload || (!pr.Upload.IsNull() && !pr.Upload.IsUnknown()) {
			m.Source.Upload = types.BoolValue(a.Source.Upload)
		}
		m.Source.Cache = pr.Cache
		if a.Source.Cache != nil && (!*a.Source.Cache || (!pr.Cache.IsNull() && !pr.Cache.IsUnknown())) {
			m.Source.Cache = types.BoolValue(*a.Source.Cache)
		} else if a.Source.Cache == nil && !pr.Cache.IsNull() && !pr.Cache.IsUnknown() {
			m.Source.Cache = types.BoolValue(true)
		}
		m.Source.KeepImages = pr.KeepImages
		if a.Source.KeepImages > 0 {
			m.Source.KeepImages = types.Int64Value(a.Source.KeepImages)
		} else if !pr.KeepImages.IsUnknown() && !pr.KeepImages.IsNull() && pr.KeepImages.ValueInt64() > 0 {
			m.Source.KeepImages = types.Int64Null()
		}
		m.Source.WatchPaths = listOf(a.Source.WatchPaths, pr.WatchPaths)
		m.Source.BuildArgs = mapOf(a.Source.BuildArgs, pr.BuildArgs)
		m.Source.BuildSecrets = listOf(a.Source.BuildSecrets, pr.BuildSecrets)
		m.Source.Platforms = listOf(a.Source.Platforms, pr.Platforms)
		m.Source.GitHub = optString(a.Source.GitHub, pr.GitHub)
		m.Source.Git = optString(a.Source.Git, pr.Git)
		m.Source.FromApp = optString(a.Source.FromApp, pr.FromApp)
		m.Source.Ref = optString(a.Source.Ref, pr.Ref)
		m.Source.Dockerfile = optString(a.Source.Dockerfile, pr.Dockerfile)
		m.Source.Context = optString(a.Source.Context, pr.Context)
		m.Source.ConfigPath = optString(a.Source.ConfigPath, pr.ConfigPath)
		m.Source.BaseUpdates = optString(a.Source.BaseUpdates, pr.BaseUpdates)
		var ssMode string
		var ssIgnore []string
		if ss := a.Source.SecretScan; ss != nil {
			ssMode, ssIgnore = ss.Mode, ss.Ignore
		}
		m.Source.SecretScan = optString(ssMode, pr.SecretScan)
		m.Source.ScanIgnore = listOf(ssIgnore, pr.ScanIgnore)
		m.Source.KnownHosts = optString(a.Source.KnownHosts, pr.KnownHosts)
	}
	// Git over SSH: the deploy key's public half ("" for other sources).
	m.DeployKey = types.StringValue("")
	if a.Source != nil && isSSHRepo(a.Source.Repo) {
		var dk struct {
			PublicKey string `json:"public_key"`
		}
		if err := r.c.do(ctx, "GET", "/api/apps/"+url.PathEscape(id)+"/deploy-key", nil, &dk); err != nil {
			return err
		}
		m.DeployKey = types.StringValue(dk.PublicKey)
	}

	// Env: keys from the API, values from the prior state; a key added
	// outside Terraform gets "" (so a plan removes or sets it).
	prior := strMap(ctx, m.Env)
	env := map[string]string{}
	for _, k := range out.EnvKeys {
		env[k] = prior[k]
	}
	m.Env = mapOf(env, m.Env)
	m.Labels = mapOf(a.Labels, m.Labels)
	m.EnvGroups = listOf(a.EnvGroups, m.EnvGroups)
	m.SecretKeys = listOf(a.SecretKeys, m.SecretKeys)
	m.NotSecretKeys = listOf(a.NotSecretKeys, m.NotSecretKeys)
	m.EnvSchema = envSchemaState(a.EnvSchema, m.EnvSchema)
	if a.Backup == nil {
		m.Backup = nil
	} else {
		src := types.StringNull() // write-only: kept from the prior state
		if m.Backup != nil {
			src = m.Backup.Source
		}
		drill := types.StringNull()
		if a.Backup.Drill != nil {
			drill = types.StringValue(a.Backup.Drill.Schedule)
		}
		m.Backup = &backupModel{Kind: types.StringValue(a.Backup.Kind), Schedule: types.StringValue(a.Backup.Schedule),
			KeepDaily: types.Int64Value(a.Backup.KeepDaily), Source: src, Drill: drill}
	}

	links := make([]linkModel, 0, len(a.Databases))
	for i, l := range a.Databases {
		var p linkModel
		if i < len(m.Databases) {
			p = m.Databases[i]
		} else {
			p = linkModel{EnvParts: types.MapNull(types.StringType)}
		}
		links = append(links, linkModel{DB: types.StringValue(l.DB), Env: types.StringValue(l.Env), EnvParts: mapOf(l.EnvParts, p.EnvParts), Replica: types.BoolValue(l.Replica), Pooled: types.BoolValue(l.Pooled), Role: linkRole(l.Role, l.Database, p.Role), Database: optString(l.Database, p.Database)})
	}
	if len(links) == 0 && m.Databases == nil {
		links = nil
	}
	m.Databases = links

	svcs := make([]serviceModel, 0, len(a.Services))
	for i, s := range a.Services {
		var p serviceModel
		if i < len(m.Services) && m.Services[i].Name.ValueString() == s.Name {
			p = m.Services[i]
		} else {
			p = serviceModel{Command: types.ListNull(types.StringType), Entrypoint: types.ListNull(types.StringType), Domains: types.ListNull(types.StringType), Port: types.Int64Null(), TCPPort: types.Int64Null(), UDPPort: types.Int64Null(), MemoryMaxMB: types.Int64Null(), DiskMB: types.Int64Null(), ErrorPages: types.MapNull(types.StringType), SleepAfter: types.StringNull(), Mode: types.StringNull(), Path: types.StringNull(), StripPrefix: types.BoolNull(), Concurrent: types.BoolNull(), StartTimeout: types.StringNull(), ScheduleTZ: types.StringNull(), Env: types.MapNull(types.StringType)}
		}
		sm := serviceModel{
			Name: types.StringValue(s.Name), Command: listOf(s.Command, p.Command), Entrypoint: listOf(s.Entrypoint, p.Entrypoint), Port: optInt(s.Port, p.Port),
			Domains: domainsOf(s.Domains, p.Domains), HealthPath: types.StringValue(s.Health), Count: types.Int64Value(s.Count),
			CPU: types.Int64Value(s.CPU), MemoryMB: types.Int64Value(s.MemoryMB), TCPPort: optInt(s.TCPPort, p.TCPPort), UDPPort: optInt(s.UDPPort, p.UDPPort),
			MemoryMaxMB:  optInt(s.MemMaxMB, p.MemoryMaxMB),
			DiskMB:       optInt(s.DiskMB, p.DiskMB),
			GPU:          gpuState(s.GPU, p.GPU),
			AutoSize:     autoSizeState(s.AutoSize, p.AutoSize),
			Shutdown:     shutdownState(s.Shutdown, p.Shutdown),
			Container:    containerState(s.Container, p.Container),
			SleepAfter:   optString(s.SleepAfter, p.SleepAfter),
			Mode:         modeState(s.Mode, p.Mode),
			Path:         optString(s.Path, p.Path),
			StripPrefix:  optBool(s.StripPrefix, p.StripPrefix),
			Concurrent:   optBool(s.Concurrent, p.Concurrent),
			StartTimeout: optString(s.StartTimeout, p.StartTimeout),
			ScheduleTZ:   optString(s.ScheduleTZ, p.ScheduleTZ),
		}
		if z := s.AutoSize; z != nil {
			sm.CPU, sm.MemoryMB = startSize(s.CPU, z.MinCPU, z.MaxCPU, p.CPU), startSize(s.MemoryMB, z.MinMemoryMB, z.MaxMemoryMB, p.MemoryMB)
		}
		for _, en := range s.Schedule {
			em := scheduleModel{Cron: types.StringValue(en.Cron), Count: types.Int64Null(), Min: types.Int64Null(), Max: types.Int64Null()}
			if en.Count != nil {
				em.Count = types.Int64Value(*en.Count)
			}
			if en.Min != 0 {
				em.Min = types.Int64Value(en.Min)
			}
			if en.Max != 0 {
				em.Max = types.Int64Value(en.Max)
			}
			sm.Schedule = append(sm.Schedule, em)
		}
		if len(sm.Schedule) == 0 && p.Schedule != nil {
			sm.Schedule = []scheduleModel{}
		}
		if rl := s.RateLimit; rl != nil {
			rm := &rateLimitModel{Requests: types.Int64Value(rl.Requests), Per: types.StringValue(rl.Per), Paths: types.ListNull(types.StringType)}
			if pr := p.RateLimit; pr != nil {
				rm.Paths = listOf(rl.Paths, pr.Paths)
				// The API shortens the window (60s -> 1m): keep the configured spelling.
				if a, err := time.ParseDuration(pr.Per.ValueString()); err == nil {
					if b, err := time.ParseDuration(rl.Per); err == nil && a == b {
						rm.Per = pr.Per
					}
				}
			} else {
				rm.Paths = listOf(rl.Paths, types.ListNull(types.StringType))
			}
			sm.RateLimit = rm
		}
		sm.WAF = wafState(ctx, s.WAF, p.WAF)
		sm.Headers = headersState(ctx, s.Headers, p.Headers)
		sm.CORS = corsState(ctx, s.CORS, p.CORS)
		sm.Cache = cacheState(ctx, s.Cache, p.Cache)
		sm.Geo = geoState(ctx, s.Geo, p.Geo)
		sm.Limits = limitsState(s.Limits, p.Limits)
		sm.ClientAuth = clientAuthState(s.ClientAuth, p.ClientAuth)
		sm.Redirects = redirectsState(s.Redirects, p.Redirects)
		sm.Rewrites = rewritesState(s.Rewrites, p.Rewrites)
		sm.SignIn = signInState(s.SignIn, p.SignIn)
		sm.Placement = placementState(s.Placement, p.Placement)
		sm.Verify = verifyState(s.Verify, p.Verify)
		sm.SLO = sloState(s.SLO, p.SLO)
		sm.DependsOn = dependsState(s.DependsOn, p.DependsOn)
		sm.Metrics = metricsState(s.Metrics, p.Metrics)
		sm.Health = healthState(s.Check, p.Health)
		if s.Check != nil && !p.HealthPath.IsNull() && !p.HealthPath.IsUnknown() {
			// health.path is in force; health_path keeps its configured value.
			sm.HealthPath = p.HealthPath
		}
		sm.Files = filesState(s.Files, p.Files)
		sm.Sidecars = sidecarsState(s.Sidecars, p.Sidecars)
		sm.ExtraPorts = extraPortsState(s.ExtraPorts, p.ExtraPorts)
		// Env: keys from the API, values from the prior state.
		priorEnv := strMap(ctx, p.Env)
		senv := map[string]string{}
		for _, k := range out.ServiceEnvKeys[s.Name] {
			senv[k] = priorEnv[k]
		}
		sm.Env = mapOf(senv, p.Env)
		for j, v := range s.Volumes {
			uid, seed, from, storage := types.Int64Null(), types.BoolNull(), types.StringNull(), types.StringNull()
			if j < len(p.Volumes) {
				if !p.Volumes[j].Storage.IsNull() { // unset: where flotila put it
					storage = types.StringValue(cmp.Or(v.Storage, "node"))
				}
				uid, seed, from = optInt(v.UID, p.Volumes[j].UID), optBool(v.Seed, p.Volumes[j].Seed), optString(v.From, p.Volumes[j].From)
			} else {
				if v.UID != 0 {
					uid = types.Int64Value(v.UID)
				}
				if v.Seed {
					seed = types.BoolValue(true)
				}
				if v.From != "" {
					from = types.StringValue(v.From)
				}
			}
			readOnly, size := types.BoolNull(), types.Int64Null()
			if j < len(p.Volumes) {
				readOnly, size = optBool(v.ReadOnly, p.Volumes[j].ReadOnly), optInt(v.SizeGB, p.Volumes[j].SizeGB)
			} else {
				if v.ReadOnly {
					readOnly = types.BoolValue(true)
				}
				if v.SizeGB != 0 {
					size = types.Int64Value(v.SizeGB)
				}
			}
			sm.Volumes = append(sm.Volumes, volumeModel{Name: types.StringValue(v.Name), Path: types.StringValue(v.Path), UID: uid, Seed: seed, From: from, Storage: storage, ReadOnly: readOnly, SizeGB: size})
		}
		if len(sm.Volumes) == 0 && p.Volumes != nil {
			sm.Volumes = []volumeModel{}
		}
		sm.RedirectFrom, sm.AllowIPs = listOf(s.RedirectFrom, p.RedirectFrom), listOf(s.AllowIPs, p.AllowIPs)
		// The API canonicalizes addresses (10.0.0.1 → 10.0.0.1/32): keep
		// the configured spelling while the entries are the same in number.
		if !p.AllowIPs.IsNull() && !p.AllowIPs.IsUnknown() && len(p.AllowIPs.Elements()) == len(s.AllowIPs) {
			sm.AllowIPs = p.AllowIPs
		}
		sm.ErrorPages = mapOf(s.ErrorPages, p.ErrorPages)
		switch mt, pm := s.Maintenance, p.Maintenance; {
		case mt != nil:
			mm := &maintenanceModel{Enabled: types.BoolValue(mt.Enabled), Message: types.StringNull(), AllowIPs: types.ListNull(types.StringType)}
			if pm != nil {
				mm.Message, mm.AllowIPs = optString(mt.Message, pm.Message), listOf(mt.AllowIPs, pm.AllowIPs)
				// The API trims the message and canonicalizes addresses.
				if strings.TrimSpace(pm.Message.ValueString()) == mt.Message && !pm.Message.IsNull() {
					mm.Message = pm.Message
				}
				if !pm.AllowIPs.IsNull() && !pm.AllowIPs.IsUnknown() && len(pm.AllowIPs.Elements()) == len(mt.AllowIPs) {
					mm.AllowIPs = pm.AllowIPs
				}
			} else {
				mm.Message, mm.AllowIPs = optString(mt.Message, types.StringNull()), listOf(mt.AllowIPs, types.ListNull(types.StringType))
			}
			sm.Maintenance = mm
		case pm != nil && !pm.Enabled.ValueBool():
			// Off without a message or addresses: the API keeps nothing.
			sm.Maintenance = pm
		}
		if len(s.BasicAuth) == 0 && p.BasicAuth != nil {
			sm.BasicAuth = []basicAuthModel{}
		}
		for j, u := range s.BasicAuth {
			bm := basicAuthModel{User: types.StringValue(u.User), Password: types.StringNull(), PasswordHash: types.StringValue(u.Hash)}
			if j < len(p.BasicAuth) && p.BasicAuth[j].User.ValueString() == u.User {
				bm.Password = p.BasicAuth[j].Password
			}
			sm.BasicAuth = append(sm.BasicAuth, bm)
		}
		if as := s.Autoscale; as != nil {
			am := &autoscaleModel{Min: types.Int64Value(as.Min), Max: types.Int64Value(as.Max), Cooldown: types.Int64Value(as.Cooldown),
				CPU: types.Int64Null(), Memory: types.Int64Null(), RPS: types.Float64Null()}
			if pa := p.Autoscale; pa != nil {
				am.CPU, am.Memory = optInt(as.CPU, pa.CPU), optInt(as.Memory, pa.Memory)
			} else {
				am.CPU, am.Memory = optInt(as.CPU, types.Int64Null()), optInt(as.Memory, types.Int64Null())
			}
			if as.RPS != 0 {
				am.RPS = types.Float64Value(as.RPS)
			}
			var pm *scaleMetricModel
			if p.Autoscale != nil {
				pm = p.Autoscale.Metric
			}
			am.Metric = scaleMetricModelOf(as.Metric, pm)
			sm.Autoscale = am
		}
		svcs = append(svcs, sm)
	}
	m.Services = svcs
	if m.WaitForHealthy.IsNull() || m.WaitForHealthy.IsUnknown() {
		m.WaitForHealthy = types.BoolValue(true)
	}
	return nil
}

func (r *appResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m appModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create app", err.Error())
		if m.ID.IsUnknown() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *appResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m appModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, m.ID.ValueString(), &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read app", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *appResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m, state appModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = state.ID
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update app", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *appResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m appModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/apps/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete app", err.Error())
	}
}

func (r *appResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// modeState: the API stores the default mode (replicated) as empty.
func modeState(v string, prior types.String) types.String {
	if v == "" && prior.ValueString() == "replicated" {
		return prior
	}
	return optString(v, prior)
}

// isSSHRepo: an SSH repository address (scp-like or ssh://).
func isSSHRepo(repo string) bool {
	if strings.HasPrefix(repo, "ssh://") {
		return true
	}
	if strings.Contains(repo, "://") {
		return false
	}
	at := strings.Index(repo, "@")
	colon := strings.Index(repo, ":")
	return at > 0 && colon > at+1
}
