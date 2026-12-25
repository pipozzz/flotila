package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// activityItem: one entry of GET /api/apps/{id}/activity (the parts printed).
type activityItem struct {
	Time        time.Time `json:"time"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Detail      string    `json:"detail"`
	By          string    `json:"by"`
	Image       string    `json:"image"`
	Commit      string    `json:"commit"`
	Changes     []string  `json:"changes"`
	ChangesMore int       `json:"changes_more"`
	Added       []string  `json:"added"`
	Changed     []string  `json:"changed"`
	Removed     []string  `json:"removed"`
}

type activityPage struct {
	Items []activityItem `json:"items"`
	Next  string         `json:"next"`
}

const activityUsage = "usage: flotila activity [APP] [-a APP] [-kinds deploy,env,...] [-n 50] [-before CURSOR] [-json]"

// cmdActivity: flotila activity prints an app's timeline, newest first,
// grouped by day.
func cmdActivity(args []string) error {
	a := newAppFlags("activity", false)
	kinds := a.fs.String("kinds", "", "only these kinds: deploy, build, env, scale, restart, alert, incident, approval, cron, notes, other")
	n := a.fs.Int("n", 50, "how many items (1-200)")
	before := a.fs.String("before", "", "continue from the cursor a previous page printed")
	asJSON := a.fs.Bool("json", false, "print the answer as JSON (with its next cursor)")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New(activityUsage)
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	q := url.Values{"limit": {strconv.Itoa(*n)}}
	if *kinds != "" {
		q.Set("kinds", *kinds)
	}
	if *before != "" {
		q.Set("before", *before)
	}
	path := appPath(id, "/activity?"+q.Encode())
	if *asJSON {
		return printJSONAt(c, path)
	}
	var page activityPage
	if err := c.getJSON(path, &page); err != nil {
		return err
	}
	printActivity(os.Stdout, page, time.Local)
	return nil
}

func printActivity(w io.Writer, page activityPage, loc *time.Location) {
	if len(page.Items) == 0 {
		fmt.Fprintln(w, "(no activity)")
		return
	}
	day := ""
	for _, it := range page.Items {
		t := it.Time.In(loc)
		if d := t.Format("Mon 2 Jan 2006"); d != day {
			if day != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, d)
			day = d
		}
		line := it.Title
		if it.By != "" {
			line += " by " + it.By
		}
		var extra []string
		if it.Commit != "" {
			extra = append(extra, "commit "+it.Commit[:min(len(it.Commit), 7)])
		} else if it.Image != "" {
			extra = append(extra, it.Image)
		}
		if len(it.Changes) > 0 {
			ch := "changed " + strings.Join(it.Changes, ", ")
			if it.ChangesMore > 0 {
				ch += fmt.Sprintf(" and %d more", it.ChangesMore)
			}
			extra = append(extra, ch)
		}
		for _, k := range []struct {
			label string
			keys  []string
		}{{"+", it.Added}, {"~", it.Changed}, {"-", it.Removed}} {
			if len(k.keys) > 0 {
				extra = append(extra, k.label+strings.Join(k.keys, " "+k.label))
			}
		}
		if it.Detail != "" {
			extra = append(extra, it.Detail)
		}
		fmt.Fprintf(w, "  %s  %-14s %s\n", t.Format("15:04"), it.Kind, line)
		for _, e := range extra {
			fmt.Fprintf(w, "  %5s  %-14s %s\n", "", "", e)
		}
	}
	if page.Next != "" {
		fmt.Fprintf(w, "\nolder: flotila activity -before %s\n", page.Next)
	}
}
