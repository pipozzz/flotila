package compose

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// get walks a converted document: get(t, doc, "apps", "web", "services", 0, "port").
func get(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("%v: not a map at %q", path, k)
			}
			v = m[k]
		case int:
			l, ok := v.([]any)
			if !ok || k >= len(l) {
				t.Fatalf("%v: no element %d", path, k)
			}
			v = l[k]
		}
	}
	return v
}

func TestConvert(t *testing.T) {
	tests := []struct {
		file    string
		want    map[string]any // path (dot-separated, numbers index lists) → value; nil = absent
		warn    []string       // substrings each found in some warning
		project string
	}{
		{file: "wordpress.yml", want: map[string]any{
			"databases.db.kind":                             "mysql",
			"databases.db.version":                          "8.0",
			"apps.wordpress.image":                          "wordpress:latest",
			"apps.wordpress.env":                            nil, // every value came from the link
			"apps.wordpress.databases.0.db":                 "db",
			"apps.wordpress.databases.0.env_parts.hostport": "WORDPRESS_DB_HOST", // the port is dynamic
			"apps.wordpress.databases.0.env_parts.host":     nil,
			"apps.wordpress.databases.0.env_parts.user":     "WORDPRESS_DB_USER",
			"apps.wordpress.databases.0.env_parts.password": "WORDPRESS_DB_PASSWORD",
			"apps.wordpress.databases.0.env_parts.database": "WORDPRESS_DB_NAME",
			"apps.wordpress.services.0.name":                "web",
			"apps.wordpress.services.0.port":                80.0,
			"apps.wordpress.services.0.domains.0":           "blog.example.com",
			"apps.wordpress.services.0.volumes.0.name":      "wp-data",
			"apps.wordpress.services.0.volumes.0.path":      "/var/www/html",
			"apps.wordpress.services.0.count":               nil, // flotila's default
		}, warn: []string{"db: data in db_data is not migrated", "db: command dropped"}},

		{file: "ghost.yml", want: map[string]any{
			"apps.ghost.databases.0.env_parts.host":         "database__connection__host",
			"apps.ghost.databases.0.env_parts.port":         "database__connection__port", // added: the port is dynamic
			"apps.ghost.databases.0.env_parts.user":         "database__connection__user",
			"apps.ghost.databases.0.env_parts.password":     "database__connection__password",
			"apps.ghost.databases.0.env_parts.database":     "database__connection__database",
			"apps.ghost.env.database__client":               "mysql",
			"apps.ghost.env.database__connection__password": nil,
			"apps.ghost.services.0.port":                    2368.0,
		}, warn: []string{"was the mysql superuser root", "was the root password", `url="http://localhost:8080" points at localhost`, "ghost: no domain"}},

		{file: "node.yml", project: "", want: map[string]any{
			// web, worker and migrate share image and env: one app;
			// migrate (restart: no) is its release command (#674).
			"apps.web.image":                          "ghcr.io/acme/shop:1.4.2",
			"apps.web.services.0.name":                "web",
			"apps.web.services.0.command.0":           "node",
			"apps.web.services.0.port":                3000.0,
			"apps.web.services.0.count":               3.0,
			"apps.web.services.0.cpu":                 500.0,
			"apps.web.services.0.memory_mb":           512.0,
			"apps.web.services.0.health_path":         "/healthz",
			"apps.web.services.0.domains.1":           "www.shop.example.com",
			"apps.web.release.0":                      "sh",
			"apps.web.release.2":                      "npm run migrate && echo done",
			"apps.web.services.1.name":                "worker",
			"apps.web.services.1.command.3":           "default",
			"apps.web.services.1.port":                nil,
			"apps.web.services.1.memory_mb":           256.0,
			"apps.web.services.2":                     nil,
			"apps.web.databases.0.db":                 "cache",
			"apps.web.databases.0.env":                nil, // REDIS_URL is the default
			"apps.web.databases.1.db":                 "postgres",
			"apps.web.env.DATABASE_URL":               nil,
			"apps.web.env.SESSION_SECRET":             "${SESSION_SECRET}",
			"apps.web.env.LOG_LEVEL":                  "info",
			"apps.web.env.API_URL":                    "http://${{api.web.HOSTPORT}}/v1",
			"apps.api.databases.0.env_parts.port":     "PGPORT",
			"apps.api.databases.0.env_parts.password": "PGPASSWORD",
			"apps.api.env":                            nil,
			"databases.postgres.version":              "16-alpine",
			"databases.cache.kind":                    "valkey",
			"databases.cache.version":                 "8",
		}, warn: []string{"?sslmode=disable are lost", "init scripts", "3000 is used, 9229 dropped",
			"one app web with services web, worker", "runs as the release command of web", "${PG_PASSWORD}, ${SESSION_SECRET}", "now takes the address of api's service web (http://${{api.web.HOSTPORT}}/v1)"}},

		{file: "build.yml", want: map[string]any{
			"apps.app.image":                          "",
			"apps.app.env.DJANGO_SETTINGS_MODULE":     "mysite.settings",
			"apps.app.databases.0.env_parts.hostport": "DB_HOST",
			"apps.app.services.0.volumes.0.name":      "media",
			"apps.app.services.0.volumes.1":           nil, // .:/code and the docker socket are dropped
			"apps.app.services.0.entrypoint.0":        "/entrypoint.sh",
			"apps.site.image":                         nil,
			"apps.site.source.repo":                   "https://github.com/acme/site.git",
			"apps.site.source.ref":                    "v2",
			"apps.site.source.context":                "web",
			"databases.db.kind":                       "postgres",
			"databases.db.version":                    "16", // postgis/postgis:16-3.4
			"databases.db.extensions.0":               "postgis",
		}, warn: []string{"build: . cannot be converted", "env_file .env not read", "Docker socket", "postgres 16 with the postgis extension",
			"bind mount .:/code dropped", "bind mounts ./media became empty", "POSTGRES_PASSWORD_FILE"}},

		{file: "memory.yml", want: map[string]any{
			"apps.api.services.0.memory_mb":       256.0,
			"apps.api.services.0.memory_max_mb":   1024.0,
			"apps.api.services.0.cpu":             1000.0,
			"apps.batch.services.0.memory_mb":     128.0,
			"apps.batch.services.0.memory_max_mb": 512.0,
			"apps.plain.services.0.memory_mb":     512.0,
			"apps.plain.services.0.memory_max_mb": nil,
			"databases.db.memory_mb":              1024.0, // a database reserves its limit
		}, warn: []string{"api: memory reservation 256 MB with a limit of 1024 MB: memory_max_mb needs memory oversubscription"}},

		{file: "mongo.yml", want: map[string]any{
			"databases.mongo.kind":      "mongodb",
			"databases.mongo.version":   "8.0",
			"apps.chat.databases.0.db":  "mongo",
			"apps.chat.databases.0.env": "MONGO_URL",
			"apps.chat.env":             nil,
			"apps.chat.services.0.port": 8080.0,
		}, warn: []string{`database "mongo"`, "mongo-data is not migrated"}},

		{file: "services.yml", want: map[string]any{
			"databases.s3-bucket.kind":                "s3",
			"databases.s3-bucket.version":             nil, // MinIO's tag does not apply
			"databases.meilisearch.kind":              "meilisearch",
			"databases.meilisearch.version":           "v1.60",
			"databases.nats.kind":                     "nats",
			"databases.clickhouse.kind":               "clickhouse",
			"apps.app.env":                            nil, // every value came from a link
			"apps.app.databases.0.db":                 "clickhouse",
			"apps.app.databases.0.env":                nil, // CLICKHOUSE_URL is the default
			"apps.app.databases.0.env_parts.password": "CLICKHOUSE_PASSWORD",
			"apps.app.databases.1.env":                "MEILI_HOST",
			"apps.app.databases.1.env_parts":          nil, // MEILI_MASTER_KEY comes with the link
			"apps.app.databases.2.db":                 "nats",
			"apps.app.databases.3.db":                 "s3-bucket",
			"apps.app.databases.3.env":                nil, // S3_ENDPOINT is the default
			"apps.app.databases.3.env_parts.user":     "AWS_ACCESS_KEY_ID",
			"apps.app.databases.3.env_parts.password": "AWS_SECRET_ACCESS_KEY",
		}, warn: []string{"Garage instead of MinIO", "named s3-bucket", `S3_BUCKET="uploads" became "s3-bucket"`, "rclone sync"}},

		{file: "rabbitmq.yml", want: map[string]any{
			"databases.rabbit.kind":       "rabbitmq",
			"databases.rabbit.version":    nil, // not a -management tag
			"apps.worker.env":             nil,
			"apps.worker.databases.0.db":  "rabbit",
			"apps.worker.databases.0.env": "AMQP_URL",
		}, warn: []string{`version "3.13-alpine" does not apply`}},

		{file: "qdrant.yml", want: map[string]any{
			"databases.qdrant.kind":          "qdrant",
			"databases.qdrant.version":       "v1.13.2",
			"apps.api.env":                   nil, // the URL and the key come with the link
			"apps.api.databases.0.db":        "qdrant",
			"apps.api.databases.0.env":       nil, // QDRANT_URL is the default
			"apps.api.databases.0.env_parts": nil,
		}, warn: []string{"snapshots/upload"}},

		{file: "redpanda.yml", want: map[string]any{
			"databases.redpanda.kind":        "redpanda",
			"databases.redpanda.version":     "v26.2.8",
			"apps.api.env":                   nil, // brokers and credentials come with the link
			"apps.api.databases.0.db":        "redpanda",
			"apps.api.databases.0.env":       nil, // KAFKA_BROKERS is the default
			"apps.api.databases.0.env_parts": nil,
		}, warn: []string{"topics start empty", "command dropped"}},

		{file: "depends.yml", want: map[string]any{
			"apps.web.services.0.name":                      "web",
			"apps.web.services.0.depends_on.0.database":     "db",
			"apps.web.services.0.depends_on.0.condition":    nil, // service_healthy: the default
			"apps.web.services.0.depends_on.1":              nil, // migrate: a one-shot task
			"apps.web.services.1.name":                      "worker",
			"apps.web.services.1.depends_on.0.database":     "db",
			"apps.web.services.1.depends_on.0.condition":    "started", // the list form
			"apps.web.services.1.depends_on.1.service":      "web",
			"apps.web.services.1.depends_on.1.condition":    "started",
			"apps.web.services.1.depends_on.2.app":          "mailer", // another app's service (#649)
			"apps.web.services.1.depends_on.2.service":      "web",
			"apps.web.services.1.depends_on.2.condition":    "started",
			"apps.mailer.services.0.depends_on.0.database":  "cache",
			"apps.mailer.services.0.depends_on.0.condition": "started",
		}, warn: []string{"waits for migrate to finish, which is not a converted service"}},

		{file: "oneshot.yml", want: map[string]any{
			"apps.web.services.0.name": "web",
			// migrate: the app's image, inherits the env and links, adds its own key.
			"apps.web.services.0.sidecars.0.name":                "fetch-assets",
			"apps.web.services.0.sidecars.0.image":               "curlimages/curl:8.11.1",
			"apps.web.services.0.sidecars.0.lifecycle":           "init",
			"apps.web.services.0.sidecars.0.env.API_TOKEN":       "abc",
			"apps.web.services.0.sidecars.0.inherit_env":         nil, // its own image: not inherited
			"apps.web.services.0.sidecars.0.cpu":                 100.0,
			"apps.web.services.0.sidecars.1.name":                "migrate",
			"apps.web.services.0.sidecars.1.image":               nil,
			"apps.web.services.0.sidecars.1.command.0":           "bin/migrate",
			"apps.web.services.0.sidecars.1.env.MIGRATE_VERBOSE": "1",
			"apps.web.services.0.sidecars.1.env.MODE":            nil,
			"apps.web.services.0.sidecars.1.inherit_env":         nil, // the app's image: inherited
			// prepare waits through migrate; MODE differs: only its own env.
			"apps.web.services.0.sidecars.2.name":         "prepare",
			"apps.web.services.0.sidecars.2.image":        nil,
			"apps.web.services.0.sidecars.2.entrypoint.0": "/bin/sh",
			"apps.web.services.0.sidecars.2.inherit_env":  false,
			"apps.web.services.0.sidecars.2.env.MODE":     "setup",
			"apps.web.services.0.depends_on.0.database":   "db",
			"apps.web.services.0.depends_on.1":            nil,
			// cleanup shares the app but is no migration: count 0.
			"apps.web.services.1.name":  "cleanup",
			"apps.web.services.1.count": 0.0,
			"apps.web.release":          nil,
			"apps.migrate":              nil,
			"apps.prepare":              nil,
			"apps.fetch-assets":         nil,
		}, warn: []string{"migrate: runs as init task migrate of web (in the app's image)", "fetch-assets: runs as init task fetch-assets of web (in its image)",
			"init task env API_TOKEN is stored in the app's spec", "env MODE differs from web's", "web: init tasks fetch-assets, migrate, prepare run at the same time",
			"migrate: waits for db: init tasks start with", "cleanup: restart: no (a one-off task?)", "does not look like a migration"}},

		{file: "health.yml", want: map[string]any{
			"apps.web.services.0.health_path":         "/up",
			"apps.web.services.0.health.type":         nil, // http
			"apps.web.services.0.health.interval":     "30s",
			"apps.web.services.0.health.timeout":      "5s",
			"apps.web.services.0.health.failures":     4.0,
			"apps.web.services.0.health.grace":        "1m",
			"apps.worker.services.0.health.type":      "command",
			"apps.worker.services.0.health.command.0": "/bin/sh",
			"apps.worker.services.0.health.command.2": "test -f /tmp/ok",
			"apps.worker.services.0.health.failures":  3.0, // Docker's default retries
			"apps.worker.services.0.health.grace":     "20s",
			"apps.api.services.0.health.command.0":    "grpc_health_probe",
			"apps.api.services.0.health.interval":     "2s",
			"apps.api.services.0.health.timeout":      "1s",
			"apps.quiet.services.0.health":            nil,
			"apps.web.services.0.shutdown.timeout":    "1m30s",
			"apps.web.services.0.shutdown.signal":     "SIGQUIT",
			"apps.worker.services.0.shutdown.timeout": "30m",
			"apps.worker.services.0.shutdown.signal":  nil,
			"apps.quiet.services.0.shutdown":          nil,
		}, warn: []string{"web: healthcheck: an instance is restarted after 4", "api: healthcheck interval 1s: flotila allows 2s-5m, 2s is used",
			"timeout 3s: flotila's must be shorter than the interval, 1s is used", "worker: stop_grace_period 2h: flotila allows 1s-30m, 30m is used",
			"worker: stop_signal SIGKILL dropped"}},

		{file: "container.yml", want: map[string]any{
			"apps.browser.services.0.container.user":              "1000:1000",
			"apps.browser.services.0.container.working_dir":       "/srv/app",
			"apps.browser.services.0.container.init":              true,
			"apps.browser.services.0.container.hostname":          "chrome",
			"apps.browser.services.0.container.shm_size_mb":       2048.0,
			"apps.browser.services.0.container.tmpfs.0.path":      "/run",
			"apps.browser.services.0.container.tmpfs.0.size_mb":   64.0,
			"apps.browser.services.0.container.tmpfs.1.path":      "/tmp/cache",
			"apps.browser.services.0.container.tmpfs.1.size_mb":   128.0,
			"apps.browser.services.0.container.tmpfs.2.path":      "/var/cache/app",
			"apps.browser.services.0.container.tmpfs.2.size_mb":   64.0,
			"apps.browser.services.0.container.ulimits.nproc":     "65535:65535",
			"apps.browser.services.0.container.ulimits.nofile":    "20000:40000",
			"apps.browser.services.0.container.ulimits.rtprio":    nil,
			"apps.browser.services.0.container.extra_hosts.0":     "db.internal:10.0.0.5",
			"apps.browser.services.0.container.extra_hosts.1":     nil,
			"apps.browser.services.0.volumes":                     nil,
			"apps.rooted.services.0.container.user":               nil,
			"apps.rooted.services.0.container.shm_size_mb":        4096.0,
			"apps.rooted.services.0.container.extra_hosts.0":      "api.internal:10.0.0.9",
			"apps.browser.services.0.container.read_only":         true,
			"apps.browser.services.0.container.cap_drop.0":        "ALL",
			"apps.browser.services.0.container.no_new_privileges": true,
			"apps.rooted.services.0.container.cap_drop.0":         "NET_RAW",
			"apps.rooted.services.0.container.cap_drop.1":         nil,
			"apps.rooted.services.0.container.no_new_privileges":  false,
			"apps.rooted.services.0.container.read_only":          nil,
		}, warn: []string{"browser: ulimits rtprio dropped", "browser: extra_hosts gw=host-gateway dropped", "browser: extra_hosts local:127.0.0.1 dropped",
			"rooted: user root dropped: user: not root", "rooted: shm_size 8g: flotila allows at most 4096 MB",
			"rooted: cap_drop SYS_ADMIN dropped", "rooted: security_opt seccomp:unconfined dropped"}},

		{file: "listenv.yml", want: map[string]any{
			"apps.kuma.env.TZ": "Europe/Bratislava",
			"apps.kuma.env.UPTIME_KUMA_DISABLE_FRAME_SAMEORIGIN": "true",
			"apps.kuma.env.PUBLIC_URL":                           "https://${DOMAIN}",
			"apps.kuma.env.EMPTY":                                "",
			"apps.kuma.env.PASSTHROUGH":                          "${PASSTHROUGH}",
			"apps.kuma.env.LITERAL":                              "$${NOT_A_VAR} costs $5",
			"apps.kuma.env.VIRTUAL_HOST":                         nil,
			"apps.kuma.services.0.domains.0":                     "status.example.com",
			"apps.kuma.services.0.port":                          3001.0,
			"apps.kuma.services.0.volumes.0.name":                "kuma-data",
			"apps.tool.services.0.name":                          "tool",
			"apps.tool.services.0.command.0":                     "sh",
			"apps.tool.services.0.command.2":                     "while true; do date; sleep 60; done",
			"apps.tool.databases.0.env_parts.hostport":           "MYSQL",
			"apps.tool.databases.0.env_parts.password":           "DB_PASS",
			"apps.tool.databases.0.env_parts.database":           "DB_NAME",
			"databases.maria.kind":                               "mariadb",
			"databases.maria.version":                            "11",
		}, warn: []string{"DB_PASS was the root password", "${DOMAIN}, ${PASSTHROUGH}"}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + tt.file)
			if err != nil {
				t.Fatal(err)
			}
			project := tt.project
			if project == "" && tt.file != "node.yml" {
				project = "test"
			}
			f, warnings, err := Convert(raw, project, "production")
			if err != nil {
				t.Fatal(err)
			}
			// Through YAML and back, as plan reads it.
			y, err := YAML(f)
			if err != nil {
				t.Fatal(err)
			}
			js, err := yamlx.ToJSON(y)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			json.Unmarshal(js, &doc)
			env := get(t, doc, "environments", "production")
			for p, want := range tt.want {
				var path []any
				for _, s := range strings.Split(p, ".") {
					if n, err := json.Number(s).Int64(); err == nil {
						path = append(path, int(n))
					} else {
						path = append(path, s)
					}
				}
				var got any
				func() {
					defer func() { recover() }()
					got = getSoft(env, path)
				}()
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", p, got, want)
				}
			}
			for _, w := range tt.warn {
				if !strings.Contains(strings.Join(warnings, "\n"), w) {
					t.Errorf("no warning with %q in:\n%s", w, strings.Join(warnings, "\n"))
				}
			}
			if t.Failed() {
				t.Logf("output:\n%s", y)
			}
		})
	}
}

// getSoft is get without failing: nil for a missing path.
func getSoft(v any, path []any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

func TestProjectName(t *testing.T) {
	raw, _ := os.ReadFile("testdata/node.yml")
	f, _, err := Convert(raw, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if f.Project != "shop-app" {
		t.Fatalf("project %q, want shop-app (from name: Shop_App)", f.Project)
	}
	if _, ok := f.Environments["production"]; !ok {
		t.Fatal("default environment is not production")
	}
	if _, _, err := Convert([]byte("services: {a: {image: x}}"), "", "production"); err == nil {
		t.Fatal("no project and no name: no error")
	}
	if _, _, err := Convert([]byte("just: text"), "p", "production"); err == nil {
		t.Fatal("no services: no error")
	}
}

func TestInterp(t *testing.T) {
	c := &conv{vars: map[string]bool{}}
	for in, want := range map[string]string{
		"plain":                  "plain",
		"${A}":                   "${A}",
		"$A/x":                   "${A}/x",
		"${A:-def}":              "def",
		"${A-def}":               "def",
		"${A:-${B:-nested}}":     "nested",
		"${A:?must be set}":      "${A}",
		"$$5 and $${LIT}":        "$5 and $${LIT}",
		"${A:+alt}":              "",
		"cost: 5$":               "cost: 5$",
		"postgres://u:${P}@db/x": "postgres://u:${P}@db/x",
	} {
		if got := c.interp(in); got != want {
			t.Errorf("interp(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]string{"web": "web", "My_App.v2": "my-app-v2", "2fa": "s-2fa", "--x--": "x",
		"a-very-long-service-name-that-goes-on": "a-very-long-service-name-that"} {
		if got := Name(in); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string][2]string{
		"postgres":                            {"postgres", ""},
		"docker.io/library/postgres:16":       {"postgres", "16"},
		"registry:5000/team/app:1.2@sha256:x": {"team/app", "1.2"},
		"ghcr.io/acme/shop":                   {"acme/shop", ""},
	} {
		if r, tag := imageRef(in); r != want[0] || tag != want[1] {
			t.Errorf("imageRef(%q) = %q %q, want %v", in, r, tag, want)
		}
	}
	for in, want := range map[string]int{"8080:80": 80, "127.0.0.1:8080:80/tcp": 80, "3000": 3000} {
		if got, _ := containerPort(in); got != want {
			t.Errorf("containerPort(%q) = %d, want %d", in, got, want)
		}
	}
	if p, why := containerPort("53:53/udp"); p != 0 || why != "udp" {
		t.Errorf("udp port: %d %q", p, why)
	}
	for in, want := range map[string]int64{"512M": 512 << 20, "1g": 1 << 30, "1.5GB": 3 << 29, "268435456": 256 << 20, "64mib": 64 << 20} {
		if got, ok := parseBytes(in); !ok || got != want {
			t.Errorf("parseBytes(%q) = %d, want %d", in, got, want)
		}
	}
	if w, sh := splitWords(`bundle exec "rails s" -b 0.0.0.0`); sh || !reflect.DeepEqual(w, []string{"bundle", "exec", "rails s", "-b", "0.0.0.0"}) {
		t.Errorf("splitWords: %q %v", w, sh)
	}
	if _, sh := splitWords("a && b"); !sh {
		t.Error("&& is shell")
	}
}

func TestAppRefsInternal(t *testing.T) {
	src := `services:
  front:
    image: nginx:1.27
    ports: ["80:80"]
    environment:
      BACKEND_HOST: backend
      BACKEND_ADDR: "backend:9000"
      BACKEND_URL: http://backend:9000/api
      WS: ws://backend/socket
      OTHER_PORT: http://backend:9100
      JOBS: http://jobs:8000
      WORKER: http://worker/run
  backend:
    image: ghcr.io/acme/backend:1.0
    ports: ["9000"]
  jobs:
    image: ghcr.io/acme/jobs:1.0
    depends_on: [worker]
  worker:
    image: ghcr.io/acme/worker:1.0
`
	pf, warns, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	env := pf.Environments["production"].Apps["front"]["env"].(map[string]any)
	for k, want := range map[string]string{
		"BACKEND_HOST": "${{backend.web.HOST}}",
		"BACKEND_ADDR": "${{backend.web.HOSTPORT}}",
		"BACKEND_URL":  "http://${{backend.web.HOSTPORT}}/api",
		"WS":           "ws://${{backend.web.HOSTPORT}}/socket",
		"OTHER_PORT":   "http://${{backend.web.HOSTPORT}}",
		"JOBS":         "http://${{jobs.web.HOSTPORT}}",
		"WORKER":       "http://worker/run",
	} {
		if env[k] != want {
			t.Errorf("%s = %v, want %s", k, env[k], want)
		}
	}
	all := strings.Join(warns, "\n")
	for _, w := range []string{"port 9100 of backend is not its service port 9000",
		"jobs: port 8000 taken from front's JOBS (the service has no ports): reachable inside the cluster only, with a TCP check",
		"service worker, which has no port in flotila", "depends on worker, which has no port"} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in\n%s", w, all)
		}
	}
	if ty := get(t, pf.Environments["production"].Apps["jobs"], "services", 0, "health", "type"); ty != "tcp" {
		t.Errorf("inferred port's check %v, want tcp", ty)
	}
	if strings.Contains(all, "jobs: no domain") {
		t.Errorf("an internal service gets no domain warning:\n%s", all)
	}
}

func TestExtraPorts(t *testing.T) {
	src := `services:
  mail:
    image: axllent/mailpit:v1.21
    ports: ["8025:8025", "1025:1025", "9229:9229"]
  app:
    image: ghcr.io/acme/app:1.0
    environment:
      SMTP: "mail:1025"
`
	pf, warns, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(pf.Environments["production"].Apps["mail"]["services"])
	if !strings.Contains(string(b), `"extra_ports":[{"name":"port-1025","port":1025}]`) {
		t.Errorf("services %s", b)
	}
	if env := pf.Environments["production"].Apps["app"]["env"].(map[string]any); env["SMTP"] != "${{mail.web--port-1025.HOSTPORT}}" {
		t.Errorf("SMTP = %v", env["SMTP"])
	}
	all := strings.Join(warns, "\n")
	for _, w := range []string{"1025 added as extra_ports", "9229 dropped"} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in\n%s", w, all)
		}
	}
}

func TestEntrypoint(t *testing.T) {
	src := `services:
  a:
    image: busybox:1.37
    entrypoint: ["sh", "-c"]
    command: ["echo hi && sleep 1d"]
  b:
    image: busybox:1.37
    entrypoint: ""
    command: httpd -f -p 8080
  c:
    image: busybox:1.37
    entrypoint: []
`
	pf, warns, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	svc := func(name string) string {
		b, _ := json.Marshal(pf.Environments["production"].Apps[name]["services"])
		return string(b)
	}
	if s := svc("a"); !strings.Contains(s, `"command":["echo hi \u0026\u0026 sleep 1d"]`) || !strings.Contains(s, `"entrypoint":["sh","-c"]`) {
		t.Errorf("a: %s", s)
	}
	if s := svc("a"); !strings.Contains(s, `"command":["-f","-p","8080"]`) || !strings.Contains(s, `"entrypoint":["httpd"]`) {
		t.Errorf("b: %s", s)
	}
	if s := svc("a"); !strings.Contains(s, `{"name":"c"}`) {
		t.Errorf("c: %s", s)
	}
	if all := strings.Join(warns, "\n"); !strings.Contains(all, "empty entrypoint dropped") {
		t.Errorf("warnings:\n%s", all)
	}
}

func TestVolumeSeed(t *testing.T) {
	src := `services:
  app:
    image: ghcr.io/acme/app:1.0
    volumes:
      - plugins:/app/plugins
      - cache:/app/cache:nocopy
      - ./conf:/app/conf
      - type: volume
        source: themes
        target: /app/themes
        volume: {nocopy: true}
volumes: {plugins: {}, cache: {}, themes: {}}
`
	pf, _, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(pf.Environments["production"].Apps["app"]["services"])
	got := string(b)
	for _, want := range []string{`{"name":"plugins","path":"/app/plugins","seed":true}`, `{"name":"cache","path":"/app/cache"}`,
		`{"name":"conf","path":"/app/conf"}`, `{"name":"themes","path":"/app/themes"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestSharedVolumes(t *testing.T) {
	src := `services:
  web:
    image: ghcr.io/acme/cms:1.0
    ports: ["8080:8080"]
    volumes: ["uploads:/app/uploads"]
  worker:
    image: ghcr.io/acme/cms:1.0
    command: ["worker"]
    volumes: ["uploads:/srv/files"]
  other:
    image: ghcr.io/acme/other:1.0
    volumes: ["uploads:/x"]
volumes:
  uploads: {}
`
	pf, warns, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(pf.Environments["production"].Apps["web"]["services"])
	if !strings.Contains(string(b), `"volumes":[{"from":"web","name":"uploads","path":"/srv/files"}]`) {
		t.Errorf("services %s", b)
	}
	all := strings.Join(warns, "\n")
	for _, w := range []string{"worker: volume uploads: shared from service web of app web", "volume uploads is mounted by the apps other, web"} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in\n%s", w, all)
		}
	}
}
