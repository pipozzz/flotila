package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestRerenderDue(t *testing.T) {
	now := time.Now()
	if !rerenderDue(&store.RerenderRun{}, now) {
		t.Fatal("never run: due")
	}
	if !rerenderDue(&store.RerenderRun{Version: Version + "-old", Last: now}, now) {
		t.Fatal("another version: due")
	}
	done := &store.RerenderRun{Version: Version, Last: now.Add(-time.Hour)}
	if rerenderDue(done, now) {
		t.Fatal("done for this version: not due")
	}
	skipped := &store.RerenderRun{Version: Version, Last: now.Add(-time.Minute), Skipped: []string{"flotila-backup-x"}}
	if rerenderDue(skipped, now) {
		t.Fatal("skipped a minute ago: not due yet")
	}
	if !rerenderDue(skipped, now.Add(rerenderRetry)) {
		t.Fatal("skipped: due after the retry interval")
	}
	failed := &store.RerenderRun{Version: Version, Last: now.Add(-rerenderRetry), Failed: []string{"x: boom"}}
	if !rerenderDue(failed, now) {
		t.Fatal("failed: due after the retry interval")
	}
}

func TestRerenderDetail(t *testing.T) {
	r := &store.RerenderRun{Version: "v1.2.3", Jobs: 14, Skipped: []string{"a"}, Failed: []string{"b: no"}}
	for i := 0; i < 12; i++ {
		r.Updated = append(r.Updated, "flotila-backup-"+string(rune('a'+i)))
	}
	d := rerenderDetail(r)
	for _, want := range []string{"version v1.2.3: 12 of 14", "flotila-backup-a", "2 more", "1 skipped", "1 failed: b: no"} {
		if !strings.Contains(d, want) {
			t.Errorf("detail %q lacks %q", d, want)
		}
	}
	if strings.Contains(d, "flotila-backup-l") {
		t.Errorf("detail lists more than 10: %q", d)
	}
	if v := rerenderViewOf(&store.RerenderRun{Version: Version}); !v.Done || v.Version != Version {
		t.Fatalf("view %+v", v)
	}
	if v := rerenderViewOf(r); v.Done {
		t.Fatal("another version is not done")
	}
}

func TestDBPlatformJobs(t *testing.T) {
	s := &Server{}
	d := &app.Database{ID: "p--e--db", Name: "db", Kind: "postgres", Version: "17"}
	if js := s.dbPlatformJobs(d); len(js) != 0 {
		t.Fatalf("no backups, jobs %v", js)
	}
	d.Backup = &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, Drill: &app.DBDrill{Schedule: "0 5 * * 0"}}
	var ids []string
	for _, pj := range s.dbPlatformJobs(d) {
		ids = append(ids, pj.id)
		if pj.owner != d.ID || pj.job == nil || pj.sync == nil {
			t.Fatalf("job %+v", pj)
		}
	}
	if strings.Join(ids, ",") != "flotila-backup-p--e--db,flotila-drill-p--e--db" {
		t.Fatalf("ids %v", ids)
	}
}
