package app

import (
	"strings"
	"testing"
)

func TestDeployStrategy(t *testing.T) {
	w := func(n int) *int { return &n }
	sv := func(d *DeployStrategy) *Service {
		return &Service{Name: "web", Port: 80, Health: "/", Count: 2, CPU: 100, MemoryMB: 64, Deploy: d}
	}
	for _, d := range []*DeployStrategy{nil, {}, {Strategy: "rolling"}, {Strategy: "canary"}, {Strategy: "canary", Weight: w(0), AutoPromote: 300},
		{Strategy: "blue_green", Weight: w(100)}} {
		if errs := sv(d).validate(); len(errs) > 0 {
			t.Errorf("%+v: %v", d, errs)
		}
	}
	for d, want := range map[*DeployStrategy]string{
		{Strategy: "red_black"}:                "strategy",
		{Strategy: "canary", Weight: w(101)}:   "percentage",
		{Strategy: "canary", Weight: w(-1)}:    "percentage",
		{Strategy: "canary", AutoPromote: 10}:  "30 to 86400",
		{Strategy: "rolling", Weight: w(5)}:    "for canary",
		{Strategy: "rolling", AutoPromote: 60}: "for canary",
	} {
		errs := sv(d).validate()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%+v: %v, want %q", d, errs, want)
		}
	}
	vol := sv(&DeployStrategy{Strategy: "canary"})
	vol.Count, vol.Volumes = 1, []Volume{{Name: "data", Path: "/data"}}
	if errs := vol.validate(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "volumes") {
		t.Errorf("volumes: %v", errs)
	}
	if n := sv(&DeployStrategy{Strategy: "canary"}).CanaryWeight(); n != 10 {
		t.Errorf("canary default weight %d", n)
	}
	if n := sv(&DeployStrategy{Strategy: "blue_green"}).CanaryWeight(); n != 0 {
		t.Errorf("blue-green default weight %d", n)
	}
	if sv(nil).Staged() || sv(&DeployStrategy{Strategy: "rolling"}).Staged() || !sv(&DeployStrategy{Strategy: "blue_green"}).Staged() {
		t.Error("Staged")
	}
}

func TestServiceKindModel(t *testing.T) {
	if len(KindNames) != len(Kinds) {
		t.Fatalf("KindNames %v vs Kinds", KindNames)
	}
	for _, k := range KindNames {
		if _, ok := Kinds[k]; !ok {
			t.Fatalf("no kind %s", k)
		}
	}
	d := &Database{ID: "p--e--ab", Project: "p", Environment: "e", Name: "ab", Kind: "s3", Backup: &DBBackup{Schedule: "@daily"}}
	d.Defaults()
	err := d.Validate()
	if err == nil || strings.Contains(err.Error(), "backup") || !strings.Contains(err.Error(), "at least 3 characters") {
		t.Fatalf("s3 validate: %v", err)
	}
	d = &Database{ID: "p--e--search", Project: "p", Environment: "e", Name: "search", Kind: "meilisearch", Backup: &DBBackup{Schedule: "@daily"}}
	d.Defaults()
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "backup: not available for meilisearch") {
		t.Fatalf("meilisearch validate: %v", err)
	}
	d = &Database{ID: "p--e--queue", Project: "p", Environment: "e", Name: "queue", Kind: "rabbitmq", Backup: &DBBackup{Schedule: "@daily"}}
	d.Defaults()
	if err := d.Validate(); err != nil || d.Version != "4.4-management-alpine" || d.MemoryMB != 512 {
		t.Fatalf("rabbitmq validate: %v %+v", err, d)
	}
	d.Version = "4.4-alpine"
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "-management tag") {
		t.Fatalf("rabbitmq without the management plugin: %v", err)
	}
	d = &Database{ID: "p--e--vectors", Project: "p", Environment: "e", Name: "vectors", Kind: "qdrant", Backup: &DBBackup{Schedule: "@daily"}}
	d.Defaults()
	if err := d.Validate(); err != nil || d.Version != "v1.21.0" || d.MemoryMB != 1024 || d.Image() != "qdrant/qdrant:v1.21.0" {
		t.Fatalf("qdrant validate: %v %+v", err, d)
	}
	if id, secret := S3Key(strings.Repeat("a", 24) + strings.Repeat("b", 64)); id != "GK"+strings.Repeat("a", 24) || secret != strings.Repeat("b", 64) {
		t.Fatalf("S3Key %s %s", id, secret)
	}
	for _, c := range []struct {
		l    DBLink
		want string
	}{
		{DBLink{Kind: "libsql", Env: "LIBSQL_URL"}, "LIBSQL_AUTH_TOKEN"},
		{DBLink{Kind: "meilisearch", Env: "MEILI_URL"}, "MEILI_MASTER_KEY"},
		{DBLink{Kind: "s3", Env: "S3_ENDPOINT"}, "S3_ACCESS_KEY_ID S3_SECRET_ACCESS_KEY S3_BUCKET S3_REGION"},
		{DBLink{Kind: "s3", Env: "AWS_ENDPOINT_URL"}, "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_BUCKET AWS_REGION"},
		{DBLink{Kind: "postgres", Env: "DATABASE_URL"}, ""},
		{DBLink{Kind: "s3"}, ""},
		{DBLink{Kind: "rabbitmq", Env: "RABBITMQ_URL"}, "RABBITMQ_MANAGEMENT_URL"},
		{DBLink{Kind: "rabbitmq", Env: "AMQP_URL"}, "AMQP_MANAGEMENT_URL"},
		{DBLink{Kind: "qdrant", Env: "QDRANT_URL"}, "QDRANT_API_KEY"},
		{DBLink{Kind: "qdrant", Env: "VECTORS_URL"}, "VECTORS_API_KEY"},
		{DBLink{Kind: "clickhouse", Env: "CLICKHOUSE_URL"}, "CLICKHOUSE_NATIVE_URL"},
	} {
		var got []string
		for _, e := range c.l.Companions() {
			got = append(got, e[0])
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%v: %v", c.l, got)
		}
	}
}

func TestDBReplicasValidate(t *testing.T) {
	base := func() Database {
		d := Database{ID: "p--e--main", Project: "p", Environment: "e", Name: "main", Kind: "postgres", Replicas: 1}
		d.Defaults()
		return d
	}
	if d := base(); d.Validate() != nil || !d.HA() || d.Members() != 2 || d.MemberVolume(1) != "p--e--main-data-1" {
		t.Fatalf("valid: %v", d.Validate())
	}
	for name, f := range map[string]func(*Database){
		"too many":     func(d *Database) { d.Replicas = MaxReplicas + 1 },
		"not a kind":   func(d *Database) { d.Kind, d.Version = "mongodb", "8.2" },
		"old postgres": func(d *Database) { d.Version = "12-alpine" },
		"no primary":   func(d *Database) { d.Primary = 2 },
	} {
		d := base()
		f(&d)
		if d.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if u := DBUsage(&Database{Kind: "postgres", Replicas: 2, CPU: 500, MemoryMB: 256}); u.CPU != 1500 || u.MemoryMB != 768 || u.Volumes != 3 {
		t.Fatalf("usage: %+v", u)
	}
}

func TestDBPoolerValidate(t *testing.T) {
	base := func() Database {
		d := Database{ID: "p--e--main", Project: "p", Environment: "e", Name: "main", Kind: "postgres", Pooler: &DBPooler{}}
		d.Defaults()
		return d
	}
	if d := base(); d.Validate() != nil || d.Pooler.Mode != "transaction" || d.Pooler.PoolSize != 20 || d.Pooler.MaxClients != 1000 {
		t.Fatalf("valid: %v %+v", d.Validate(), d.Pooler)
	}
	for name, f := range map[string]func(*Database){
		"mode":         func(d *Database) { d.Pooler.Mode = "statement" },
		"pool size":    func(d *Database) { d.Pooler.PoolSize = MaxPoolSize + 1 },
		"max clients":  func(d *Database) { d.Pooler.MaxClients = 5 },
		"not postgres": func(d *Database) { d.Kind, d.Version = "mysql", "8.4" },
	} {
		d := base()
		f(&d)
		if d.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if u := DBUsage(&Database{Kind: "postgres", CPU: 500, MemoryMB: 256, Pooler: &DBPooler{}}); u.CPU != 600 || u.MemoryMB != 320 || u.Volumes != 1 {
		t.Fatalf("usage: %+v", u)
	}
}

func TestDBFailoverValidate(t *testing.T) {
	d := Database{ID: "p--e--main", Project: "p", Environment: "e", Name: "main", Kind: "postgres", Replicas: 1, Failover: &DBFailover{}}
	d.Defaults()
	if err := d.Validate(); err != nil || d.Failover.AfterSeconds != 60 {
		t.Fatalf("valid: %v %+v", err, d.Failover)
	}
	d.Failover.AfterSeconds = MinFailoverSeconds - 1
	if d.Validate() == nil {
		t.Error("too short accepted")
	}
	d.Failover.AfterSeconds, d.Replicas = 60, 0
	if d.Validate() == nil {
		t.Error("failover without replicas accepted")
	}
}

func TestDBReplicaVersions(t *testing.T) {
	for _, c := range []struct {
		kind, version string
		ok            bool
	}{
		{"postgres", "17-alpine", true}, {"postgres", "12", false},
		{"mysql", "8.4", true}, {"mysql", "8.0", true}, {"mysql", "8.0.26", true}, {"mysql", "9.1", true},
		{"mysql", "8.0.25", false}, {"mysql", "5.7", false}, {"mysql", "lts", false},
		{"mariadb", "11.4", true}, {"mariadb", "10.5", true}, {"mariadb", "10", true},
		{"mariadb", "10.4", false}, {"mongodb", "8.2", false}, {"redis", "7.4-alpine", false},
	} {
		d := Database{ID: "p--e--main", Project: "p", Environment: "e", Name: "main", Kind: c.kind, Version: c.version, Replicas: 1}
		d.Defaults()
		if err := d.Validate(); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.kind, c.version, err)
		}
	}
	for kind, ok := range map[string]bool{"mysql": true, "mariadb": true, "mongodb": false} {
		d := Database{ID: "p--e--main", Project: "p", Environment: "e", Name: "main", Kind: kind, Replicas: 1, Failover: &DBFailover{}}
		if !ok {
			d.Replicas = 0
		}
		d.Defaults()
		if err := d.Validate(); (err == nil) != ok {
			t.Errorf("failover for %s: %v", kind, err)
		}
	}
}
