package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// The images of Postgres 18+ do not start with a volume at the old data
// directory unless PGDATA names it; older jobs keep their spec.
func TestPostgresDataDir(t *testing.T) {
	for v, want := range map[string]string{"17-alpine": "", "16.4": "", "18-alpine": "/var/lib/postgresql/data", "19": "/var/lib/postgresql/data", "latest": "/var/lib/postgresql/data"} {
		d := &app.Database{ID: "shop--production--main", Name: "main", Kind: "postgres", Version: v}
		if got := dbTask(d, d.ID).Env["PGDATA"]; got != want {
			t.Errorf("%s: PGDATA %q, want %q", v, got, want)
		}
	}
}
