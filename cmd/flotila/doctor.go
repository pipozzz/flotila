package main

// flotila doctor: the platform health checks (GET /api/health/checks,
// admin), with an exit code by the worst status: 0 ok, 1 warn, 2 fail.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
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
