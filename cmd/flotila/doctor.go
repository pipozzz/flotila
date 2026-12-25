package main

// flotila doctor: the platform health checks (GET /api/health/checks,
// admin), with an exit code by the worst status: 0 ok, 1 warn, 2 fail.
// flotila doctor -a APP: one app's checklist (GET /api/apps/{id}/diagnose),
// exit 1 when a check fails.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

type doctorCheck struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Title    string   `json:"title"`
	Status   string   `json:"status"`
	Finding  string   `json:"finding"`
	Hint     string   `json:"hint"`
	Docs     string   `json:"docs"`
	Items    []string `json:"items"`
}

type doctorReport struct {
	Status string         `json:"status"`
	Counts map[string]int `json:"counts"`
	Checks []doctorCheck  `json:"checks"`
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the report as JSON")
	quiet := fs.Bool("q", false, "only the checks that are not ok")
	refresh := fs.Bool("refresh", true, "check now (false: a result up to 30 s old)")
	appFlag := fs.String("a", "", "diagnose this app (project/environment/name, or . for the linked one) instead of the platform")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errors.New("usage: flotila doctor [-q] [-json] | flotila doctor -a APP [-q] [-json]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *appFlag != "" {
		id := *appFlag
		if id == "." {
			id = ""
		}
		if id, err = (appArgs{app: &id}).appID(); err != nil {
			return err
		}
		return diagnoseApp(c, id, *asJSON, *quiet)
	}
	var rep doctorReport
	path := "/api/health/checks"
	if *refresh {
		path += "?refresh=true"
	}
	if err := c.getJSON(path, &rep); err != nil {
		return err
	}
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.Encode(rep)
	} else {
		printDoctor(os.Stdout, rep, *quiet)
	}
	os.Exit(map[string]int{"ok": 0, "warn": 1, "fail": 2}[rep.Status])
	return nil
}

func printDoctor(w io.Writer, rep doctorReport, quiet bool) {
	mark := map[string]string{"ok": "ok  ", "warn": "WARN", "fail": "FAIL"}
	for _, ch := range rep.Checks {
		if quiet && ch.Status == "ok" {
			continue
		}
		fmt.Fprintf(w, "%s  %-30s %s\n", mark[ch.Status], ch.Title, ch.Finding)
		if ch.Status == "ok" {
			continue
		}
		if len(ch.Items) > 1 {
			for _, it := range ch.Items {
				fmt.Fprintf(w, "      %-30s - %s\n", "", it)
			}
		}
		if ch.Hint != "" {
			fmt.Fprintf(w, "      %-30s → %s\n", "", ch.Hint)
		}
		if ch.Docs != "" {
			fmt.Fprintf(w, "      %-30s   https://flotila.dev%s\n", "", ch.Docs)
		}
	}
	fmt.Fprintf(w, "\n%d ok, %d warning(s), %d failure(s): %s\n", rep.Counts["ok"], rep.Counts["warn"], rep.Counts["fail"], strings.ToUpper(rep.Status))
}

// diagCheck and diagReport: GET /api/apps/{id}/diagnose (the parts printed).
type diagCheck struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Finding string   `json:"finding"`
	Why     string   `json:"why"`
	Action  string   `json:"action"`
	Link    string   `json:"link"`
	Docs    string   `json:"docs"`
	Items   []string `json:"items"`
}

type diagReport struct {
	Project     string         `json:"project"`
	Environment string         `json:"environment"`
	Name        string         `json:"name"`
	Status      string         `json:"status"`
	Counts      map[string]int `json:"counts"`
	Checks      []diagCheck    `json:"checks"`
	LogsHidden  bool           `json:"logs_hidden"`
}

func diagnoseApp(c *client, id string, asJSON, quiet bool) error {
	var rep diagReport
	if err := c.getJSON(appPath(id, "/diagnose"), &rep); err != nil {
		return err
	}
	if asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.Encode(rep)
	} else {
		printDiagnose(os.Stdout, rep, strings.TrimSuffix(c.base, "/"), quiet)
	}
	if rep.Status == "fail" {
		os.Exit(1)
	}
	return nil
}

// printDiagnose: failures first, then warnings and unknowns, then the
// checks that pass (left out with quiet).
func printDiagnose(w io.Writer, rep diagReport, base string, quiet bool) {
	mark := map[string]string{"ok": "ok  ", "warn": "WARN", "fail": "FAIL", "unknown": "????"}
	rank := map[string]int{"fail": 0, "warn": 1, "unknown": 2, "ok": 3}
	checks := append([]diagCheck{}, rep.Checks...)
	sort.SliceStable(checks, func(i, j int) bool { return rank[checks[i].Status] < rank[checks[j].Status] })
	fmt.Fprintf(w, "Diagnose %s/%s/%s\n\n", rep.Project, rep.Environment, rep.Name)
	for _, ch := range checks {
		if quiet && ch.Status == "ok" {
			continue
		}
		fmt.Fprintf(w, "%s  %-28s %s\n", mark[ch.Status], ch.Title, ch.Finding)
		if ch.Status == "ok" {
			continue
		}
		pad := strings.Repeat(" ", 34)
		if len(ch.Items) > 1 || (len(ch.Items) == 1 && ch.Items[0] != ch.Finding) {
			for _, it := range ch.Items {
				fmt.Fprintf(w, "%s- %s\n", pad, it)
			}
		}
		if ch.Why != "" {
			fmt.Fprintf(w, "%swhy: %s\n", pad, ch.Why)
		}
		if ch.Action != "" {
			fmt.Fprintf(w, "%s→ %s\n", pad, ch.Action)
		}
		if ch.Link != "" && base != "" {
			fmt.Fprintf(w, "%s  %s/%s\n", pad, base, ch.Link)
		}
	}
	fmt.Fprintf(w, "\n%d ok, %d warning(s), %d failure(s), %d unknown: %s\n", rep.Counts["ok"], rep.Counts["warn"], rep.Counts["fail"], rep.Counts["unknown"], strings.ToUpper(rep.Status))
	if rep.LogsHidden {
		fmt.Fprintln(w, "(log lines left out: the token has no logs scope)")
	}
}
