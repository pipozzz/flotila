package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
)

type cliBinding struct {
	Project string `json:"project"`
	Role    string `json:"role"`
}

// cliUser is a user as GET /api/users returns it.
type cliUser struct {
	Name     string       `json:"name"`
	Role     string       `json:"role"`
	Tokens   int          `json:"tokens"`
	Projects []string     `json:"projects"`
	TOTP     bool         `json:"totp"`
	Passkeys int          `json:"passkeys"`
	Bindings []cliBinding `json:"bindings"`
	Teams    []string     `json:"teams"`
	Disabled bool         `json:"disabled"`
}

func bindingText(bs []cliBinding) string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Role+" in "+b.Project)
	}
	return orDash(strings.Join(out, ", "))
}

// cmdUsers: flotila users [list] | role USER ROLE | disable|enable|delete
// USER (admin). People join with flotila invites.
func cmdUsers(args []string) error {
	fs := flag.NewFlagSet("users", flag.ContinueOnError)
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
		var list []cliUser
		if err := c.getJSON("/api/users", &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no users: flotila invites create admin")
			return nil
		}
		tw := newTable(os.Stdout)
		fmt.Fprintln(tw, "USER\tROLE\tPROJECTS\tIN PROJECTS\tTEAMS\tSECOND FACTOR\tTOKENS")
		for _, u := range list {
			name, factor := u.Name, "no"
			if u.Disabled {
				name += " (disabled)"
			}
			if u.TOTP || u.Passkeys > 0 {
				factor = "yes"
			}
			projects := "all"
			if len(u.Projects) > 0 {
				projects = strings.Join(u.Projects, ", ")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n", name, u.Role, projects, bindingText(u.Bindings), orDash(strings.Join(u.Teams, ", ")), factor, u.Tokens)
		}
		return tw.Flush()
	}
	if len(pos) < 2 || len(pos) != map[string]int{"role": 3, "disable": 2, "enable": 2, "delete": 2}[pos[0]] {
		return errArgs
	}
	user, done := pos[1], ""
	path := "/api/users/" + url.PathEscape(user)
	var body map[string]any
	switch pos[0] {
	case "role":
		body, done = map[string]any{"role": pos[2]}, user+" is "+pos[2]
	case "disable":
		body, done = map[string]any{"disabled": true}, user+" disabled: cannot sign in, tokens do not work"
	case "enable":
		body, done = map[string]any{"disabled": false}, user+" enabled"
	case "delete":
		if !*yes && !confirmPrompt("Delete the account "+user+" and its tokens?") {
			return errors.New("not deleted")
		}
		if _, _, err := c.do("DELETE", path, nil); err != nil {
			return err
		}
		done = user + " deleted"
	}
	if body != nil {
		// A PUT makes a missing user: a typo must not.
		var list []cliUser
		if err := c.getJSON("/api/users", &list); err != nil {
			return err
		}
		if !slices.ContainsFunc(list, func(u cliUser) bool { return u.Name == user }) {
			return fmt.Errorf("no user %q (new people: flotila invites create ROLE)", user)
		}
		if err := c.doJSON("PUT", path, body, nil); err != nil {
			return err
		}
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Println(done)
	return nil
}

// cliTeam is a team as GET /api/teams returns it and PUT takes it.
type cliTeam struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Members     []string     `json:"members"`
	Bindings    []cliBinding `json:"bindings"`
	SCIM        string       `json:"scim,omitempty"`
}

// cmdTeams: flotila teams [list] | add|remove TEAM USER... | role TEAM
// PROJECT ROLE|none | delete TEAM (admin). add makes the team.
func cmdTeams(args []string) error {
	fs := flag.NewFlagSet("teams", flag.ContinueOnError)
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
	var list []cliTeam
	if err := c.getJSON("/api/teams", &list); err != nil {
		return err
	}
	if len(pos) == 0 || len(pos) == 1 && pos[0] == "list" {
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no teams: flotila teams add TEAM USER...")
			return nil
		}
		tw := newTable(os.Stdout)
		fmt.Fprintln(tw, "TEAM\tMEMBERS\tROLES")
		for _, t := range list {
			name := t.Name
			if t.SCIM != "" {
				name += " (from " + t.SCIM + ")"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", name, orDash(strings.Join(t.Members, ", ")), bindingText(t.Bindings))
		}
		return tw.Flush()
	}
	if len(pos) < 2 {
		return errArgs
	}
	path := "/api/teams/" + url.PathEscape(pos[1])
	i := slices.IndexFunc(list, func(t cliTeam) bool { return t.Name == pos[1] })
	t := cliTeam{Name: pos[1], Members: []string{}, Bindings: []cliBinding{}}
	if i >= 0 {
		t = list[i]
	} else if pos[0] != "add" {
		return fmt.Errorf("no team %q", pos[1])
	}
	if t.SCIM != "" && (pos[0] == "add" || pos[0] == "remove") {
		return fmt.Errorf("%s comes from %s: its identity provider sets the members", t.Name, t.SCIM)
	}
	switch {
	case pos[0] == "add" && len(pos) > 2:
		t.Members = slices.Compact(slices.Sorted(slices.Values(append(t.Members, pos[2:]...))))
	case pos[0] == "remove" && len(pos) > 2:
		for _, m := range pos[2:] {
			if !slices.Contains(t.Members, m) {
				return fmt.Errorf("%s is not in %s", m, t.Name)
			}
		}
		t.Members = slices.DeleteFunc(t.Members, func(m string) bool { return slices.Contains(pos[2:], m) })
	case pos[0] == "role" && len(pos) == 4:
		t.Bindings = slices.DeleteFunc(t.Bindings, func(b cliBinding) bool { return b.Project == pos[2] })
		if pos[3] != "none" {
			t.Bindings = append(t.Bindings, cliBinding{Project: pos[2], Role: pos[3]})
		}
	case pos[0] == "delete" && len(pos) == 2:
		if !*yes && !confirmPrompt("Delete the team "+t.Name+"? Its members lose the roles it gives.") {
			return errors.New("not deleted")
		}
		if _, _, err := c.do("DELETE", path, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s deleted\n", t.Name)
		return nil
	default:
		return errArgs
	}
	if err := c.doJSON("PUT", path, t, nil); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("%s: members %s; %s\n", t.Name, orDash(strings.Join(t.Members, ", ")), bindingText(t.Bindings))
	return nil
}
