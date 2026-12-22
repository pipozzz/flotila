package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/pipozzz/flotila/internal/registry"
)

// Minor version updates (server/dbupdates.go): a database's "updates"
// has the control plane look for newer image tags of the same major
// (postgres 16.4 → 16.6, mysql 8.4.3 → 8.4.5, redis 7.2.4 → 7.4.1) in
// the registry, notify db_update_available and, with minor "apply",
// update the tag in place in the maintenance window: a pre-update backup,
// the new tag (replicas first, then the primary) and the deployment
// watched until healthy. Runs are recorded in flotila/db-updates/<db>.

// Update modes.
const (
	UpdatesOff    = "off"
	UpdatesNotify = "notify"
	UpdatesApply  = "apply"
)

// DBUpdates is a database's minor update setting.
type DBUpdates struct {
	// Minor: off (default), notify (report a newer tag of the same
	// major), apply (also update to it in the window).
	Minor string `json:"minor,omitempty"`
	// Window: when apply may update (needed for apply).
	Window *UpdateWindow `json:"window,omitempty"`
}

// UpdateWindow is a recurring maintenance window: Cron is when it starts
// (five fields, in TimeZone), Duration how long it stays open.
type UpdateWindow struct {
	Cron     string `json:"cron"`
	Duration string `json:"duration"`
	TimeZone string `json:"time_zone,omitempty"` // IANA name, default UTC
}

// Window lengths.
const (
	MinUpdateWindow = 15 * time.Minute
	MaxUpdateWindow = 24 * time.Hour
)

// UpdatesMode is the database's minor update mode (off when unset).
func (d *Database) UpdatesMode() string {
	if d.Updates == nil || d.Updates.Minor == "" {
		return UpdatesOff
	}
	return d.Updates.Minor
}

func (d *Database) normalizeUpdates() {
	u := d.Updates
	if u == nil {
		return
	}
	u.Minor = strings.ToLower(strings.TrimSpace(u.Minor))
	if w := u.Window; w != nil {
		w.Cron = strings.Join(strings.Fields(w.Cron), " ")
		w.Duration = strings.TrimSpace(w.Duration)
		w.TimeZone = strings.TrimSpace(w.TimeZone)
		if w.Cron == "" && w.Duration == "" && w.TimeZone == "" {
			u.Window = nil
		}
	}
	if (u.Minor == "" || u.Minor == UpdatesOff) && u.Window == nil {
		d.Updates = nil
	}
}

func (d *Database) validateUpdates() []error {
	u := d.Updates
	if u == nil {
		return nil
	}
	var errs []error
	switch u.Minor {
	case "", UpdatesOff, UpdatesNotify, UpdatesApply:
	default:
		errs = append(errs, fmt.Errorf("updates.minor %q: off, notify or apply", u.Minor))
	}
	if u.Minor == UpdatesApply && u.Window == nil {
		errs = append(errs, errors.New(`updates.window: apply needs a maintenance window, e.g. {"cron":"0 3 * * 0","duration":"2h"}`))
	}
	if w := u.Window; w != nil {
		e, err := cronexpr.Parse(w.Cron)
		if err != nil || len(strings.Fields(w.Cron)) != 5 {
			errs = append(errs, fmt.Errorf("updates.window.cron: five fields, e.g. \"0 3 * * 0\" (got %q)", w.Cron))
		} else if e.Next(time.Now()).IsZero() {
			errs = append(errs, fmt.Errorf("updates.window.cron %q never matches", w.Cron))
		}
		if dur, err := time.ParseDuration(w.Duration); err != nil || dur < MinUpdateWindow || dur > MaxUpdateWindow {
			errs = append(errs, fmt.Errorf("updates.window.duration: 15m to 24h, e.g. \"2h\" (got %q)", w.Duration))
		}
		if w.TimeZone != "" {
			if _, err := time.LoadLocation(w.TimeZone); err != nil || w.TimeZone == "Local" {
				errs = append(errs, fmt.Errorf("updates.window.time_zone: unknown %q (IANA name, e.g. Europe/Bratislava)", w.TimeZone))
			}
		}
	}
	if u.Minor != "" && u.Minor != UpdatesOff {
		if why := d.UpdatesUnsupported(); why != "" {
			errs = append(errs, errors.New("updates: "+why))
		}
	}
	return errs
}

// UpdatesUnsupported says why the database's tag cannot follow minor
// updates ("" when it can).
func (d *Database) UpdatesUnsupported() string {
	if d.Kind == "postgres" && len(d.Extensions) > 0 {
		return fmt.Sprintf("the database runs the %s extension's image (%s), which follows the Postgres major on its own", d.Extensions[0], d.Image())
	}
	return ""
}

// At is the window open at now (cur) and the next one to open (next).
func (w *UpdateWindow) At(now time.Time) (cur, next *FreezeState) {
	if w == nil {
		return nil, nil
	}
	f := Freeze{Cron: w.Cron, Duration: w.Duration, TimeZone: w.TimeZone}
	return f.window(now)
}

// MinorSeries is how many leading numbers of a tag a minor update keeps:
// the major. Postgres, Redis and Valkey: the first (16.x, 7.x); the
// others release features in their second number (MySQL and MariaDB 8.4,
// MongoDB 8.0, ClickHouse 26.8, RabbitMQ 4.1), so only their third moves.
func MinorSeries(kind string) int {
	switch kind {
	case "postgres", "redis", "valkey":
		return 1
	}
	return 2
}

// MinorTarget is the newest tag in tags that d may move to in place
// ("" if none). why says, when there is none, why the tag cannot move.
func MinorTarget(d *Database, tags []string) (target, why string) {
	if why := d.UpdatesUnsupported(); why != "" {
		return "", why
	}
	keep := MinorSeries(d.Kind)
	v, ok := registry.ParseVersion(d.Version)
	switch {
	case !ok:
		return "", fmt.Sprintf("the tag %s is not a version number", d.Version)
	case len(v.Nums) <= keep:
		return "", fmt.Sprintf("the tag %s follows its series already (pulled again when the database restarts); pin a full version such as %s to update it here", d.Version, examplePin(v, keep))
	}
	return registry.NewestInSeries(d.Version, tags, keep), ""
}

// InSeries reports whether tag is a newer (or, with same, equal) tag of
// d's series and shape.
func InSeries(d *Database, tag string, same bool) bool {
	keep := MinorSeries(d.Kind)
	a, ok1 := registry.ParseVersion(d.Version)
	b, ok2 := registry.ParseVersion(tag)
	if !ok1 || !ok2 || len(a.Nums) <= keep || a.Prefix != b.Prefix || a.Suffix != b.Suffix || len(a.Nums) != len(b.Nums) {
		return false
	}
	if !slices.Equal(a.Nums[:keep], b.Nums[:keep]) {
		return false
	}
	c := slices.Compare(b.Nums, a.Nums)
	return c > 0 || same && c == 0
}

// examplePin is a full tag of v's series, for the hint.
func examplePin(v registry.Version, keep int) string {
	p := registry.Version{Prefix: v.Prefix, Suffix: v.Suffix, Nums: slices.Clone(v.Nums)}
	for len(p.Nums) <= keep {
		p.Nums = append(p.Nums, 1)
	}
	return p.String()
}

// DBMemberUpdate is a minor update moving a database's members in turn
// (set by the platform, never by a PUT): the members in Members run
// Version already, the others still the database's Version.
type DBMemberUpdate struct {
	Version string `json:"version"`
	Members []int  `json:"members"`
}

// MemberImage is member i's image (the update's tag once it moved).
func (d *Database) MemberImage(i int) string {
	if u := d.Updating; u != nil && slices.Contains(u.Members, i) {
		c := *d
		c.Version = u.Version
		return c.Image()
	}
	return d.Image()
}

// ReplicaMembers are the members other than the primary.
func (d *Database) ReplicaMembers() []int {
	var out []int
	for i := range d.Members() {
		if i != d.Primary {
			out = append(out, i)
		}
	}
	return out
}
