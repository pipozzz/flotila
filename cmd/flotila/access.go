package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

type cliAccess struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Target     string    `json:"target"`
	Minutes    int       `json:"minutes"`
	User       string    `json:"user"`
	Project    string    `json:"project"`
	Role       string    `json:"role"`
	Hours      int       `json:"hours"`
	Reason     string    `json:"reason"`
	BreakGlass bool      `json:"break_glass"`
	State      string    `json:"state"`
	Created    time.Time `json:"created"`
	DecidedBy  string    `json:"decided_by"`
	Note       string    `json:"note"`
	Until      time.Time `json:"until"`
	CanDecide  bool      `json:"can_decide"`
}

// cmdAccess: just-in-time access.
//
//	flotila access [-all]                       requests (yours and those you decide)
//	flotila access request -p PROJECT -role admin -for 2h -reason "…" [-break-glass]
//	flotila access approve|reject|revoke|cancel ID [-m NOTE]
//	flotila access review [-p PROJECT] [-csv] [-flag F] [-attest [-m NOTE]]
func cmdAccess(args []string) error {
	if len(args) > 0 && args[0] == "review" {
		return cmdAccessReview(args[1:])
	}
	fs := flag.NewFlagSet("access", flag.ContinueOnError)
	all := fs.Bool("all", false, "also finished requests (30 days)")
	project := fs.String("p", "", "project (request)")
	role := fs.String("role", "admin", "role to ask for: deployer or admin (request)")
	dur := fs.Duration("for", time.Hour, "how long, whole hours (request)")
	reason := fs.String("reason", "", "why (request)")
	breakGlass := fs.Bool("break-glass", false, "approve it yourself where the project allows it; notified (request)")
	note := fs.String("m", "", "a note for approve or reject")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		var out struct {
			Requests []cliAccess `json:"requests"`
		}
		if err := c.getJSON("/api/access", &out); err != nil {
			return err
		}
		if *asJSON {
			return printFiltered(c.last, "requests", func(r map[string]any) bool {
				return *all || r["state"] == "pending" || r["state"] == "approved"
			})
		}
		n := 0
		for _, a := range out.Requests {
			if !*all && a.State != "pending" && a.State != "approved" {
				continue
			}
			n++
			line := fmt.Sprintf("%s  %-9s %s as %s in %s for %dh", a.ID, a.State, a.User, a.Role, a.Project, a.Hours)
			if a.Kind == "session" {
				line = fmt.Sprintf("%s  %-9s %s: sessions in %s for %d min", a.ID, a.State, a.User, a.Target, a.Minutes)
			}
			if a.State == "approved" {
				line += ", until " + a.Until.Local().Format("2006-01-02 15:04")
			}
			if a.BreakGlass {
				line += " (break glass)"
			}
			if a.CanDecide {
				line += "  [you decide]"
			}
			fmt.Println(line)
			fmt.Printf("    %s\n", a.Reason)
			if a.DecidedBy != "" && !a.BreakGlass {
				d := "    " + a.DecidedBy
				if a.Note != "" {
					d += ": " + a.Note
				}
				fmt.Println(d)
			}
		}
		if n == 0 {
			fmt.Println("no access requests")
		}
		return nil
	case len(pos) == 1 && pos[0] == "request":
		if *project == "" || strings.TrimSpace(*reason) == "" {
			return usagef("access request: -p PROJECT and -reason are needed")
		}
		hours := int((*dur + time.Hour - 1) / time.Hour)
		var a cliAccess
		if err := c.doJSON("POST", "/api/access", map[string]any{"project": *project, "role": *role, "hours": hours,
			"reason": *reason, "break_glass": *breakGlass}, &a); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if a.State == "approved" {
			fmt.Printf("%s: %s in %s until %s (break glass: notified)\n", a.ID, a.Role, a.Project, a.Until.Local().Format("2006-01-02 15:04"))
		} else {
			fmt.Printf("%s: asked for %s in %s for %dh; an admin of the project approves it\n", a.ID, a.Role, a.Project, a.Hours)
		}
		return nil
	case len(pos) == 2 && (pos[0] == "approve" || pos[0] == "reject" || pos[0] == "revoke" || pos[0] == "cancel"):
		var a cliAccess
		if err := c.doJSON("POST", "/api/access/"+url.PathEscape(pos[1])+"/"+pos[0], map[string]any{"note": *note}, &a); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if a.Kind == "session" {
			fmt.Printf("%s: %s: sessions in %s: %s\n", a.ID, a.User, a.Target, a.State)
		} else {
			fmt.Printf("%s: %s as %s in %s: %s\n", a.ID, a.User, a.Role, a.Project, a.State)
		}
		return nil
	}
	return usagef("access: want nothing (list), request, review, or approve|reject|revoke|cancel ID")
}

type cliAccessRow struct {
	Kind     string    `json:"kind"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	Via      []string  `json:"via"`
	Owner    string    `json:"owner"`
	LastUsed time.Time `json:"last_used"`
	Expires  time.Time `json:"expires"`
	Flags    []string  `json:"flags"`
}

type cliAttestation struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

// cmdAccessReview: who has access to a project, flagged; -csv prints the
// export, -attest marks it as reviewed.
func cmdAccessReview(args []string) error {
	fs := flag.NewFlagSet("access review", flag.ContinueOnError)
	project := fs.String("p", "", "project (default: the linked one)")
	csvOut := fs.Bool("csv", false, "print the review as CSV")
	only := fs.String("flag", "", "only rows with this flag (admin, unused_90d, never_expires, no_2fa, broad, disabled, sso_managed, expired)")
	attest := fs.Bool("attest", false, "mark the project's access as reviewed")
	note := fs.String("m", "", "a note for -attest")
	asJSON := jsonFlag(fs)
	if _, err := parseInterleaved(fs, args); err != nil {
		return err
	}
	if *project == "" {
		if l, _ := findLink(); l.Project != "" {
			*project = l.Project
		}
	}
	if *project == "" {
		return usagef("access review: -p PROJECT is needed (or run it in a linked directory)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/projects/" + url.PathEscape(*project) + "/access-review"
	if *attest {
		var out struct {
			LastReview cliAttestation `json:"last_review"`
		}
		if err := c.doJSON("POST", base+"/attest", map[string]any{"note": *note}, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s: marked as reviewed by %s at %s\n", *project, out.LastReview.By, out.LastReview.At.Local().Format("2006-01-02 15:04"))
		return nil
	}
	if *csvOut {
		b, _, err := c.do("GET", base+"?format=csv", nil)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	}
	var rev struct {
		Rows       []cliAccessRow  `json:"rows"`
		Counts     map[string]int  `json:"counts"`
		LastReview *cliAttestation `json:"last_review"`
		EveryDays  int             `json:"every_days"`
		Overdue    bool            `json:"overdue"`
	}
	if err := c.getJSON(base, &rev); err != nil {
		return err
	}
	if *asJSON {
		return printFiltered(c.last, "rows", func(r map[string]any) bool {
			flags, _ := r["flags"].([]any)
			return *only == "" || slices.Contains(flags, any(*only))
		})
	}
	last := "never reviewed"
	if rev.LastReview != nil {
		last = fmt.Sprintf("last reviewed %s by %s", rev.LastReview.At.Local().Format("2006-01-02"), rev.LastReview.By)
	}
	if rev.Overdue {
		last += " (overdue)"
	}
	fmt.Printf("%s: %d principals, %s\n", *project, len(rev.Rows), last)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tNAME\tROLE\tHOW\tLAST USED\tFLAGS")
	for _, r := range rev.Rows {
		if *only != "" && !slices.Contains(r.Flags, *only) {
			continue
		}
		used := "-"
		if !r.LastUsed.IsZero() {
			used = r.LastUsed.Local().Format("2006-01-02")
		}
		name := r.Name
		if r.Kind == "token" && r.Owner != "" {
			name = r.Owner + "/" + r.Name
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Kind, name, r.Role, strings.Join(r.Via, "; "), used, strings.Join(r.Flags, " "))
	}
	return tw.Flush()
}
