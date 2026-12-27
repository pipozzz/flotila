package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"time"
)

// cliRefreshRun is a refresh run as /api/addons/{id}/refresh returns it.
type cliRefreshRun struct {
	ID           string    `json:"id"`
	Source       string    `json:"source"`
	By           string    `json:"by"`
	Status       string    `json:"status"`
	Reason       string    `json:"reason"`
	Snapshot     string    `json:"snapshot"`
	SnapshotTime time.Time `json:"snapshot_time"`
	Masked       int       `json:"masked"`
	Paused       []string  `json:"paused"`
	Started      time.Time `json:"started"`
	Finished     time.Time `json:"finished"`
}

// refreshPoll is how often db refresh asks how the run goes.
var refreshPoll = 3 * time.Second

// cmdDBRefresh: flotila addon refresh DB [-status] [-nowait] starts a
// refresh of the database from its refresh source and follows it, or
// prints the setting and the last runs.
func cmdDBRefresh(args []string) error {
	fs := flag.NewFlagSet("addon refresh", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	status := fs.Bool("status", false, "print the setting and the last runs")
	nowait := fs.Bool("nowait", false, "start it and return")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("addon refresh: want DB [-status] [-nowait]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(dashID(pos[0])) + "/refresh"
	type view struct {
		Refresh *struct {
			From     string `json:"from"`
			Schedule string `json:"schedule"`
			Mask     bool   `json:"mask"`
			StopApps bool   `json:"stop_apps"`
		} `json:"refresh"`
		Next      time.Time       `json:"next"`
		Protected bool            `json:"protected"`
		Running   *cliRefreshRun  `json:"running"`
		Runs      []cliRefreshRun `json:"runs"`
	}
	if *status {
		var v view
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if v.Refresh == nil {
			say("no refresh set (refresh.from in the database's settings)")
		} else {
			sayf("from %s", v.Refresh.From)
			if v.Refresh.Schedule != "" {
				sayf(", schedule %q (next %s)", v.Refresh.Schedule, v.Next.Local().Format(time.DateTime))
			} else {
				sayf(", on demand only")
			}
			if v.Refresh.Mask {
				sayf(", masked")
			}
			if v.Refresh.StopApps {
				sayf(", linked apps paused")
			}
			say()
		}
		if v.Protected {
			say("the environment is protected: refreshes are refused")
		}
		if v.Running != nil {
			say("running:", refreshLine(*v.Running))
		}
		for _, r := range v.Runs {
			say(refreshLine(r))
		}
		return nil
	}
	var started struct {
		Running cliRefreshRun `json:"running"`
	}
	if err := c.doJSON("POST", base, map[string]any{}, &started); err != nil {
		return err
	}
	id := started.Running.ID
	sayf("refresh %s from %s started\n", id, started.Running.Source)
	if *nowait {
		if *asJSON {
			return c.printAnswer()
		}
		return nil
	}
	last := ""
	for deadline := time.Now().Add(3 * time.Hour); time.Now().Before(deadline); time.Sleep(refreshPoll) {
		var v view
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if v.Running != nil && v.Running.ID == id {
			if line := v.Running.Status + " " + v.Running.Reason; line != last {
				say(refreshLine(*v.Running))
				last = line
			}
			continue
		}
		for _, r := range v.Runs {
			if r.ID != id {
				continue
			}
			say(refreshLine(r))
			if r.Status != "succeeded" {
				return fmt.Errorf("refresh %s failed", id)
			}
			if *asJSON {
				return printJSON(r)
			}
			return nil
		}
	}
	return fmt.Errorf("refresh %s still running; see the database's Backups tab", id)
}

// refreshLine is one run in a line.
func refreshLine(r cliRefreshRun) string {
	s := fmt.Sprintf("%s  %-10s from %s by %s", r.Started.Local().Format(time.DateTime), r.Status, r.Source, r.By)
	if r.Snapshot != "" {
		s += fmt.Sprintf(", backup %s of %s", r.Snapshot, r.SnapshotTime.Local().Format(time.DateTime))
	}
	if r.Masked > 0 {
		s += fmt.Sprintf(", %d masking rules", r.Masked)
	}
	if len(r.Paused) > 0 {
		s += fmt.Sprintf(", paused %v", r.Paused)
	}
	if r.Reason != "" {
		s += ": " + r.Reason
	}
	return s
}
