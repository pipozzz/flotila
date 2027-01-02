package app

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

var tagRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var envRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Kind describes a database template.
type Kind struct {
	Image    string // repository, tag comes from Database.Version
	Version  string // default tag
	Port     int
	DataDir  string
	Scheme   string // URL scheme for DATABASE_URL-style links
	EnvVar   string // default env name for a link
	MemoryMB int
	URLQuery string // appended to a link's URL, e.g. ?authSource=admin
	// NoBackup: the kind has no backups (a search index rebuilt from the
	// app's data, a message queue), so no restore, clone or drills either.
	NoBackup bool
	// Service kinds are not databases (object storage, search, queues);
	// the UI lists them as services. They share the database model.
	Service bool
}

var Kinds = map[string]Kind{
	"postgres": {Image: "postgres", Version: "17-alpine", Port: 5432, DataDir: "/var/lib/postgresql/data", Scheme: "postgres", EnvVar: "DATABASE_URL", MemoryMB: 512},
	"mysql":    {Image: "mysql", Version: "8.4", Port: 3306, DataDir: "/var/lib/mysql", Scheme: "mysql", EnvVar: "DATABASE_URL", MemoryMB: 768},
	"mariadb":  {Image: "mariadb", Version: "11.4", Port: 3306, DataDir: "/var/lib/mysql", Scheme: "mysql", EnvVar: "DATABASE_URL", MemoryMB: 512},
	"mongodb":  {Image: "mongo", Version: "8.2", Port: 27017, DataDir: "/data/db", Scheme: "mongodb", EnvVar: "MONGODB_URL", MemoryMB: 1024, URLQuery: "?authSource=admin"},
	"libsql":   {Image: "ghcr.io/tursodatabase/libsql-server", Version: "v0.24.33", Port: 8080, DataDir: "/var/lib/sqld", Scheme: "http", EnvVar: "LIBSQL_URL", MemoryMB: 256},
	"redis":    {Image: "redis", Version: "7.4-alpine", Port: 6379, DataDir: "/data", Scheme: "redis", EnvVar: "REDIS_URL", MemoryMB: 256},
	// Valkey (the Redis fork): the same protocol, so the same redis://
	// URL in REDIS_URL and redis's code paths (RedisLike).
	"valkey": {Image: "valkey/valkey", Version: "9.2-alpine", Port: 6379, DataDir: "/data", Scheme: "redis", EnvVar: "REDIS_URL", MemoryMB: 256},
	// ClickHouse over its HTTP interface: http://app:<password>@host:port/<name>.
	"clickhouse": {Image: "clickhouse/clickhouse-server", Version: "26.8-alpine", Port: 8123, DataDir: "/var/lib/clickhouse", Scheme: "http", EnvVar: "CLICKHOUSE_URL", MemoryMB: 1536},
	// S3-compatible object storage (Garage, one node): one bucket named like
	// the service and one access key.
	"s3":          {Image: "dxflrs/garage", Version: "v2.6.0", Port: 3900, DataDir: "/var/lib/garage", Scheme: "http", EnvVar: "S3_ENDPOINT", MemoryMB: 256, Service: true},
	"meilisearch": {Image: "getmeili/meilisearch", Version: "v1.60", Port: 7700, DataDir: "/meili_data", Scheme: "http", EnvVar: "MEILI_URL", MemoryMB: 512, NoBackup: true, Service: true},
	// NATS with JetStream (streams and key-value stored on the volume).
	"nats": {Image: "nats", Version: "2.15-alpine", Port: 4222, DataDir: "/data", Scheme: "nats", EnvVar: "NATS_URL", MemoryMB: 256, NoBackup: true, Service: true},
	// RabbitMQ with the management plugin (the -management images): one
	// user and one vhost named like the service. Backups hold the vhost's
	// definitions (queues, exchanges, bindings, policies), not messages.
	"rabbitmq": {Image: "rabbitmq", Version: "4.4-management-alpine", Port: 5672, DataDir: "/var/lib/rabbitmq", Scheme: "amqp", EnvVar: "RABBITMQ_URL", MemoryMB: 512, Service: true},
	// Qdrant (vector search): REST on 6333, gRPC on 6334 (GRPCService),
	// one API key. Backups hold a snapshot per collection.
	"qdrant": {Image: "qdrant/qdrant", Version: "v1.21.0", Port: 6333, DataDir: "/qdrant/storage", Scheme: "http", EnvVar: "QDRANT_URL", MemoryMB: 1024, Service: true},
	// Redpanda (Kafka API): one broker, SASL/SCRAM for every client
	// (superuser app), the Admin API only inside the task. No backups.
	"redpanda": {Image: "redpandadata/redpanda", Version: "v26.2.8", Port: 9092, DataDir: "/var/lib/redpanda/data", Scheme: "kafka", EnvVar: "KAFKA_BROKERS", MemoryMB: 1024, NoBackup: true, Service: true},
}

// Redpanda's listeners. The Kafka API listens three times, each with SASL:
// the cluster listener on Port (advertised as the node's address and host
// port, the address Consul publishes, so apps reach it through links), the
// proxy listener on RedpandaProxyPort (published like it, advertised as
// 127.0.0.1:RedpandaProxyLocal: the local end of flotila proxy) and the
// task's own on RedpandaLocalPort (127.0.0.1, for rpk through exec). The
// Admin API listens on 127.0.0.1:RedpandaAdminPort only and asks for the
// superuser's password as well.
const (
	RedpandaProxyPort  = 9093
	RedpandaLocalPort  = 9094
	RedpandaAdminPort  = 9644
	RedpandaProxyLocal = 9092
	// RedpandaMechanism is the SASL mechanism of the user app.
	RedpandaMechanism = "SCRAM-SHA-256"
	// RedpandaUID owns the data directory (the image runs as redpanda).
	RedpandaUID = 101
	// RedpandaMinMemoryMB: Seastar takes most of the reservation; below
	// this the broker does not start reliably.
	RedpandaMinMemoryMB = 512
)

// VolumeUID is the owner a kind's new data volume needs (0: root's): the
// images that do not start as root cannot chown it themselves.
func VolumeUID(kind string) int {
	if kind == "redpanda" {
		return RedpandaUID
	}
	return 0
}

// QdrantGRPCPort is Qdrant's gRPC port; the job publishes it as the port
// label "grpc" and registers it in Consul as GRPCService.
const QdrantGRPCPort = 6334

// GRPCService is the Consul service of a Qdrant service's gRPC API.
func GRPCService(id string) string { return id + "--grpc" }

// RabbitMQManagementPort is the management plugin's HTTP port (its API and
// UI); the job publishes it as the port label "management" and registers
// it in Consul as ManagementService.
const RabbitMQManagementPort = 15672

// ManagementService is the Consul service of a RabbitMQ service's
// management API (links' RABBITMQ_MANAGEMENT_URL, backups, restores).
func ManagementService(id string) string { return id + "--management" }

// ClickHouseNativePort is ClickHouse's native TCP protocol port (clients
// such as clickhouse-go and golang-migrate's clickhouse driver); the job
// publishes it as the port label "native" and registers it in Consul as
// NativeService.
const ClickHouseNativePort = 9000

// NativeService is the Consul service of a ClickHouse service's native
// TCP protocol (links' CLICKHOUSE_NATIVE_URL, flotila proxy -native).
func NativeService(id string) string { return id + "--native" }

// KindParts are the link parts (DBLink.EnvParts keys, references'
// DBRefParts) only some kinds have, each read from a Consul service of
// its own (PartService).
var KindParts = map[string][]string{"clickhouse": {"native_url", "native_hostport"}}

// PartService is the Consul service a kind-specific part is read from
// ("" for the parts of the link's own service).
func PartService(db, part string) string {
	if strings.HasPrefix(part, "native_") {
		return NativeService(db)
	}
	return ""
}

// ValidateParts checks the link's env_parts against its kind (filled in).
func (l DBLink) ValidateParts() error {
	for _, part := range slices.Sorted(maps.Keys(l.EnvParts)) {
		if !slices.Contains(LinkParts, part) && !slices.Contains(KindParts[l.Kind], part) {
			return fmt.Errorf("database %q: env_parts: %s has no part %q", l.DB, l.Kind, part)
		}
	}
	return nil
}

// KindNames lists the kinds in the order the docs and errors give them.
var KindNames = []string{"postgres", "mysql", "mariadb", "mongodb", "libsql", "redis", "valkey", "clickhouse", "s3", "meilisearch", "nats", "rabbitmq", "qdrant", "redpanda"}

// EngineDB is the name of the database inside the engine: the service's
// name, except ClickHouse, whose entrypoint does not quote it (dashes
// become underscores).
func EngineDB(kind, name string) string {
	if kind == "clickhouse" {
		return strings.ReplaceAll(name, "-", "_")
	}
	return name
}

// ReservedDBNames are, per kind, the databases a server keeps for itself:
// a database record whose EngineDB is one of them would point its apps,
// insights, the console and dumps at the server's own schema. Names only
// hold lowercase letters, digits and dashes, so the underscore names can
// only come from ClickHouse (EngineDB turns dashes into underscores).
var ReservedDBNames = map[string][]string{
	"postgres":   {"postgres", "template0", "template1"},
	"mysql":      {"mysql", "sys", "information_schema", "performance_schema"},
	"mariadb":    {"mysql", "sys", "information_schema", "performance_schema"},
	"mongodb":    {"admin", "config", "local"},
	"clickhouse": {"system", "information_schema"},
}

// ReservedDBName refuses a new database whose name is one of its server's
// own databases (ReservedDBNames). Checked on create only: an existing
// record with such a name keeps loading and saving.
func ReservedDBName(kind, name string) error {
	if slices.Contains(ReservedDBNames[kind], strings.ToLower(EngineDB(kind, name))) {
		return fmt.Errorf("name %q is reserved: %s keeps a database of that name for itself (reserved: %s)", name, kind, strings.Join(ReservedDBNames[kind], ", "))
	}
	return nil
}

// S3Region is the region the object storage answers for.
const S3Region = "garage"

// S3Key splits an s3 service's generated secret into its access key ID
// (Garage's format: GK and 24 hex digits) and secret key (64 hex digits).
func S3Key(pw string) (id, secret string) {
	if len(pw) < 24 {
		return "", pw
	}
	return "GK" + pw[:24], pw[24:]
}

// DBUser is the application user created in SQL databases.
const DBUser = "app"

// Database is a single-instance database on a Nomad dynamic host volume.
// Its password lives in nomad/jobs/<name> (readable only by its own job).
type Database struct {
	// Expect: the modify index the record must still have when it is
	// written (an If-Match write, store/etag.go); 0: no check.
	Expect uint64 `json:"-"`
	// ID is the Nomad job ID and storage key: <project>--<environment>--<name>
	// (older databases: their name). Name is also the database inside the
	// engine (POSTGRES_DB / MYSQL_DATABASE).
	ID          string    `json:"id"`
	Environment string    `json:"environment"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`              // one of KindNames
	Version     string    `json:"version,omitempty"` // image tag
	CPU         int       `json:"cpu,omitempty"`
	MemoryMB    int       `json:"memory_mb,omitempty"`
	Backup      *DBBackup `json:"backup,omitempty"`
	Project     string    `json:"project"`
	// Extensions (postgres): "vector", "postgis" or "timescaledb" run an
	// image of the same major version that carries it (ExtensionImages)
	// and create the extension. Extensions cannot be removed.
	Extensions []string `json:"extensions,omitempty"`
	// PGExtensions (postgres): extensions created in the database with
	// CREATE EXTENSION IF NOT EXISTS (app/pgext.go), from PGContrib or
	// the one the image carries. Never dropped automatically: one taken
	// off the list stays installed until the project's admin drops it.
	PGExtensions []string `json:"pg_extensions,omitempty"`
	// Origin: the database was created by a point-in-time restore of
	// another one (set by the platform, never by a PUT).
	Origin *DBOrigin `json:"origin,omitempty"`
	// Upgrade: the database was created by a major version upgrade of
	// another one (set by the platform, never by a PUT).
	Upgrade *DBUpgrade `json:"upgrade,omitempty"`
	// Replicas (postgres, mysql, mariadb, mongodb): standbys that replicate
	// from the primary (Postgres streaming, MySQL/MariaDB GTID replication,
	// a MongoDB replica set, always with two),
	// each on its own volume (another node when there is one). They serve
	// the read-only endpoint (service <id>--ro) and the backups; one can
	// be promoted.
	Replicas int `json:"replicas,omitempty"`
	// Primary is the member that runs as the primary (0: the first, set by
	// a promote, never by a PUT).
	Primary int `json:"primary,omitempty"`
	// MemberPort: the first of the database's fixed ports (set by the
	// platform, never by a PUT). MongoDB with replicas: a port per member.
	// The other kinds with replicas: every member's port, each on its own
	// node, and the pooler's next to it (stableaddr.go).
	MemberPort int `json:"member_port,omitempty"`
	// Pooler (postgres): PgBouncer in front of the primary (service
	// <id>--pool), for links with "pooled".
	Pooler *DBPooler `json:"pooler,omitempty"`
	// Failover (with replicas): promote a replica on its own when
	// the primary's node is down (see DBFailover).
	Failover *DBFailover `json:"failover,omitempty"`
	// Failovers are the latest automatic promotes (set by the platform,
	// never by a PUT; newest last, at most MaxFailoverRecords).
	Failovers []DBFailoverRecord `json:"failovers,omitempty"`
	// Insights: the query statistics of the Insights tab
	// (server/insights.go, server/myinsights.go). Postgres: preload
	// pg_stat_statements (new databases get it). MySQL: performance_schema,
	// on unless this is false. MariaDB: performance_schema, off unless this
	// is true (it costs memory). An omitted value keeps the stored one;
	// changing it restarts the database.
	Insights *bool `json:"insights,omitempty"`
	// Masking: rules run on this database's copies after a restore
	// (preview data, environment copies, clones with mask; app/masking.go).
	Masking []MaskRule `json:"masking,omitempty"`
	// Placement: the node pool the database (its volumes) lives in.
	Placement *Placement `json:"placement,omitempty"`
	// Rotate: the platform may change the password (Rotation).
	Rotate *Rotation `json:"rotate,omitempty"`
	// Redis: maxmemory and maxmemory-policy (app/redis.go).
	Redis *RedisSettings `json:"redis,omitempty"`
	// Profile (mongodb): the profiler's slow operation threshold
	// (app/mongo.go); unset: the profiler is off.
	Profile *MongoProfile `json:"profile,omitempty"`
	// Maintenance (postgres): a scheduled VACUUM (ANALYZE) of the whole
	// database (app/pgmaint.go).
	Maintenance *DBMaintenance `json:"maintenance,omitempty"`
	// Refresh: restore another database's latest backup into this one on
	// a schedule or on demand (app/dbrefresh.go).
	Refresh *DBRefresh `json:"refresh,omitempty"`
	// Updates: look for newer tags of the same major and notify or update
	// in a maintenance window (app/dbupdates.go).
	Updates *DBUpdates `json:"updates,omitempty"`
	// Updating: a minor update moving the members in turn (set by the
	// platform, never by a PUT; app/dbupdates.go).
	Updating *DBMemberUpdate `json:"updating,omitempty"`
	// Move: the servers are moving to other nodes; Moves: the latest
	// finished moves, newest last. JobPools: the job's meta flotila.pools as
	// it was before a move, kept because a new value would restart every
	// server at once. All set by the platform, never by a PUT
	// (app/dbmove.go).
	Move     *DBMove        `json:"move,omitempty"`
	Moves    []DBMoveRecord `json:"moves,omitempty"`
	JobPools *string        `json:"job_pools,omitempty"`
	// Params: engine configuration parameters from the kind's allow list
	// (ParamDefs), rendered onto the server's command line after the
	// platform's own options; changing one restarts the database
	// (app/dbparams.go).
	Params DBParams `json:"params,omitempty"`
}

// InsightsOn reports whether the database runs with its query statistics:
// pg_stat_statements (postgres) or performance_schema (mysql, mariadb).
func (d *Database) InsightsOn() bool {
	switch d.Kind {
	case "postgres", "mariadb":
		return d.Insights != nil && *d.Insights
	case "mysql":
		return d.Insights == nil || *d.Insights // the server's default
	}
	return false
}

// MyArgs are the MySQL or MariaDB server options the platform sets (after
// the image's entrypoint, which puts the server in front of options).
// The database's params follow (performance_schema is not one of them).
func (d *Database) MyArgs() []string {
	var out []string
	switch {
	case d.Kind == "mariadb" && d.InsightsOn():
		out = []string{"--performance-schema=ON"}
	case d.Kind == "mysql" && !d.InsightsOn():
		out = []string{"--performance-schema=OFF"}
	}
	if d.Kind == "mysql" || d.Kind == "mariadb" {
		out = append(out, d.myParamArgs()...)
	}
	return out
}

// PGArgs are the postgres server options the platform sets, then the
// database's params (none of which the platform sets: ManagedParams).
func (d *Database) PGArgs() []string {
	var preload, args []string
	for _, e := range d.Extensions {
		if x := ExtensionImages[e]; x.Preload != "" && d.Kind == "postgres" {
			preload = append(preload, x.Preload)
		}
	}
	if d.HasExtension("timescaledb") {
		args = append(args, "-c", "timescaledb.telemetry_level=off")
	}
	if d.InsightsOn() {
		preload = append(preload, "pg_stat_statements")
		args = append(args, "-c", "pg_stat_statements.track=top", "-c", "track_io_timing=on")
	}
	if d.Kind == "postgres" {
		args = append(args, d.pgParamArgs()...)
	}
	if len(preload) > 0 {
		args = append([]string{"-c", "shared_preload_libraries=" + strings.Join(preload, ",")}, args...)
	}
	if len(args) == 0 {
		return nil
	}
	return args
}

// DBFailover: when Nomad's servers have had the primary's node down for
// AfterSeconds, the replica that received the most is promoted. The
// old primary stops on its own when its Nomad client has lost the servers
// for FenceSeconds, so it accepts no writes by then.
type DBFailover struct {
	AfterSeconds int `json:"after_seconds,omitempty"` // default 60
}

// DBFailoverRecord is one automatic promote.
type DBFailoverRecord struct {
	Time   time.Time `json:"time"`
	From   int       `json:"from"` // the member that was the primary
	To     int       `json:"to"`
	Reason string    `json:"reason"`
}

// FenceSeconds: a member's Nomad client stops it after this long without
// the servers. A server that dies costs a healthy node up to about 25 s
// (its client talked to that one), which must not stop its database. The
// servers call a node down after its heartbeat TTL (10 s or more) and the
// grace (30 s, bootstrap.sh), failover waits MinFailoverSeconds on top:
// the old primary has stopped before another member is promoted.
const (
	FenceSeconds       = 40
	MinFailoverSeconds = 30
	MaxFailoverRecords = 10
)

// DBPooler configures a database's PgBouncer.
type DBPooler struct {
	// Mode: transaction (default; a server connection per transaction)
	// or session (per client connection: session state, LISTEN, advisory
	// locks keep working).
	Mode string `json:"mode,omitempty"`
	// PoolSize: server connections per database and user (default 20).
	PoolSize int `json:"pool_size,omitempty"`
	// MaxClients: client connections the pooler accepts (default 1000).
	MaxClients int `json:"max_clients,omitempty"`
}

// MaxPoolSize keeps the pool below Postgres's 100 connections, with room
// for backups, replicas and direct links.
const MaxPoolSize = 80

// PoolSizeLimit is the largest pooler.pool_size: MaxPoolSize with
// postgres's default 100 connections, else max_connections less 20.
func (d *Database) PoolSizeLimit() int {
	if _, ok := d.Params["max_connections"]; !ok {
		return MaxPoolSize
	}
	return max(d.PGMaxConnections()-20, 1)
}

// PoolService is the Consul service of a database's pooler.
func PoolService(id string) string { return id + "--pool" }

// PoolerPort is the port PgBouncer listens on inside its container.
const PoolerPort = 6432

// MaxReplicas caps a database's standbys.
const MaxReplicas = 2

// ReplicaKinds are the kinds that can run replicas.
var ReplicaKinds = []string{"postgres", "mysql", "mariadb", "mongodb"}

// FailoverKinds are those whose primary flotila replaces (failover);
// MongoDB's members elect one by themselves.
var FailoverKinds = []string{"postgres", "mysql", "mariadb"}

// Replica set members listen on fixed ports, so their addresses in the
// set's configuration stay true after a restart: MemberPort for member 0,
// the next ones for the others.
const (
	MemberPortMin = 11000
	MemberPortMax = 11999
)

// MongoSet reports whether the MongoDB server runs as a replica set. One
// that had replicas stays a set (of one).
func (d *Database) MongoSet() bool { return d.Kind == "mongodb" && d.MemberPort > 0 }

// HA reports whether the database runs replicas.
func (d *Database) HA() bool { return d.Replicas > 0 && slices.Contains(ReplicaKinds, d.Kind) }

// Members is the number of database servers (the primary and its replicas).
func (d *Database) Members() int { return 1 + d.Replicas }

// MemberGroup is member i's task group: "db" for the first (the group of a
// database without replicas), then "db-1", "db-2".
func MemberGroup(i int) string {
	if i == 0 {
		return "db"
	}
	return fmt.Sprintf("db-%d", i)
}

// MemberVolume is member i's data volume.
func (d *Database) MemberVolume(i int) string {
	if i == 0 {
		return d.VolumeName()
	}
	return fmt.Sprintf("%s-%d", d.VolumeName(), i)
}

// ReplicaService is the Consul service of the replicas that are streaming
// (the read-only endpoint).
func ReplicaService(id string) string { return id + "--ro" }

// DBOrigin records a point-in-time restore into a new database. While
// Status is "restoring", the restore job fills the volume and the database
// job is not registered yet.
type DBOrigin struct {
	DB        string    `json:"addon"`         // the source database ID
	Name      string    `json:"name"`          // its name (the database inside Postgres)
	Time      time.Time `json:"time,omitzero"` // recovery target; zero: the end of the archived WAL
	Base      string    `json:"base"`          // restic snapshot of the base backup
	RestoreID string    `json:"restore_id"`    // the restore job's version (meta flotila.restore)
	Status    string    `json:"status"`        // restoring | ready | failed
	Error     string    `json:"error,omitempty"`
	Created   time.Time `json:"created"`
}

// Restoring: the volume is being filled, the database must not start.
func (d *Database) Restoring() bool { return d.Origin != nil && d.Origin.Status == "restoring" }

// PITR reports whether the database archives its WAL (point-in-time recovery).
func (d *Database) PITR() bool { return d.Kind == "postgres" && d.Backup != nil && d.Backup.PITR }

// Extensions available per kind.
var Extensions = map[string][]string{"postgres": {"vector", "postgis", "timescaledb"}}

// pgExtension is an extension's image and the Postgres majors it has.
type pgExtension struct {
	MinMajor, MaxMajor int
	Image              func(major int) string
	// Preload: the library must be in shared_preload_libraries.
	Preload string
}

// PostGISVersion is the PostGIS of the postgis images (13 has 3.5 at most).
const PostGISVersion = "3.6"

// ExtensionImages: one upstream image per extension, each built on the
// official postgres image (same entrypoint, data directory and user).
// Two extensions together have no such image: Validate refuses them.
var ExtensionImages = map[string]pgExtension{
	// Debian, one tag per major with the newest pgvector.
	"vector": {13, 18, func(m int) string { return fmt.Sprintf("pgvector/pgvector:pg%d", m) }, ""},
	// Debian, the major and the PostGIS version.
	"postgis": {13, 18, func(m int) string {
		if m == 13 {
			return "postgis/postgis:13-3.5"
		}
		return fmt.Sprintf("postgis/postgis:%d-%s", m, PostGISVersion)
	}, ""},
	// Alpine, the newest TimescaleDB for the major.
	"timescaledb": {15, 18, func(m int) string { return fmt.Sprintf("timescale/timescaledb:latest-pg%d", m) }, "timescaledb"},
}

// HasExtension reports whether the database enables extension e.
func (d *Database) HasExtension(e string) bool { return slices.Contains(d.Extensions, e) }

// PostgresMajor is the major version in a postgres tag: 17 for 17-alpine,
// 16.4 or 16; 0 if the tag does not start with one.
func PostgresMajor(tag string) int { return versionParts(tag)[0] }

// versionParts reads the dotted numbers a tag starts with: [8 4] for
// "8.4", [11 4 5] for "11.4.5-noble", [0] for "lts".
func versionParts(tag string) []int {
	out := []int{0}
	for _, c := range tag {
		switch {
		case c >= '0' && c <= '9':
			out[len(out)-1] = out[len(out)-1]*10 + int(c-'0')
		case c == '.':
			out = append(out, 0)
		default:
			return out
		}
	}
	return out
}

// replicaVersionErr says why the version tag cannot run replicas: they
// need Postgres 13+, MySQL 8.0.26+ (the replica statements and options
// without "master"/"slave") and MariaDB 10.5+ (SHOW/STOP REPLICA).
func (d *Database) replicaVersionErr() error {
	v := versionParts(d.Version)
	at := func(i int) int {
		if i < len(v) {
			return v[i]
		}
		return -1 // not in the tag: the image's newest
	}
	switch d.Kind {
	case "postgres":
		if v[0] < 13 {
			return fmt.Errorf("replicas: need a version tag starting with the Postgres major, 13 or newer (got %q)", d.Version)
		}
	case "mysql":
		if v[0] < 8 || v[0] == 8 && at(1) == 0 && at(2) >= 0 && at(2) < 26 {
			return fmt.Errorf("replicas: need a version tag starting with the MySQL version, 8.0.26 or newer (got %q)", d.Version)
		}
	case "mariadb":
		if v[0] < 10 || v[0] == 10 && at(1) >= 0 && at(1) < 5 {
			return fmt.Errorf("replicas: need a version tag starting with the MariaDB version, 10.5 or newer (got %q)", d.Version)
		}
	case "mongodb":
		if v[0] < 5 { // acknowledges writes by a majority from 5 on
			return fmt.Errorf("replicas: need a version tag starting with the MongoDB version, 5.0 or newer (got %q)", d.Version)
		}
	}
	return nil
}

// Normalize upgrades older records (see App.Normalize).
func (d *Database) Normalize() {
	if d.ID == "" {
		d.ID = d.Name // a record from before projects
	}
	if d.Project == "" {
		d.Project = "default"
	}
	if d.Environment == "" {
		d.Environment = "production"
	}
}

// What the forms and the CLI give a new add-on: a backup a day at 03:00
// UTC, kept for 14 days.
const (
	DefaultBackupSchedule = "0 3 * * *"
	DefaultKeepDaily      = 14
)

// DBBackup schedules a dump of the database to the restic repository.
type DBBackup struct {
	Schedule  string `json:"schedule"` // cron
	KeepDaily int    `json:"keep_daily,omitempty"`
	// KeepWeekly and KeepMonthly keep the newest backup of that many
	// weeks and months besides the daily ones (0: none).
	KeepWeekly  int `json:"keep_weekly,omitempty"`
	KeepMonthly int `json:"keep_monthly,omitempty"`
	// Copy stores each backup in the cluster's second repository too
	// (PUT /api/backups/copy), with the same retention.
	Copy bool `json:"copy,omitempty"`
	// PITR (postgres): stream the WAL to the repository continuously and
	// take a base backup with each scheduled backup, so a new database can
	// be restored to any point in time within the last KeepDaily days.
	PITR bool `json:"pitr,omitempty"`
	// Drill restores the latest backup into a throwaway database on its
	// own schedule and runs a check, so a broken backup shows up before it
	// is needed.
	Drill *DBDrill `json:"drill,omitempty"`
	// Anomaly: thresholds of the backup_anomaly alert over the project's
	// backups.anomaly (backupanomaly.go).
	Anomaly *BackupAnomaly `json:"anomaly,omitempty"`
}

// Retention is the backup's restic forget policy.
func (b *DBBackup) Retention() string {
	r := fmt.Sprintf("--keep-daily %d", b.KeepDaily)
	if b.KeepWeekly > 0 {
		r += fmt.Sprintf(" --keep-weekly %d", b.KeepWeekly)
	}
	if b.KeepMonthly > 0 {
		r += fmt.Sprintf(" --keep-monthly %d", b.KeepMonthly)
	}
	return r
}

// DBDrill schedules restore drills.
type DBDrill struct {
	Schedule string `json:"schedule"` // cron
	// Check runs against the restored database; empty: count the tables
	// (collections, keys). Postgres, MySQL and MariaDB take SQL, libsql
	// SQL, MongoDB a mongosh expression, Redis a command. A check that
	// errors fails the drill.
	Check string `json:"check,omitempty"`
}

// DBLink injects a database's connection URL into an app as Env.
type DBLink struct {
	DB   string `json:"addon"`          // database ID
	Name string `json:"name,omitempty"` // its name, filled in by the platform
	Env  string `json:"env,omitempty"`  // default by kind: DATABASE_URL / REDIS_URL
	Kind string `json:"kind,omitempty"` // filled in by the platform
	// Replica: connect to the read-only endpoint (a postgres database's
	// streaming replicas) instead of the primary.
	Replica bool `json:"replica,omitempty"`
	// Pooled: connect through the database's pooler (PgBouncer).
	Pooled bool `json:"pooled,omitempty"`
	// EnvParts also injects parts of the connection, for apps that do not
	// read a URL: {"host": "DB_HOST", "password": "DB_PASSWORD"}.
	EnvParts map[string]string `json:"env_parts,omitempty"`
	// Role gives the link a database user of its own (LinkUser) with
	// these rights: owner, readwrite or readonly (linkuser.go). Empty:
	// the database's shared user.
	Role string `json:"role,omitempty"`
	// Database: a database of the app's own inside the add-on instead of
	// its main one, made on the app's save (linkdb.go). The link then has
	// a user of its own; without a role it is the owner.
	Database string `json:"database,omitempty"`
	// Port: the fixed port of a database with a stable address, which the
	// link then uses (StableHost); 0: the address Consul gives. Filled in
	// before a job is rendered, never stored.
	Port int `json:"-"`
}

// Companions are the env variables a link sets next to Env for kinds whose
// URL carries no secret, as env name → part (a LinkParts key, or "region"):
//   - libsql: LIBSQL_URL → LIBSQL_AUTH_TOKEN
//   - meilisearch: MEILI_URL (or MEILI_HOST) → MEILI_MASTER_KEY
//   - s3: S3_ENDPOINT (or AWS_ENDPOINT_URL) → S3_ACCESS_KEY_ID,
//     S3_SECRET_ACCESS_KEY, S3_BUCKET, S3_REGION
//   - rabbitmq: RABBITMQ_URL → RABBITMQ_MANAGEMENT_URL (the management
//     API with the credentials, part "management")
//   - qdrant: QDRANT_URL → QDRANT_API_KEY
//   - clickhouse: CLICKHOUSE_URL → CLICKHOUSE_NATIVE_URL (the native TCP
//     protocol, clickhouse://, part "native_url")
//   - redpanda: KAFKA_BROKERS (host:port) → KAFKA_USERNAME,
//     KAFKA_PASSWORD, KAFKA_SASL_MECHANISM (part "mechanism")
func (l DBLink) Companions() [][2]string {
	if l.Env == "" {
		return nil
	}
	switch l.Kind {
	case "libsql":
		return [][2]string{{strings.TrimSuffix(l.Env, "_URL") + "_AUTH_TOKEN", "password"}}
	case "meilisearch":
		p, ok := strings.CutSuffix(l.Env, "_URL")
		if !ok {
			p = strings.TrimSuffix(l.Env, "_HOST")
		}
		return [][2]string{{p + "_MASTER_KEY", "password"}}
	case "s3":
		p := l.Env
		for _, suf := range []string{"_ENDPOINT_URL", "_ENDPOINT", "_URL"} {
			if t, ok := strings.CutSuffix(p, suf); ok {
				p = t
				break
			}
		}
		return [][2]string{{p + "_ACCESS_KEY_ID", "user"}, {p + "_SECRET_ACCESS_KEY", "password"}, {p + "_BUCKET", "database"}, {p + "_REGION", "region"}}
	case "rabbitmq":
		return [][2]string{{strings.TrimSuffix(l.Env, "_URL") + "_MANAGEMENT_URL", "management"}}
	case "qdrant":
		return [][2]string{{strings.TrimSuffix(l.Env, "_URL") + "_API_KEY", "password"}}
	case "clickhouse":
		return [][2]string{{strings.TrimSuffix(l.Env, "_URL") + "_NATIVE_URL", "native_url"}}
	case "redpanda":
		p := l.Env
		for _, suf := range []string{"_BOOTSTRAP_SERVERS", "_BROKERS", "_URL"} {
			if t, ok := strings.CutSuffix(p, suf); ok {
				p = t
				break
			}
		}
		return [][2]string{{p + "_USERNAME", "user"}, {p + "_PASSWORD", "password"}, {p + "_SASL_MECHANISM", "mechanism"}}
	}
	return nil
}

// LinkParts are the keys of DBLink.EnvParts.
var LinkParts = []string{"host", "port", "hostport", "user", "password", "database"}

func (d *Database) Image() string {
	if d.Kind == "postgres" && len(d.Extensions) > 0 {
		if x, ok := ExtensionImages[d.Extensions[0]]; ok {
			return x.Image(PostgresMajor(d.Version))
		}
	}
	k := Kinds[d.Kind]
	return k.Image + ":" + d.Version
}

// VolumeName is the dynamic host volume holding the data.
func (d *Database) VolumeName() string { return d.ID + "-data" }

func (d *Database) Defaults() {
	k, ok := Kinds[d.Kind]
	if !ok {
		return
	}
	if d.Version == "" {
		d.Version = k.Version
	}
	if d.CPU == 0 {
		d.CPU = 500
	}
	if d.MemoryMB == 0 {
		d.MemoryMB = k.MemoryMB
	}
	if d.Backup != nil && d.Backup.KeepDaily == 0 {
		d.Backup.KeepDaily = DefaultKeepDaily
	}
	d.normalizeRedis()
	d.normalizeMaintenance()
	d.normalizeRefresh()
	d.normalizeUpdates()
	d.normalizeParams()
	if f := d.Failover; f != nil && f.AfterSeconds == 0 {
		f.AfterSeconds = 60
	}
	if p := d.Pooler; p != nil {
		if p.Mode == "" {
			p.Mode = "transaction"
		}
		if p.PoolSize == 0 {
			p.PoolSize = 20
		}
		if p.MaxClients == 0 {
			p.MaxClients = 1000
		}
	}
}

func (d *Database) Validate() error {
	var errs []error
	errs = append(errs, d.Placement.validate("", false)...)
	if d.Insights != nil && *d.Insights && d.Kind != "postgres" && d.Kind != "mysql" && d.Kind != "mariadb" {
		errs = append(errs, errors.New("insights: postgres, mysql and mariadb only"))
	}
	errs = append(errs, validMaskRules(d.Kind, d.Masking)...)
	if err := validIDs(d.ID, d.Project, d.Environment, d.Name); err != nil {
		errs = append(errs, err)
	}
	k, ok := Kinds[d.Kind]
	if !ok {
		errs = append(errs, fmt.Errorf("kind %q: one of %s", d.Kind, strings.Join(KindNames, ", ")))
	}
	if ok && k.NoBackup && d.Backup != nil {
		errs = append(errs, fmt.Errorf("backup: not available for %s", d.Kind))
	}
	if d.Kind == "rabbitmq" && !strings.Contains(d.Version, "management") {
		errs = append(errs, fmt.Errorf("version %q: a -management tag (insights, backups and the management URL use the management plugin)", d.Version))
	}
	if d.Kind == "redpanda" && d.MemoryMB < RedpandaMinMemoryMB {
		errs = append(errs, fmt.Errorf("memory_mb: redpanda needs at least %d", RedpandaMinMemoryMB))
	}
	if d.Kind == "s3" && len(d.Name) < 3 {
		errs = append(errs, fmt.Errorf("name %q: the bucket name needs at least 3 characters", d.Name))
	}
	if !tagRe.MatchString(d.Version) {
		errs = append(errs, fmt.Errorf("invalid version %q", d.Version))
	}
	if d.MemoryMB < 64 {
		errs = append(errs, errors.New("memory_mb must be >= 64"))
	}
	if b := d.Backup; b != nil && (b.KeepDaily < 1 || b.KeepDaily > 3650 || b.KeepWeekly < 0 || b.KeepWeekly > 520 || b.KeepMonthly < 0 || b.KeepMonthly > 240) {
		errs = append(errs, errors.New("backup: keep_daily 1-3650, keep_weekly 0-520, keep_monthly 0-240"))
	}
	if b := d.Backup; b != nil && strings.TrimSpace(b.Schedule) == "" {
		errs = append(errs, errors.New("backup needs a schedule"))
	}
	if b := d.Backup; b != nil && b.Drill != nil {
		if strings.TrimSpace(b.Drill.Schedule) == "" {
			errs = append(errs, errors.New("backup.drill needs a schedule"))
		}
		if len(b.Drill.Check) > 2000 || strings.ContainsAny(b.Drill.Check, "\x00\n\r") {
			errs = append(errs, errors.New("backup.drill.check: one line, at most 2000 characters"))
		}
	}
	if b := d.Backup; b != nil {
		if err := b.Anomaly.Validate("backup.anomaly"); err != nil {
			errs = append(errs, err)
		}
	}
	if b := d.Backup; b != nil && b.PITR {
		if d.Kind != "postgres" {
			errs = append(errs, errors.New("backup.pitr: only for postgres"))
		} else if m := PostgresMajor(d.Version); m < 13 {
			errs = append(errs, fmt.Errorf("backup.pitr: needs a version tag starting with the Postgres major, 13 or newer (got %q)", d.Version))
		}
	}
	for i, e := range d.Extensions {
		if !slices.Contains(Extensions[d.Kind], e) {
			errs = append(errs, fmt.Errorf("extension %q: not available for %s (available: %s)", e, d.Kind, strings.Join(Extensions[d.Kind], ", ")))
		} else if slices.Contains(d.Extensions[:i], e) {
			errs = append(errs, fmt.Errorf("extension %q twice", e))
		}
	}
	if d.Replicas != 0 {
		if !slices.Contains(ReplicaKinds, d.Kind) {
			errs = append(errs, fmt.Errorf("replicas: only for %s", strings.Join(ReplicaKinds, ", ")))
		} else if d.Replicas < 0 || d.Replicas > MaxReplicas {
			errs = append(errs, fmt.Errorf("replicas: 0-%d", MaxReplicas))
		} else if d.Kind == "mongodb" && d.Replicas != 2 {
			errs = append(errs, errors.New("replicas: MongoDB needs 2 (three servers): it takes a majority to elect a primary, and one of two servers is none"))
		} else if err := d.replicaVersionErr(); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, d.validateRotation()...)
	errs = append(errs, d.validateRedis()...)
	errs = append(errs, d.validateMongoProfile()...)
	errs = append(errs, d.validateMaintenance()...)
	errs = append(errs, d.validateRefresh()...)
	errs = append(errs, d.validateUpdates()...)
	errs = append(errs, d.validateParams()...)
	if f := d.Failover; f != nil {
		if d.Kind == "mongodb" {
			errs = append(errs, errors.New("failover: not for mongodb: with replicas its servers elect a new primary by themselves"))
		} else if !d.HA() {
			errs = append(errs, fmt.Errorf("failover: needs replicas (%s with replicas >= 1)", strings.Join(FailoverKinds, ", ")))
		}
		if f.AfterSeconds < MinFailoverSeconds || f.AfterSeconds > 3600 {
			errs = append(errs, fmt.Errorf("failover.after_seconds: %d-3600", MinFailoverSeconds))
		}
	}
	if d.Primary < 0 || d.Primary > max(d.Replicas, 0) {
		errs = append(errs, fmt.Errorf("primary: member %d does not exist (replicas: %d); promote another member before removing replicas", d.Primary, d.Replicas))
	}
	if p := d.Pooler; p != nil {
		if d.Kind != "postgres" {
			errs = append(errs, errors.New("pooler: only for postgres"))
		}
		if p.Mode != "transaction" && p.Mode != "session" {
			errs = append(errs, fmt.Errorf("pooler.mode %q: transaction or session", p.Mode))
		}
		if limit := d.PoolSizeLimit(); p.PoolSize < 1 || p.PoolSize > limit {
			errs = append(errs, fmt.Errorf("pooler.pool_size: 1-%d (Postgres allows %d connections; %d stay for backups, replicas and direct links)", limit, d.PGMaxConnections(), d.PGMaxConnections()-limit))
		}
		if p.MaxClients < 10 || p.MaxClients > 10000 {
			errs = append(errs, errors.New("pooler.max_clients: 10-10000"))
		}
	}
	if d.Kind == "postgres" {
		errs = append(errs, d.validateExtensions()...)
	}
	errs = append(errs, d.validatePGExtensions()...)
	return errors.Join(errs...)
}

// validateExtensions: each extension needs a major its image has, and two
// extensions together have no image.
func (d *Database) validateExtensions() []error {
	var errs []error
	m := PostgresMajor(d.Version)
	for _, e := range d.Extensions {
		x, ok := ExtensionImages[e]
		if !ok {
			continue // reported as not available
		}
		if m < x.MinMajor || m > x.MaxMajor {
			errs = append(errs, fmt.Errorf("extension %s: needs a version tag starting with the Postgres major, %d to %d (got %q)", e, x.MinMajor, x.MaxMajor, d.Version))
		}
	}
	if len(d.Extensions) > 1 {
		errs = append(errs, fmt.Errorf("extensions: %s cannot be combined yet (each runs its own image); pick one", strings.Join(d.Extensions, " and ")))
	}
	return errs
}

// ValidName checks a name usable as an app or database (both are Nomad job
// IDs in the same namespace, next to the platform's own jobs).
func ValidName(n string) error {
	if !nameRe.MatchString(n) {
		return fmt.Errorf("name %q: lowercase letters, digits, dashes", n)
	}
	if n == "flotila" || strings.HasPrefix(n, "flotila-") {
		return fmt.Errorf("name %q is reserved", n)
	}
	return nil
}

// ValidEnvName checks a link's env variable name.
func ValidEnvName(s string) bool { return envRe.MatchString(s) }

// segRe is a project, environment, app, database or service name: no
// double dash (the ID separator), no dots (volume names), at most 30 chars.
var segRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// ValidSegment checks one name of the hierarchy.
func ValidSegment(kind, n string) error {
	if !segRe.MatchString(n) || len(n) > 30 {
		return fmt.Errorf("%s name %q: lowercase letters, digits and single dashes, at most 30 characters", kind, n)
	}
	return nil
}

// validIDs checks the names and that the ID is the one they make (or a
// legacy ID, kept by records from before projects).
func validIDs(id, project, env, name string) error {
	var errs []error
	for _, p := range [][2]string{{"project", project}, {"environment", env}} {
		if err := ValidSegment(p[0], p[1]); err != nil {
			errs = append(errs, err)
		}
	}
	if project == "flotila" {
		errs = append(errs, errors.New(`project name "flotila" is reserved`))
	}
	if Legacy(id) {
		if id != name {
			errs = append(errs, fmt.Errorf("id %q does not match name %q", id, name))
		}
		if err := ValidName(name); err != nil {
			errs = append(errs, err)
		}
	} else {
		if err := ValidSegment("name", name); err != nil {
			errs = append(errs, err)
		}
		if id != MakeID(project, env, name) {
			errs = append(errs, fmt.Errorf("id %q does not match %s/%s/%s", id, project, env, name))
		}
	}
	return errors.Join(errs...)
}

// ValidProject checks a project name.
func ValidProject(p string) error {
	if err := ValidSegment("project", p); err != nil {
		return err
	}
	if p == "flotila" {
		return errors.New(`project name "flotila" is reserved`)
	}
	return nil
}

// Project groups apps and databases into environments (production,
// staging, ...). Users can be limited to projects.
type Project struct {
	// Protected, Freezes and Policies are omitzero, not omitempty: a PUT
	// keeps a missing list and clears an empty one, so apply must send [].

	// Expect: the modify index the record must still have when it is
	// written (an If-Match write, store/etag.go); 0: no check.
	Expect       uint64    `json:"-"`
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	Environments []string  `json:"environments"`
	Previews     *Previews `json:"previews,omitempty"`
	// Quota limits what the project's apps and databases reserve.
	Quota *Quota `json:"quota,omitempty"`
	// Protected environments: changes by deployers wait for an approval
	// (server/approvals.go). Omitted in a PUT keeps them.
	Protected []ProtectedEnv `json:"protected,omitzero"`
	// Freezes: deploy freeze windows (app/freeze.go). Omitted in a PUT
	// keeps them.
	Freezes []Freeze `json:"freezes,omitzero"`
	// Signatures: the image signature policy (app/signatures.go).
	// Omitted in a PUT keeps it.
	Signatures *SignaturePolicy `json:"signatures,omitempty"`
	// Policies: guardrails app and database saves must pass
	// (app/policy.go). Omitted in a PUT keeps them.
	Policies []Policy `json:"policies,omitzero"`
	// Access: just-in-time role elevation (app/access.go). Omitted in a
	// PUT keeps it; {} removes it.
	Access *AccessPolicy `json:"access,omitempty"`
	// Budget: the monthly cost budget (app/budget.go). Omitted in a PUT
	// keeps it; {} removes it.
	Budget *Budget `json:"budget,omitempty"`
	// Terminal: the policy for terminal sessions (exec). Omitted in a PUT
	// keeps it; {} removes it.
	Terminal *TerminalPolicy `json:"terminal,omitempty"`
	// Digest: the weekly or daily summary (app/digest.go). Omitted in a
	// PUT keeps it; {} removes it.
	Digest *Digest `json:"digest,omitempty"`
	// Backups: the project's backup settings (app/backuppins.go).
	// Omitted in a PUT keeps them; {} removes them.
	Backups *BackupPolicy `json:"backups,omitempty"`
	// Secrets: the stale secret policy (app/stalesecrets.go). Omitted in
	// a PUT keeps it; {} removes it.
	Secrets *SecretAge `json:"secrets,omitempty"`
	// TrashDays: how long deleted apps and databases stay in the trash
	// (app/trash.go; nil: DefaultTrashDays, 0: deleted at once).
	// Omitted in a PUT keeps it.
	TrashDays *int `json:"trash_days,omitempty"`
	// Pipeline: the release pipeline between environments
	// (app/pipeline.go). Omitted in a PUT keeps it; {} removes it.
	Pipeline *Pipeline `json:"pipeline,omitempty"`
	// Logs: log exclusion filters (app/logexclude.go). Omitted in a PUT
	// keeps them; {} removes them.
	Logs *ProjectLogs `json:"logs,omitempty"`
	// IdleDays: the window of the idle app report (app/idle.go; nil:
	// DefaultIdleDays, 0: no app_idle events or digest section).
	// Omitted in a PUT keeps it.
	IdleDays *int `json:"idle_days,omitempty"`
	// Costs: cost settings (anomaly detection, app/costanomaly.go).
	// Omitted in a PUT keeps them; {} removes them.
	Costs *CostSettings `json:"costs,omitempty"`
	// Builds: where the project's builds run (app/buildpool.go). Omitted
	// in a PUT keeps it; {} removes it.
	Builds *BuildSettings `json:"builds,omitempty"`
	// Archived: the project is archived (app/archive.go): set and cleared
	// by POST .../archive and .../unarchive only; a PUT keeps it.
	Archived *Archive `json:"archived,omitempty"`
	// Unarchived: the last archive that ended (events).
	Unarchived *Unarchive `json:"unarchived,omitempty"`
}

// ProtectedEnv is an environment whose changes need an approval from an
// admin of the project, or a member of Approvers (a team).
type ProtectedEnv struct {
	Environment string `json:"environment"`
	Approvers   string `json:"approvers,omitempty"`
	// Required: how many distinct users approve a change (1-3; 0, as in
	// records from before it, is 1). The two-person rule is 2.
	Required int `json:"required,omitempty"`
}

// MaxRequiredApprovals: the most approvals an environment can require.
const MaxRequiredApprovals = 3

// RequiredApprovals is how many approvals a change there needs (at least 1).
func (pe *ProtectedEnv) RequiredApprovals() int {
	if pe == nil || pe.Required < 1 {
		return 1
	}
	return pe.Required
}

// teamNameRe: like auth.ValidTeamName (app does not import auth).
var teamNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// ProtectionOf is the environment's protection (nil: not protected).
func (p *Project) ProtectionOf(env string) *ProtectedEnv {
	for i := range p.Protected {
		if p.Protected[i].Environment == env {
			return &p.Protected[i]
		}
	}
	return nil
}

// Previews turns pull/merge requests into environments pr-<number>: a copy
// of From, with the apps of the request's repository built from its branch.
type Previews struct {
	From string `json:"from"` // environment to copy, e.g. "staging"
	// Domain: services get pr-<n>-<app>[-<service>].<domain>. Empty: the
	// services that have a domain get automatic names under the cluster's
	// apps domain.
	Domain string `json:"domain,omitempty"`
	Max    int    `json:"max,omitempty"`
	// SleepAfter: the previews' web services sleep after this long
	// without requests (Service.SleepAfter), unless they set their own.
	SleepAfter string `json:"sleep_after,omitempty"`
	// Data: what the previews' databases start with (PreviewData);
	// databases without an entry start empty.
	Data []PreviewData `json:"data,omitempty"`
	// Branches: glob patterns of branches whose pushes get a preview
	// br-<slug> too (app/branchpreview.go); MaxBranches bounds them
	// (DefaultMaxBranches when 0).
	Branches    []string `json:"branches,omitempty"`
	MaxBranches int      `json:"max_branches,omitempty"`
}

// PreviewEnv is the environment of pull request n.
func PreviewEnv(n int) string { return fmt.Sprintf("pr-%d", n) }

// PreviewDomain is a service's domain in a preview: one label below Domain,
// so one wildcard certificate covers every preview.
func (pv *Previews) PreviewDomain(n int, app, svc string) string {
	return pv.EnvDomain(PreviewEnv(n), app, svc)
}

// Validate checks names and preview settings.
func (p *Project) Validate() error {
	var errs []error
	if err := ValidProject(p.Name); err != nil {
		errs = append(errs, err)
	}
	if p.Quota != nil {
		if err := p.Quota.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(p.Description) > 200 {
		errs = append(errs, errors.New("description: at most 200 characters"))
	}
	for i, e := range p.Environments {
		if err := ValidSegment("environment", e); err != nil {
			errs = append(errs, err)
		}
		if slices.Contains(p.Environments[:i], e) {
			errs = append(errs, fmt.Errorf("environment %q twice", e))
		}
	}
	for i, pe := range p.Protected {
		if !slices.Contains(p.Environments, pe.Environment) {
			errs = append(errs, fmt.Errorf("protected: no environment %q", pe.Environment))
		}
		for _, o := range p.Protected[:i] {
			if o.Environment == pe.Environment {
				errs = append(errs, fmt.Errorf("protected: %q twice", pe.Environment))
			}
		}
		if pe.Approvers != "" && !teamNameRe.MatchString(pe.Approvers) {
			errs = append(errs, fmt.Errorf("protected: approvers %q is not a team name", pe.Approvers))
		}
		if pe.Required < 0 || pe.Required > MaxRequiredApprovals {
			errs = append(errs, fmt.Errorf("protected: %s: required approvals must be 1-%d", pe.Environment, MaxRequiredApprovals))
		}
	}
	errs = append(errs, p.validateFreezes()...)
	if err := p.Backups.Validate(); err != nil {
		errs = append(errs, err)
	}
	if p.Digest != nil {
		if err := p.Digest.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := p.Secrets.Validate(); err != nil {
		errs = append(errs, err)
	}
	if err := validTrashDays(p.TrashDays); err != nil {
		errs = append(errs, err)
	}
	if err := p.Pipeline.Validate(p.Environments); err != nil {
		errs = append(errs, err)
	}
	if err := p.Logs.Validate(p.Environments); err != nil {
		errs = append(errs, err)
	}
	if err := validIdleDays(p.IdleDays); err != nil {
		errs = append(errs, err)
	}
	if err := p.Costs.Validate(); err != nil {
		errs = append(errs, err)
	}
	if err := p.Builds.Validate(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, p.Signatures.validate(p.Environments)...)
	if err := ValidatePolicies(p.Policies, p.Environments); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, p.Access.validate()...)
	errs = append(errs, p.Terminal.validate()...)
	errs = append(errs, p.Budget.validate(p.Environments)...)
	if pv := p.Previews; pv != nil {
		if !slices.Contains(p.Environments, pv.From) {
			errs = append(errs, fmt.Errorf("previews.from: no environment %q", pv.From))
		}
		if pv.Domain != "" && !domainRe.MatchString(pv.Domain) {
			errs = append(errs, fmt.Errorf("previews.domain: invalid domain %q", pv.Domain))
		}
		if pv.Max < 0 || pv.Max > 50 {
			errs = append(errs, errors.New("previews.max: 0-50"))
		}
		if pv.SleepAfter != "" {
			if _, err := ParseSleepAfter(pv.SleepAfter); err != nil {
				errs = append(errs, errors.New("previews."+err.Error()))
			}
		}
		errs = append(errs, validatePreviewData(pv.Data)...)
		errs = append(errs, validateBranchPatterns(pv.Branches, pv.MaxBranches)...)
	}
	return errors.Join(errs...)
}

// ProjectFile is a project as code (flotila.yaml): what export writes and
// plan/apply read. Apps and databases stay loose maps (the fields of their
// PUT bodies, without id/name/project/environment: the structure gives them).
type ProjectFile struct {
	Project     string    `json:"project"`
	Description string    `json:"description,omitempty"`
	Previews    *Previews `json:"previews,omitempty"`
	// Protected environments; omitted keeps them (only admins change them).
	Protected []ProtectedEnv `json:"protected,omitempty"`
	// Freezes: deploy freeze windows; omitted keeps them (admins only).
	Freezes []Freeze `json:"freezes,omitempty"`
	// Policies: guardrails; omitted keeps them (admins only).
	Policies []Policy `json:"policies,omitempty"`
	// Budget: the monthly cost budget; omitted keeps it (admins only).
	Budget *Budget `json:"budget,omitempty"`
	// Terminal: the terminal session policy; omitted keeps it (admins only).
	Terminal *TerminalPolicy `json:"terminal,omitempty"`
	// Quota: the project's limits; omitted keeps them, {} removes them
	// (global admins only).
	Quota *Quota `json:"quota,omitempty"`
	// TrashDays: how long deleted apps and databases stay in the trash
	// (0: off); omitted keeps it (admins only).
	TrashDays *int `json:"trash_days,omitempty"`
	// Logs: log exclusion filters; omitted keeps them, {} removes them
	// (admins only).
	Logs *ProjectLogs `json:"logs,omitempty"`
	// IdleDays: the idle app report's window (0: no app_idle events or
	// digest section); omitted keeps it (admins only).
	IdleDays *int `json:"idle_days,omitempty"`
	// Backups: the project's backup settings (max_pinned, anomaly);
	// omitted keeps them, {} removes them (admins only).
	Backups *BackupPolicy `json:"backups,omitempty"`
	// Secrets: the stale secret policy and scheduled rotation
	// (secrets.auto_rotate); omitted keeps it, {} removes it (admins only).
	Secrets *SecretAge `json:"secrets,omitempty"`
	// Signatures (image signing), Access (just-in-time access), Digest,
	// Pipeline (release pipeline) and Costs (cost anomalies): omitted
	// keeps them, {} removes them (admins only).
	Signatures *SignaturePolicy `json:"signatures,omitempty"`
	Access     *AccessPolicy    `json:"access,omitempty"`
	Digest     *Digest          `json:"digest,omitempty"`
	Pipeline   *Pipeline        `json:"pipeline,omitempty"`
	Costs      *CostSettings    `json:"costs,omitempty"`
	// Builds: the node pool of the project's builds; omitted keeps it, {}
	// removes it (admins only).
	Builds *BuildSettings `json:"builds,omitempty"`
	// Dashboards by ID (server/dashboards.go); omitted keeps them, and
	// with --prune a listed set removes the dashboards it leaves out.
	Dashboards map[string]map[string]any `json:"dashboards,omitempty"`
	// Checks are the project's uptime checks and Alerts its alert rules,
	// by name (server/iacwatch.go); omitted keeps them, as with dashboards.
	Checks map[string]map[string]any `json:"checks,omitempty"`
	Alerts map[string]map[string]any `json:"alerts,omitempty"`
	// StatusPages and Webhooks (admins only) of the project, by name
	// (server/iacpages.go); omitted keeps them.
	StatusPages map[string]map[string]any `json:"status_pages,omitempty"`
	Webhooks    map[string]map[string]any `json:"webhooks,omitempty"`
	// EnvGroups are the project-wide env groups.
	EnvGroups    map[string]EnvGroupFile    `json:"env_groups,omitempty"`
	Environments map[string]EnvironmentFile `json:"environments"`
}

// EnvironmentFile is one environment of a ProjectFile (a template is a
// fragment of one).
type EnvironmentFile struct {
	// EnvGroups are the environment's own env groups.
	EnvGroups map[string]EnvGroupFile   `json:"env_groups,omitempty"`
	Databases map[string]map[string]any `json:"addons,omitempty"`
	Apps      map[string]map[string]any `json:"apps,omitempty"`
	// Schedule pauses and resumes the environment (project files only);
	// omitted keeps it, {} removes it (admins only).
	Schedule *EnvSchedule `json:"schedule,omitempty"`
}

// EnvGroupFile is an env group in a ProjectFile. Env values are strings
// (numbers and booleans are taken as text) or null: keep the current
// value, which export writes for every key since values are secret.
type EnvGroupFile struct {
	Description string         `json:"description,omitempty"`
	Env         map[string]any `json:"env,omitempty"`
}

// ValidDomain checks a service domain.
func ValidDomain(d string) bool { return domainRe.MatchString(d) }
