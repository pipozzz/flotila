// Package compose converts a docker-compose file into a flotila.yaml for
// one project environment, best effort: whatever has no flotila equivalent
// is dropped with a warning.
//
//   - postgres (also pgvector, PostGIS and TimescaleDB images, as the
//     extension), mysql/mariadb, mongo, redis/valkey and clickhouse
//     services become databases, and minio/garage, meilisearch, nats,
//     rabbitmq, qdrant and redpanda services become flotila's services of those kinds; env values of the apps that point at them (URLs, host,
//     host:port, the user/password/database the database service set)
//     become database links, so no credentials are copied.
//   - Every other service becomes an app; services with the same image and
//     the same env become services of one app (web + worker).
//   - ${VAR:-default} takes the default; ${VAR} stays a placeholder that
//     flotila plan/apply fill from the CLI's environment.
package compose

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// Convert reads a compose file and returns the flotila.yaml document for
// project/environment and the warnings about what was dropped or changed.
// An empty project takes the compose file's name.
func Convert(data []byte, project, environment string) (*app.ProjectFile, []string, error) {
	doc, warnings, _, err := ConvertFiles(data, project, environment, nil)
	return doc, warnings, err
}

// ConvertFiles is Convert with the contents of the local files the
// compose file references (configs, secrets, env_file), by FileRef.Path.
// It also returns the references, given or not.
func ConvertFiles(data []byte, project, environment string, files map[string][]byte) (*app.ProjectFile, []string, []FileRef, error) {
	js, err := yamlx.ToJSON(data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse: %w", err)
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(js))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, nil, nil, errors.New("parse: not a compose file (a map with services)")
	}
	return convertDoc(doc, project, environment, files, Hooks{})
}

// Hooks let another importer build on this one (internal/k8simport): it
// writes a compose document, converts it with ConvertDoc and finishes
// what compose has no words for through these.
type Hooks struct {
	// Service adjusts the app service the compose service became, after
	// its own conversion and before services are grouped into apps.
	Service func(compose string, sv *app.Service)
	// App adjusts an app's flotila.yaml entry (the fields of its PUT
	// body); services are the compose services in it, in order.
	App func(name string, services []string, entry map[string]any)
}

// ConvertDoc converts a parsed compose document (JSON numbers as
// json.Number; strings are interpolated, so a literal $ is written $$).
// It changes doc.
func ConvertDoc(doc map[string]any, project, environment string, h Hooks) (*app.ProjectFile, []string, error) {
	f, warnings, _, err := convertDoc(doc, project, environment, nil, h)
	return f, warnings, err
}

// DatabaseKind tells whether an image is one flotila runs as a database
// or service kind (postgres, redis, …) and which.
func DatabaseKind(image string) (string, bool) {
	repo, _ := imageRef(image)
	info, ok := dbKind(repo)
	return info.kind, ok
}

func convertDoc(doc map[string]any, project, environment string, files map[string][]byte, h Hooks) (*app.ProjectFile, []string, []FileRef, error) {
	c := &conv{vars: map[string]bool{}, files: cleanFiles(files), hooks: h}
	doc = c.interpAll(doc).(map[string]any)
	if project == "" {
		project = Name(str(doc["name"]))
	}
	if err := app.ValidProject(project); err != nil {
		return nil, nil, nil, err
	}
	if environment == "" {
		environment = "production"
	}
	if err := app.ValidSegment("environment", environment); err != nil {
		return nil, nil, nil, err
	}
	services, _ := doc["services"].(map[string]any)
	if len(services) == 0 {
		return nil, nil, nil, errors.New("no services: not a compose file?")
	}
	c.topFiles(doc)
	c.envFiles(services)
	c.topVolumes, _ = doc["volumes"].(map[string]any)
	env := c.convert(services)
	if len(c.vars) > 0 {
		names := slices.Sorted(maps.Keys(c.vars))
		c.warnings = append(c.warnings, fmt.Sprintf("placeholders ${%s}: flotila plan/apply fill them from the CLI's environment (an unset one is an error); the UI sends the file as is, so replace them there first", strings.Join(names, "}, ${")))
	}
	return &app.ProjectFile{Project: project, Environments: map[string]app.EnvironmentFile{environment: env}}, c.warnings, c.refs, nil
}

// YAML renders the document as flotila.yaml.
func YAML(f *app.ProjectFile) ([]byte, error) {
	js, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	out, err := yamlx.FromJSON(js)
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("# flotila project %s, converted from docker-compose: read the warnings,\n# then flotila plan / flotila apply.\n", f.Project)
	return append([]byte(head), out...), nil
}

type conv struct {
	warnings   []string
	vars       map[string]bool // ${VAR} placeholders left in the file
	topVolumes map[string]any
	names      map[string]string // compose service → flotila name
	used       map[string]bool
	files      map[string][]byte   // referenced local files given by the caller
	refs       []FileRef           // the local files referenced
	defs       map[string]*fileDef // top-level configs and secrets
	release    map[string][]string // app → release command (oneshot.go)
	hooks      Hooks
}

func (c *conv) warn(svc, f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	if svc != "" {
		msg = svc + ": " + msg
	}
	if !slices.Contains(c.warnings, msg) {
		c.warnings = append(c.warnings, msg)
	}
}

// ---- interpolation ----

// interpAll interpolates every string value (not keys) as compose does.
func (c *conv) interpAll(v any) any {
	switch x := v.(type) {
	case string:
		return c.interp(x)
	case map[string]any:
		for k, e := range x {
			if strings.HasPrefix(k, "x-") { // extension fields: anchors only
				delete(x, k)
				continue
			}
			x[k] = c.interpAll(e)
		}
	case []any:
		for i, e := range x {
			x[i] = c.interpAll(e)
		}
	}
	return v
}

// interp resolves compose's $VAR, ${VAR}, ${VAR:-default}, ${VAR-default},
// ${VAR:?err} and $$ into flotila.yaml's syntax: defaults are applied, the
// others become ${VAR} placeholders, a literal "${" becomes "$${".
func (c *conv) interp(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		switch {
		case i+1 < len(s) && s[i+1] == '$':
			if i+2 < len(s) && s[i+2] == '{' {
				b.WriteString("$$") // stays literal in flotila.yaml too
			} else {
				b.WriteByte('$')
			}
			i += 2
		case i+1 < len(s) && s[i+1] == '{':
			end := closing(s, i+1)
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(c.expand(s[i+2 : end]))
			i = end + 1
		default:
			j := i + 1
			for j < len(s) && (s[j] == '_' || isAlpha(s[j]) || (j > i+1 && isDigit(s[j]))) {
				j++
			}
			if j == i+1 {
				b.WriteByte('$')
				i++
				continue
			}
			c.vars[s[i+1:j]] = true
			b.WriteString("${" + s[i+1:j] + "}")
			i = j
		}
	}
	return b.String()
}

func closing(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

func (c *conv) expand(inner string) string {
	name := nameRe.FindString(inner)
	rest := inner[len(name):]
	if name == "" {
		c.warn("", "cannot interpolate ${%s}: kept as text", inner)
		return "$${" + inner + "}"
	}
	switch {
	case rest == "":
	case strings.HasPrefix(rest, ":-"):
		return c.interp(rest[2:])
	case strings.HasPrefix(rest, "-"):
		return c.interp(rest[1:])
	case strings.HasPrefix(rest, ":?"), strings.HasPrefix(rest, "?"):
	case strings.HasPrefix(rest, ":+"), strings.HasPrefix(rest, "+"):
		c.warn("", "${%s} (a value only when %s is set) became empty", inner, name)
		return ""
	default:
		c.warn("", "${%s}: unsupported modifier, kept as ${%s}", inner, name)
	}
	c.vars[name] = true
	return "${" + name + "}"
}

func isAlpha(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
func isDigit(b byte) bool { return b >= '0' && b <= '9' }

var placeholderRe = regexp.MustCompile(`(^|[^$])\$\{[A-Za-z_]`)

func hasPlaceholder(s string) bool { return placeholderRe.MatchString(s) }

// ---- names ----

var dashRe = regexp.MustCompile(`[^a-z0-9]+`)

// Name turns a compose name into a flotila name (lowercase letters,
// digits, single dashes, at most 30 characters, starting with a letter).
func Name(s string) string {
	n := strings.Trim(dashRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if n != "" && !isAlpha(n[0]) {
		n = "s-" + n
	}
	if len(n) > 30 {
		n = strings.TrimRight(n[:30], "-")
	}
	return n
}

// unique gives each compose service a free flotila name (apps and databases
// share one namespace per environment).
func (c *conv) unique(svc string) string { return c.uniqueAs(svc, svc) }

// uniqueAs names the compose service svc after want in flotila.
func (c *conv) uniqueAs(svc, want string) string {
	n := Name(want)
	if n == "" {
		n = "app"
	}
	base := n
	for i := 2; c.used[n]; i++ {
		suf := "-" + strconv.Itoa(i)
		n = strings.TrimRight(base[:min(len(base), 30-len(suf))], "-") + suf
	}
	c.used[n] = true
	if n != svc {
		c.warn(svc, "named %s in flotila", n)
	}
	c.names[svc] = n
	return n
}

// ---- value helpers ----

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// strList reads a string or a list of strings.
func strList(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			out = append(out, str(e))
		}
		return out
	}
	return []string{str(v)}
}

// kvMap reads compose's map or ["K=V"] list form. A key without a value
// (list "K" or map "K:") passes the host's variable through: ${K}.
func (c *conv) kvMap(v any) map[string]string {
	out := map[string]string{}
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if e == nil {
				c.vars[k] = true
				out[k] = "${" + k + "}"
			} else {
				out[k] = str(e)
			}
		}
	case []any:
		for _, e := range x {
			k, val, ok := strings.Cut(str(e), "=")
			if !ok {
				c.vars[k] = true
				val = "${" + k + "}"
			}
			out[strings.TrimSpace(k)] = val
		}
	}
	return out
}

// ---- images ----

// imageRef splits an image into its repository path (without registry and
// "library/") and tag; digests are dropped.
func imageRef(img string) (repo, tag string) {
	img, _, _ = strings.Cut(img, "@")
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		img, tag = img[:i], img[i+1:]
	}
	parts := strings.Split(img, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		parts = parts[1:]
	}
	if len(parts) == 2 && parts[0] == "library" {
		parts = parts[1:]
	}
	return strings.ToLower(strings.Join(parts, "/")), tag
}

type dbInfo struct {
	kind     string
	official bool // the image flotila runs, so its tag can be kept
	note     string
	ext      string // a postgres extension image (app.ExtensionImages)
	// linkEnv is env the apps linking it need for flotila's image (Immich
	// on pgvector instead of VectorChord).
	linkEnv map[string]string
}

// ownImageDBs are database images whose roles, schemas and extensions
// the apps need (Supabase's postgres): flotila's database would not run
// them, so the service stays an app with its image and volumes.
var ownImageDBs = map[string]string{
	"supabase/postgres": "Supabase's postgres (its roles, schemas and extensions)",
}

// dbKind tells whether an image is a database flotila runs itself.
func dbKind(repo string) (dbInfo, bool) {
	base := repo[strings.LastIndex(repo, "/")+1:]
	if ownImageDBs[repo] != "" {
		return dbInfo{}, false
	}
	switch {
	case repo == "immich-app/postgres" || base == "pgvecto-rs" || base == "vchord-postgres" || base == "vectorchord":
		return dbInfo{kind: "postgres", ext: "vector",
			note:    "Immich's postgres with VectorChord: flotila's postgres with pgvector instead, which Immich supports (DB_VECTOR_EXTENSION=pgvector is set on the apps that link it)",
			linkEnv: map[string]string{"DB_VECTOR_EXTENSION": "pgvector"}}, true
	}
	switch base {
	case "postgres", "postgresql":
		return dbInfo{"postgres", repo == "postgres", "", "", nil}, true
	case "postgis":
		return dbInfo{"postgres", false, "", "postgis", nil}, true
	case "pgvector":
		return dbInfo{"postgres", false, "", "vector", nil}, true
	case "timescaledb", "timescaledb-ha":
		return dbInfo{"postgres", false, "", "timescaledb", nil}, true
	case "mysql":
		return dbInfo{"mysql", repo == "mysql", "", "", nil}, true
	case "mariadb":
		return dbInfo{"mariadb", repo == "mariadb", "", "", nil}, true
	case "mongo", "mongodb":
		return dbInfo{"mongodb", repo == "mongo", "", "", nil}, true
	case "redis":
		return dbInfo{"redis", repo == "redis", "", "", nil}, true
	case "valkey":
		return dbInfo{"valkey", repo == "valkey/valkey", "", "", nil}, true
	case "clickhouse-server":
		return dbInfo{"clickhouse", repo == "clickhouse/clickhouse-server", "", "", nil}, true
	case "meilisearch":
		return dbInfo{"meilisearch", repo == "getmeili/meilisearch", "", "", nil}, true
	case "nats":
		return dbInfo{"nats", repo == "nats", "", "", nil}, true
	case "rabbitmq":
		return dbInfo{"rabbitmq", repo == "rabbitmq", "", "", nil}, true
	case "qdrant":
		return dbInfo{"qdrant", repo == "qdrant/qdrant", "", "", nil}, true
	case "redpanda":
		return dbInfo{"redpanda", repo == "redpandadata/redpanda", "", "", nil}, true
	case "garage":
		return dbInfo{"s3", repo == "dxflrs/garage", "", "", nil}, true
	case "minio":
		return dbInfo{"s3", false, "flotila runs Garage instead of MinIO (S3 API, one bucket named like the service, path-style addressing)", "", nil}, true
	}
	return dbInfo{}, false
}

// officialRepo is the repository of the image flotila runs for a kind.
func officialRepo(kind string) string {
	repo, _ := imageRef(app.Kinds[kind].Image)
	return repo
}

var tagRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

var pgMajorRe = regexp.MustCompile(`(?:^|-)pg(\d+)`)

// extMajor reads the Postgres major from an extension image's tag:
// pgvector's pg16 or 0.8.0-pg14, TimescaleDB's latest-pg16 or
// pg16.4-ts2.17, PostGIS's 16-3.4; 0 when it does not say.
func extMajor(tag string) int {
	if m := pgMajorRe.FindStringSubmatch(tag); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return app.PostgresMajor(tag)
}

// ---- conversion ----

type dbSvc struct {
	compose, name, kind string
	env                 map[string]string // the compose service's environment
	port                string
	linkEnv             map[string]string // dbInfo.linkEnv
}

// creds returns the database-side values an app might repeat: part →
// values, with the env name that set it (for warnings).
func (d *dbSvc) creds() map[string][]string {
	e := d.env
	get := func(keys ...string) []string {
		var out []string
		for _, k := range keys {
			if v := e[k]; v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	switch d.kind {
	case "postgres":
		user := get("POSTGRES_USER", "POSTGRESQL_USERNAME")
		if len(user) == 0 {
			user = []string{"postgres"}
		}
		db := get("POSTGRES_DB", "POSTGRESQL_DATABASE")
		if len(db) == 0 {
			db = user
		}
		return map[string][]string{"user": user, "database": db,
			"password": get("POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD", "POSTGRES_PASSWORD_FILE")}
	case "mysql", "mariadb":
		user := get("MYSQL_USER", "MARIADB_USER")
		if len(get("MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD_FILE", "MARIADB_ROOT_PASSWORD_FILE")) > 0 {
			user = append(user, "root")
		}
		return map[string][]string{"user": user, "database": get("MYSQL_DATABASE", "MARIADB_DATABASE"),
			"password": get("MYSQL_PASSWORD", "MARIADB_PASSWORD", "MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD",
				"MYSQL_PASSWORD_FILE", "MARIADB_PASSWORD_FILE", "MYSQL_ROOT_PASSWORD_FILE", "MARIADB_ROOT_PASSWORD_FILE")}
	case "mongodb":
		return map[string][]string{"user": get("MONGO_INITDB_ROOT_USERNAME"), "database": get("MONGO_INITDB_DATABASE"),
			"password": get("MONGO_INITDB_ROOT_PASSWORD", "MONGO_INITDB_ROOT_PASSWORD_FILE")}
	case "redis", "valkey":
		return map[string][]string{"password": get("REDIS_PASSWORD", "VALKEY_PASSWORD", "requirepass")}
	case "clickhouse":
		return map[string][]string{"user": get("CLICKHOUSE_USER"), "database": get("CLICKHOUSE_DB"), "password": get("CLICKHOUSE_PASSWORD")}
	case "meilisearch":
		return map[string][]string{"password": get("MEILI_MASTER_KEY")}
	case "rabbitmq":
		return map[string][]string{"user": get("RABBITMQ_DEFAULT_USER"), "password": get("RABBITMQ_DEFAULT_PASS"), "database": get("RABBITMQ_DEFAULT_VHOST")}
	case "qdrant":
		return map[string][]string{"password": get("QDRANT__SERVICE__API_KEY")}
	case "redpanda":
		// RP_BOOTSTRAP_USER is user:password[:mechanism].
		user, rest, _ := strings.Cut(e["RP_BOOTSTRAP_USER"], ":")
		pw, _, _ := strings.Cut(rest, ":")
		out := map[string][]string{}
		if user != "" && pw != "" {
			out["user"], out["password"] = []string{user}, []string{pw}
		}
		return out
	case "s3":
		return map[string][]string{"user": get("MINIO_ROOT_USER", "MINIO_ACCESS_KEY"), "password": get("MINIO_ROOT_PASSWORD", "MINIO_SECRET_KEY")}
	}
	return nil
}

// kindWords are words in an env name that point at a service kind whose
// env names do not say "DB" (AWS_SECRET_ACCESS_KEY, MEILI_MASTER_KEY).
var kindWords = map[string][]string{
	"clickhouse":  {"CLICKHOUSE"},
	"meilisearch": {"MEILI", "SEARCH"},
	"s3":          {"S3", "AWS", "MINIO", "STORAGE", "BUCKET"},
	"nats":        {"NATS"},
	"rabbitmq":    {"RABBIT", "AMQP"},
	"qdrant":      {"QDRANT", "VECTOR"},
	"redpanda":    {"KAFKA", "REDPANDA", "SASL", "BROKER"},
}

func kindish(key, kind string) bool {
	k := strings.ToUpper(key)
	return slices.ContainsFunc(kindWords[kind], func(w string) bool { return strings.Contains(k, w) })
}

// sqlKinds create the database an app names (the fallback for a database
// name nobody set on the database service).
var sqlKinds = map[string]bool{"postgres": true, "mysql": true, "mariadb": true, "mongodb": true, "clickhouse": true}

// roleKinds are the kinds whose links can have a role of their own
// (app.LinkUser).
var roleKinds = map[string]bool{"postgres": true, "mysql": true, "mariadb": true}

// userOf: the env name is the user of a database of this kind (DB_USER,
// POSTGRESQL_USER), not of another kind's (REDIS_USERNAME).
func userOf(key, kind string) bool {
	k := strings.ToUpper(key)
	has := func(ws ...string) bool {
		return slices.ContainsFunc(ws, func(w string) bool { return strings.Contains(k, w) })
	}
	for other := range kindWords {
		if kindish(key, other) {
			return false
		}
	}
	if has("REDIS", "VALKEY", "MONGO", "CACHE") {
		return false
	}
	if kind == "postgres" && has("PG", "POSTGRES") || kind != "postgres" && has("MYSQL", "MARIA") {
		return true
	}
	return has("DB", "DATABASE", "SQL")
}

// appSvc is one compose service converted to an app service, before
// services sharing an image are grouped into one app.
type appSvc struct {
	compose  string
	image    string
	source   *app.GitSource
	build    string // build context when no image/source can be used
	env      map[string]string
	links    []app.DBLink // DB = flotila database name
	svc      app.Service
	countSet bool
	restart  string
	deps     []string // depends_on
	depCond  map[string]string
	awaits   []string          // depends_on with service_completed_successfully (oneshot.go)
	app      string            // flotila app name, after grouping
	vols     map[string]string // compose volume source → flotila volume name (sharedvolumes.go)
}

func (c *conv) convert(services map[string]any) app.EnvironmentFile {
	c.names, c.used = map[string]string{}, map[string]bool{}
	order := slices.Sorted(maps.Keys(services))
	out := app.EnvironmentFile{Databases: map[string]map[string]any{}, Apps: map[string]map[string]any{}}

	// Databases first: apps refer to them.
	dbs := map[string]*dbSvc{}
	aliases, groupName := s3Clusters(services, order)
	for _, n := range order {
		s, _ := services[n].(map[string]any)
		repo, tag := imageRef(str(s["image"]))
		info, ok := dbKind(repo)
		if !ok || s["image"] == nil || aliases[n] != "" {
			continue
		}
		var name string
		if g := groupName[n]; g != "" {
			name = c.uniqueAs(n, g)
		} else {
			name = c.unique(n)
		}
		if info.kind == "s3" && len(name) < 3 {
			// The bucket is named like the service: 3+ characters.
			delete(c.used, name)
			name = c.uniqueAs(n, name+"-bucket")
		}
		d := &dbSvc{compose: n, name: name, kind: info.kind, env: c.kvMap(s["environment"]),
			port: strconv.Itoa(app.Kinds[info.kind].Port), linkEnv: info.linkEnv}
		dbs[n] = d
		entry := map[string]any{"kind": info.kind}
		if info.note != "" {
			c.warn(n, "%s", info.note)
		}
		switch {
		case info.ext != "":
			x := app.ExtensionImages[info.ext]
			entry["extensions"] = []string{info.ext}
			m := extMajor(tag)
			if m >= x.MinMajor && m <= x.MaxMajor {
				entry["version"] = strconv.Itoa(m)
				c.warn(n, "image %s: flotila's postgres %d with the %s extension (extensions: [%s])", str(s["image"]), m, info.ext, info.ext)
			} else {
				c.warn(n, "image %s: flotila's postgres with the %s extension (extensions: [%s]) at its default version %s; the tag does not name a Postgres major from %d to %d", str(s["image"]), info.ext, info.ext, app.Kinds["postgres"].Version, x.MinMajor, x.MaxMajor)
			}
		case tag == "" || tag == "latest":
		case info.official && tagRe.MatchString(tag) && !hasPlaceholder(tag) && (info.kind != "rabbitmq" || strings.Contains(tag, "management")):
			entry["version"] = tag
		case !info.official && info.note == "" && repo != officialRepo(info.kind):
			c.warn(n, "image %s is not the image flotila runs: the %s database uses %s:%s, without what this image adds (extensions, plugins, init scripts)", str(s["image"]), info.kind, app.Kinds[info.kind].Image, app.Kinds[info.kind].Version)
		default:
			c.warn(n, "image %s: version %q does not apply to flotila's %s image; it uses its default (%s)", str(s["image"]), tag, app.Kinds[info.kind].Image, app.Kinds[info.kind].Version)
		}
		if cmd := c.command(n, s["command"]); app.RedisLike(info.kind) {
			if i := slices.Index(cmd, "--requirepass"); i >= 0 && i+1 < len(cmd) {
				d.env["requirepass"] = cmd[i+1] // apps repeating it get the link's password
			}
		}
		if s["command"] != nil {
			c.warn(n, "command dropped: flotila configures the database itself")
		}
		var dropped []string
		for k := range d.env {
			if !knownDBEnv[k] {
				dropped = append(dropped, k)
			}
		}
		if len(dropped) > 0 {
			slices.Sort(dropped)
			c.warn(n, "environment %s dropped: flotila sets up the database (user %q, database %q, its own password)", strings.Join(dropped, ", "), app.DBUser, d.name)
		}
		for _, k := range slices.Sorted(maps.Keys(d.env)) {
			if strings.HasSuffix(k, "_FILE") {
				c.warn(n, "%s: file secrets are not used; flotila generates the password", k)
			}
		}
		cpu, mem, memMax := c.resources(n, s)
		mem = max(mem, memMax) // a database reserves its limit
		if cpu > 0 {
			entry["cpu"] = cpu
		}
		if mem > 0 {
			entry["memory_mb"] = max(mem, 64)
		}
		var vols []string
		for _, v := range strList(s["volumes"]) {
			if src, dst, ok := strings.Cut(volString(v), ":"); ok {
				dst, _, _ = strings.Cut(dst, ":") // options: ro, z, Z
				if strings.Contains(dst, "docker-entrypoint-initdb.d") {
					c.warn(n, "init scripts in %s do not run: create the schema from the app or restore a dump", dst)
					continue
				}
				vols = append(vols, src)
			}
		}
		if len(vols) > 0 {
			how := "dump the old one and restore it, e.g. psql, mysql or mongorestore through the database's shell"
			switch info.kind {
			case "s3":
				how = "copy the objects over, e.g. rclone sync from the old store to the new bucket"
			case "meilisearch":
				how = "index the documents again from the app"
			case "nats":
				how = "streams start empty"
			case "rabbitmq":
				how = "queues start empty; export the definitions from the old management UI and import them in the new one"
			case "qdrant":
				how = "snapshot each collection in the old one and upload it to the new one (POST /collections/<name>/snapshots/upload)"
			case "redpanda":
				how = "topics start empty; mirror them over (e.g. MirrorMaker 2 or Redpanda Connect) if their messages are still needed"
			case "clickhouse":
				how = "export the tables (SELECT … FORMAT Native) and insert them into the new database"
			}
			c.warn(n, "data in %s is not migrated: the flotila %s starts empty (%s)", strings.Join(vols, ", "), info.kind, how)
		}
		if len(strList(s["ports"])) > 0 {
			c.warn(n, "ports not published: flotila databases are reachable only from linked apps")
		}
		out.Databases[d.name] = entry
	}

	for _, n := range slices.Sorted(maps.Keys(aliases)) {
		dbs[n] = dbs[aliases[n]]
	}
	for _, first := range slices.Sorted(maps.Keys(groupName)) {
		var members []string
		for _, n := range order {
			if n == first || aliases[n] == first {
				members = append(members, n)
			}
		}
		c.warn(first, "%s are one distributed MinIO: one flotila s3 service %s replaces them (links to any of them point at it)", strings.Join(members, ", "), dbs[first].name)
	}

	// Apps.
	var apps []*appSvc
	for _, n := range order {
		if dbs[n] != nil {
			continue
		}
		s, _ := services[n].(map[string]any)
		if s == nil {
			c.warn(n, "not a service definition: skipped")
			continue
		}
		repo, _ := imageRef(str(s["image"]))
		own := ownImageDBs[repo] != ""
		if own {
			c.warn(n, "image %s stays an app with its image and volumes: the apps need %s, which flotila's database would not have (no flotila backups or insights for it; back its volume up with backup.kind: volumes)", str(s["image"]), ownImageDBs[repo])
		}
		a := c.appService(n, s, dbs)
		if own && a.svc.Port == 0 {
			// Its clients reach it on the database's port; a TCP check.
			a.svc.Port = app.Kinds["postgres"].Port
			if a.svc.Check == nil {
				a.svc.Check = &app.HealthCheck{Type: "tcp"}
			}
			c.warn(n, "port %d with a TCP check: other services reach it at ${{%s.<service>.HOST}} and .PORT (set the variables that held its host, like POSTGRES_HOST, to them)", a.svc.Port, a.app)
		}
		if c.hooks.Service != nil {
			c.hooks.Service(n, &a.svc)
		}
		apps = append(apps, a)
	}
	apps, oneshots := c.splitOneshots(apps)
	c.inferPorts(apps, oneshots)
	groups := c.releases(c.group(apps))
	apps = slices.Concat(groups...)

	// References between apps: flotila has no private network, only domains.
	byCompose := map[string]*appSvc{}
	for _, a := range apps {
		byCompose[a.compose] = a
	}
	for _, a := range slices.Concat(apps, oneshots) {
		for _, k := range slices.Sorted(maps.Keys(a.env)) {
			a.env[k] = c.appRefs(a, k, a.env[k], byCompose)
		}
	}

	for _, a := range apps {
		c.dependsOn(a, dbs, byCompose)
	}
	c.attachInits(apps, oneshots)

	c.shareVolumes(groups)
	for _, g := range groups {
		e := c.appEntry(g)
		if c.hooks.App != nil {
			var ns []string
			for _, a := range g {
				ns = append(ns, a.compose)
			}
			c.hooks.App(g[0].app, ns, e)
		}
		out.Apps[g[0].app] = e
	}
	if len(out.Databases) == 0 {
		out.Databases = nil
	}
	return out
}

var clusterNameRe = regexp.MustCompile(`^(.*?[a-z])-?\d+$`)

// s3Clusters finds a distributed MinIO: s3 services named <prefix><n>
// (minio1..minio4) with one image and one command. flotila runs one s3
// service for them: aliases maps the others to the first, groupName names
// the first's flotila service after the prefix.
func s3Clusters(services map[string]any, order []string) (aliases, groupName map[string]string) {
	aliases, groupName = map[string]string{}, map[string]string{}
	first := map[string]string{} // prefix|image|command → first member
	count := map[string]int{}
	keyOf := map[string]string{}
	for _, n := range order {
		s, _ := services[n].(map[string]any)
		if s == nil {
			continue
		}
		repo, _ := imageRef(str(s["image"]))
		info, ok := dbKind(repo)
		m := clusterNameRe.FindStringSubmatch(n)
		if !ok || info.kind != "s3" || m == nil {
			continue
		}
		cmd, _ := json.Marshal(s["command"])
		k := m[1] + "|" + str(s["image"]) + "|" + string(cmd)
		keyOf[n] = k
		count[k]++
		if first[k] == "" {
			first[k] = n
		}
	}
	for _, n := range order {
		k := keyOf[n]
		if k == "" || count[k] < 2 {
			continue
		}
		if f := first[k]; f != n {
			aliases[n] = f
		} else {
			groupName[n] = strings.TrimSuffix(strings.SplitN(k, "|", 2)[0], "-")
		}
	}
	return aliases, groupName
}

var knownDBEnv = map[string]bool{
	"POSTGRES_USER": true, "POSTGRES_PASSWORD": true, "POSTGRES_DB": true, "POSTGRES_PASSWORD_FILE": true, "PGDATA": true,
	"POSTGRESQL_USERNAME": true, "POSTGRESQL_PASSWORD": true, "POSTGRESQL_DATABASE": true,
	"MYSQL_USER": true, "MYSQL_PASSWORD": true, "MYSQL_DATABASE": true, "MYSQL_ROOT_PASSWORD": true,
	"MYSQL_PASSWORD_FILE": true, "MYSQL_ROOT_PASSWORD_FILE": true, "MYSQL_RANDOM_ROOT_PASSWORD": true, "MYSQL_ALLOW_EMPTY_PASSWORD": true,
	"MARIADB_USER": true, "MARIADB_PASSWORD": true, "MARIADB_DATABASE": true, "MARIADB_ROOT_PASSWORD": true,
	"MARIADB_PASSWORD_FILE": true, "MARIADB_ROOT_PASSWORD_FILE": true, "MARIADB_RANDOM_ROOT_PASSWORD": true, "MARIADB_ALLOW_EMPTY_ROOT_PASSWORD": true,
	"MARIADB_AUTO_UPGRADE": true, "REDIS_PASSWORD": true, "requirepass": true, "ALLOW_EMPTY_PASSWORD": true, "TZ": true,
	"CLICKHOUSE_USER": true, "CLICKHOUSE_PASSWORD": true, "CLICKHOUSE_DB": true, "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT": true,
	"MEILI_MASTER_KEY": true, "MEILI_ENV": true, "MEILI_NO_ANALYTICS": true,
	"MINIO_ROOT_USER": true, "MINIO_ROOT_PASSWORD": true, "MINIO_ACCESS_KEY": true, "MINIO_SECRET_KEY": true,
	"RP_BOOTSTRAP_USER": true,
}

// command reads compose's command: a list, or a string split like a shell
// splits words (what compose does). A string with shell operators runs in
// sh -c, which is what such a string means.
func (c *conv) command(svc string, v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return strList(x)
	}
	s := str(v)
	words, shell := splitWords(s)
	if shell {
		return []string{"sh", "-c", s}
	}
	return words
}

// splitWords splits like a POSIX shell (quotes, backslashes); shell reports
// operators outside quotes (&& || | ; > < ` $( ).
func splitWords(s string) (words []string, shell bool) {
	var cur strings.Builder
	in := false // a word started
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			} else if ch == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote, in = ch, true
		case ch == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			in = true
		case ch == ' ' || ch == '\t' || ch == '\n':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			if strings.IndexByte("&|;<>`", ch) >= 0 || (ch == '$' && i+1 < len(s) && s[i+1] == '(') {
				shell = true
			}
			cur.WriteByte(ch)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words, shell
}

// resources reads deploy.resources (limits, else reservations) and the
// older cpus / mem_limit: 1 CPU = 1000 MHz, memory in MiB.
func (c *conv) resources(svc string, s map[string]any) (cpu, mem, memMax int) {
	var cpus, memory, reserved string
	if d, ok := s["deploy"].(map[string]any); ok {
		if r, ok := d["resources"].(map[string]any); ok {
			for _, k := range []string{"reservations", "limits"} {
				if l, ok := r[k].(map[string]any); ok {
					if v := str(l["cpus"]); v != "" {
						cpus = v
					}
					if v := str(l["memory"]); v != "" {
						if k == "reservations" {
							reserved = v
						}
						memory = v
					}
				}
			}
		}
	}
	if v := str(s["cpus"]); v != "" && cpus == "" {
		cpus = v
	}
	if v := str(s["mem_limit"]); v != "" && memory == "" {
		memory = v
	}
	if v := str(s["mem_reservation"]); v != "" && reserved == "" {
		reserved = v
		if memory == "" {
			memory = v
		}
	}
	if cpus != "" {
		if f, err := strconv.ParseFloat(cpus, 64); err == nil && f > 0 {
			cpu = max(10, int(math.Round(f*1000)))
		} else {
			c.warn(svc, "cpus %q not understood: default CPU", cpus)
		}
	}
	if memory != "" {
		if b, ok := parseBytes(memory); ok {
			mem = max(16, int(b/(1<<20)))
		} else {
			c.warn(svc, "memory %q not understood: default memory", memory)
		}
	}
	// A reservation below the limit: the service reserves it and may use
	// up to the limit (memory_max_mb, Nomad's memory oversubscription).
	if reserved != "" && reserved != memory && mem > 0 {
		if b, ok := parseBytes(reserved); ok && int(b/(1<<20)) < mem {
			memMax, mem = min(mem, app.MemoryMaxLimitMB), max(16, int(b/(1<<20)))
		}
	}
	return cpu, mem, memMax
}

var bytesRe = regexp.MustCompile(`^([0-9.]+)\s*([kmgt]?)i?b?$`)

func parseBytes(s string) (int64, bool) {
	m := bytesRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	mult := map[string]float64{"": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30, "t": 1 << 40}[m[2]]
	return int64(f * mult), true
}

// volString turns the long volume syntax into the short one.
func volString(v string) string {
	if !strings.HasPrefix(v, "{") {
		return v
	}
	var m map[string]any
	json.Unmarshal([]byte(v), &m)
	src, dst := str(m["source"]), str(m["target"])
	if str(m["type"]) == "tmpfs" || src == "" {
		return dst
	}
	return src + ":" + dst
}

var nonHTTP = map[int]bool{22: true, 25: true, 53: true, 443: true, 465: true, 587: true, 993: true, 995: true,
	1883: true, 3306: true, 5432: true, 6379: true, 9229: true, 11211: true, 27017: true, 5672: true}

// debugPorts are debuggers' ports (node --inspect, JDWP, delve): not
// kept as extra ports.
var debugPorts = map[int]bool{9229: true, 5005: true, 2345: true}

// containerPort reads a port entry: "8080:80", "127.0.0.1:8080:80/tcp",
// "80", {target: 80}. 0 when it is not one TCP port.
func containerPort(v any) (int, string) {
	if m, ok := v.(map[string]any); ok {
		if p := str(m["protocol"]); p != "" && p != "tcp" {
			return 0, p
		}
		n, _ := strconv.Atoi(str(m["target"]))
		return n, ""
	}
	s := str(v)
	s, proto, _ := strings.Cut(s, "/")
	if proto != "" && proto != "tcp" {
		return 0, proto
	}
	parts := strings.Split(s, ":")
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return 0, "range"
	}
	return n, ""
}

// udpPort is the container port of a UDP port entry ("53:53/udp",
// {target: 53, protocol: udp}); 0 for a range or a placeholder.
func udpPort(v any) int {
	if m, ok := v.(map[string]any); ok {
		n, _ := strconv.Atoi(str(m["target"]))
		return n
	}
	s, _, _ := strings.Cut(str(v), "/")
	parts := strings.Split(s, ":")
	n, _ := strconv.Atoi(parts[len(parts)-1])
	return n
}

var (
	hostRuleRe = regexp.MustCompile("Host\\(([^)]*)\\)")
	quotedRe   = regexp.MustCompile("[`\"']([^`\"']+)[`\"']")
	lbPortRe   = regexp.MustCompile(`^traefik\.http\.services\.[^.]+\.loadbalancer\.server\.port$`)
	upstreamRe = regexp.MustCompile(`upstreams\s+(?:https?\s+)?(\d+)`)
	healthURL  = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::(\d+))?(/[^\s"'|;&]*)?`)
)

func (c *conv) appService(n string, s map[string]any, dbs map[string]*dbSvc) *appSvc {
	a := &appSvc{compose: n, image: str(s["image"]), env: c.kvMap(s["environment"]), svc: app.Service{}}
	a.app = c.unique(n)

	// Image or build.
	if b, ok := s["build"]; ok {
		ctx := str(b)
		if m, ok := b.(map[string]any); ok {
			ctx = str(m["context"])
		}
		if src := gitSource(ctx); src != nil {
			a.source = src
			c.warn(n, "built by flotila from %s (ref %s); a private repository needs a token in source.token", src.Repo, src.Ref)
			a.image = ""
		} else if a.image != "" {
			c.warn(n, "build: %s dropped: flotila deploys the image %s, so push it to a registry the cluster can pull from (or set source: {repo: https://…} to build from git)", ctx, a.image)
		} else {
			a.build = ctx
			c.warn(n, "build: %s cannot be converted: set image to a pushed image, or replace image with source: {repo: https://git.example.com/you/repo, ref: main} for flotila to build it; plan fails until then", ctx)
		}
	} else if a.image == "" {
		c.warn(n, "no image: set one before planning")
	}
	if hasPlaceholder(a.image) {
		c.warn(n, "the image name has a placeholder (%s)", a.image)
	}

	// Command.
	if v, ok := s["command"]; ok {
		a.svc.Command = c.command(n, v)
		if _, isList := v.([]any); !isList {
			if _, shell := splitWords(str(v)); shell {
				c.warn(n, "command runs in sh -c (it uses shell operators)")
			}
		}
	}
	if v, ok := s["entrypoint"]; ok && v != nil {
		ep := c.command(n, v)
		switch {
		case len(ep) > 0 && ep[0] != "":
			a.svc.Entrypoint = ep
		case len(a.svc.Command) > 0:
			// An empty entrypoint clears the image's: the command is the
			// whole program then.
			a.svc.Entrypoint, a.svc.Command = a.svc.Command[:1], a.svc.Command[1:]
			if len(a.svc.Command) == 0 {
				a.svc.Command = nil
			}
		default:
			c.warn(n, "empty entrypoint dropped: without a command flotila keeps the image's entrypoint")
		}
	}

	// Configs and secrets (env_file is merged into environment before).
	c.serviceFiles(n, s, a)

	// Other fields flotila has no equivalent for.
	for _, k := range []string{"cap_add", "privileged", "devices", "dns", "sysctls",
		"network_mode", "pid", "ipc", "extends", "platform"} {
		if s[k] != nil {
			c.warn(n, "%s dropped: no flotila equivalent", k)
		}
	}
	if p := s["profiles"]; p != nil {
		c.warn(n, "profiles %v ignored: the service is converted", strList(p))
	}
	a.restart = str(s["restart"])

	// Ports and domains.
	labels := c.kvMap(s["labels"])
	var domains []string
	labelPort := 0
	var skipped []string
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		v := labels[k]
		switch {
		case strings.HasPrefix(k, "traefik.http.routers.") && strings.HasSuffix(k, ".rule"):
			for _, m := range hostRuleRe.FindAllStringSubmatch(v, -1) {
				for _, q := range quotedRe.FindAllStringSubmatch(m[1], -1) {
					domains = append(domains, q[1])
				}
			}
			if strings.Contains(v, "HostRegexp") || strings.Contains(v, "Path") {
				c.warn(n, "traefik rule %q: only Host() is converted (flotila routes whole domains)", v)
			}
		case lbPortRe.MatchString(k):
			labelPort, _ = strconv.Atoi(v)
		case k == "caddy" || regexp.MustCompile(`^caddy_\d+$`).MatchString(k):
			for _, d := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' }) {
				d = strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
				if d != "" && !strings.HasPrefix(d, ":") {
					domains = append(domains, d)
				}
			}
		case strings.HasPrefix(k, "caddy") && strings.HasSuffix(k, "reverse_proxy"):
			if m := upstreamRe.FindStringSubmatch(v); m != nil {
				labelPort, _ = strconv.Atoi(m[1])
			}
		case strings.HasPrefix(k, "traefik.") || strings.HasPrefix(k, "caddy"):
		default:
			skipped = append(skipped, k)
		}
	}
	if len(skipped) > 0 {
		c.warn(n, "labels %s dropped (flotila labels select apps for rollouts; add some if you want)", strings.Join(skipped, ", "))
	}
	if v, ok := a.env["VIRTUAL_HOST"]; ok { // nginx-proxy / acme-companion
		domains = append(domains, strings.Split(v, ",")...)
		delete(a.env, "VIRTUAL_HOST")
		delete(a.env, "LETSENCRYPT_HOST")
		delete(a.env, "LETSENCRYPT_EMAIL")
	}
	if v, ok := a.env["VIRTUAL_PORT"]; ok {
		labelPort, _ = strconv.Atoi(v)
		delete(a.env, "VIRTUAL_PORT")
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		switch {
		case d == "" || slices.Contains(a.svc.Domains, d):
		case app.ValidDomain(d) || hasPlaceholder(d):
			a.svc.Domains = append(a.svc.Domains, d)
		default:
			c.warn(n, "domain %q is not a valid domain: dropped", d)
		}
	}

	var ports, udp []int
	published := map[int]bool{} // UDP ports in ports (not expose)
	for i, p := range append(asList(s["ports"]), asList(s["expose"])...) {
		port, why := containerPort(p)
		switch {
		case port > 0 && !slices.Contains(ports, port):
			ports = append(ports, port)
		case port > 0:
		case why == "udp":
			u := udpPort(p)
			switch {
			case u == 0:
				c.warn(n, "port %s: ranges and placeholders are not converted", str(p))
			case u == 443:
				c.warn(n, "port %s dropped: HTTP/3 is the edge's (it terminates TLS for the domains)", str(p))
			case !slices.Contains(udp, u):
				udp = append(udp, u)
				published[u] = i < len(asList(s["ports"]))
			}
		case why == "range":
			c.warn(n, "port %s: ranges and placeholders are not converted", str(p))
		case why != "":
			c.warn(n, "port %s: protocol %s is not supported (dropped)", str(p), why)
		}
	}
	switch {
	case labelPort > 0:
		a.svc.Port = labelPort
	default:
		for _, p := range ports {
			// A port open for TCP and UDP (DNS) is not HTTP.
			if !nonHTTP[p] && !slices.Contains(udp, p) {
				a.svc.Port = p
				break
			}
		}
	}
	if a.svc.Port == 0 && len(udp) > 0 {
		// A UDP server (DNS, a game server): its first UDP port is the
		// service's port, published at the edge as udp_port.
		a.svc.Port = udp[0]
		if published[udp[0]] {
			a.svc.UDPPort = app.AutoPort
		}
		if !slices.Contains(ports, udp[0]) {
			ports = append([]int{udp[0]}, ports...)
		}
	}
	var dropped []string
	for _, p := range ports {
		if p != a.svc.Port {
			dropped = append(dropped, strconv.Itoa(p))
		}
	}
	for _, u := range udp {
		if u != a.svc.Port && !slices.Contains(ports, u) {
			dropped = append(dropped, strconv.Itoa(u)+"/udp")
		}
	}
	switch {
	case a.svc.Port == 0 && len(ports) > 0:
		c.warn(n, "ports %s are not HTTP: flotila only routes HTTP to domains, so this service runs without a port (a worker)", strings.Join(dropped, ", "))
	case len(dropped) > 0:
		// The others become extra ports, reachable inside the cluster by
		// ${{<app>.<service>--port-<n>.HOSTPORT}} and at the edge with a
		// tcp_port (a published UDP port gets udp_port: auto); debuggers'
		// ports are dropped.
		var kept, gone []string
		add := func(name string, p int) *app.ExtraPort {
			if debugPorts[p] || len(a.svc.ExtraPorts) >= app.MaxExtraPorts {
				gone = append(gone, name)
				return nil
			}
			a.svc.ExtraPorts = append(a.svc.ExtraPorts, app.ExtraPort{Name: "port-" + name, Port: p})
			kept = append(kept, name)
			return &a.svc.ExtraPorts[len(a.svc.ExtraPorts)-1]
		}
		for _, p := range ports {
			if p == a.svc.Port {
				continue
			}
			if ep := add(strconv.Itoa(p), p); ep != nil && published[p] {
				ep.UDPPort = app.AutoPort
			}
		}
		for _, u := range udp {
			if u == a.svc.Port || slices.Contains(ports, u) {
				continue
			}
			if ep := add(strconv.Itoa(u)+"-udp", u); ep != nil && published[u] {
				ep.UDPPort = app.AutoPort
			}
		}
		how := "routes one HTTP"
		if a.svc.UDPPort.Set() {
			how = "serves one UDP"
		}
		if len(kept) > 0 {
			c.warn(n, "flotila %s port per service: %d is used; %s added as extra_ports (reachable inside the cluster; give one tcp_port: auto to publish it at the edge)", how, a.svc.Port, strings.Join(kept, ", "))
		}
		if len(gone) > 0 {
			c.warn(n, "flotila %s port per service: %d is used, %s dropped", how, a.svc.Port, strings.Join(gone, ", "))
		}
	}
	if len(udp) > 0 {
		var pub []string
		for _, u := range udp {
			if published[u] {
				pub = append(pub, strconv.Itoa(u))
			}
		}
		if len(pub) > 0 {
			c.warn(n, "UDP ports %s published at the edge with udp_port: auto: a free edge port of %d-%d, not the same number (clients must use the port the save picks)", strings.Join(pub, ", "), app.TCPPortMin, app.TCPPortMax)
		}
	}
	if a.svc.UDPPort.Set() && len(a.svc.Domains) > 0 {
		c.warn(n, "domains %s dropped: a UDP service is reached at the edge's udp_port, not by domain", strings.Join(a.svc.Domains, ", "))
		a.svc.Domains = nil
	}
	if a.svc.Port == 0 && len(a.svc.Domains) > 0 {
		c.warn(n, "domains %s dropped: no HTTP port found (set port)", strings.Join(a.svc.Domains, ", "))
		a.svc.Domains = nil
	}
	if a.svc.Port > 0 && len(a.svc.Domains) == 0 && !a.svc.Layer4() {
		c.warn(n, "no domain: add domains to the service to reach it (flotila routes by domain; published host ports do not exist)")
	}

	// Health check.
	if hc, ok := s["healthcheck"].(map[string]any); ok {
		c.healthcheck(n, &a.svc, hc)
	}

	c.shutdown(n, &a.svc, s)
	c.container(n, &a.svc, s)

	// Replicas and resources.
	if d, ok := s["deploy"].(map[string]any); ok {
		if r := str(d["replicas"]); r != "" {
			if v, err := strconv.Atoi(r); err == nil && v >= 0 && v <= 100 {
				a.svc.Count, a.countSet = v, true
			} else {
				c.warn(n, "deploy.replicas %q not converted", r)
			}
		}
		if m := str(d["mode"]); m == "global" {
			// One instance per node (app/global.go); replicas do not apply.
			a.svc.Mode, a.svc.Count, a.countSet = app.ModeGlobal, 1, true
		}
	}
	if r := str(s["scale"]); r != "" && !a.countSet {
		if v, err := strconv.Atoi(r); err == nil {
			a.svc.Count, a.countSet = v, true
		}
	}
	a.svc.CPU, a.svc.MemoryMB, a.svc.MemoryMaxMB = c.resources(n, s)
	if a.svc.MemoryMaxMB > 0 {
		c.warn(n, "memory reservation %d MB with a limit of %d MB: memory_max_mb needs memory oversubscription in Nomad (%s)",
			a.svc.MemoryMB, a.svc.MemoryMaxMB, app.MemoryOversubscriptionHint)
	}

	// Volumes.
	c.volumes(n, s, a)
	if len(a.svc.Volumes) > 0 && a.svc.Global() {
		c.warn(n, "deploy.mode global with volumes: flotila runs a service with volumes as one instance, not one per node")
		a.svc.Mode = ""
	}
	if len(a.svc.Volumes) > 0 && a.countSet && a.svc.Count > 1 {
		c.warn(n, "%d replicas with volumes: flotila runs a service with volumes as one instance", a.svc.Count)
		a.svc.Count = 1
	}

	// depends_on: links to databases, and the service's start order
	// (dependsOn, once the services are grouped into apps). The list
	// form means service_started.
	a.deps = strList(s["depends_on"])
	a.depCond = map[string]string{}
	for _, k := range a.deps {
		a.depCond[k] = app.DependStarted
	}
	if dep, ok := s["depends_on"].(map[string]any); ok {
		a.deps = slices.Sorted(maps.Keys(dep))
		for _, k := range slices.Sorted(maps.Keys(dep)) {
			m, _ := dep[k].(map[string]any)
			switch cond := str(m["condition"]); cond {
			case "service_completed_successfully":
				a.awaits = append(a.awaits, k) // an init task (oneshot.go)
			case "service_healthy":
				a.depCond[k] = app.DependHealthy
			case "", "service_started":
				a.depCond[k] = app.DependStarted
			default:
				c.warn(n, "depends_on %s: condition %q not understood: it waits until %s has started", k, cond, k)
				a.depCond[k] = app.DependStarted
			}
		}
	}
	switch {
	case a.restart == "no":
		a.svc.Count, a.countSet = 0, true // or the release command (oneshot.go)
	case strings.HasPrefix(a.restart, "on-failure"):
		c.warn(n, "restart: %s: flotila restarts a service whenever it exits", a.restart)
	}

	c.dbLinks(a, dbs)
	return a
}

// dependsOn turns depends_on into the service's start order: databases
// (linked by dbLinks), services of the same app with a port and services
// of the other apps the file became ({app, service}, #649).
func (c *conv) dependsOn(a *appSvc, dbs map[string]*dbSvc, byCompose map[string]*appSvc) {
	for _, dep := range a.deps {
		cond := a.depCond[dep]
		if cond == "" {
			continue // service_completed_successfully: an init task (oneshot.go)
		}
		if cond == app.DependHealthy {
			cond = "" // the default
		}
		if d := dbs[dep]; d != nil {
			if !slices.ContainsFunc(a.svc.DependsOn, func(x app.Dependency) bool { return x.Database == d.name }) {
				a.svc.DependsOn = append(a.svc.DependsOn, app.Dependency{Database: d.name, Condition: cond})
			}
			continue
		}
		t := byCompose[dep]
		switch {
		case t == nil:
			c.warn(a.compose, "depends on %s, which is not converted: dropped", dep)
		case t.svc.Port == 0:
			c.warn(a.compose, "depends on %s, which has no port (nothing registers it to wait for): dropped", dep)
		case t.app != a.app:
			a.svc.DependsOn = append(a.svc.DependsOn, app.Dependency{App: t.app, Service: t.svc.Name, Condition: cond})
		default:
			a.svc.DependsOn = append(a.svc.DependsOn, app.Dependency{Service: t.svc.Name, Condition: cond})
		}
	}
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// gitSource reads a build context that is a git URL:
// https://host/repo.git#ref:subdir.
func gitSource(ctx string) *app.GitSource {
	if !strings.HasPrefix(ctx, "https://") {
		return nil
	}
	repo, frag, _ := strings.Cut(ctx, "#")
	ref, sub, _ := strings.Cut(frag, ":")
	if ref == "" {
		ref = "main"
	}
	if _, err := url.Parse(repo); err != nil {
		return nil
	}
	return &app.GitSource{Repo: repo, Ref: ref, Context: sub}
}

// hostOnly: a bind mount of the host's own system files, which a flotila
// volume cannot stand for (an empty directory over /etc/localtime breaks
// the container).
func hostOnly(src string) bool {
	src = strings.TrimRight(src, "/")
	switch src {
	case "/etc/localtime", "/etc/timezone", "/etc/hosts", "/etc/hostname", "/etc/resolv.conf", "/etc/machine-id",
		"/var/lib/dbus/machine-id", "/etc/passwd", "/etc/group":
		return true
	}
	for _, p := range []string{"/proc", "/sys", "/dev", "/run", "/var/run", "/lib/modules", "/usr/share/zoneinfo"} {
		if src == p || strings.HasPrefix(src, p+"/") {
			return true
		}
	}
	return false
}

var volNameRe = regexp.MustCompile(`[^a-z0-9]+`)

func (c *conv) volumes(n string, s map[string]any, a *appSvc) {
	var binds, anon []string
	for _, raw := range asList(s["volumes"]) {
		v := str(raw)
		if m, ok := raw.(map[string]any); ok && str(m["type"]) == "tmpfs" {
			continue // container.tmpfs (container.go)
		}
		if m, ok := raw.(map[string]any); ok {
			b, _ := json.Marshal(m)
			v = volString(string(b))
		}
		src, rest, hasSrc := strings.Cut(v, ":")
		dst, opts, _ := strings.Cut(rest, ":")
		nocopy, ro := slices.Contains(strings.Split(opts, ","), "nocopy"), slices.Contains(strings.Split(opts, ","), "ro")
		if len(dst) > 1 {
			dst = strings.TrimRight(dst, "/") // /app/data/ is /app/data
		}
		if m, ok := raw.(map[string]any); ok {
			if vo, ok := m["volume"].(map[string]any); ok && vo["nocopy"] == true {
				nocopy = true
			}
			ro = ro || m["read_only"] == true
		}
		if !hasSrc {
			anon = append(anon, src)
			continue
		}
		if dst == "" || !app.HostPathRe.MatchString(dst) {
			c.warn(n, "volume %s: target %q is not a plain absolute path: dropped", v, dst)
			continue
		}
		// A source with a placeholder is a host path set per machine.
		bind := strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") || strings.HasPrefix(src, "~") || hasPlaceholder(src)
		name := src
		if bind {
			if src == "/var/run/docker.sock" || src == "/run/docker.sock" {
				c.warn(n, "the Docker socket is not available in flotila: dropped")
				continue
			}
			if hostOnly(src) {
				c.warn(n, "bind mount %s dropped: a file of the host (the node's own; set TZ for the time zone)", v)
				continue
			}
			base := src[strings.LastIndex(strings.TrimRight(src, "/"), "/")+1:]
			if src == "." || src == "./" || strings.Contains(strings.Trim(base, "."), ".") {
				c.warn(n, "bind mount %s dropped: files from the host do not exist in flotila (bake them into the image)", v)
				continue
			}
			binds = append(binds, src)
			name = base
		}
		name = strings.Trim(volNameRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
		if name == "" || !isAlpha(name[0]) {
			name = "v-" + name
		}
		name = strings.TrimRight(name[:min(len(name), 31)], "-")
		for i := 2; slices.ContainsFunc(a.svc.Volumes, func(x app.Volume) bool { return x.Name == name }); i++ {
			name = fmt.Sprintf("%s-%d", strings.TrimRight(name[:min(len(name), 28)], "-"), i)
		}
		if slices.ContainsFunc(a.svc.Volumes, func(x app.Volume) bool { return x.Path == dst }) {
			continue
		}
		// Docker fills an empty named volume from the image (unless
		// nocopy); a bind mount shows the host's directory instead, and its
		// volume stays writable: the files are still to be put there.
		a.svc.Volumes = append(a.svc.Volumes, app.Volume{Name: name, Path: dst, Seed: !bind && !nocopy, ReadOnly: ro && !bind})
		if a.vols == nil {
			a.vols = map[string]string{}
		}
		if _, ok := a.vols[src]; !ok {
			a.vols[src] = name
		}
	}
	if len(binds) > 0 {
		c.warn(n, "bind mounts %s became empty flotila volumes: copy the data in yourself", strings.Join(binds, ", "))
	}
	if len(anon) > 0 {
		c.warn(n, "anonymous volumes %s dropped", strings.Join(anon, ", "))
	}
	if len(a.svc.Volumes) > 0 {
		c.warn(n, "volumes start empty (data is not migrated; named volumes are filled from the image like Docker does: seed) and pin the service to one node and one instance")
	}
}

// ---- database links ----

// partHint reads which connection part an env name holds, and whether it
// is about a database at all (DB_USER yes, ADMIN_USER no).
func partHint(key, db string) (part string, dbish bool) {
	k := strings.ToUpper(key)
	has := func(ws ...string) bool {
		return slices.ContainsFunc(ws, func(w string) bool { return strings.Contains(k, w) })
	}
	dbish = has("DB", "DATABASE", "SCHEMA", "PG", "POSTGRES", "MYSQL", "MARIA", "SQL", "REDIS", "CACHE") ||
		(db != "" && has(strings.ToUpper(strings.ReplaceAll(db, "-", "_"))))
	switch {
	case typeKey(k):
	case has("PASS", "PWD", "SECRET", "MASTER_KEY") || strings.HasSuffix(k, "_AUTH"):
		part = "password"
	case has("ACCESS_KEY", "KEY_ID"):
		part = "user"
	case has("USER", "LOGIN"):
		part = "user"
	case has("PORT"):
		part = "port"
	case has("HOST", "SERVER", "ADDR", "SEEDS"):
		part = "host"
	case dbish:
		part = "database"
	}
	return part, dbish
}

// typeKey: the env name holds a setting about the connection (its driver,
// pool, SSL), not one of its parts.
func typeKey(key string) bool {
	k := strings.ToUpper(key)
	return slices.ContainsFunc([]string{"CLIENT", "TYPE", "DRIVER", "ENGINE", "DIALECT", "ADAPTER", "SSL", "POOL", "TIMEOUT", "PREFIX"},
		func(w string) bool { return strings.Contains(k, w) })
}

// schemeKinds are the kinds a connection URL's scheme points at.
var schemeKinds = map[string][]string{
	"postgres": {"postgres"}, "postgresql": {"postgres"},
	"mysql": {"mysql", "mariadb"}, "mysql2": {"mysql", "mariadb"}, "mariadb": {"mysql", "mariadb"},
	"mongodb": {"mongodb"}, "mongodb+srv": {"mongodb"},
	"redis": {"redis", "valkey"}, "rediss": {"redis", "valkey"}, "valkey": {"redis", "valkey"},
	"amqp": {"rabbitmq"}, "amqps": {"rabbitmq"}, "nats": {"nats"},
}

// placeholderDB finds the database an env value means without naming its
// host: a connection URL whose host is a placeholder
// (postgresql://${USER}:${PW}@${DB_HOST}/${DB}) when the file has one
// database of the scheme's kind, or the kind's own variable left to the
// host (REDIS_URL: ${REDIS_URL}, or empty) when the app depends on the one
// database of that kind.
func placeholderDB(k, v string, a *appSvc, dbs map[string]*dbSvc, order []string) *dbSvc {
	one := func(ok func(d *dbSvc) bool) *dbSvc {
		var hit *dbSvc
		for _, dn := range order {
			if ok(dbs[dn]) {
				if hit != nil {
					return nil
				}
				hit = dbs[dn]
			}
		}
		return hit
	}
	if scheme, rest, ok := strings.Cut(v, "://"); ok {
		kinds := schemeKinds[strings.ToLower(scheme)]
		hostport := rest
		if i := strings.LastIndex(hostport, "@"); i >= 0 {
			hostport = hostport[i+1:]
		}
		if i := strings.IndexAny(hostport, "/?"); i >= 0 {
			hostport = hostport[:i]
		}
		if len(kinds) == 0 || !hasPlaceholder(hostport) {
			return nil
		}
		return one(func(d *dbSvc) bool { return slices.Contains(kinds, d.kind) })
	}
	if v != "" && v != "${"+k+"}" {
		return nil
	}
	d := one(func(d *dbSvc) bool { return app.Kinds[d.kind].EnvVar == k })
	if d == nil || !slices.Contains(a.deps, d.compose) {
		return nil
	}
	return d
}

// dbLinks turns env values pointing at database services into links and
// removes them from env.
func (c *conv) dbLinks(a *appSvc, dbs map[string]*dbSvc) {
	n := a.compose
	links := map[string]*app.DBLink{} // flotila addon name → link
	var extra []app.DBLink            // second URL of the same database
	link := func(d *dbSvc) *app.DBLink {
		if links[d.name] == nil {
			links[d.name] = &app.DBLink{DB: d.name}
		}
		return links[d.name]
	}
	setPart := func(d *dbSvc, part, key string) {
		l := link(d)
		if l.EnvParts == nil {
			l.EnvParts = map[string]string{}
		}
		if prev, ok := l.EnvParts[part]; ok && prev != key {
			c.warn(n, "%s and %s both hold the %s of %s: only %s is linked, %s is removed", prev, key, part, d.compose, prev, key)
			return
		}
		l.EnvParts[part] = key
	}
	order := slices.Sorted(maps.Keys(dbs))
	keys := slices.Sorted(maps.Keys(a.env))

	// URLs and hosts first: they tell which database a port or name belongs to.
	hasURL := map[string]bool{}
	for _, k := range keys {
		v := a.env[k]
		for _, dn := range order {
			d := dbs[dn]
			if urlRe(dn).MatchString(v) && (!strings.HasPrefix(v, "http") || app.Kinds[d.kind].Scheme == "http") {
				l := link(d)
				if l.Env == "" {
					l.Env = k
				} else {
					extra = append(extra, app.DBLink{DB: d.name, Env: k})
				}
				hasURL[d.name] = true
				c.checkURL(n, k, v, d)
				delete(a.env, k)
				break
			}
			if d.kind == "redpanda" && kafkaBroker(v, dn) {
				// Kafka clients take host:port where others take a URL:
				// the link's own variable.
				l := link(d)
				if l.Env == "" {
					l.Env = k
				} else {
					extra = append(extra, app.DBLink{DB: d.name, Env: k})
				}
				hasURL[d.name] = true
				delete(a.env, k)
				break
			}
			part, _ := partHint(k, dn)
			if v == dn && part == "host" {
				setPart(d, "host", k)
				delete(a.env, k)
				break
			}
			if v == dn+":"+d.port || (strings.HasPrefix(v, dn+":") && part == "host") {
				setPart(d, "hostport", k)
				delete(a.env, k)
				break
			}
		}
		if _, left := a.env[k]; !left {
			continue
		}
		if d := placeholderDB(k, v, a, dbs, order); d != nil {
			l := link(d)
			if l.Env == "" {
				l.Env = k
			} else {
				extra = append(extra, app.DBLink{DB: d.name, Env: k})
			}
			hasURL[d.name] = true
			delete(a.env, k)
			if v == "" || !strings.Contains(v, "://") {
				c.warn(n, "%s (left to the host) became the link to %s: flotila sets it", k, d.compose)
			} else {
				c.warn(n, "%s=%q became the link to %s, the file's only %s: flotila sets the whole URL", k, v, d.compose, d.kind)
				c.urlUser(n, k, v, d)
			}
		}
	}
	// Ports, names, users, passwords: by the env name's meaning and the value
	// the database service set.
	var unnamed []string // database names nobody created (below)
	var users []string   // database users nobody created (below)
	for _, k := range keys {
		v, ok := a.env[k]
		if !ok || v == "" {
			continue
		}
		key, isFile := strings.CutSuffix(k, "_FILE")
		var hits []*dbSvc
		var part string
		for _, dn := range order {
			d := dbs[dn]
			hint, dbish := partHint(key, dn)
			if hint == "port" && v == d.port && links[d.name] != nil && !slices.Contains(hits, d) {
				hits, part = append(hits, d), "port"
				continue
			}
			for p, vals := range d.creds() {
				if slices.Contains(hits, d) {
					break
				}
				if slices.Contains(vals, v) && hint == p && (dbish || kindish(key, d.kind)) {
					hits, part = append(hits, d), p
				}
			}
		}
		if len(hits) == 0 && !isFile {
			if hint, dbish := partHint(key, ""); hint == "database" && dbish && nameKey(key) && dbNameRe.MatchString(v) && !notDBNameRe.MatchString(v) && dbs[v] == nil {
				unnamed = append(unnamed, k)
				continue
			}
			if hint, dbish := partHint(key, ""); hint == "user" && dbish && !hasPlaceholder(v) {
				users = append(users, k)
				continue
			}
		}
		if len(hits) == 0 {
			hint, _ := partHint(key, "")
			for _, dn := range order {
				for _, p := range []string{"password", "user"} {
					if slices.Contains(dbs[dn].creds()[p], v) && hint == "" && !typeKey(key) {
						c.warn(n, "%s has the value of %s's %s, but its name does not say so: kept as is (if it is, link it with env_parts.%s)", k, dn, p, p)
					}
				}
			}
			continue
		}
		if len(hits) > 1 {
			c.warn(n, "%s matches several databases (%s, %s): linked to %s", k, hits[0].compose, hits[1].compose, hits[0].compose)
		}
		d := hits[0]
		if isFile {
			c.warn(n, "%s (a file secret) became %s, set by the link to %s", k, key, d.name)
		}
		if part == "user" && (v == "root" || v == "postgres") {
			c.warn(n, "%s was the %s superuser %s; flotila gives the app the user %q", k, d.kind, v, app.DBUser)
		}
		if part == "password" && (v == d.env["MYSQL_ROOT_PASSWORD"] || v == d.env["MARIADB_ROOT_PASSWORD"]) {
			c.warn(n, "%s was the root password; it is now the password of the app user %q", k, app.DBUser)
		}
		setPart(d, part, key)
		delete(a.env, k)
	}
	// A database name the database service did not create (the app creates
	// it as root): the one SQL database the app links, if no other variable
	// named it.
	var sql []*dbSvc
	for _, dn := range order {
		if d := dbs[dn]; links[d.name] != nil && sqlKinds[d.kind] {
			sql = append(sql, d)
		}
	}
	for _, k := range unnamed {
		if len(sql) == 1 && links[sql[0].name].EnvParts["database"] == "" {
			c.warn(n, "%s=%q became the name of the database %s (%q)", k, a.env[k], sql[0].name, sql[0].name)
			setPart(sql[0], "database", k)
			delete(a.env, k)
		}
	}
	// A user the database service did not set (an init script makes the
	// role): the app would sign in as it with flotila's password.
	for _, k := range users {
		if len(sql) == 1 && links[sql[0].name].EnvParts["user"] == "" && roleKinds[sql[0].kind] && userOf(k, sql[0].kind) {
			c.warn(n, "%s=%q is a role the database's own setup makes (not its user): it became the link's user %q; give the link a role, or make %q a database user (flotila addon users) and set it in the app", k, a.env[k], app.DBUser, a.env[k])
			setPart(sql[0], "user", k)
			delete(a.env, k)
		}
	}
	// A flotila database listens on a dynamic port: a host without a port
	// is not enough. Images known to read host:port get it in the same
	// variable; others get the port next to it (DB_HOST → DB_PORT).
	for _, dn := range order {
		d := dbs[dn]
		l := links[d.name]
		if l == nil || l.EnvParts["host"] == "" || l.EnvParts["port"] != "" || l.EnvParts["hostport"] != "" {
			continue
		}
		hk := l.EnvParts["host"]
		if hostportKeys[hk] {
			delete(l.EnvParts, "host")
			l.EnvParts["hostport"] = hk
			continue
		}
		pk := strings.NewReplacer("HOST", "PORT", "host", "port", "Host", "Port").Replace(hk)
		if pk == hk || a.env[pk] != "" || slices.Contains(slices.Collect(maps.Values(l.EnvParts)), pk) {
			c.warn(n, "%s: the database's port is not fixed in flotila (not %s): use env_parts.hostport if the app reads host:port there, or env_parts.port", hk, d.port)
			continue
		}
		l.EnvParts["port"] = pk
		c.warn(n, "%s: the database's port is not fixed in flotila (not %s), so the link also sets %s; if the app reads the port elsewhere, change env_parts.port (or use env_parts.hostport for host:port)", hk, d.port, pk)
	}
	// Leftovers that still mention a database.
	for _, k := range slices.Sorted(maps.Keys(a.env)) {
		for _, dn := range order {
			if regexp.MustCompile(`(^|[@/,= ])` + regexp.QuoteMeta(dn) + `(:\d+)?($|[/,; ])`).MatchString(a.env[k]) {
				c.warn(n, "%s=%q mentions the database %s but was not converted: flotila databases have their own address; use a link (env or env_parts)", k, a.env[k], dn)
			}
		}
	}
	// depends_on a database that no env mentions: link it with the default URL.
	for _, dep := range a.deps {
		if d := dbs[dep]; d != nil && links[d.name] == nil {
			link(d)
			c.warn(n, "depends on %s, but no env variable points at it: linked as %s (check the app reads that)", dep, app.Kinds[d.kind].EnvVar)
		}
	}
	for _, dn := range order {
		d := dbs[dn]
		if l := links[d.name]; l != nil && app.RedisLike(d.kind) && !hasURL[d.name] && l.EnvParts != nil && l.EnvParts["password"] == "" {
			c.warn(n, "flotila's %s needs a password: the app gets it from %s or from env_parts.password, not from the host/port it used", d.kind, app.Kinds[d.kind].EnvVar)
		}
	}

	// Defaults: a link without a URL env gets the kind's (DATABASE_URL /
	// REDIS_URL) unless taken, then <NAME>_URL.
	taken := map[string]bool{}
	for k := range a.env {
		taken[k] = true
	}
	for _, l := range links {
		taken[l.Env] = true
		for _, e := range l.EnvParts {
			taken[e] = true
		}
	}
	for _, l := range extra {
		taken[l.Env] = true
	}
	emitted := map[string]bool{} // aliases of a distributed MinIO share a link
	for _, dn := range order {
		d := dbs[dn]
		l := links[d.name]
		if l == nil || emitted[d.name] {
			continue
		}
		emitted[d.name] = true
		for _, k := range slices.Sorted(maps.Keys(d.linkEnv)) {
			if v, ok := a.env[k]; !ok || v != d.linkEnv[k] {
				if ok {
					c.warn(n, "%s=%q became %q for flotila's %s", k, v, d.linkEnv[k], d.name)
				}
				a.env[k] = d.linkEnv[k]
			}
		}
		def := app.Kinds[d.kind].EnvVar
		switch {
		case l.Env == def:
			l.Env = ""
		case l.Env == "" && taken[def]:
			base := strings.ToUpper(strings.ReplaceAll(d.name, "-", "_"))
			l.Env = base + "_URL"
			for i := 2; taken[l.Env]; i++ { // a database named "database": DATABASE_URL is taken
				l.Env = base + "_" + strconv.Itoa(i) + "_URL"
			}
			taken[l.Env] = true
		case l.Env == "":
			taken[def] = true
		}
		// Companion env (S3 keys and bucket, Meilisearch key) comes with
		// the link: drop the same names from env and env_parts.
		full := *l
		full.Kind = d.kind
		if full.Env == "" {
			full.Env = def
		}
		for _, comp := range full.Companions() {
			for part, k := range l.EnvParts {
				if k == comp[0] {
					delete(l.EnvParts, part)
				}
			}
			if v, ok := a.env[comp[0]]; ok {
				delete(a.env, comp[0])
				if comp[1] == "database" && v != d.name {
					c.warn(n, "%s=%q became %q: flotila's %s service has one bucket, named like the service", comp[0], v, d.name, d.compose)
				}
			}
		}
		if len(l.EnvParts) == 0 {
			l.EnvParts = nil
		}
		a.links = append(a.links, *l)
	}
	a.links = append(a.links, extra...)
}

// kafkaBroker: v is the broker dn as host:port (any of its listeners'
// ports: compose files often use an internal one such as 29092).
func kafkaBroker(v, dn string) bool {
	port, ok := strings.CutPrefix(v, dn+":")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n < 65536
}

// dbNameRe is a value that can be a database's name; notDBName are values
// of switches and drivers that name databases by their kind (KONG_DATABASE:
// postgres, DISABLE_DB_MIGRATIONS: true).
var (
	dbNameRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	notDBNameRe = regexp.MustCompile(`(?i)^(true|false|yes|no|on|off|none|enabled|disabled|\d+|(postgres(ql)?|pg|mysql|mariadb|mongo(db)?|sqlite|clickhouse|redis)\d*)$`)
)

// nameKey: the env name says it holds a database's name (POSTGRES_DB,
// DB_NAME, database__connection__database), not some other setting of
// the database (DB_CONN_MAX_IDLE_TIME, PGRST_DB_ANON_ROLE).
func nameKey(key string) bool {
	k := strings.ToUpper(key)
	parts := strings.FieldsFunc(k, func(r rune) bool { return r == '_' })
	if len(parts) == 0 {
		return false
	}
	last := parts[len(parts)-1]
	return last == "DB" || last == "DATABASE" || last == "DBNAME" || strings.Contains(k, "DB_NAME") || strings.Contains(k, "DATABASE_NAME")
}

// hostportKeys are env variables of well-known images that take host:port.
var hostportKeys = map[string]bool{"WORDPRESS_DB_HOST": true}

var localRe = regexp.MustCompile(`^https?://(localhost|127\.0\.0\.1)([:/]|$)`)

// urlRe matches a connection URL to host h: @h: //h: //h/ //h at the end.
func urlRe(h string) *regexp.Regexp {
	q := regexp.QuoteMeta(h)
	return regexp.MustCompile(`(@|//)` + q + `(:\d+)?(/|\?|$)`)
}

func (c *conv) checkURL(svc, key, v string, d *dbSvc) {
	scheme, rest, _ := strings.Cut(v, "://")
	want := app.Kinds[d.kind].Scheme
	if d.kind == "redpanda" {
		c.warn(svc, "%s: flotila sets the brokers as host:port without a scheme (%s:// dropped), with SASL/SCRAM credentials next to it", key, scheme)
		return
	}
	if scheme != want && !(d.kind == "postgres" && scheme == "postgresql") {
		c.warn(svc, "%s: flotila links %s as %s://…, the compose value used %s://", key, d.name, want, scheme)
	}
	if _, q, ok := strings.Cut(rest, "?"); ok && "?"+q != app.Kinds[d.kind].URLQuery {
		c.warn(svc, "%s: URL options ?%s are lost (flotila sets the whole URL); add them in the app if needed", key, q)
	}
	c.urlUser(svc, key, v, d)
	if app.RedisLike(d.kind) {
		if _, path, ok := strings.Cut(rest, "/"); ok && path != "" && path != "0" {
			c.warn(svc, "%s: Redis database %s became 0", key, path)
		}
	}
}

// urlUser warns when a connection URL signs in as a role of its own
// (Supabase's authenticator): flotila's link has its own user.
func (c *conv) urlUser(svc, key, v string, d *dbSvc) {
	_, rest, ok := strings.Cut(v, "://")
	if !ok || !roleKinds[d.kind] {
		return
	}
	auth, _, ok := strings.Cut(rest, "@")
	if !ok {
		return
	}
	user, _, _ := strings.Cut(auth, ":")
	if user != "" && !hasPlaceholder(user) && !slices.Contains(d.creds()["user"], user) && user != "root" && user != "postgres" {
		c.warn(svc, "%s connected as %q, a role the database's own setup makes (not its user): flotila links the user %q; give the link a role, or make %q a database user (flotila addon users) and set it in the app", key, user, app.DBUser, user)
	}
}

// appRefs rewrites a reference to another app's service (http://api:3000)
// to its address in flotila: ${{app.service.HOSTPORT}} (or .HOST),
// resolved on the node from the Consul catalog, so the traffic stays
// inside the cluster like on the compose network.
func (c *conv) appRefs(a *appSvc, key, v string, byCompose map[string]*appSvc) string {
	if localRe.MatchString(v) {
		c.warn(a.compose, "%s=%q points at localhost: set it to the app's public URL (https://<domain>)", key, v)
	}
	for _, other := range slices.Sorted(maps.Keys(byCompose)) {
		t := byCompose[other]
		q := regexp.QuoteMeta(other)
		urlRe := regexp.MustCompile(`(//)` + q + `(?::(\d+))?(/|\?|$)`)
		hint, _ := partHint(key, "")
		bareHost := v == other && (hint == "host" || strings.Contains(strings.ToUpper(key), "URL"))
		hostPort := regexp.MustCompile(`^` + q + `:(\d+)$`).FindStringSubmatch(v)
		if !urlRe.MatchString(v) && !bareHost && hostPort == nil {
			continue
		}
		if t.svc.Port == 0 {
			c.warn(a.compose, "%s=%q points at the service %s, which has no port in flotila: give it one (ports) and use ${{<app>.<service>.HOSTPORT}}", key, v, other)
			return v
		}
		ref := func(svc, k string) string { return "${{" + t.app + "." + svc + "." + k + "}}" }
		// svcFor is the service (or service--extra port) behind port p.
		svcFor := func(p string) string {
			if p != "" && p != strconv.Itoa(t.svc.Port) {
				for _, ep := range t.svc.ExtraPorts {
					if strconv.Itoa(ep.Port) == p {
						return t.svc.Name + app.Sep + ep.Name
					}
				}
				c.warn(a.compose, "%s: port %s of %s is not its service port %d: flotila gives a service one port", key, p, other, t.svc.Port)
			}
			return t.svc.Name
		}
		var nv string
		switch {
		case bareHost:
			nv = ref(t.svc.Name, "HOST")
		case hostPort != nil:
			nv = ref(svcFor(hostPort[1]), "HOSTPORT")
		default:
			nv = urlRe.ReplaceAllStringFunc(v, func(m string) string {
				sm := urlRe.FindStringSubmatch(m)
				return "//" + ref(svcFor(sm[2]), "HOSTPORT") + sm[3]
			})
		}
		c.warn(a.compose, "%s pointed at %s on the compose network: it now takes the address of %s's service %s (%s), resolved on the node", key, other, t.app, t.svc.Name, nv)
		return nv
	}
	return v
}

// inferPorts gives a service without ports the port other services reach
// it at (PRIVATE_BACKEND_URL=http://backend:8000): many compose files run
// internal services that listen without ports or expose. The port gets a
// TCP check (it may not speak HTTP) and no domain, so the references
// become service addresses and depends_on on it is kept.
func (c *conv) inferPorts(apps, oneshots []*appSvc) {
	for _, t := range apps {
		if t.svc.Port != 0 || t.svc.Mode == "global" {
			continue
		}
		q := regexp.QuoteMeta(t.compose)
		urlRe := regexp.MustCompile(`//` + q + `:(\d+)(?:/|\?|$)`)
		hostPort := regexp.MustCompile(`^` + q + `:(\d+)$`)
		seen := map[int]string{}
		var ports []int
		for _, a := range slices.Concat(apps, oneshots) {
			if a == t {
				continue
			}
			for _, k := range slices.Sorted(maps.Keys(a.env)) {
				v := a.env[k]
				m := hostPort.FindStringSubmatch(v)
				if m == nil {
					m = urlRe.FindStringSubmatch(v)
				}
				if m == nil {
					continue
				}
				p, err := strconv.Atoi(m[1])
				if err != nil || p < 1 || p > 65535 {
					continue
				}
				if _, ok := seen[p]; !ok {
					seen[p] = a.compose + "'s " + k
					ports = append(ports, p)
				}
			}
		}
		if len(ports) == 0 {
			continue
		}
		t.svc.Port = ports[0]
		if t.svc.Check == nil {
			t.svc.Check = &app.HealthCheck{Type: "tcp"}
		}
		c.warn(t.compose, "port %d taken from %s (the service has no ports): reachable inside the cluster only, with a TCP check", ports[0], seen[ports[0]])
		if len(ports) > 1 {
			var more []string
			for _, p := range ports[1:] {
				more = append(more, strconv.Itoa(p))
			}
			c.warn(t.compose, "other services also reach it at %s: flotila gives a service one port (add extra_ports if it listens there too)", strings.Join(more, ", "))
		}
	}
}

// ---- grouping ----

// group joins services with the same image (or source) and the same env
// and links into one app: web + worker. The first service with a port
// names the app and becomes "web".
func (c *conv) group(apps []*appSvc) [][]*appSvc {
	key := func(a *appSvc) string {
		if a.image == "" && a.source == nil && a.build == "" {
			return "\x00" + a.compose // never grouped
		}
		// The mode too: an app's services run all global or none.
		b, _ := json.Marshal([]any{a.image, a.source, a.build, a.env, a.links, a.svc.Global()})
		return string(b)
	}
	var groups [][]*appSvc
	idx := map[string]int{}
	for _, a := range apps {
		k := key(a)
		if i, ok := idx[k]; ok {
			groups[i] = append(groups[i], a)
			continue
		}
		idx[k] = len(groups)
		groups = append(groups, []*appSvc{a})
	}
	for _, g := range groups {
		slices.SortStableFunc(g, func(x, y *appSvc) int {
			if (x.svc.Port > 0) != (y.svc.Port > 0) {
				if x.svc.Port > 0 {
					return -1
				}
				return 1
			}
			return 0
		})
		name := g[0].app
		for i, a := range g {
			a.svc.Name = Name(a.compose)
			if i == 0 && a.svc.Port > 0 {
				a.svc.Name = "web"
			}
			if i > 0 {
				delete(c.used, a.app)
				a.app = name
			}
			c.names[a.compose] = name
		}
		if len(g) > 1 {
			var ns []string
			for _, a := range g {
				ns = append(ns, a.compose)
			}
			c.warn("", "%s share the image and env: one app %s with services %s", strings.Join(ns, ", "), name, strings.Join(svcNames(g), ", "))
		}
		// Unique service names within the app.
		seen := map[string]bool{}
		for _, a := range g {
			base := a.svc.Name
			if base == "" {
				base = "svc"
			}
			n := base
			for i := 2; seen[n]; i++ {
				n = fmt.Sprintf("%s-%d", base, i)
			}
			seen[n], a.svc.Name = true, n
		}
	}
	return groups
}

func svcNames(g []*appSvc) []string {
	var out []string
	for _, a := range g {
		out = append(out, a.svc.Name)
	}
	return out
}

// appEntry is the flotila.yaml entry of one app: the fields of its PUT body.
func (c *conv) appEntry(g []*appSvc) map[string]any {
	a := g[0]
	x := app.App{Image: a.image, Source: a.source, Env: a.env, Databases: a.links, Release: c.release[a.app]}
	for _, s := range g {
		x.Services = append(x.Services, s.svc)
	}
	var m map[string]any
	b, _ := json.Marshal(x)
	json.Unmarshal(b, &m)
	for _, k := range []string{"id", "name", "project", "environment"} {
		delete(m, k)
	}
	if len(a.env) == 0 {
		delete(m, "env")
	}
	if a.source != nil {
		delete(m, "image")
	}
	for i, s := range asList(m["services"]) {
		if !g[i].countSet {
			delete(s.(map[string]any), "count")
		}
	}
	return m
}
