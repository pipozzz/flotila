package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func selectorText(s store.Selector) string {
	var ls []string
	for k, v := range s.Labels {
		ls = append(ls, k+"="+v)
	}
	slices.Sort(ls)
	out := strings.Join(ls, ",")
	if s.Project != "" {
		out += " in " + strings.TrimSuffix(s.Project+"/"+s.Environment, "/")
	}
	return orDash(strings.TrimSpace(out))
}

// cmdRollouts: flotila rollouts [list|ID] | pause|resume|abort ID. They
// are started in the UI, by a watch or POST /api/rollouts.
func cmdRollouts(args []string) error {
	fs := flag.NewFlagSet("rollouts", flag.ContinueOnError)
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(pos) == 0 || len(pos) == 1 && pos[0] == "list" {
		var list []store.Rollout
		if err := c.getJSON("/api/rollouts", &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		return printRollouts(os.Stdout, list, time.Now())
	}
	method, path := "GET", "/api/rollouts/"
	switch {
	case len(pos) == 1:
		path += url.PathEscape(pos[0])
	case len(pos) == 2 && slices.Contains([]string{"pause", "resume", "abort"}, pos[0]):
		method, path = "POST", path+url.PathEscape(pos[1])+"/"+pos[0]
	default:
		return errArgs
	}
	var ro store.Rollout
	if err := c.doJSON(method, path, nil, &ro); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("rollout %s: %s\n", ro.ID, ro.Status)
	if ro.Message != "" {
		fmt.Println(cell(ro.Message))
	}
	tw := newTable(os.Stdout)
	fmt.Fprintln(tw, "APP\tBATCH\tSTATE\tERROR")
	for _, t := range ro.Targets {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", slashed(t.ID), t.Batch, t.Status, cell(t.Error))
	}
	return tw.Flush()
}

func printRollouts(w io.Writer, list []store.Rollout, now time.Time) error {
	if len(list) == 0 {
		fmt.Fprintln(w, "no rollouts")
		return nil
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "ROLLOUT\tSTATE\tAPPS\tFAILED\tSTARTED\tBY\tSELECTOR")
	for _, ro := range list {
		done, failed := 0, 0
		for _, t := range ro.Targets {
			switch t.Status {
			case "healthy", "unchanged":
				done++
			case "failed":
				failed++
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d\t%s\t%s\t%s\n", ro.ID, ro.Status, done, len(ro.Targets), failed, ago(ro.Created, now), cell(ro.CreatedBy), cell(selectorText(ro.Selector)))
	}
	return tw.Flush()
}

// cmdWatches: flotila watches [list] | check NAME | delete NAME.
func cmdWatches(args []string) error {
	fs := flag.NewFlagSet("watches", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "delete: do not ask")
	dry := fs.Bool("dry-run", false, "check: say what the watch would do, change nothing")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(pos) == 0 || len(pos) == 1 && pos[0] == "list" {
		var list []store.Watch
		if err := c.getJSON("/api/watches", &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		return printWatches(os.Stdout, list, time.Now())
	}
	if len(pos) != 2 {
		return errArgs
	}
	path := "/api/watches/" + url.PathEscape(pos[1])
	switch pos[0] {
	case "check":
		path += "/check"
		if *dry {
			path += "?dry_run=true"
		}
		var wt store.Watch
		if err := c.doJSON("POST", path, nil, &wt); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if wt.LastError != "" {
			fmt.Println(cell(wt.LastError))
		}
		tw := newTable(os.Stdout)
		fmt.Fprintln(tw, "APP\tIMAGE\tNEWEST\tSTATE\tDETAIL")
		for _, a := range wt.Apps {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", slashed(a.ID), cell(a.Image), cell(a.Newest), a.Status, cell(a.Detail))
		}
		return tw.Flush()
	case "delete":
		if !*yes && !confirmPrompt("Delete the image watch "+pos[1]+"?") {
			return errors.New("not deleted")
		}
		if _, _, err := c.do("DELETE", path, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s deleted\n", pos[1])
		return nil
	}
	return errArgs
}

func printWatches(w io.Writer, list []store.Watch, now time.Time) error {
	if len(list) == 0 {
		fmt.Fprintln(w, "no image watches: add one on the Watches page")
		return nil
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "WATCH\tAPPS WITH\tPOLICY\tACTION\tUPDATES\tCHECKED\tERROR")
	for _, wt := range list {
		updates, checked := 0, "-"
		for _, a := range wt.Apps {
			if a.Status == "update" {
				updates++
			}
		}
		if !wt.LastCheck.IsZero() {
			checked = ago(wt.LastCheck, now)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", wt.Name, cell(selectorText(wt.Selector)), wt.Policy, wt.Action, updates, checked, cell(wt.LastError))
	}
	return tw.Flush()
}
