package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"
)

// cliImportRun is an import as /api/addons/{id}/import returns it.
type cliImportRun struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Into   string `json:"database"`
	By     string `json:"by"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Tables []struct {
		Name   string `json:"name"`
		Source int64  `json:"source"`
		Target int64  `json:"target"`
	} `json:"tables"`
	Mismatched int       `json:"mismatched"`
	Log        string    `json:"log"`
	Started    time.Time `json:"started"`
	Finished   time.Time `json:"finished"`
}

// importPoll is how often db import asks how the import goes.
var importPoll = 3 * time.Second

// cmdDBImport: flotila addon import DB [URL|-] [-skip-backup] [-nowait]
// | -status | -cancel fills the database from an external one. The URL
// (with its password) comes from the argument, stdin ("-") or
// FLOTILA_IMPORT_URL, so it need not be in the shell's history.
func cmdDBImport(args []string) error {
	fs := flag.NewFlagSet("addon import", flag.ContinueOnError)
	status := fs.Bool("status", false, "print the import in progress and the last ones")
	cancel := fs.Bool("cancel", false, "stop the running import")
	skipBackup := fs.Bool("skip-backup", false, "no backup of the database before the import")
	database := fs.String("database", "", "fill this database inside the add-on (default: the main one)")
	nowait := fs.Bool("nowait", false, "start it and return")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usagef("addon import: want DB [URL|-] [-skip-backup] [-nowait], DB -status or DB -cancel")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(dashID(pos[0])) + "/import"
	type view struct {
		Supported bool           `json:"supported"`
		Kind      string         `json:"kind"`
		Running   *cliImportRun  `json:"running"`
		Runs      []cliImportRun `json:"runs"`
	}
	switch {
	case *status:
		var v view
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if !v.Supported {
			sayf("%s databases cannot be imported\n", v.Kind)
		}
		if v.Running != nil {
			say("running:", importLine(*v.Running))
		}
		for _, r := range v.Runs {
			say(importLine(r))
		}
		if v.Running == nil && len(v.Runs) == 0 {
			say("no imports yet")
		}
		return nil
	case *cancel:
		if err := c.doJSON("DELETE", base, nil, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		say("import cancelled")
		return nil
	}
	src := os.Getenv("FLOTILA_IMPORT_URL")
	if len(pos) == 2 {
		src = pos[1]
	}
	if src == "-" {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		src = strings.TrimSpace(line)
	}
	if src == "" {
		return usagef("addon import: the source URL: an argument, - (stdin) or FLOTILA_IMPORT_URL")
	}
	var started struct {
		Running cliImportRun `json:"running"`
	}
	body := map[string]any{"url": src, "skip_backup": *skipBackup}
	if *database != "" {
		body["database"] = *database
	}
	if err := c.doJSON("POST", base, body, &started); err != nil {
		return err
	}
	id := started.Running.ID
	sayf("import %s from %s started\n", id, started.Running.Source)
	if *nowait {
		if *asJSON {
			return c.printAnswer()
		}
		return nil
	}
	last := ""
	for deadline := time.Now().Add(4 * time.Hour); time.Now().Before(deadline); time.Sleep(importPoll) {
		var v view
		if err := c.getJSON(base, &v); err != nil {
			return err
		}
		if v.Running != nil && v.Running.ID == id {
			if line := v.Running.Status + " " + v.Running.Reason; line != last {
				say(importLine(*v.Running))
				last = line
			}
			continue
		}
		for _, r := range v.Runs {
			if r.ID != id {
				continue
			}
			say(importLine(r))
			for _, t := range r.Tables {
				mark := ""
				if t.Source != t.Target {
					mark = "  ≠"
				}
				sayf("  %-40s %10s %10s%s\n", t.Name, countStr(t.Source), countStr(t.Target), mark)
			}
			if r.Status != "succeeded" {
				if r.Log != "" {
					fmt.Fprintln(os.Stderr, r.Log)
				}
				return fmt.Errorf("import %s %s", id, r.Status)
			}
			if *asJSON {
				return printJSON(r)
			}
			return nil
		}
	}
	return fmt.Errorf("import %s still running; see the database's Backups tab", id)
}

func countStr(n int64) string {
	if n < 0 {
		return "-"
	}
	return fmt.Sprint(n)
}

// importLine is one import in a line.
func importLine(r cliImportRun) string {
	s := fmt.Sprintf("%s  %-10s from %s by %s", r.Started.Local().Format(time.DateTime), r.Status, r.Source, r.By)
	if r.Into != "" {
		s += " into " + r.Into
	}
	if len(r.Tables) > 0 {
		s += fmt.Sprintf(", %d tables", len(r.Tables))
	}
	if r.Mismatched > 0 {
		s += fmt.Sprintf(" (%d differ)", r.Mismatched)
	}
	if r.Reason != "" {
		s += ": " + r.Reason
	}
	return s
}
