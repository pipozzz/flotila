package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// errorGroup: one group of GET /api/apps/{id}/errors (the parts printed).
type errorGroup struct {
	ID          string    `json:"id"`
	Service     string    `json:"service"`
	Title       string    `json:"title"`
	Culprit     string    `json:"culprit"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	Count       int64     `json:"count"`
	Hourly      []int64   `json:"hourly"`
	Status      string    `json:"status"`
	StatusBy    string    `json:"status_by"`
	New         bool      `json:"new"`
	Regression  bool      `json:"regression"`
	Sample      string    `json:"sample"`
	SampleTrace string    `json:"sample_trace"`
	FirstDeploy *struct {
		Seq   int    `json:"seq"`
		Image string `json:"image"`
	} `json:"first_deploy"`
}

type errorList struct {
	Available bool           `json:"available"`
	Reason    string         `json:"reason"`
	Groups    []errorGroup   `json:"groups"`
	Counts    map[string]int `json:"counts"`
}

const errorsUsage = "usage: flotila errors [APP] [-a APP] [-status open|resolved|ignored|all] [-json] | flotila errors show|resolve|ignore|reopen ID [-a APP]"

var errorIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// cmdErrors: flotila errors lists an app's error groups (error tracking,
// docs/guide/logs.md); show prints one with its latest occurrence;
// resolve, ignore and reopen change its status.
func cmdErrors(args []string) error {
	a := newAppFlags("errors", false)
	status := a.fs.String("status", "open", "open, resolved, ignored or all")
	asJSON := a.fs.Bool("json", false, "print the answer as JSON")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	action, group := "", ""
	switch len(pos) {
	case 0:
	case 1:
		switch pos[0] {
		case "show", "resolve", "ignore", "reopen":
			return fmt.Errorf("errors %s: which group? flotila errors %s ID (flotila errors lists them)", pos[0], pos[0])
		}
		*a.app = pos[0]
	case 2:
		action, group = pos[0], pos[1]
		if !errorIDRe.MatchString(group) {
			return fmt.Errorf("errors: %q is not a group ID (16 hex digits, see flotila errors)", group)
		}
	default:
		return errors.New(errorsUsage)
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch action {
	case "":
		path := appPath(id, "/errors?"+url.Values{"status": {*status}}.Encode())
		if *asJSON {
			return printJSONAt(c, path)
		}
		var l errorList
		if err := c.getJSON(path, &l); err != nil {
			return err
		}
		printErrors(os.Stdout, l, time.Now())
		return nil
	case "show":
		path := appPath(id, "/errors/"+group)
		if *asJSON {
			return printJSONAt(c, path)
		}
		var g errorGroup
		if err := c.getJSON(path, &g); err != nil {
			return err
		}
		printErrorGroup(os.Stdout, g)
		return nil
	case "resolve", "ignore", "reopen":
		var g errorGroup
		if err := c.doJSON("POST", appPath(id, "/errors/"+group), map[string]string{"action": action}, &g); err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", g.ID, g.Status)
		return nil
	}
	return errors.New(errorsUsage)
}

// spark draws counts as a line of block characters (the last 24 values).
func spark(vs []int64) string {
	if len(vs) > 24 {
		vs = vs[len(vs)-24:]
	}
	var max int64
	for _, v := range vs {
		max = maxOf(max, v)
	}
	blocks := []rune(" ▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, v := range vs {
		i := 0
		if max > 0 && v > 0 {
			i = 1 + int(v*int64(len(blocks)-2)/max)
		}
		b.WriteRune(blocks[i])
	}
	return b.String()
}

func maxOf(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func printErrors(w io.Writer, l errorList, now time.Time) {
	if !l.Available {
		fmt.Fprintf(w, "error tracking needs central logs: %s\n", l.Reason)
	}
	if len(l.Groups) == 0 {
		fmt.Fprintln(w, "(no error groups)")
	}
	for _, g := range l.Groups {
		mark := ""
		switch {
		case g.Regression && g.New:
			mark = " [regression]"
		case g.New:
			mark = " [new]"
		}
		if g.Status != "open" {
			mark += " [" + g.Status + "]"
		}
		fmt.Fprintf(w, "%s  %-8s %6d  %s  %s%s\n", g.ID, g.Service, g.Count, spark(g.Hourly), g.Title, mark)
		where := "last " + ago(g.LastSeen, now) + ", first " + ago(g.FirstSeen, now)
		if g.Culprit != "" {
			where = "at " + g.Culprit + "; " + where
		}
		fmt.Fprintf(w, "%16s  %s\n", "", where)
	}
	if l.Counts != nil {
		fmt.Fprintf(w, "\n%d open, %d resolved, %d ignored\n", l.Counts["open"], l.Counts["resolved"], l.Counts["ignored"])
	}
}

func printErrorGroup(w io.Writer, g errorGroup) {
	fmt.Fprintf(w, "%s  %s\n", g.ID, g.Title)
	fmt.Fprintf(w, "service %s, %s, %d times, first %s, last %s\n", g.Service, g.Status, g.Count,
		g.FirstSeen.Local().Format(time.DateTime), g.LastSeen.Local().Format(time.DateTime))
	if g.Culprit != "" {
		fmt.Fprintf(w, "at %s\n", g.Culprit)
	}
	if d := g.FirstDeploy; d != nil {
		fmt.Fprintf(w, "first seen with deploy #%d (%s)\n", d.Seq, d.Image)
	}
	if g.SampleTrace != "" {
		fmt.Fprintf(w, "trace %s\n", g.SampleTrace)
	}
	if g.Sample != "" {
		fmt.Fprintf(w, "\n%s\n", g.Sample)
	}
}
