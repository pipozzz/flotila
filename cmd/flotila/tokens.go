package main

import (
	"cmp"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// cliToken is a token as GET …/tokens and /api/tokens/unused return it.
type cliToken struct {
	User      string        `json:"user"`
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Created   time.Time     `json:"created"`
	LastUsed  time.Time     `json:"last_used"`
	ExpiresAt time.Time     `json:"expires_at"`
	Projects  []string      `json:"projects"`
	Role      string        `json:"role"`
	AllowIPs  []string      `json:"allow_ips"`
	Scopes    []string      `json:"scopes"`
	IdleDays  int           `json:"idle_days"`
	Expired   bool          `json:"expired"`
	Usage     cliTokenUsage `json:"usage"`
}

// cliTokenUsage is a token's usage report (GET /api/tokens/{id}/usage).
type cliTokenUsage struct {
	UsedCount         int      `json:"used_count"`
	GrantedCount      int      `json:"granted_count"`
	GrantedScopes     []string `json:"granted_scopes"`
	UsedScopes        []string `json:"used_scopes"`
	GrantedProjects   []string `json:"granted_projects"`
	UsedProjects      []string `json:"used_projects"`
	HistoryDays       int      `json:"history_days"`
	SuggestedScopes   []string `json:"suggested_scopes"`
	SuggestedProjects []string `json:"suggested_projects"`
	Note              string   `json:"note"`
}

// usageText: "uses 2 of 7 scopes" (the token's scopes, or all seven).
func (u cliTokenUsage) usageText() string {
	return fmt.Sprintf("uses %d of %d scopes", u.UsedCount, u.GrantedCount)
}

func (u cliTokenUsage) suggestion() string {
	var out []string
	if len(u.SuggestedScopes) > 0 {
		out = append(out, "scopes "+strings.Join(u.SuggestedScopes, ","))
	}
	if len(u.SuggestedProjects) > 0 {
		out = append(out, "projects "+strings.Join(u.SuggestedProjects, ","))
	}
	if len(out) == 0 {
		return "-"
	}
	return strings.Join(out, "; ")
}

// narrowBody: the PATCH that narrows a token to its suggestion.
func (u cliTokenUsage) narrowBody() map[string]any {
	body := map[string]any{}
	if len(u.SuggestedScopes) > 0 {
		body["scopes"] = u.SuggestedScopes
	}
	if len(u.SuggestedProjects) > 0 {
		body["projects"] = u.SuggestedProjects
	}
	return body
}

func orAll(v []string, all string) string {
	if len(v) == 0 {
		return all
	}
	return strings.Join(v, ",")
}

func dayOr(t time.Time, none string) string {
	if t.IsZero() {
		return none
	}
	return t.Local().Format("2006-01-02 15:04")
}

// cmdTokens: flotila tokens [create NAME | allow ID | revoke ID | unused |
// usage [ID] | narrow ID]: API tokens
// (your own, or a user's with -u for admins).
func cmdTokens(args []string) error {
	fs := flag.NewFlagSet("tokens", flag.ContinueOnError)
	user := fs.String("u", "", "another user's tokens (admin)")
	expires := fs.String("expires", "", "create: lifetime, e.g. 90d or 12h (required when the cluster sets a maximum)")
	projects := fs.String("projects", "", "create, narrow: limit to these projects (comma-separated)")
	role := fs.String("role", "", "create: at most this role (viewer, deployer, admin)")
	allowIP := fs.String("allow-ip", "", "create, allow: only from these addresses or CIDRs (comma-separated; allow without it: anywhere)")
	scope := fs.String("scope", "", "create, narrow: only for this work (comma-separated: read, deploy, env, logs, exec, addons, admin)")
	days := fs.Int("days", 30, "unused: idle for at least this many days")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/me/tokens"
	if *user != "" {
		base = "/api/users/" + url.PathEscape(*user) + "/tokens"
	}
	now := time.Now()
	switch {
	case len(pos) == 0 || (len(pos) == 1 && pos[0] == "list"):
		var list []cliToken
		if err := c.getJSON(base, &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no tokens: flotila tokens create NAME [-expires 90d]")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tCREATED\tLAST USED\tEXPIRES\tLIMITS")
		for _, t := range list {
			exp := dayOr(t.ExpiresAt, "never")
			if !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt) {
				exp += " (expired)"
			}
			var lim []string
			if len(t.Projects) > 0 {
				lim = append(lim, "only "+strings.Join(t.Projects, ","))
			}
			if t.Role != "" {
				lim = append(lim, "at most "+t.Role)
			}
			if len(t.AllowIPs) > 0 {
				lim = append(lim, "from "+strings.Join(t.AllowIPs, ","))
			}
			if len(t.Scopes) > 0 {
				lim = append(lim, "scopes "+strings.Join(t.Scopes, ","))
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, dayOr(t.Created, ""), dayOr(t.LastUsed, "never"), exp, strings.Join(lim, "; "))
		}
		return tw.Flush()
	case len(pos) == 2 && pos[0] == "create":
		body := map[string]any{"name": pos[1]}
		if *expires != "" {
			body["expires_in"] = *expires
		}
		if *projects != "" {
			body["projects"] = strings.Split(*projects, ",")
		}
		if *role != "" {
			body["role"] = *role
		}
		if *allowIP != "" {
			body["allow_ips"] = splitList(*allowIP)
		}
		if *scope != "" {
			body["scopes"] = splitList(*scope)
		}
		var out struct {
			Token     string    `json:"token"`
			ID        string    `json:"id"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err := c.doJSON("POST", base, body, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Println(out.Token)
		fmt.Fprintf(os.Stderr, "\nToken %s (%s), expires %s. Shown only now.\n", pos[1], out.ID, dayOr(out.ExpiresAt, "never"))
		return nil
	case len(pos) == 2 && pos[0] == "allow":
		var out cliToken
		if err := c.doJSON("PATCH", base+"/"+url.PathEscape(pos[1]), map[string]any{"allow_ips": splitList(*allowIP)}, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(out.AllowIPs) == 0 {
			fmt.Printf("token %s: usable from anywhere\n", pos[1])
		} else {
			fmt.Printf("token %s: only from %s\n", pos[1], strings.Join(out.AllowIPs, ", "))
		}
		return nil
	case len(pos) == 2 && pos[0] == "revoke":
		if _, _, err := c.do("DELETE", base+"/"+url.PathEscape(pos[1]), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("revoked token %s\n", pos[1])
		return nil
	case len(pos) == 1 && pos[0] == "unused":
		var list []cliToken
		if err := c.getJSON(fmt.Sprintf("/api/tokens/unused?days=%d", *days), &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Printf("no token has been idle for %d days\n", *days)
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "USER\tID\tNAME\tLAST USED\tIDLE\tEXPIRES")
		for _, t := range list {
			exp := dayOr(t.ExpiresAt, "never")
			if t.Expired {
				exp += " (expired)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%dd\t%s\n", t.User, t.ID, t.Name, dayOr(t.LastUsed, "never"), t.IdleDays, exp)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Println("\nrevoke with: flotila tokens -u USER revoke ID")
		return nil
	case len(pos) == 1 && pos[0] == "usage":
		var list []cliToken
		if err := c.getJSON(base, &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tUSES\tSCOPES USED\tPROJECTS USED\tSUGGESTED")
		for _, t := range list {
			u := t.Usage
			sug := u.suggestion()
			if sug == "-" && u.Note != "" {
				sug = "- (" + u.Note + ")"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, u.usageText(), orAll(u.UsedScopes, "-"), orAll(u.UsedProjects, "-"), sug)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Println("\nnarrow a token to its suggestion: flotila tokens narrow ID")
		return nil
	case len(pos) == 2 && pos[0] == "usage":
		var out struct {
			User  string        `json:"user"`
			Token cliToken      `json:"token"`
			Usage cliTokenUsage `json:"usage"`
		}
		if err := c.getJSON("/api/tokens/"+url.PathEscape(pos[1])+"/usage", &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		u := out.Usage
		fmt.Printf("token %s (%s) of %s: %s, %d days of history\n", out.Token.Name, out.Token.ID, out.User, u.usageText(), u.HistoryDays)
		fmt.Printf("  scopes:   granted %s, used %s\n", orAll(u.GrantedScopes, "all"), orAll(u.UsedScopes, "none"))
		fmt.Printf("  projects: granted %s, used %s\n", orAll(u.GrantedProjects, "all"), orAll(u.UsedProjects, "none"))
		if s := u.suggestion(); s != "-" {
			fmt.Printf("  suggested: %s (flotila tokens narrow %s)\n", s, out.Token.ID)
		} else if u.Note != "" {
			fmt.Printf("  no suggestion: %s\n", u.Note)
		}
		return nil
	case len(pos) == 2 && pos[0] == "narrow":
		body := map[string]any{}
		if *scope != "" {
			body["scopes"] = splitList(*scope)
		}
		if *projects != "" {
			body["projects"] = splitList(*projects)
		}
		if len(body) == 0 {
			var out struct {
				Usage cliTokenUsage `json:"usage"`
			}
			if err := c.getJSON("/api/tokens/"+url.PathEscape(pos[1])+"/usage", &out); err != nil {
				return err
			}
			if body = out.Usage.narrowBody(); len(body) == 0 {
				return fmt.Errorf("token %s: nothing to narrow (%s); name -scope or -projects", pos[1], cmp.Or(out.Usage.Note, "no suggestion"))
			}
		}
		var out cliToken
		if err := c.doJSON("PATCH", base+"/"+url.PathEscape(pos[1]), body, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("token %s: scopes %s, projects %s\n", pos[1], orAll(out.Scopes, "all"), orAll(out.Projects, "all"))
		return nil
	}
	return usagef("tokens: want nothing (list), create NAME, allow ID, revoke ID, unused, usage [ID] or narrow ID")
}

// splitList: comma-separated values without blanks (never nil).
func splitList(v string) []string {
	out := []string{}
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
