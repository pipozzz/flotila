package app

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Backup anomalies (#825): a backup that succeeds but is suddenly much
// smaller (data lost, the wrong database), takes far longer than usual,
// or keeps failing. The backup-stats loop records each run's size,
// file count and duration (server/backupstats.go); JudgeBackups compares
// the newest run with the median of the ones before it.

// Defaults of the thresholds.
const (
	DefaultShrinkPercent = 50
	DefaultSlowFactor    = 3
	DefaultFailures      = 3
	// BackupBaseline is how many earlier successful runs make the median;
	// BackupMinBaseline the fewest that are judged against (fewer: the
	// first runs, or the runs since a restore, are not judged).
	BackupBaseline    = 7
	BackupMinBaseline = 3
	// BackupSlowMin: a run shorter than this is never slow (seconds of
	// noise on a tiny backup are not an anomaly).
	BackupSlowMin = 60 * time.Second
)

// BackupAnomaly holds the thresholds: a project's backups.anomaly, and a
// database's backup.anomaly over it (each field set wins).
type BackupAnomaly struct {
	// Off turns the alert off (a database's off: true wins over the
	// project; its off: false does not turn a project's off back on).
	Off bool `json:"off,omitempty"`
	// ShrinkPercent: the newest backup is this many percent smaller than
	// the median (1-99; 0: 50).
	ShrinkPercent int `json:"shrink_percent,omitempty"`
	// SlowFactor: the newest backup took this many times the median
	// duration (2-100; 0: 3).
	SlowFactor int `json:"slow_factor,omitempty"`
	// Failures: this many failed runs in a row (1-100; 0: 3).
	Failures int `json:"failures,omitempty"`
}

// Validate checks the bounds.
func (b *BackupAnomaly) Validate(field string) error {
	if b == nil {
		return nil
	}
	var errs []error
	if b.ShrinkPercent < 0 || b.ShrinkPercent > 99 {
		errs = append(errs, fmt.Errorf("%s.shrink_percent: 1-99 (0: %d)", field, DefaultShrinkPercent))
	}
	if b.SlowFactor != 0 && (b.SlowFactor < 2 || b.SlowFactor > 100) {
		errs = append(errs, fmt.Errorf("%s.slow_factor: 2-100 (0: %d)", field, DefaultSlowFactor))
	}
	if b.Failures < 0 || b.Failures > 100 {
		errs = append(errs, fmt.Errorf("%s.failures: 1-100 (0: %d)", field, DefaultFailures))
	}
	return errors.Join(errs...)
}

// EffectiveAnomaly merges the thresholds: defaults, then the project's,
// then the database's (nil for an app's backup).
func EffectiveAnomaly(project, own *BackupAnomaly) BackupAnomaly {
	out := BackupAnomaly{ShrinkPercent: DefaultShrinkPercent, SlowFactor: DefaultSlowFactor, Failures: DefaultFailures}
	for _, b := range []*BackupAnomaly{project, own} {
		if b == nil {
			continue
		}
		out.Off = out.Off || b.Off
		if b.ShrinkPercent > 0 {
			out.ShrinkPercent = b.ShrinkPercent
		}
		if b.SlowFactor > 0 {
			out.SlowFactor = b.SlowFactor
		}
		if b.Failures > 0 {
			out.Failures = b.Failures
		}
	}
	return out
}

// Anomaly is the project's thresholds (nil: none set).
func (p *Project) Anomaly() *BackupAnomaly {
	if p == nil || p.Backups == nil {
		return nil
	}
	return p.Backups.Anomaly
}

// BackupRun is one recorded run of a backup job.
type BackupRun struct {
	Job     string    `json:"job"` // the periodic job's child
	At      time.Time `json:"at"`  // started
	Status  string    `json:"status"`
	Seconds float64   `json:"seconds,omitempty"`
	// Size: the bytes the snapshot holds (restic's total_bytes_processed),
	// Added: new data stored in the repository, Files: files in it. Summed
	// over the groups of a volume backup. Zero when the run printed no
	// summary (an older backup job, a failed run).
	Size  int64 `json:"size,omitempty"`
	Added int64 `json:"added,omitempty"`
	Files int64 `json:"files,omitempty"`
	Stats bool  `json:"stats,omitempty"` // the sizes were read
}

// Succeeded: the run completed.
func (r BackupRun) Succeeded() bool { return r.Status == "succeeded" }

// BackupFinding is one anomaly of the newest runs.
type BackupFinding struct {
	Kind    string `json:"kind"` // shrink, slow, failing
	Job     string `json:"job"`  // the run it is about (failing: the newest)
	Message string `json:"message"`
}

// JudgeBackups looks at runs (oldest first) with the thresholds; reset:
// a restore, refresh or import ran then, so runs before it are no
// baseline for size and duration.
func JudgeBackups(runs []BackupRun, th BackupAnomaly, reset time.Time) []BackupFinding {
	if th.Off || len(runs) == 0 {
		return nil
	}
	var out []BackupFinding
	// Failures in a row, newest first.
	n := 0
	for i := len(runs) - 1; i >= 0 && !runs[i].Succeeded(); i-- {
		n++
	}
	if th.Failures > 0 && n >= th.Failures {
		out = append(out, BackupFinding{Kind: "failing", Job: runs[len(runs)-1].Job,
			Message: fmt.Sprintf("the last %d backups failed (threshold %d in a row)", n, th.Failures)})
	}
	// The newest successful run against the ones before it.
	last := -1
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Succeeded() && runs[i].Stats {
			last = i
			break
		}
	}
	if last < 0 || !runs[last].At.After(reset) {
		return out
	}
	var base []BackupRun
	for i := last - 1; i >= 0 && len(base) < BackupBaseline; i-- {
		r := runs[i]
		if !r.At.After(reset) {
			break
		}
		if r.Succeeded() && r.Stats {
			base = append(base, r)
		}
	}
	if len(base) < BackupMinBaseline {
		return out
	}
	cur := runs[last]
	sizes := make([]float64, len(base))
	secs := make([]float64, len(base))
	for i, r := range base {
		sizes[i], secs[i] = float64(r.Size), r.Seconds
	}
	if med := median(sizes); med > 0 && float64(cur.Size) < med*float64(100-th.ShrinkPercent)/100 {
		out = append(out, BackupFinding{Kind: "shrink", Job: cur.Job, Message: fmt.Sprintf(
			"the backup of %s is %s, %.0f%% smaller than the median %s of the %d before it (threshold %d%%)",
			cur.At.UTC().Format("2006-01-02 15:04 UTC"), HumanBytes(cur.Size), 100-100*float64(cur.Size)/med,
			HumanBytes(int64(med)), len(base), th.ShrinkPercent)})
	}
	if med := median(secs); med > 0 && cur.Seconds >= BackupSlowMin.Seconds() && cur.Seconds > med*float64(th.SlowFactor) {
		out = append(out, BackupFinding{Kind: "slow", Job: cur.Job, Message: fmt.Sprintf(
			"the backup of %s took %s, %.1f times the median %s of the %d before it (threshold %d×)",
			cur.At.UTC().Format("2006-01-02 15:04 UTC"), secsText(cur.Seconds), cur.Seconds/med, secsText(med), len(base), th.SlowFactor)})
	}
	return out
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func secsText(s float64) string {
	return (time.Duration(s * float64(time.Second))).Round(time.Second).String()
}

// HumanBytes prints a size in binary units (1.5 GiB).
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
