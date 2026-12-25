package main

// flotila builds [-a APP] [BUILD] [-json]: an app's builds, failed ones
// with why (GET /api/apps/{id}/builds/{build}/explain); with BUILD, that
// build's explanation with its hint and the matching log lines.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

type buildRow struct {
	ID       string    `json:"id"`
	Ref      string    `json:"ref"`
	Status   string    `json:"status"`
	Deployed bool      `json:"deployed"`
	Started  time.Time `json:"started"`
	Reason   string    `json:"reason"`
}

type buildWhy struct {
	Build   string   `json:"build"`
	Status  string   `json:"status"`
	Kind    string   `json:"kind"`
	Summary string   `json:"summary"`
	Hint    string   `json:"hint"`
	Docs    string   `json:"docs"`
	Lines   []string `json:"lines"`
}

// buildsListExplained: how many of the newest failed builds the list
// explains (one request each).
const buildsListExplained = 5

func cmdBuilds(args []string) error {
	a := newAppFlags("builds", false)
	asJSON := a.fs.Bool("json", false, "print JSON")
	n := a.fs.Int("n", 20, "how many builds to list")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		var e buildWhy
		if err := c.getJSON(appPath(id, "/builds/"+url.PathEscape(pos[0])+"/explain"), &e); err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(e)
		}
		if e.Kind == "" {
			fmt.Printf("Build %s is %s.\n", e.Build, e.Status)
			return nil
		}
		fmt.Printf("Build %s failed (%s)\n%s\n", e.Build, e.Kind, e.text())
		return nil
	}
	var bs []buildRow
	if err := c.getJSON(appPath(id, "/builds"), &bs); err != nil {
		return err
	}
	if len(bs) > *n {
		bs = bs[:*n]
	}
	why := map[string]buildWhy{}
	for _, b := range bs {
		if b.Status != "failed" || len(why) >= buildsListExplained {
			continue
		}
		var e buildWhy
		if c.getJSON(appPath(id, "/builds/"+url.PathEscape(b.ID)+"/explain"), &e) == nil {
			why[b.ID] = e
		}
	}
	if *asJSON {
		type row struct {
			buildRow
			Explain *buildWhy `json:"explain,omitempty"`
		}
		out := []row{}
		for _, b := range bs {
			r := row{buildRow: b}
			if e, ok := why[b.ID]; ok {
				r.Explain = &e
			}
			out = append(out, r)
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	if len(bs) == 0 {
		fmt.Println("No builds.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BUILD\tSTATUS\tREF\tSTARTED\tWHY")
	for _, b := range bs {
		st := b.Status
		if b.Deployed {
			st += " (deployed)"
		}
		note := b.Reason
		if e, ok := why[b.ID]; ok {
			note = e.Summary
		}
		// A summary can quote a log line: no tabs or escapes in the table.
		note = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, note)
		started := ""
		if !b.Started.IsZero() {
			started = b.Started.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", b.ID, st, b.Ref, started, note)
	}
	return tw.Flush()
}

// text: the explanation as indented lines (why, hint, docs, log lines).
func (e buildWhy) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "  why: %s\n", e.Summary)
	if e.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", e.Hint)
	}
	if e.Docs != "" {
		fmt.Fprintf(&b, "  docs: %s\n", e.Docs)
	}
	if len(e.Lines) > 0 {
		b.WriteString("  log lines:\n")
		for _, l := range e.Lines {
			fmt.Fprintf(&b, "    %s\n", l)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// explainBuild: why build of app id failed, as indented lines ("" when
// flotila knows nothing more).
func (c *client) explainBuild(id, build string) string {
	var e buildWhy
	if c.getJSON(appPath(id, "/builds/"+url.PathEscape(build)+"/explain"), &e) != nil || e.Kind == "" {
		return ""
	}
	return e.text()
}
