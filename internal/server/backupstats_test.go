package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseBackupStats(t *testing.T) {
	log := "using parent snapshot\n" + render.BackupStatsMark + `{"message_type":"summary","files_new":3,"data_added":2048,"total_files_processed":12,"total_bytes_processed":104857600,"total_duration":3.2,"snapshot_id":"abc"}` +
		"\nApplying Policy: keep 7 daily snapshots\n"
	got, ok := parseBackupStats(log)
	if !ok || got != (backupSummary{Size: 104857600, Added: 2048, Files: 12}) {
		t.Fatalf("%+v %v", got, ok)
	}
	for _, bad := range []string{"", "no mark here", render.BackupStatsMark, render.BackupStatsMark + "{not json", render.BackupStatsMark + `{"message_type":"status"}`} {
		if _, ok := parseBackupStats(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestBackupStatsPut(t *testing.T) {
	var b store.BackupStats
	t0 := time.Now()
	for i := range store.MaxBackupStats + 5 {
		b.Put(app.BackupRun{Job: string(rune('a'+i%26)) + time.Duration(i).String(), At: t0.Add(time.Duration(i) * time.Hour), Status: "succeeded"})
	}
	if len(b.Runs) != store.MaxBackupStats || !b.Runs[0].At.Equal(t0.Add(5*time.Hour)) {
		t.Fatalf("%d runs, oldest %v", len(b.Runs), b.Runs[0].At)
	}
	last := b.Runs[len(b.Runs)-1]
	last.Size = 9
	b.Put(last)
	if len(b.Runs) != store.MaxBackupStats || b.Find(last.Job).Size != 9 {
		t.Fatal("replace")
	}
}
