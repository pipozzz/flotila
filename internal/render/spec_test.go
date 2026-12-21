package render

import (
	"encoding/json"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSpecHash(t *testing.T) {
	d := &app.Database{ID: "p--e--db", Name: "db", Kind: "postgres", Version: "17", Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}
	a, b := DBBackupJob(d), DBBackupJob(d)
	if SpecHash(a) != SpecHash(b) || len(SpecHash(a)) != 16 {
		t.Fatalf("not stable: %s %s", SpecHash(a), SpecHash(b))
	}
	h := SpecHash(a)
	Stamp(a)
	if a.Meta[SpecMeta] != h || SpecHash(a) != h {
		t.Fatalf("stamp changed the hash: %v", a.Meta)
	}
	d.Backup.Schedule = "0 4 * * *"
	if SpecHash(DBBackupJob(d)) == h {
		t.Fatal("a changed schedule keeps the hash")
	}
}

// A record read back from the store renders the job the save registered,
// so an unchanged job is not re-registered.
func TestSpecHashRoundTrip(t *testing.T) {
	for _, kind := range []string{"postgres", "mysql", "redis", "mongodb"} {
		d := app.Database{ID: "p--e--" + kind, Name: kind, Kind: kind, Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 3, Drill: &app.DBDrill{Schedule: "0 5 * * 0"}}}
		d.Defaults()
		b, err := json.Marshal(&d)
		if err != nil {
			t.Fatal(err)
		}
		var back app.Database
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		back.ID = d.ID
		back.Normalize()
		if SpecHash(DBBackupJob(&d)) != SpecHash(DBBackupJob(&back)) || SpecHash(DrillJob(&d)) != SpecHash(DrillJob(&back)) {
			t.Errorf("%s: the stored record renders another job", kind)
		}
	}
}
