package compose

import (
	"encoding/json"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// Fixes for what the real-world corpus (TestCorpus) showed, each on a
// small file.

// convYAML converts a compose file and returns the flotila.yaml as a
// generic document and the warnings.
func convYAML(t *testing.T, src string) (map[string]any, []string) {
	t.Helper()
	pf, warnings, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	out, err := YAML(pf)
	if err != nil {
		t.Fatal(err)
	}
	js, err := yamlx.ToJSON(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(js, &doc); err != nil {
		t.Fatal(err)
	}
	return get(t, doc, "environments", "production").(map[string]any), warnings
}

// pgvector, PostGIS and TimescaleDB images are flotila's postgres with
// the extension, at the major their tag names.
func TestCorpusExtensionImages(t *testing.T) {
	env, warnings := convYAML(t, `
services:
  a: {image: pgvector/pgvector:pg16}
  b: {image: "pgvector/pgvector:0.8.0-pg14"}
  c: {image: timescale/timescaledb:latest-pg15}
  d: {image: "postgis/postgis:17-3.5-alpine"}
  e: {image: pgvector/pgvector:pg11}
`)
	for name, want := range map[string][2]any{"a": {"vector", "16"}, "b": {"vector", "14"}, "c": {"timescaledb", "15"}, "d": {"postgis", "17"}, "e": {"vector", nil}} {
		if k := get(t, env, "databases", name, "kind"); k != "postgres" {
			t.Errorf("%s: kind %v", name, k)
		}
		if x := get(t, env, "databases", name, "extensions", 0); x != want[0] {
			t.Errorf("%s: extension %v, want %v", name, x, want[0])
		}
		if v := get(t, env, "databases", name, "version"); v != want[1] {
			t.Errorf("%s: version %v, want %v", name, v, want[1])
		}
	}
	if !hasWarning(warnings, "e: image pgvector/pgvector:pg11: flotila's postgres with the vector extension (extensions: [vector]) at its default version") {
		t.Errorf("no warning for an unsupported major: %q", warnings)
	}
}

// Another project's postgres image: Immich's becomes pgvector with
// DB_VECTOR_EXTENSION on the linking apps, Supabase's stays an app with
// its image, an unknown one is named as such.
func TestCorpusThirdPartyDBImage(t *testing.T) {
	env, warnings := convYAML(t, `services:
  db: {image: ghcr.io/immich-app/postgres:16-vectorchord0.4.3}
  server: {image: ghcr.io/immich-app/immich-server:release, environment: {DB_HOSTNAME: db}}
  supa: {image: supabase/postgres:17.6.1.136, volumes: ["data:/var/lib/postgresql/data"]}
  other: {image: example/postgres:16}
`)
	if x := get(t, env, "databases", "db", "extensions", 0); x != "vector" {
		t.Errorf("immich: extension %v", x)
	}
	if v := get(t, env, "apps", "server", "env", "DB_VECTOR_EXTENSION"); v != "pgvector" {
		t.Errorf("immich server env %v", v)
	}
	if get(t, env, "apps", "supa", "image") != "supabase/postgres:17.6.1.136" {
		t.Errorf("supabase's postgres stays an app: %v", env)
	}
	for _, w := range []string{"Immich's postgres with VectorChord", "image supabase/postgres:17.6.1.136 stays an app", "image example/postgres:16 is not the image flotila runs: the postgres database uses postgres:"} {
		if !hasWarning(warnings, w) {
			t.Errorf("no warning %q in %q", w, warnings)
		}
	}
}

// Volume targets with a trailing slash are plain paths; a placeholder
// source is a host path; the host's own files are not volumes.
func TestCorpusVolumePaths(t *testing.T) {
	env, warnings := convYAML(t, `
services:
  web:
    image: x
    volumes:
      - data:/app/data/
      - ${MEDIA_PATH}:/media
      - /etc/localtime:/etc/localtime:ro
      - /etc/timezone:/etc/timezone:ro
`)
	vols := get(t, env, "apps", "web", "services", 0, "volumes").([]any)
	if len(vols) != 2 {
		t.Fatalf("volumes: %v", vols)
	}
	if p := get(t, vols, 0, "path"); p != "/app/data" {
		t.Errorf("path %v", p)
	}
	if get(t, vols, 1, "path") != "/media" || get(t, vols, 1, "seed") != nil || get(t, vols, 1, "name") != "media-path" {
		t.Errorf("placeholder source: %v", vols[1])
	}
	for _, w := range []string{"bind mounts ${MEDIA_PATH} became empty", "bind mount /etc/localtime:/etc/localtime:ro dropped: a file of the host"} {
		if !hasWarning(warnings, w) {
			t.Errorf("no warning %q in %q", w, warnings)
		}
	}
}

// SELinux options (:Z) are not part of an init script's path.
func TestCorpusInitScriptOptions(t *testing.T) {
	_, warnings := convYAML(t, "services:\n  db:\n    image: postgres:16\n    volumes: [\"./init.sql:/docker-entrypoint-initdb.d/init.sql:Z\"]\n")
	if !hasWarning(warnings, "init scripts in /docker-entrypoint-initdb.d/init.sql do not run") || hasWarning(warnings, ".sql:Z") {
		t.Errorf("warnings: %q", warnings)
	}
}

// The default link variable of a database named "database" is not the
// DATABASE_URL the app already sets.
func TestCorpusDefaultLinkEnvTaken(t *testing.T) {
	env, _ := convYAML(t, `
services:
  database: {image: postgres:16}
  app:
    image: x
    depends_on: [database]
    environment: {DATABASE_URL: "sqlite:///data/app.db"}
`)
	if e := get(t, env, "apps", "app", "databases", 0, "env"); e != "DATABASE_2_URL" {
		t.Errorf("link env %v", e)
	}
	if v := get(t, env, "apps", "app", "env", "DATABASE_URL"); v != "sqlite:///data/app.db" {
		t.Errorf("env %v", v)
	}
}

// A connection URL whose host is a placeholder links the file's only
// database of its kind; the kind's own variable left to the host links
// the database the app depends on.
func TestCorpusPlaceholderLinks(t *testing.T) {
	env, warnings := convYAML(t, `
services:
  pg: {image: postgres:16}
  cache: {image: redis:7}
  app:
    image: x
    depends_on: [pg, cache]
    environment:
      DATABASE_URL: postgresql://${PG_USER}:${PG_PASSWORD}@${PG_HOST}/${PG_DB}
      DATABASE_READ_URL: postgresql://${PG_USER}:${PG_PASSWORD}@${PG_HOST}/${PG_DB}
      REDIS_URL: ${REDIS_URL}
      OTHER_URL: http://${HOST}/x
  noDeps:
    image: y
    environment: {REDIS_URL: "${REDIS_URL}"}
`)
	app := get(t, env, "apps", "app").(map[string]any)
	if app["env"] != nil {
		if e := app["env"].(map[string]any); e["DATABASE_URL"] != nil || e["REDIS_URL"] != nil || e["DATABASE_READ_URL"] != nil || e["OTHER_URL"] == nil {
			t.Errorf("env %v", e)
		}
	}
	links := map[string]string{}
	for _, l := range app["databases"].([]any) {
		m := l.(map[string]any)
		e, _ := m["env"].(string)
		links[e] = m["db"].(string)
	}
	if links["DATABASE_URL"] != "pg" || links["DATABASE_READ_URL"] != "pg" || links[""] != "cache" { // REDIS_URL: the default
		t.Errorf("links %v", links)
	}
	if get(t, env, "apps", "nodeps", "env", "REDIS_URL") != "${REDIS_URL}" || get(t, env, "apps", "nodeps", "databases") != nil {
		t.Errorf("an app without depends_on keeps its variable: %v", get(t, env, "apps", "nodeps"))
	}
	if !hasWarning(warnings, "app: REDIS_URL (left to the host) became the link to cache") {
		t.Errorf("warnings %q", warnings)
	}

	// Two postgres databases: the placeholder host says nothing.
	env, _ = convYAML(t, `
services:
  a: {image: postgres:16}
  b: {image: postgres:16}
  app:
    image: x
    environment: {DATABASE_URL: "postgres://u:p@${HOST}/x"}
`)
	if get(t, env, "apps", "app", "databases") != nil {
		t.Errorf("linked with two candidates: %v", get(t, env, "apps", "app"))
	}
}

// The name of a database nobody created comes from a variable that says
// it holds a name, after the variables matching the database's values,
// and never from a switch or a driver.
func TestCorpusDatabaseNameFallback(t *testing.T) {
	env, _ := convYAML(t, `
services:
  db:
    image: postgres:16
    environment: {POSTGRES_DB: kong, POSTGRES_USER: kong, POSTGRES_PASSWORD: pw}
  kong:
    image: kong
    environment:
      KONG_DATABASE: "off"
      KONG_PG_DATABASE: kong
      KONG_PG_HOST: db
      KONG_PG_USER: kong
      KONG_PG_PASSWORD: pw
  temporal:
    image: temporal
    environment: {DB: postgres12, DB_CONN_MAX_IDLE_TIME: 1s, DISABLE_DB_MIGRATIONS: "true", APP_DB_NAME: mine, DB_HOST: db}
`)
	if p := get(t, env, "apps", "kong", "databases", 0, "env_parts", "database"); p != "KONG_PG_DATABASE" {
		t.Errorf("kong database part %v", p)
	}
	if v := get(t, env, "apps", "kong", "env", "KONG_DATABASE"); v != "off" {
		t.Errorf("KONG_DATABASE %v", v)
	}
	if p := get(t, env, "apps", "temporal", "databases", 0, "env_parts", "database"); p != "APP_DB_NAME" {
		t.Errorf("temporal database part %v", p)
	}
	for _, k := range []string{"DB", "DB_CONN_MAX_IDLE_TIME", "DISABLE_DB_MIGRATIONS"} {
		if get(t, env, "apps", "temporal", "env", k) == nil {
			t.Errorf("%s was taken", k)
		}
	}
}

// REDIS_AUTH holds the password; a driver or a user name with the
// password's value is not reported as a password.
func TestCorpusPasswordHints(t *testing.T) {
	env, warnings := convYAML(t, `
services:
  redis:
    image: redis:7
    command: redis-server --requirepass s3cret
  pg:
    image: postgres:16
    environment: {POSTGRES_USER: postgres, POSTGRES_PASSWORD: same}
  app:
    image: x
    environment:
      REDIS_HOST: redis
      REDIS_AUTH: s3cret
      DB_DRIVER: postgres
      PG_HOST: pg
      PG_USERNAME: same
`)
	links := get(t, env, "apps", "app", "databases").([]any)
	var pw any
	for _, l := range links {
		if l.(map[string]any)["db"] == "redis" {
			pw = get(t, l, "env_parts", "password")
		}
	}
	if pw != "REDIS_AUTH" {
		t.Errorf("REDIS_AUTH not the password: %v", links)
	}
	if hasWarning(warnings, "DB_DRIVER has the value") || hasWarning(warnings, "PG_USERNAME has the value") {
		t.Errorf("warnings %q", warnings)
	}
}
