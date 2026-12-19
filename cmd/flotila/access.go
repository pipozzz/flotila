package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type cliAccess struct {
	ID         string    `json:"id"`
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
func cmdAccess(args []string) error {
	fs := flag.NewFlagSet("access", flag.ContinueOnError)
	all := fs.Bool("all", false, "also finished requests (30 days)")
	project := fs.String("p", "", "project (request)")
	role := fs.String("role", "admin", "role to ask for: deployer or admin (request)")
	dur := fs.Duration("for", time.Hour, "how long, whole hours (request)")
	reason := fs.String("reason", "", "why (request)")
	breakGlass := fs.Bool("break-glass", false, "approve it yourself where the project allows it; notified (request)")
	note := fs.String("m", "", "a note for approve or reject")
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
		n := 0
		for _, a := range out.Requests {
			if !*all && a.State != "pending" && a.State != "approved" {
				continue
			}
			n++
			line := fmt.Sprintf("%s  %-9s %s as %s in %s for %dh", a.ID, a.State, a.User, a.Role, a.Project, a.Hours)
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
			return errors.New("access request: -p PROJECT and -reason are needed")
		}
		hours := int((*dur + time.Hour - 1) / time.Hour)
		var a cliAccess
		if err := c.doJSON("POST", "/api/access", map[string]any{"project": *project, "role": *role, "hours": hours,
			"reason": *reason, "break_glass": *breakGlass}, &a); err != nil {
			return err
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
		fmt.Printf("%s: %s as %s in %s: %s\n", a.ID, a.User, a.Role, a.Project, a.State)
		return nil
	}
	return errors.New("access: want nothing (list), request, or approve|reject|revoke|cancel ID")
}
