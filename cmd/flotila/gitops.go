package main

import (
	"flag"
	"fmt"
	"net/url"
	"time"
)

// cliGitOps is the part of GET /api/projects/{project}/gitops the CLI
// prints.
type cliGitOps struct {
	Project string `json:"project"`
	Config  *struct {
		Repo, Branch, Path, GitHub, Git, URL, Mode, Role, Interval string
		Prune                                                      bool
		SelfHeal                                                   bool `json:"self_heal"`
		Paused                                                     bool
	} `json:"config"`
	Status    string    `json:"status"`
	Error     string    `json:"error"`
	Checked   time.Time `json:"checked"`
	NextCheck time.Time `json:"next_check"`
	Commit    string    `json:"commit"`
	AppliedAt time.Time `json:"applied_at"`
	Plan      *struct {
		Changes []struct {
			Kind, ID, Action, Error, Approval string
			Fields                            []string
			Done                              bool
		} `json:"changes"`
		Notes []string `json:"notes"`
	} `json:"plan"`
	Runs []struct {
		Time                      time.Time
		By, Result, Commit, Error string
		Changes                   int
	} `json:"runs"`
}

// cmdGitOps: flotila gitops PROJECT shows the project's sync; flotila
// gitops PROJECT sync [-apply] checks now.
func cmdGitOps(args []string) error {
	fs := flag.NewFlagSet("gitops", flag.ContinueOnError)
	apply := fs.Bool("apply", false, "sync: also apply drift (admin, mode apply)")
	runs := fs.Int("runs", 5, "how many recent runs to show")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 || len(pos) > 2 || (len(pos) == 2 && pos[1] != "sync") {
		return usagef("gitops: want PROJECT or PROJECT sync [-apply]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/projects/" + url.PathEscape(pos[0]) + "/gitops"
	var g cliGitOps
	if len(pos) == 2 {
		q := ""
		if *apply {
			q = "?apply=true"
		}
		if err := c.doJSON("POST", path+"/sync"+q, nil, &g); err != nil {
			return err
		}
	} else if err := c.getJSON(path, &g); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	if g.Config == nil {
		fmt.Printf("%s does not follow a file in git (set it up in the project's settings or PUT %s)\n", g.Project, path)
		return nil
	}
	cf := g.Config
	src := cf.URL
	if src == "" {
		src = fmt.Sprintf("%s %s:%s", cf.Repo, cf.Branch, cf.Path)
	}
	fmt.Printf("%s follows %s (mode %s, role %s", g.Project, src, cf.Mode, cf.Role)
	if cf.SelfHeal {
		fmt.Print(", self heal")
	}
	if cf.Prune {
		fmt.Print(", prune")
	}
	if cf.Paused {
		fmt.Print(", paused")
	}
	fmt.Println(")")
	at := ""
	if len(g.Commit) >= 7 {
		at = " at " + g.Commit[:7]
	}
	fmt.Printf("status: %s%s", g.Status, at)
	if !g.Checked.IsZero() {
		fmt.Printf(", checked %s", g.Checked.Local().Format("2006-01-02 15:04:05"))
	}
	if !g.NextCheck.IsZero() {
		fmt.Printf(", next %s", g.NextCheck.Local().Format("15:04:05"))
	}
	fmt.Println()
	if g.Error != "" {
		fmt.Println("error:", g.Error)
	}
	if g.Plan != nil && (g.Status == "drift" || g.Status == "waiting" || g.Status == "error") {
		for _, ch := range g.Plan.Changes {
			state := ""
			switch {
			case ch.Error != "":
				state = "  failed: " + ch.Error
			case ch.Approval != "":
				state = "  waits for approval " + ch.Approval
			case ch.Done:
				state = "  done"
			}
			fmt.Printf("  %-7s %-9s %s %v%s\n", ch.Action, ch.Kind, ch.ID, ch.Fields, state)
		}
		for _, n := range g.Plan.Notes {
			fmt.Println("  note:", n)
		}
	}
	for i, r := range g.Runs {
		if i >= *runs {
			break
		}
		line := fmt.Sprintf("  %s  %-8s %d changes (%s)", r.Time.Local().Format("2006-01-02 15:04"), r.Result, r.Changes, r.By)
		if r.Error != "" {
			line += ": " + r.Error
		}
		fmt.Println(line)
	}
	return nil
}
