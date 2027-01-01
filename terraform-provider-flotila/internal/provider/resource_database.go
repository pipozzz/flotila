package provider

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type databaseResource struct{ c *client }

func newDatabaseResource() resource.Resource { return &databaseResource{} }

type dbBackupModel struct {
	Schedule  types.String `tfsdk:"schedule"`
	KeepDaily types.Int64  `tfsdk:"keep_daily"`
	KeepWeek  types.Int64  `tfsdk:"keep_weekly"`
	KeepMonth types.Int64  `tfsdk:"keep_monthly"`
	Copy      types.Bool   `tfsdk:"copy"`
	PITR      types.Bool   `tfsdk:"pitr"`
	Drill     types.String `tfsdk:"drill_schedule"`
	Check     types.String `tfsdk:"drill_check"`
	// backup.anomaly: thresholds of the backup_anomaly alert (0: the project's).
	AnShrink types.Int64 `tfsdk:"anomaly_shrink_percent"`
	AnSlow   types.Int64 `tfsdk:"anomaly_slow_factor"`
	AnFail   types.Int64 `tfsdk:"anomaly_failures"`
	AnOff    types.Bool  `tfsdk:"anomaly_off"`
}

type dbFailoverModel struct {
	AfterSeconds types.Int64 `tfsdk:"after_seconds"`
}

type dbRotateModel struct {
	Every types.String `tfsdk:"every"`
}

type dbRedisModel struct {
	MaxMemory       types.String `tfsdk:"maxmemory"`
	MaxMemoryPolicy types.String `tfsdk:"maxmemory_policy"`
}

type dbProfileModel struct {
	SlowMS types.Int64 `tfsdk:"slowms"`
}

type dbMaintenanceModel struct {
	Schedule types.String `tfsdk:"schedule"`
}

type dbRefreshModel struct {
	From     types.String `tfsdk:"from"`
	Schedule types.String `tfsdk:"schedule"`
	Mask     types.Bool   `tfsdk:"mask"`
	StopApps types.Bool   `tfsdk:"stop_apps"`
}

type dbUpdatesModel struct {
	Minor  types.String         `tfsdk:"minor"`
	Window *dbUpdateWindowModel `tfsdk:"window"`
}

type dbUpdateWindowModel struct {
	Cron     types.String `tfsdk:"cron"`
	Duration types.String `tfsdk:"duration"`
	TimeZone types.String `tfsdk:"time_zone"`
}

type dbPoolerModel struct {
	Mode       types.String `tfsdk:"mode"`
	PoolSize   types.Int64  `tfsdk:"pool_size"`
	MaxClients types.Int64  `tfsdk:"max_clients"`
}

type databaseModel struct {
	ID             types.String        `tfsdk:"id"`
	Project        types.String        `tfsdk:"project"`
	Environment    types.String        `tfsdk:"environment"`
	Name           types.String        `tfsdk:"name"`
	Kind           types.String        `tfsdk:"kind"`
	Version        types.String        `tfsdk:"version"`
	CPU            types.Int64         `tfsdk:"cpu"`
	MemoryMB       types.Int64         `tfsdk:"memory_mb"`
	Replicas       types.Int64         `tfsdk:"replicas"`
	Insights       types.Bool          `tfsdk:"insights"`
	Extensions     types.List          `tfsdk:"extensions"`
	PGExtensions   types.List          `tfsdk:"pg_extensions"`
	Placement      *placementModel     `tfsdk:"placement"`
	Backup         *dbBackupModel      `tfsdk:"backup"`
	Pooler         *dbPoolerModel      `tfsdk:"pooler"`
	Failover       *dbFailoverModel    `tfsdk:"failover"`
	Rotate         *dbRotateModel      `tfsdk:"rotate"`
	Redis          *dbRedisModel       `tfsdk:"redis"`
	Profile        *dbProfileModel     `tfsdk:"profile"`
	Maintenance    *dbMaintenanceModel `tfsdk:"maintenance"`
	Refresh        *dbRefreshModel     `tfsdk:"refresh"`
	Updates        *dbUpdatesModel     `tfsdk:"updates"`
	Params         types.Map           `tfsdk:"params"`
	PurgeOnDestroy types.Bool          `tfsdk:"purge_data_on_destroy"`
	WaitForHealthy types.Bool          `tfsdk:"wait_for_healthy"`
}

type apiDB struct {
	ID          string        `json:"id"`
	Project     string        `json:"project"`
	Environment string        `json:"environment"`
	Name        string        `json:"name"`
	Kind        string        `json:"kind"`
	Version     string        `json:"version,omitempty"`
	CPU         int64         `json:"cpu,omitempty"`
	MemoryMB    int64         `json:"memory_mb,omitempty"`
	Replicas    int64         `json:"replicas,omitempty"`
	Insights    *bool         `json:"insights,omitempty"`
	Extensions  []string      `json:"extensions,omitempty"`
	PGExt       []string      `json:"pg_extensions,omitempty"`
	Placement   *apiPlacement `json:"placement,omitempty"`
	Backup      *struct {
		Schedule  string `json:"schedule"`
		KeepDaily int64  `json:"keep_daily,omitempty"`
		KeepWeek  int64  `json:"keep_weekly,omitempty"`
		KeepMonth int64  `json:"keep_monthly,omitempty"`
		Copy      bool   `json:"copy,omitempty"`
		PITR      bool   `json:"pitr,omitempty"`
		Drill     *struct {
			Schedule string `json:"schedule"`
			Check    string `json:"check,omitempty"`
		} `json:"drill,omitempty"`
		Anomaly *struct {
			Off           bool  `json:"off,omitempty"`
			ShrinkPercent int64 `json:"shrink_percent,omitempty"`
			SlowFactor    int64 `json:"slow_factor,omitempty"`
			Failures      int64 `json:"failures,omitempty"`
		} `json:"anomaly,omitempty"`
	} `json:"backup,omitempty"`
	Pooler *struct {
		Mode       string `json:"mode,omitempty"`
		PoolSize   int64  `json:"pool_size,omitempty"`
		MaxClients int64  `json:"max_clients,omitempty"`
	} `json:"pooler,omitempty"`
	Failover *struct {
		AfterSeconds int64 `json:"after_seconds,omitempty"`
	} `json:"failover,omitempty"`
	Rotate *struct {
		Every string `json:"every,omitempty"`
	} `json:"rotate,omitempty"`
	Redis *struct {
		MaxMemory       string `json:"maxmemory,omitempty"`
		MaxMemoryPolicy string `json:"maxmemory_policy,omitempty"`
	} `json:"redis,omitempty"`
	Profile *struct {
		SlowMS int64 `json:"slowms"`
	} `json:"profile,omitempty"`
	Maintenance *struct {
		Schedule string `json:"schedule"`
	} `json:"maintenance,omitempty"`
	Refresh *struct {
		From     string `json:"from"`
		Schedule string `json:"schedule,omitempty"`
		Mask     bool   `json:"mask,omitempty"`
		StopApps bool   `json:"stop_apps,omitempty"`
	} `json:"refresh,omitempty"`
	Updates *struct {
		Minor  string `json:"minor,omitempty"`
		Window *struct {
			Cron     string `json:"cron"`
			Duration string `json:"duration"`
			TimeZone string `json:"time_zone,omitempty"`
		} `json:"window,omitempty"`
	} `json:"updates,omitempty"`
	Params map[string]string `json:"params,omitempty"`
}

func (r *databaseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_addon"
}

func idAttrs(what string) map[string]schema.Attribute {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	return map[string]schema.Attribute{
		"id":          schema.StringAttribute{Computed: true, Description: "<project>--<environment>--<name>", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"project":     schema.StringAttribute{Required: true, PlanModifiers: replace},
		"environment": schema.StringAttribute{Required: true, PlanModifiers: replace},
		"name":        schema.StringAttribute{Required: true, Description: what + " name, unique in the environment.", PlanModifiers: replace},
		"wait_for_healthy": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
			Description: "Wait until the deployment of a change is healthy (up to 15 min)."},
	}
}

func (r *databaseResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := idAttrs("Database")
	keepInt := []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
	attrs["kind"] = schema.StringAttribute{Required: true, Description: "postgres, mysql, mariadb, mongodb, libsql, redis, valkey or clickhouse; services: s3, meilisearch, nats, rabbitmq, qdrant or redpanda (meilisearch, nats and redpanda without backups; rabbitmq backs up its definitions, qdrant a snapshot per collection).", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}
	attrs["version"] = schema.StringAttribute{Optional: true, Computed: true, Description: "Image tag (default per kind).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
	attrs["cpu"] = schema.Int64Attribute{Optional: true, Computed: true, Description: "MHz.", PlanModifiers: keepInt}
	attrs["memory_mb"] = schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt}
	placement := placementSchema(false)
	placement.Description = "The node pool the database (its volume) lives in; it cannot change once the database has data."
	attrs["placement"] = placement
	attrs["insights"] = schema.BoolAttribute{Optional: true, Computed: true,
		Description: "Query insights. Postgres: preload pg_stat_statements (on by default for new databases). MySQL: performance_schema (on unless false). MariaDB: performance_schema (off unless true). Changing it restarts the database."}
	attrs["extensions"] = schema.ListAttribute{Optional: true, ElementType: types.StringType,
		Description: "Postgres: one of \"vector\" (pgvector, Postgres 13-18), \"postgis\" (13-18) or \"timescaledb\" (15-18). The database runs an image of the same major that carries it; it cannot be removed once set."}
	attrs["pg_extensions"] = schema.ListAttribute{Optional: true, ElementType: types.StringType,
		Description: "Postgres: extensions created in the database with CREATE EXTENSION IF NOT EXISTS, from the allow list btree_gin, btree_gist, citext, fuzzystrmatch, hstore, intarray, ltree, pg_stat_statements, pg_trgm, pgcrypto, tablefunc, unaccent, uuid-ossp (plus the image's extension: vector, postgis or timescaledb). Removing one leaves it installed; the project's admin drops it in the UI or with DELETE /api/addons/{id}/extensions/{name}."}
	attrs["replicas"] = schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
		Description: "Postgres, MySQL, MariaDB, MongoDB: replicas (0-2; Postgres streaming, MySQL 8.0.26+ and MariaDB 10.5+ GTID replication, MongoDB 5.0+ a replica set that elects its primary, always 2), each on its own volume; they serve the read-only endpoint (a link with replica = true) and the backups. Promote one in the UI or with POST /api/addons/{id}/promote."}
	attrs["backup"] = schema.SingleNestedAttribute{Optional: true, Description: "Daily (or cron) restic backups.",
		Attributes: map[string]schema.Attribute{
			"schedule":   schema.StringAttribute{Required: true, Description: "Cron, e.g. \"0 3 * * *\"."},
			"keep_daily": schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt},
			"keep_weekly": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Description: "Also keep the newest backup of that many weeks (0-520)."},
			"keep_monthly": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Description: "Also keep the newest backup of that many months (0-240)."},
			"copy": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Store each backup in the cluster's second repository too (set by an admin: PUT /api/backups/copy), with the same retention."},
			"pitr": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Postgres: point-in-time recovery (stream the WAL continuously, base backups with each backup)."},
			"drill_schedule": schema.StringAttribute{Optional: true,
				Description: "Cron for restore drills: restore the latest backup into a throwaway database and run drill_check."},
			"drill_check": schema.StringAttribute{Optional: true,
				Description: "The drill's check (SQL; mongosh for MongoDB, a command for Redis); an error fails the drill. Default: count the tables."},
			"anomaly_shrink_percent": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Description: "backup_anomaly alert: a backup this many percent smaller than the median of the 7 before it (1-99; 0: the project's backups.anomaly, else 50)."},
			"anomaly_slow_factor": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Description: "backup_anomaly alert: a backup taking this many times the median duration (2-100; 0: the project's, else 3)."},
			"anomaly_failures": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				Description: "backup_anomaly alert: this many failed backups in a row (1-100; 0: the project's, else 3)."},
			"anomaly_off": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Turn the backup_anomaly alert off for this database."},
		}}
	attrs["pooler"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Postgres: a connection pooler (PgBouncer) in front of the primary; links with pooled = true connect through it.",
		Attributes: map[string]schema.Attribute{
			"mode": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("transaction"),
				Description: "transaction (a server connection per transaction) or session (per client connection)."},
			"pool_size": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(20),
				Description: "Server connections per database and user (1-80)."},
			"max_clients": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1000),
				Description: "Client connections the pooler accepts (10-10000)."},
		}}
	attrs["failover"] = schema.SingleNestedAttribute{Optional: true,
		Description: "With replicas (postgres, mysql, mariadb): automatic failover. When Nomad's servers have had the primary's node down for after_seconds, the replica that received the most is promoted; the old primary stops on its own after 40 s without the servers.",
		Attributes: map[string]schema.Attribute{
			"after_seconds": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(60),
				Description: "Seconds with the primary's node down before a replica is promoted (30-3600)."},
		}}
	attrs["rotate"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Postgres, MySQL 8+, MariaDB, Redis and Valkey without replicas: password rotation. flotila sets a new password in the running database, stores it and restarts the linked apps with it (POST /api/addons/{id}/rotate, or on the every schedule); MySQL, Redis and Valkey keep the old password for 5 minutes. Turning it on restarts the database once.",
		Attributes: map[string]schema.Attribute{
			"every": schema.StringAttribute{Optional: true,
				Description: "Rotate on this schedule: days (\"30d\") or a duration (\"720h\"), 1 to 365 days. Unset: on demand only."},
		}}
	attrs["redis"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Redis and Valkey: the memory limit and what the server does when the data reaches it (rendered onto redis-server's or valkey-server's command line; changing them restarts it).",
		Attributes: map[string]schema.Attribute{
			"maxmemory": schema.StringAttribute{Optional: true,
				Description: "Redis's notation in lower case: bytes or a number with k, kb, m, mb, g or gb (\"200mb\"); at most memory_mb. Unset: 60 % of memory_mb, 50 % with an evicting policy."},
			"maxmemory_policy": schema.StringAttribute{Optional: true,
				Description: "noeviction (redis's default), allkeys-lru, allkeys-lfu, allkeys-random, volatile-lru, volatile-lfu, volatile-random or volatile-ttl."},
		}}
	attrs["profile"] = schema.SingleNestedAttribute{Optional: true,
		Description: "MongoDB: the profiler at level 1 for every database of the server; operations slower than slowms are written to system.profile and listed as slow operations on the Insights tab (rendered onto mongod's command line; changing it restarts the database).",
		Attributes: map[string]schema.Attribute{
			"slowms": schema.Int64Attribute{Required: true,
				Description: "The slow operation threshold in milliseconds, 1 to 60000."},
		}}
	attrs["params"] = schema.MapAttribute{Optional: true, ElementType: types.StringType,
		Description: "Postgres, MySQL, MariaDB, MongoDB, Redis, Valkey: engine configuration parameters from the kind's allow list (GET /api/addons/{id}/params lists it), e.g. max_connections, work_mem, statement_timeout, innodb_buffer_pool_size; values are checked by type (sizes with units, durations, enums, booleans). Rendered onto the server's command line; changing one restarts the database. Parameters flotila sets itself (shared_preload_libraries, performance_schema, maxmemory, replication) are refused: use insights, redis or profile. Write names and values the way the allow list spells them (e.g. 256MB, off), or the server's canonical form shows as a change."}
	attrs["maintenance"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Postgres: a scheduled VACUUM (ANALYZE) of the whole database, run by the control plane through exec in the primary; the runs are recorded (GET /api/addons/{id}/maintenance).",
		Attributes: map[string]schema.Attribute{
			"schedule": schema.StringAttribute{Required: true,
				Description: "A cron expression in UTC, at most once an hour (\"0 3 * * 0\": Sundays at 03:00)."},
		}}
	attrs["refresh"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Refresh this database from another database of the project (staging from production): the control plane restores the source's latest backup into it on the schedule or on demand (POST /api/addons/{id}/refresh), recorded in GET /api/addons/{id}/refresh; db_refresh_failed is notified. Refused for a database in a protected environment; setting or changing it needs the project's admin.",
		Attributes: map[string]schema.Attribute{
			"from": schema.StringAttribute{Required: true,
				Description: "The source database's ID (<project>--<environment>--<name>): same project and kind, with a backup schedule."},
			"schedule": schema.StringAttribute{Optional: true,
				Description: "A cron expression in UTC, at most once an hour (\"0 4 * * *\"). Unset: only on demand."},
			"mask": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Run the source's masking rules on the copy after the restore (postgres, mysql, mariadb; the source needs rules)."},
			"stop_apps": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Pause the apps linked to this database while the refresh runs and resume them after it."},
		}}
	attrs["updates"] = schema.SingleNestedAttribute{Optional: true,
		Description: "Minor version updates: the control plane looks in the registry for newer tags of the same major (postgres 16.x, mysql 8.4.x, redis 7.x) and notifies db_update_available, or with minor = \"apply\" updates the tag in place in the window (a pre-update backup, replicas first, then the primary). An applied update changes the database's version on the server: add version to the resource's lifecycle ignore_changes.",
		Attributes: map[string]schema.Attribute{
			"minor": schema.StringAttribute{Required: true,
				Description: "off, notify or apply."},
			"window": schema.SingleNestedAttribute{Optional: true,
				Description: "The maintenance window apply updates in (needed for apply).",
				Attributes: map[string]schema.Attribute{
					"cron": schema.StringAttribute{Required: true,
						Description: "When the window opens: five cron fields (\"0 3 * * 0\": Sundays at 03:00)."},
					"duration": schema.StringAttribute{Required: true,
						Description: "How long it stays open, 15m to 24h (\"2h\")."},
					"time_zone": schema.StringAttribute{Optional: true,
						Description: "The cron's time zone (IANA name); unset: UTC."},
				}},
		}}
	attrs["purge_data_on_destroy"] = schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
		Description: "Delete the data volume with the database. By default the data stays on disk and a database of the same name gets it back."}
	resp.Schema = schema.Schema{Description: "An add-on: a database (PostgreSQL, MySQL, Redis, ...) or a service (s3, nats, ...).", Attributes: attrs}
}

func (r *databaseResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func dbID(m *databaseModel) string {
	return m.Project.ValueString() + "--" + m.Environment.ValueString() + "--" + m.Name.ValueString()
}

func (r *databaseResource) write(ctx context.Context, m *databaseModel) error {
	id := dbID(m)
	if !m.ID.IsNull() && !m.ID.IsUnknown() {
		id = m.ID.ValueString()
	}
	b := map[string]any{"project": m.Project.ValueString(), "environment": m.Environment.ValueString(), "name": m.Name.ValueString(), "kind": m.Kind.ValueString()}
	if v := strPtr(m.Version); v != nil {
		b["version"] = *v
	}
	if v := intPtr(m.CPU); v != nil {
		b["cpu"] = *v
	}
	if v := intPtr(m.MemoryMB); v != nil {
		b["memory_mb"] = *v
	}
	if v := intPtr(m.Replicas); v != nil && *v > 0 {
		b["replicas"] = *v
	}
	if !m.Insights.IsNull() && !m.Insights.IsUnknown() {
		b["insights"] = m.Insights.ValueBool()
	}
	if !m.Extensions.IsNull() && !m.Extensions.IsUnknown() {
		b["extensions"] = strList(ctx, m.Extensions)
	}
	if !m.PGExtensions.IsUnknown() {
		// Null sends [] (the list is the configuration's): the server
		// takes them off the list and drops none.
		b["pg_extensions"] = append([]string{}, strList(ctx, m.PGExtensions)...)
	}
	if m.Placement != nil {
		b["placement"] = placementBody(m.Placement)
	}
	if f := m.Failover; f != nil {
		fo := map[string]any{}
		if v := intPtr(f.AfterSeconds); v != nil {
			fo["after_seconds"] = *v
		}
		b["failover"] = fo
	}
	if ro := m.Rotate; ro != nil {
		rot := map[string]any{}
		if v := strPtr(ro.Every); v != nil && *v != "" {
			rot["every"] = *v
		}
		b["rotate"] = rot
	}
	if rd := m.Redis; rd != nil {
		rs := map[string]any{}
		if v := strPtr(rd.MaxMemory); v != nil && *v != "" {
			rs["maxmemory"] = *v
		}
		if v := strPtr(rd.MaxMemoryPolicy); v != nil && *v != "" {
			rs["maxmemory_policy"] = *v
		}
		b["redis"] = rs
	}
	if !m.Params.IsUnknown() {
		b["params"] = map[string]string{}
		if p := strMap(ctx, m.Params); p != nil {
			b["params"] = p
		}
	}
	if pr := m.Profile; pr != nil {
		b["profile"] = map[string]any{"slowms": pr.SlowMS.ValueInt64()}
	}
	if mt := m.Maintenance; mt != nil {
		b["maintenance"] = map[string]any{"schedule": mt.Schedule.ValueString()}
	}
	if rf := m.Refresh; rf != nil {
		b["refresh"] = map[string]any{"from": rf.From.ValueString(), "schedule": rf.Schedule.ValueString(),
			"mask": rf.Mask.ValueBool(), "stop_apps": rf.StopApps.ValueBool()}
	}
	if u := m.Updates; u != nil {
		ub := map[string]any{"minor": u.Minor.ValueString()}
		if w := u.Window; w != nil {
			ub["window"] = map[string]any{"cron": w.Cron.ValueString(), "duration": w.Duration.ValueString(), "time_zone": w.TimeZone.ValueString()}
		}
		b["updates"] = ub
	}
	if p := m.Pooler; p != nil {
		pl := map[string]any{}
		if v := strPtr(p.Mode); v != nil && *v != "" {
			pl["mode"] = *v
		}
		if v := intPtr(p.PoolSize); v != nil {
			pl["pool_size"] = *v
		}
		if v := intPtr(p.MaxClients); v != nil {
			pl["max_clients"] = *v
		}
		b["pooler"] = pl
	}
	if m.Backup != nil {
		bk := map[string]any{"schedule": m.Backup.Schedule.ValueString()}
		if m.Backup.PITR.ValueBool() {
			bk["pitr"] = true
		}
		if v := strPtr(m.Backup.Drill); v != nil && *v != "" {
			dr := map[string]any{"schedule": *v}
			if c := strPtr(m.Backup.Check); c != nil && *c != "" {
				dr["check"] = *c
			}
			bk["drill"] = dr
		}
		if v := intPtr(m.Backup.KeepDaily); v != nil {
			bk["keep_daily"] = *v
		}
		if v := intPtr(m.Backup.KeepWeek); v != nil && *v > 0 {
			bk["keep_weekly"] = *v
		}
		if v := intPtr(m.Backup.KeepMonth); v != nil && *v > 0 {
			bk["keep_monthly"] = *v
		}
		if !m.Backup.Copy.IsNull() && !m.Backup.Copy.IsUnknown() && m.Backup.Copy.ValueBool() {
			bk["copy"] = true
		}
		an := map[string]any{}
		if m.Backup.AnOff.ValueBool() {
			an["off"] = true
		}
		for k, v := range map[string]types.Int64{"shrink_percent": m.Backup.AnShrink, "slow_factor": m.Backup.AnSlow, "failures": m.Backup.AnFail} {
			if p := intPtr(v); p != nil && *p > 0 {
				an[k] = *p
			}
		}
		if len(an) > 0 {
			bk["anomaly"] = an
		}
		b["backup"] = bk
	}
	before := r.c.jobVersion(ctx, "addons", id)
	if err := r.c.do(ctx, "PUT", "/api/addons/"+url.PathEscape(id), b, nil); err != nil {
		return err
	}
	var werr error
	if m.WaitForHealthy.ValueBool() {
		werr = r.c.waitHealthy(ctx, "addons", id, before, 15*time.Minute)
	}
	if err := r.read(ctx, id, m); err != nil {
		return err
	}
	return werr // the database exists: state is kept (tainted on create)
}

func (r *databaseResource) read(ctx context.Context, id string, m *databaseModel) error {
	var out struct {
		DB apiDB `json:"addon"`
	}
	if err := r.c.do(ctx, "GET", "/api/addons/"+url.PathEscape(id), nil, &out); err != nil {
		return err
	}
	d := out.DB
	m.ID, m.Project, m.Environment, m.Name = types.StringValue(d.ID), types.StringValue(d.Project), types.StringValue(d.Environment), types.StringValue(d.Name)
	m.Kind, m.Version = types.StringValue(d.Kind), types.StringValue(d.Version)
	m.CPU, m.MemoryMB, m.Replicas = types.Int64Value(d.CPU), types.Int64Value(d.MemoryMB), types.Int64Value(d.Replicas)
	m.Insights = types.BoolValue(d.Insights != nil && *d.Insights)
	if len(d.Extensions) > 0 || !m.Extensions.IsNull() {
		m.Extensions = listOf(d.Extensions, m.Extensions)
	}
	if len(d.PGExt) > 0 || !m.PGExtensions.IsNull() {
		m.PGExtensions = listOf(d.PGExt, m.PGExtensions)
	}
	if m.Placement != nil || d.Placement != nil {
		m.Placement = placementState(d.Placement, m.Placement)
	}
	if d.Backup == nil {
		m.Backup = nil
	} else {
		prior := dbBackupModel{Drill: types.StringNull(), Check: types.StringNull()}
		if m.Backup != nil {
			prior = *m.Backup
		}
		m.Backup = &dbBackupModel{Schedule: types.StringValue(d.Backup.Schedule), KeepDaily: types.Int64Value(d.Backup.KeepDaily), PITR: types.BoolValue(d.Backup.PITR),
			KeepWeek: types.Int64Value(d.Backup.KeepWeek), KeepMonth: types.Int64Value(d.Backup.KeepMonth), Copy: types.BoolValue(d.Backup.Copy),
			Drill: types.StringNull(), Check: types.StringNull(),
			AnShrink: types.Int64Value(0), AnSlow: types.Int64Value(0), AnFail: types.Int64Value(0), AnOff: types.BoolValue(false)}
		if an := d.Backup.Anomaly; an != nil {
			m.Backup.AnShrink, m.Backup.AnSlow, m.Backup.AnFail, m.Backup.AnOff = types.Int64Value(an.ShrinkPercent), types.Int64Value(an.SlowFactor), types.Int64Value(an.Failures), types.BoolValue(an.Off)
		}
		if dr := d.Backup.Drill; dr != nil {
			m.Backup.Drill, m.Backup.Check = types.StringValue(dr.Schedule), optString(dr.Check, prior.Check)
		}
	}
	m.Failover = nil
	if f := d.Failover; f != nil {
		m.Failover = &dbFailoverModel{AfterSeconds: types.Int64Value(f.AfterSeconds)}
	}
	m.Redis = nil
	if rd := d.Redis; rd != nil {
		m.Redis = &dbRedisModel{MaxMemory: types.StringNull(), MaxMemoryPolicy: types.StringNull()}
		if rd.MaxMemory != "" {
			m.Redis.MaxMemory = types.StringValue(rd.MaxMemory)
		}
		if rd.MaxMemoryPolicy != "" {
			m.Redis.MaxMemoryPolicy = types.StringValue(rd.MaxMemoryPolicy)
		}
	}
	m.Profile = nil
	if pr := d.Profile; pr != nil {
		m.Profile = &dbProfileModel{SlowMS: types.Int64Value(pr.SlowMS)}
	}
	m.Params = paramsState(ctx, d.Params, m.Params)
	m.Maintenance = nil
	if mt := d.Maintenance; mt != nil {
		m.Maintenance = &dbMaintenanceModel{Schedule: types.StringValue(mt.Schedule)}
	}
	m.Refresh = nil
	if rf := d.Refresh; rf != nil {
		m.Refresh = &dbRefreshModel{From: types.StringValue(rf.From), Schedule: types.StringNull(), Mask: types.BoolValue(rf.Mask), StopApps: types.BoolValue(rf.StopApps)}
		if rf.Schedule != "" {
			m.Refresh.Schedule = types.StringValue(rf.Schedule)
		}
	}
	// minor = "off" without a window is no setting on the server: kept.
	if prev := m.Updates; !(d.Updates == nil && prev != nil && prev.Minor.ValueString() == "off" && prev.Window == nil) {
		m.Updates = nil
	}
	if u := d.Updates; u != nil {
		m.Updates = &dbUpdatesModel{Minor: types.StringValue(u.Minor)}
		if u.Minor == "" {
			m.Updates.Minor = types.StringValue("off")
		}
		if w := u.Window; w != nil {
			m.Updates.Window = &dbUpdateWindowModel{Cron: types.StringValue(w.Cron), Duration: types.StringValue(w.Duration), TimeZone: types.StringNull()}
			if w.TimeZone != "" {
				m.Updates.Window.TimeZone = types.StringValue(w.TimeZone)
			}
		}
	}
	m.Rotate = nil
	if ro := d.Rotate; ro != nil {
		m.Rotate = &dbRotateModel{Every: types.StringNull()}
		if ro.Every != "" {
			m.Rotate.Every = types.StringValue(ro.Every)
		}
	}
	m.Pooler = nil
	if p := d.Pooler; p != nil {
		m.Pooler = &dbPoolerModel{Mode: types.StringValue(p.Mode), PoolSize: types.Int64Value(p.PoolSize), MaxClients: types.Int64Value(p.MaxClients)}
	}
	if m.PurgeOnDestroy.IsNull() || m.PurgeOnDestroy.IsUnknown() {
		m.PurgeOnDestroy = types.BoolValue(false)
	}
	if m.WaitForHealthy.IsNull() || m.WaitForHealthy.IsUnknown() {
		m.WaitForHealthy = types.BoolValue(true)
	}
	return nil
}

func (r *databaseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create database", err.Error())
		if m.ID.IsUnknown() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *databaseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, m.ID.ValueString(), &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read database", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *databaseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update database", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *databaseResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	q := ""
	if m.PurgeOnDestroy.ValueBool() {
		q = "?purge_data=true"
	}
	// An app that linked it may still be going away: retry "is linked to".
	var err error
	for range 12 {
		err = r.c.do(ctx, "DELETE", "/api/addons/"+url.PathEscape(m.ID.ValueString())+q, nil, nil)
		if err == nil || errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "linked to") {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete database", err.Error())
	}
}

func (r *databaseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// paramsState keeps the configuration's spelling of a parameter the
// server stored in its canonical form (name case and - or _, value case:
// "8mb" is stored as "8MB").
func paramsState(ctx context.Context, vals map[string]string, prior types.Map) types.Map {
	fold := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	byFold := map[string]string{}
	for k := range strMap(ctx, prior) {
		byFold[fold(k)] = k
	}
	pm := strMap(ctx, prior)
	out := map[string]string{}
	for k, v := range vals {
		if pk, ok := byFold[fold(k)]; ok && strings.EqualFold(pm[pk], v) {
			k, v = pk, pm[pk]
		}
		out[k] = v
	}
	return mapOf(out, prior)
}
