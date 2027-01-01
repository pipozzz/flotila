package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// cliCheck is an uptime check as GET /api/checks returns it.
type cliCheck struct {
	ID      string             `json:"id"`
	Project string             `json:"project"`
	Name    string             `json:"name"`
	Type    string             `json:"type"`
	Target  string             `json:"target"`
	Status  string             `json:"status"` // up | down | paused | pending
	Since   time.Time          `json:"since"`
	Uptime  map[string]float64 `json:"uptime"`
	AvgMS   *float64           `json:"avg_ms"`
	Last    *cliCheckResult    `json:"last"`
}

type cliCheckResult struct {
	OK    bool   `json:"ok"`
	MS    int    `json:"ms"`
	Error string `json:"error"`
}

// checkID turns project/name (or an ID) into an ID.
func checkID(s string) (string, error) {
	if p, n, ok := strings.Cut(s, "/"); ok && p != "" && n != "" && !strings.Contains(n, "/") {
		return p + app.Sep + n, nil
	}
	if p, n, ok := strings.Cut(s, app.Sep); ok && p != "" && n != "" {
		return s, nil
	}
	return "", usagef("%q: give project/check", s)
}

// cmdChecks: flotila checks [list] [-p PROJECT] | run|pause|resume|delete
// PROJECT/CHECK. New and changed checks go through flotila.yaml.
func cmdChecks(args []string) error {
	fs := flag.NewFlagSet("checks", flag.ContinueOnError)
	project := fs.String("p", "", "list: only this project's checks")
	yes := fs.Bool("yes", false, "delete: do not ask")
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
		var list []json.RawMessage
		if err := c.getJSON("/api/checks", &list); err != nil {
			return err
		}
		keep, checks := []json.RawMessage{}, []cliCheck{}
		for _, raw := range list {
			var x cliCheck
			if err := json.Unmarshal(raw, &x); err != nil {
				return err
			}
			if *project == "" || x.Project == *project {
				keep, checks = append(keep, raw), append(checks, x)
			}
		}
		if *asJSON {
			return printJSON(keep)
		}
		return printChecks(os.Stdout, checks, time.Now())
	}
	if len(pos) != 2 {
		return errArgs
	}
	id, err := checkID(pos[1])
	if err != nil {
		return err
	}
	path := "/api/checks/" + url.PathEscape(id)
	switch pos[0] {
	case "run":
		var res cliCheckResult
		if err := c.doJSON("POST", path+"/run", nil, &res); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if !res.OK {
			return fmt.Errorf("%s is down: %s", slashed(id), cell(res.Error))
		}
		fmt.Printf("%s is up (%d ms)\n", slashed(id), res.MS)
		return nil
	case "pause", "resume":
		// The API takes the whole check; secrets it does not return are
		// kept when they come back empty.
		var x map[string]any
		if err := c.getJSON(path, &x); err != nil {
			return err
		}
		x["paused"] = pos[0] == "pause"
		if err := c.doJSON("PUT", path, x, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s %sd\n", slashed(id), pos[0])
		return nil
	case "delete":
		if !*yes && !confirmPrompt("Delete the check "+slashed(id)+" and its history?") {
			return errors.New("not deleted")
		}
		if _, _, err := c.do("DELETE", path, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s deleted\n", slashed(id))
		return nil
	}
	return errArgs
}

func printChecks(w io.Writer, list []cliCheck, now time.Time) error {
	if len(list) == 0 {
		fmt.Fprintln(w, "no uptime checks: add them under checks in flotila.yaml, or on the Uptime page")
		return nil
	}
	up := func(x cliCheck, span string) string {
		if v, ok := x.Uptime[span]; ok {
			return fmt.Sprintf("%.2f%%", v)
		}
		return "-"
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "CHECK\tSTATE\tSINCE\t24H\t30D\tAVG\tTARGET")
	var down []string
	for _, x := range list {
		since, avg := "-", "-"
		if !x.Since.IsZero() {
			since = ago(x.Since, now)
		}
		if x.AvgMS != nil {
			avg = fmt.Sprintf("%.0f ms", *x.AvgMS)
		}
		target := x.Target
		if x.Type != "http" {
			target = strings.TrimSpace(x.Type + " " + target)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", cell(slashed(x.ID)), x.Status, since, up(x, "24h"), up(x, "30d"), avg, cell(target))
		if x.Status == "down" && x.Last != nil && x.Last.Error != "" {
			down = append(down, slashed(x.ID)+": "+cell(x.Last.Error))
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, d := range down {
		fmt.Fprintln(w, d)
	}
	return nil
}
