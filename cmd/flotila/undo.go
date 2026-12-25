package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// undoPlan is GET /api/apps/{id}/undo.
type undoPlan struct {
	Available bool   `json:"available"`
	Code      string `json:"code"`
	Reason    string `json:"reason"`
	Action    string `json:"action"`
	Reverts   *struct {
		Seq   int       `json:"seq"`
		Time  time.Time `json:"time"`
		By    string    `json:"by"`
		Image string    `json:"image"`
	} `json:"reverts"`
	Changes []struct {
		Path, Kind, From, To string
	} `json:"changes"`
	ETag string `json:"etag"`
}

// cmdUndo: flotila undo [-a APP] [-dry-run] undoes the app's last change
// (POST /api/apps/{id}/undo with the ETag the plan was made against, so
// a change by someone else in between is never overwritten).
func cmdUndo(args []string) error {
	a := newAppFlags("undo", false)
	dry := a.fs.Bool("dry-run", false, "only show what would be undone")
	asJSON := a.fs.Bool("json", false, "print the API's answer")
	if _, err := parseInterleaved(a.fs, args); err != nil {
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
	var p undoPlan
	if err := c.getJSON(appPath(id, "/undo"), &p); err != nil {
		return err
	}
	if !p.Available {
		return errors.New(p.Reason)
	}
	if !*asJSON {
		printUndo(&p)
	}
	if *dry {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"etag": p.ETag})
	out, code, err := c.do("POST", appPath(id, "/undo"), body)
	if err != nil {
		if code == 412 {
			return fmt.Errorf("%s (HTTP 412)", apiError(out))
		}
		return err
	}
	if *asJSON {
		os.Stdout.Write(out)
		fmt.Println()
		return nil
	}
	var res struct {
		Status   string   `json:"status"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(out, &res)
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	fmt.Println("Undone:", res.Status)
	return nil
}

func printUndo(p *undoPlan) {
	if r := p.Reverts; r != nil {
		by := r.By
		if by == "" {
			by = "the platform"
		}
		fmt.Printf("Undoing deploy #%d (%s, by %s):\n", r.Seq, r.Time.Local().Format("2006-01-02 15:04"), by)
	}
	switch p.Action {
	case "pause":
		fmt.Println("  pause the app again")
		return
	case "resume":
		fmt.Println("  resume the app")
		return
	}
	for _, ch := range p.Changes {
		line := "  " + ch.Path
		switch {
		case ch.From != "" || ch.To != "":
			line += fmt.Sprintf(": %s → %s", orNone(ch.From), orNone(ch.To))
		case strings.HasPrefix(ch.Path, "env.") || strings.Contains(ch.Path, "].env."):
			line += " (" + ch.Kind + ", value not shown)"
		default:
			line += " (" + ch.Kind + ")"
		}
		fmt.Println(line)
	}
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
