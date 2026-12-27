package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PreviewData says what a preview's copy of a database starts with
// (Previews.Data, one entry per database of the source environment).
// Without an entry it starts empty.
type PreviewData struct {
	// DB is the database's name in the source environment ("main").
	DB string `json:"addon"`
	// Mode: empty, backup (the source database's latest backup restored
	// into the copy) or seed (Command run in App's image once the copy is up).
	Mode string `json:"mode"`
	// MaxAge (backup): the newest backup must be at most this old
	// ("36h", "7d"; default 7d), otherwise the preview's database stays
	// empty and the step fails.
	MaxAge string `json:"max_age,omitempty"`
	// App and Command (seed): an app of the source environment whose
	// preview copy runs the command as a one-off run (its image, env and
	// links), e.g. ["npm", "run", "seed"].
	App     string   `json:"app,omitempty"`
	Command []string `json:"command,omitempty"`
	// Mode volumes: App is an app of the source environment with volume
	// backups (backup kind volumes); its copy's services with volumes are
	// held without instances until each service's newest snapshot (at
	// most MaxAge old) is restored into the copy's volumes. SkipServices
	// start empty instead.
	SkipServices []string `json:"skip_services,omitempty"`
}

const (
	PreviewDataEmpty  = "empty"
	PreviewDataBackup = "backup"
	PreviewDataSeed   = "seed"
	PreviewDataVolume = "volumes"

	DefaultPreviewDataAge = 7 * 24 * time.Hour
)

// ParseAge reads a Go duration or a number of days ("7d").
func ParseAge(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("%q: days as a positive number, e.g. 7d", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q: a duration like 36h or 7d", s)
	}
	return d, nil
}

// Age is MaxAge parsed (the default when empty).
func (d *PreviewData) Age() time.Duration {
	if a, err := ParseAge(d.MaxAge); err == nil && d.MaxAge != "" {
		return a
	}
	return DefaultPreviewDataAge
}

func validatePreviewData(ds []PreviewData) []error {
	var errs []error
	seen := map[string]bool{}
	for i, d := range ds {
		pre := fmt.Sprintf("previews.data[%d]: ", i)
		if d.Mode == PreviewDataVolume {
			if d.DB != "" {
				errs = append(errs, errors.New(pre+"mode volumes takes an app, not an addon"))
			}
			if err := ValidSegment("app", d.App); err != nil {
				errs = append(errs, errors.New(pre+"volumes needs app: "+err.Error()))
			}
			if seen["app:"+d.App] {
				errs = append(errs, fmt.Errorf(pre+"app %q twice", d.App))
			}
			seen["app:"+d.App] = true
		} else {
			if err := ValidSegment("addon", d.DB); err != nil {
				errs = append(errs, errors.New(pre+err.Error()))
			}
			if seen[d.DB] {
				errs = append(errs, fmt.Errorf(pre+"add-on %q twice", d.DB))
			}
			seen[d.DB] = true
		}
		if d.Mode != PreviewDataVolume && len(d.SkipServices) > 0 {
			errs = append(errs, errors.New(pre+"skip_services is for mode volumes"))
		}
		for _, sv := range d.SkipServices {
			if err := ValidSegment("service", sv); err != nil {
				errs = append(errs, errors.New(pre+"skip_services: "+err.Error()))
			}
		}
		switch d.Mode {
		case PreviewDataEmpty:
		case PreviewDataBackup, PreviewDataVolume:
			if d.MaxAge != "" {
				if a, err := ParseAge(d.MaxAge); err != nil {
					errs = append(errs, errors.New(pre+"max_age: "+err.Error()))
				} else if a > 90*24*time.Hour {
					errs = append(errs, errors.New(pre+"max_age: at most 90d"))
				}
			}
		case PreviewDataSeed:
			if err := ValidSegment("app", d.App); err != nil {
				errs = append(errs, errors.New(pre+"seed needs app: "+err.Error()))
			}
			if len(d.Command) == 0 || d.Command[0] == "" {
				errs = append(errs, errors.New(pre+"seed needs a command"))
			}
		default:
			errs = append(errs, fmt.Errorf(pre+"mode: empty, backup, seed or volumes (got %q)", d.Mode))
		}
		if d.Mode != PreviewDataSeed && len(d.Command) > 0 || d.Mode != PreviewDataSeed && d.Mode != PreviewDataVolume && d.App != "" {
			errs = append(errs, errors.New(pre+"app is for modes seed and volumes, command for seed"))
		}
		if d.Mode != PreviewDataBackup && d.Mode != PreviewDataVolume && d.MaxAge != "" {
			errs = append(errs, errors.New(pre+"max_age is for modes backup and volumes"))
		}
	}
	return errs
}

// ValidatePreviewData checks data entries given outside previews (an
// ephemeral environment's).
func ValidatePreviewData(ds []PreviewData) error { return errors.Join(validatePreviewData(ds)...) }

// Ephemeral environments live MinEnvTTL to MaxEnvTTL.
const (
	MinEnvTTL = 10 * time.Minute
	MaxEnvTTL = 30 * 24 * time.Hour
)

// ParseEnvTTL reads an ephemeral environment's lifetime ("8h", "3d").
func ParseEnvTTL(s string) (time.Duration, error) {
	d, err := ParseAge(s)
	if err != nil {
		return 0, fmt.Errorf("ttl %w", err)
	}
	if d < MinEnvTTL || d > MaxEnvTTL {
		return 0, fmt.Errorf("ttl: 10m to 30d (got %s)", s)
	}
	return d, nil
}
