package app

import "time"

// Pausing an app (server/pause.go): every service is scaled to 0 while the
// job, its volumes and its record stay; the edge answers its domains with
// a maintenance page. Autoscaling, sleeping and scheduled scaling do
// nothing while it is paused; resuming gives the services their counts
// back (PausedCounts: an autoscaled one's live count at the pause).

// Pause is a pause of an app (App.Paused) or the last one ended
// (App.Resumed: At and By of the resume, PausedAt when the pause began).
type Pause struct {
	At time.Time `json:"at"`
	By string    `json:"by,omitempty"`
	// Cron: the cron entries the pause suspended (suspend_cron); a resume
	// starts them again (others stay as they were).
	Cron []string `json:"cron,omitempty"`
	// PausedAt (Resumed only): when the pause that ended began.
	PausedAt time.Time `json:"paused_at,omitzero"`
	// Origin: "schedule" for a pause (or resume) the environment's
	// schedule made (app/envschedule.go); empty: by hand. A scheduled
	// resume ends only scheduled pauses.
	Origin string `json:"origin,omitempty"`
}

// PausedBySchedule reports whether the environment's schedule paused the app.
func (a *App) PausedBySchedule() bool {
	return a.Paused != nil && a.Paused.Origin == PauseOriginSchedule
}

// IsPaused reports whether the app is paused.
func (a *App) IsPaused() bool { return a.Paused != nil }

// KeepPause carries the platform's pause state over from the stored
// record into a new version of the app (a PUT while paused stays paused).
func (a *App) KeepPause(old *App) {
	a.Paused, a.PausedCounts, a.Resumed, a.ResumeCounts = nil, nil, nil, nil
	if old == nil {
		return
	}
	a.Paused, a.Resumed = old.Paused, old.Resumed
	if a.Paused != nil {
		// The cron entries the pause suspended stay suspended until the
		// resume, whatever the new version says.
		for _, n := range a.Paused.Cron {
			for i := range a.Cron {
				if a.Cron[i].Name == n {
					a.Cron[i].Suspended = true
				}
			}
		}
	}
	for svc, n := range old.PausedCounts {
		if a.Service(svc) != nil {
			if a.PausedCounts == nil {
				a.PausedCounts = map[string]int{}
			}
			a.PausedCounts[svc] = n
		}
	}
}

// SuspendCronForPause suspends the app's running cron entries and
// returns their names (recorded in the pause).
func (a *App) SuspendCronForPause() []string {
	var out []string
	for i := range a.Cron {
		if !a.Cron[i].Suspended {
			a.Cron[i].Suspended = true
			out = append(out, a.Cron[i].Name)
		}
	}
	return out
}

// ResumeCron starts the cron entries a pause suspended (those that still
// exist); it reports whether any changed.
func (a *App) ResumeCron(names []string) bool {
	changed := false
	for _, n := range names {
		for i := range a.Cron {
			if a.Cron[i].Name == n && a.Cron[i].Suspended {
				a.Cron[i].Suspended = false
				changed = true
			}
		}
	}
	return changed
}
