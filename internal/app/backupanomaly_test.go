package app

import (
	"strings"
	"testing"
	"time"
)

func TestEffectiveAnomaly(t *testing.T) {
	got := EffectiveAnomaly(nil, nil)
	if got != (BackupAnomaly{ShrinkPercent: 50, SlowFactor: 3, Failures: 3}) {
		t.Fatalf("defaults %+v", got)
	}
	got = EffectiveAnomaly(&BackupAnomaly{ShrinkPercent: 30, Failures: 5}, &BackupAnomaly{Failures: 1})
	if got != (BackupAnomaly{ShrinkPercent: 30, SlowFactor: 3, Failures: 1}) {
		t.Fatalf("merged %+v", got)
	}
	if !EffectiveAnomaly(&BackupAnomaly{Off: true}, &BackupAnomaly{}).Off || !EffectiveAnomaly(nil, &BackupAnomaly{Off: true}).Off {
		t.Fatal("off")
	}
}

func TestBackupAnomalyValidate(t *testing.T) {
	for _, b := range []BackupAnomaly{{ShrinkPercent: 100}, {ShrinkPercent: -1}, {SlowFactor: 1}, {SlowFactor: 101}, {Failures: 101}, {Failures: -2}} {
		if b.Validate("x") == nil {
			t.Errorf("%+v passed", b)
		}
	}
	for _, b := range []BackupAnomaly{{}, {ShrinkPercent: 99, SlowFactor: 2, Failures: 1}} {
		if err := b.Validate("x"); err != nil {
			t.Errorf("%+v: %v", b, err)
		}
	}
	var nilB *BackupAnomaly
	if nilB.Validate("x") != nil {
		t.Fatal("nil")
	}
	d := Database{Backup: &DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, Anomaly: &BackupAnomaly{ShrinkPercent: 120}}}
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "backup.anomaly.shrink_percent") {
		t.Fatalf("db: %v", err)
	}
	p := Project{Backups: &BackupPolicy{Anomaly: &BackupAnomaly{Failures: 500}}}
	if err := p.Backups.Validate(); err == nil || !strings.Contains(err.Error(), "backups.anomaly.failures") {
		t.Fatalf("project: %v", err)
	}
}

func TestJudgeBackups(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	ok := func(day int, size int64, secs float64) BackupRun {
		return BackupRun{Job: "j" + time.Duration(day).String(), At: t0.AddDate(0, 0, day), Status: "succeeded", Size: size, Seconds: secs, Stats: true}
	}
	fail := func(day int) BackupRun {
		return BackupRun{Job: "f" + time.Duration(day).String(), At: t0.AddDate(0, 0, day), Status: "failed"}
	}
	th := EffectiveAnomaly(nil, nil)
	kinds := func(f []BackupFinding) string {
		var k []string
		for _, x := range f {
			k = append(k, x.Kind)
		}
		return strings.Join(k, ",")
	}
	normal := []BackupRun{ok(0, 1000, 100), ok(1, 1100, 110), ok(2, 1050, 90), ok(3, 1000, 100)}
	cases := []struct {
		name  string
		runs  []BackupRun
		reset time.Time
		want  string
	}{
		{"none", nil, time.Time{}, ""},
		{"normal", normal, time.Time{}, ""},
		{"shrink", append(normal[:4:4], ok(4, 400, 100)), time.Time{}, "shrink"},
		{"not quite", append(normal[:4:4], ok(4, 600, 100)), time.Time{}, ""},
		{"slow", append(normal[:4:4], ok(4, 1000, 400)), time.Time{}, "slow"},
		{"fast tiny backup is not slow", []BackupRun{ok(0, 10, 2), ok(1, 10, 2), ok(2, 10, 2), ok(3, 10, 30)}, time.Time{}, ""},
		{"first runs", []BackupRun{ok(0, 1000, 100), ok(1, 1000, 100), ok(2, 10, 100)}, time.Time{}, ""},
		{"after a restore", append(normal[:4:4], ok(4, 100, 100)), t0.AddDate(0, 0, 2).Add(time.Hour), ""},
		{"failing", append(normal[:4:4], fail(4), fail(5), fail(6)), time.Time{}, "failing"},
		{"two failures", append(normal[:4:4], fail(4), fail(5)), time.Time{}, ""},
		{"failures then shrink", append(normal[:4:4], fail(4), ok(5, 100, 100)), time.Time{}, "shrink"},
		{"no stats is no baseline", []BackupRun{{Job: "a", At: t0, Status: "succeeded"}, {Job: "b", At: t0.Add(time.Hour), Status: "succeeded"}, {Job: "c", At: t0.Add(2 * time.Hour), Status: "succeeded"}, ok(1, 1, 1)}, time.Time{}, ""},
	}
	for _, c := range cases {
		if got := kinds(JudgeBackups(c.runs, th, c.reset)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	f := JudgeBackups(append(normal[:4:4], ok(4, 400, 100)), th, time.Time{})
	if !strings.Contains(f[0].Message, "61% smaller") || !strings.Contains(f[0].Message, "1.0 KiB") {
		t.Errorf("message %q", f[0].Message)
	}
	if got := JudgeBackups(append(normal[:4:4], fail(4), fail(5), fail(6)), BackupAnomaly{Off: true, Failures: 1}, time.Time{}); got != nil {
		t.Errorf("off: %v", got)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 20: "1.5 GiB"} {
		if got := HumanBytes(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}
