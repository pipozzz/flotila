package compose

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLinkEdgeCases(t *testing.T) {
	pf, ws, err := Convert([]byte(`services:
  api:
    image: example/api
    environment:
      DATABASE_URL: postgres://authenticator:secret@db:5432/app
      DB_USER: reporting
      POSTGRES_SEEDS: db
      S3_ENDPOINT: http://minio2:9000
      REDIS_USERNAME: someone
    depends_on: [minio1, minio3]
  db:
    image: postgres:17
  minio1:
    image: minio/minio:latest
    command: server http://minio{1...3}/data
  minio2:
    image: minio/minio:latest
    command: server http://minio{1...3}/data
  minio3:
    image: minio/minio:latest
    command: server http://minio{1...3}/data
  other1:
    image: minio/minio:latest
    command: server /data
`), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	env := pf.Environments["production"]
	if _, ok := env.Databases["minio"]; !ok || env.Databases["minio2"] != nil || env.Databases["other1"] == nil {
		t.Errorf("databases %v", env.Databases)
	}
	b, _ := json.Marshal(env.Apps["api"]["databases"])
	links := string(b)
	if strings.Count(links, `"db":"minio"`) != 1 {
		t.Errorf("one link to the MinIO cluster: %s", links)
	}
	if !strings.Contains(links, `"user":"DB_USER"`) || !strings.Contains(links, `"host":"POSTGRES_SEEDS"`) {
		t.Errorf("user and host parts: %s", links)
	}
	if e := env.Apps["api"]["env"].(map[string]any); e["REDIS_USERNAME"] != "someone" {
		t.Errorf("another kind's user is not the postgres user: %v", e)
	}
	b, _ = json.Marshal(env.Apps["api"]["services"])
	if strings.Count(string(b), `"database":"minio"`) != 1 {
		t.Errorf("depends_on once: %s", b)
	}
	all := strings.Join(ws, "\n")
	for _, w := range []string{
		`DATABASE_URL connected as "authenticator"`,
		`DB_USER="reporting" is a role the database's own setup makes`,
		"minio1, minio2, minio3 are one distributed MinIO",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in\n%s", w, all)
		}
	}
}
