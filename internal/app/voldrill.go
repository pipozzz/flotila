package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/cronexpr"
)

// VolumeDrill schedules restore drills of an app's volume backups
// (backup kind volumes): the latest snapshot of each service is restored
// into a throwaway directory and its file count and size compared with
// the snapshot's (render.VolumeDrillJob).
type VolumeDrill struct {
	Schedule string `json:"schedule"` // cron
}

func (b *Backup) validateDrill() []error {
	if b.Drill == nil {
		return nil
	}
	var errs []error
	if b.Kind != BackupVolumes {
		errs = append(errs, errors.New("backup.drill: only for backup kind volumes"))
	}
	if s := strings.TrimSpace(b.Drill.Schedule); s == "" || len(s) > 100 || strings.ContainsAny(s, "\x00\n\r") {
		errs = append(errs, errors.New("backup.drill needs a schedule (cron, one line)"))
	} else if _, err := cronexpr.Parse(s); err != nil {
		errs = append(errs, fmt.Errorf("backup.drill.schedule: %v", err))
	}
	return errs
}
