package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// cliInvite is an invite as GET /api/invites returns it.
type cliInvite struct {
	ID       string   `json:"id"`
	Role     string   `json:"role"`
	Projects []string `json:"projects"`
	Bindings []struct {
		Project string `json:"project"`
		Role    string `json:"role"`
	} `json:"bindings"`
	Teams      []string  `json:"teams"`
	Email      string    `json:"email"`
	Require2FA bool      `json:"require_2fa"`
	By         string    `json:"by"`
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
	Expired    bool      `json:"expired"`
}

// cmdInvites: flotila invites [create ROLE | revoke ID]: links that let
// someone make their own account (admin).
func cmdInvites(args []string) error {
	fs := flag.NewFlagSet("invites", flag.ContinueOnError)
	email := fs.String("email", "", "create: send the link to this address (through the first email channel)")
	expires := fs.String("expires", "", "create: lifetime, 1h to 30d (default 7d)")
	projects := fs.String("projects", "", "create: limit the account to these projects (comma-separated)")
	bindings := fs.String("bind", "", "create: roles in single projects, e.g. shop=admin,blog=deployer")
	teams := fs.String("teams", "", "create: teams the account joins (comma-separated)")
	twofa := fs.Bool("2fa", false, "create: the invitee must set up two-factor sign-in")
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
	case len(pos) == 0 || (len(pos) == 1 && pos[0] == "list"):
		var list []cliInvite
		if err := c.getJSON("/api/invites", &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no invites: flotila invites create ROLE [-email ADDRESS]")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tROLE\tEMAIL\tBY\tCREATED\tEXPIRES\tGRANTS")
		for _, inv := range list {
			exp := dayOr(inv.Expires, "")
			if inv.Expired {
				exp += " (expired)"
			}
			var g []string
			if len(inv.Projects) > 0 {
				g = append(g, "only "+strings.Join(inv.Projects, ","))
			}
			for _, b := range inv.Bindings {
				g = append(g, b.Role+" in "+b.Project)
			}
			if len(inv.Teams) > 0 {
				g = append(g, "teams "+strings.Join(inv.Teams, ","))
			}
			if inv.Require2FA {
				g = append(g, "2FA")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", inv.ID, inv.Role, orDash(inv.Email), inv.By, dayOr(inv.Created, ""), exp, strings.Join(g, "; "))
		}
		return tw.Flush()
	case len(pos) == 2 && pos[0] == "create":
		body := map[string]any{"role": pos[1], "require_2fa": *twofa}
		if *email != "" {
			body["email"] = *email
		}
		if *expires != "" {
			body["expires_in"] = *expires
		}
		if *projects != "" {
			body["projects"] = strings.Split(*projects, ",")
		}
		if *teams != "" {
			body["teams"] = strings.Split(*teams, ",")
		}
		if *bindings != "" {
			var bs []map[string]string
			for _, kv := range strings.Split(*bindings, ",") {
				p, r, ok := strings.Cut(kv, "=")
				if !ok {
					return usagef("-bind %q: PROJECT=ROLE", kv)
				}
				bs = append(bs, map[string]string{"project": p, "role": r})
			}
			body["bindings"] = bs
		}
		var out struct {
			Invite  cliInvite `json:"invite"`
			URL     string    `json:"url"`
			Emailed string    `json:"emailed"`
		}
		if err := c.doJSON("POST", "/api/invites", body, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Println(out.URL)
		msg := fmt.Sprintf("\nInvite %s as %s, expires %s. The link works once and is shown only now.", out.Invite.ID, out.Invite.Role, dayOr(out.Invite.Expires, ""))
		if out.Emailed != "" {
			msg += fmt.Sprintf(" Sent to %s through %s.", out.Invite.Email, out.Emailed)
		} else if out.Invite.Email != "" {
			msg += " No email channel: pass the link on yourself."
		}
		fmt.Fprintln(os.Stderr, msg)
		return nil
	case len(pos) == 2 && pos[0] == "revoke":
		if _, _, err := c.do("DELETE", "/api/invites/"+url.PathEscape(pos[1]), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("revoked invite %s\n", pos[1])
		return nil
	}
	return usagef("invites: want nothing (list), create ROLE or revoke ID")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
