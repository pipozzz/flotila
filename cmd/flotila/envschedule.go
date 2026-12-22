package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// listFlag is a flag given more than once (-pause A -pause B).
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, "; ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// cmdEnvSchedule: flotila env schedule, environment schedules (pause and
// resume a whole environment on cron):
//
//	flotila env schedule PROJECT [ENV]                     (show)
//	flotila env schedule PROJECT ENV -pause "0 20 * * 1-5" -resume "0 7 * * 1-5" [-tz Europe/Bratislava] [-exclude docs,status] [-suspend-cron]
//	flotila env schedule PROJECT ENV -now pause|resume     (until the next entry)
//	flotila env schedule PROJECT ENV -delete
func cmdEnvSchedule(args []string) error {
	fs := flag.NewFlagSet("env schedule", flag.ContinueOnError)
	var pause, resume listFlag
	fs.Var(&pause, "pause", "cron entry that pauses the environment (repeatable)")
	fs.Var(&resume, "resume", "cron entry that resumes it (repeatable)")
	tz := fs.String("tz", "", "time zone of the entries (IANA name; default UTC)")
	exclude := fs.String("exclude", "", "apps the schedule leaves alone, comma separated")
	suspendCron := fs.Bool("suspend-cron", false, "a scheduled pause also suspends the apps' cron jobs")
	now := fs.String("now", "", "pause or resume the environment now, until the next entry")
	del := fs.Bool("delete", false, "remove the schedule (apps it paused stay paused)")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return errors.New("env schedule: want PROJECT [ENV]")
	}
	project := pos[0]
	env := ""
	if len(pos) == 2 {
		env = pos[1]
	}
	set := len(pause) > 0 || len(resume) > 0
	if (set || *now != "" || *del) && env == "" {
		return errors.New("env schedule: which environment? PROJECT ENV")
	}
	if *now != "" && *now != "pause" && *now != "resume" {
		return errors.New("env schedule: -now pause or -now resume")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(env) + "/schedule"
	var one envScheduleOut
	switch {
	case *del:
		if err := c.doJSON("DELETE", path, nil, nil); err != nil {
			return err
		}
		fmt.Printf("removed the schedule of %s/%s\n", project, env)
		return nil
	case set:
		body := map[string]any{"pause": []string(pause), "resume": []string(resume)}
		if *tz != "" {
			body["time_zone"] = *tz
		}
		if *exclude != "" {
			var ex []string
			for _, x := range strings.Split(*exclude, ",") {
				if x = strings.TrimSpace(x); x != "" {
					ex = append(ex, x)
				}
			}
			body["exclude"] = ex
		}
		if *suspendCron {
			body["suspend_cron"] = true
		}
		if err := c.doJSON("PUT", path, body, &one); err != nil {
			return err
		}
	case *now != "":
		if err := c.doJSON("POST", path+"/override", map[string]string{"action": *now}, &one); err != nil {
			return err
		}
	case env != "":
		if err := c.doJSON("GET", path, nil, &one); err != nil {
			return err
		}
	default:
		var list struct {
			Schedules []envScheduleOut `json:"schedules"`
		}
		if err := c.doJSON("GET", "/api/projects/"+url.PathEscape(project)+"/env-schedules", nil, &list); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(list.Schedules)
		}
		if len(list.Schedules) == 0 {
			fmt.Printf("%s has no environment schedules\n", project)
		}
		for _, s := range list.Schedules {
			s.print()
		}
		return nil
	}
	if *asJSON {
		return printJSON(one)
	}
	one.print()
	return nil
}

type envScheduleEntry struct {
	Action string    `json:"action"`
	Cron   string    `json:"cron"`
	Since  time.Time `json:"since"`
}

type envScheduleOut struct {
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Schedule    struct {
		Pause       []string `json:"pause"`
		Resume      []string `json:"resume"`
		TimeZone    string   `json:"time_zone,omitempty"`
		Exclude     []string `json:"exclude,omitempty"`
		SuspendCron bool     `json:"suspend_cron,omitempty"`
	} `json:"schedule"`
	Next  *envScheduleEntry `json:"next,omitempty"`
	State *struct {
		Action   string            `json:"action"`
		Override bool              `json:"override,omitempty"`
		By       string            `json:"by,omitempty"`
		Changed  []string          `json:"changed,omitempty"`
		Errors   map[string]string `json:"errors,omitempty"`
	} `json:"state,omitempty"`
	Protected bool     `json:"protected,omitempty"`
	Apps      int      `json:"apps"`
	Paused    []string `json:"paused,omitempty"`
	ByHand    []string `json:"paused_by_hand,omitempty"`
}

func (s envScheduleOut) print() {
	tz := s.Schedule.TimeZone
	if tz == "" {
		tz = "UTC"
	}
	fmt.Printf("%s/%s: pause %s; resume %s (%s)\n", s.Project, s.Environment, strings.Join(s.Schedule.Pause, ", "), strings.Join(s.Schedule.Resume, ", "), tz)
	if len(s.Schedule.Exclude) > 0 {
		fmt.Printf("  leaves alone: %s\n", strings.Join(s.Schedule.Exclude, ", "))
	}
	switch {
	case s.Protected:
		fmt.Println("  on hold: the environment is protected")
	case s.State != nil:
		how := "by the schedule"
		if s.State.Override {
			how = "by " + s.State.By + " until the next entry"
		}
		fmt.Printf("  now: %s %s\n", map[string]string{"pause": "paused", "resume": "running"}[s.State.Action], how)
	}
	if s.Next != nil {
		fmt.Printf("  next: %s at %s\n", s.Next.Action, s.Next.Since.Local().Format("Mon 2006-01-02 15:04"))
	}
	fmt.Printf("  apps: %d, paused %d", s.Apps, len(s.Paused))
	if len(s.ByHand) > 0 {
		fmt.Printf(" (by hand: %s)", strings.Join(s.ByHand, ", "))
	}
	fmt.Println()
	if s.State != nil {
		for a, e := range s.State.Errors {
			fmt.Printf("  %s: %s (retried)\n", a, e)
		}
	}
}
