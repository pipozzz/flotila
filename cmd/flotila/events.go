package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"time"
)

// flotila events: the event log (GET /api/events), newest first; -diff
// prints what each audited write changed (#827).

type cliChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

type cliEvent struct {
	Seq         uint64      `json:"seq"`
	Time        time.Time   `json:"time"`
	Type        string      `json:"type"`
	Project     string      `json:"project"`
	Name        string      `json:"name"`
	Detail      string      `json:"detail"`
	User        string      `json:"user"`
	Method      string      `json:"method"`
	Path        string      `json:"path"`
	Status      int         `json:"status"`
	Changes     []cliChange `json:"changes"`
	ChangesMore int         `json:"changes_more"`
}

type cliEvents struct {
	Events []cliEvent `json:"events"`
	Next   uint64     `json:"next"`
}

const eventsUsage = "usage: flotila events [-p PROJECT] [-type T,..] [-name ID] [-field PATH] [-n 50] [-before SEQ] [-diff] [-json]"

func cmdEvents(args []string) error {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	project := fs.String("p", "", "only this project's events")
	types := fs.String("type", "", "only these types (audit = API writes), comma-separated")
	name := fs.String("name", "", "only events about this app, database or other record (its ID)")
	field := fs.String("field", "", "only writes that changed a setting whose path contains this (memory_mb, env.API_KEY)")
	n := fs.Int("n", 50, "how many events (1-500)")
	before := fs.Uint64("before", 0, "older than this event number")
	diff := fs.Bool("diff", false, "print what each write changed")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errors.New(eventsUsage)
	}
	q := url.Values{"limit": {strconv.Itoa(*n)}}
	for k, v := range map[string]string{"project": *project, "type": *types, "name": *name, "field": *field} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if *before > 0 {
		q.Set("before", strconv.FormatUint(*before, 10))
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/events?" + q.Encode()
	if *asJSON {
		return printJSONAt(c, path)
	}
	var page cliEvents
	if err := c.getJSON(path, &page); err != nil {
		return err
	}
	printEvents(os.Stdout, page, *diff, time.Local)
	return nil
}

func printEvents(w io.Writer, page cliEvents, diff bool, loc *time.Location) {
	if len(page.Events) == 0 {
		fmt.Fprintln(w, "(no events)")
		return
	}
	for _, e := range page.Events {
		what := e.Type
		if e.Type == "audit" {
			what = fmt.Sprintf("%s %s %s %d", e.User, e.Method, e.Path, e.Status)
		} else if e.Name != "" {
			what += " " + e.Name
		}
		fmt.Fprintf(w, "#%-7d %s  %s\n", e.Seq, e.Time.In(loc).Format("2006-01-02 15:04:05"), what)
		if e.Detail != "" && e.Type != "audit" {
			fmt.Fprintf(w, "          %s\n", e.Detail)
		}
		if !diff {
			if len(e.Changes) > 0 {
				fmt.Fprintf(w, "          %d changes (-diff)\n", len(e.Changes)+e.ChangesMore)
			}
			continue
		}
		for _, c := range e.Changes {
			fmt.Fprintf(w, "          %s\n", changeLine(c))
		}
		if e.ChangesMore > 0 {
			fmt.Fprintf(w, "          … and %d more\n", e.ChangesMore)
		}
	}
	if page.Next > 0 {
		fmt.Fprintf(w, "\nolder: flotila events -before %d\n", page.Next)
	}
}

func changeLine(c cliChange) string {
	switch c.Kind {
	case "added":
		if c.To == "" {
			return "+ " + c.Path
		}
		return "+ " + c.Path + " = " + c.To
	case "removed":
		if c.From == "" {
			return "- " + c.Path
		}
		return "- " + c.Path + " (was " + c.From + ")"
	}
	if c.From == "" {
		return "~ " + c.Path + ": " + c.To
	}
	return "~ " + c.Path + ": " + c.From + " -> " + c.To
}
