package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// Valkey renders like redis: only the image, the binaries and the kind's
// name (the task) differ.
func TestValkeyLikeRedis(t *testing.T) {
	render := func(kind string) string {
		d := drillDB(kind, "")
		d.Redis = &app.RedisSettings{MaxMemory: "200mb", MaxMemoryPolicy: "allkeys-lru"}
		dump, err := DumpJob(d, "d1", "", false, "")
		if err != nil {
			t.Fatal(err)
		}
		url, parts := linkExprs(&app.App{ID: "shop--production--web"}, app.DBLink{DB: d.ID, Kind: kind})
		b, err := json.Marshal([]any{DBJob(d), DBBackupJob(d), RestoreJob(d, "r1", "abc", false, false), DrillJob(d), dump, url, parts, DumpFile[kind], DefaultCheck[kind]})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	redis, valkey := render("redis"), render("valkey")
	for _, bin := range []string{"valkey-server", "valkey-cli"} {
		if !strings.Contains(valkey, bin) {
			t.Errorf("valkey: no %s", bin)
		}
	}
	if strings.Contains(valkey, "redis-cli") || strings.Contains(valkey, "redis-server") {
		t.Error("valkey: runs a redis binary")
	}
	if !strings.Contains(valkey, `"valkey/valkey:9.2-alpine"`) || !strings.Contains(valkey, "redis://default:") {
		t.Error("valkey: image or redis:// URL")
	}
	same := strings.NewReplacer("valkey/valkey:9.2-alpine", "redis:7.4-alpine", "valkey", "redis").Replace(valkey)
	if same != redis {
		t.Errorf("valkey differs from redis beyond image and binaries:\n%s\n%s", same, redis)
	}
}
