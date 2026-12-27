package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
)

// cmdDBUsers: flotila addon users [list] DB lists the database's users (per
// link and made by hand); create DB NAME [-role R] [-schema S]
// [-rotate-with-db], rotate DB NAME and delete DB NAME manage the ones
// made by hand (the password is printed once).
func cmdDBUsers(args []string) error {
	fs := flag.NewFlagSet("addon users", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	role := fs.String("role", "readonly", "readonly, readwrite or owner")
	schema := fs.String("schema", "", "postgres: limit the user to this schema (default public)")
	withDB := fs.Bool("rotate-with-db", false, "the database's password rotation rotates this user too")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	sub := "list"
	if len(pos) > 0 && (pos[0] == "list" || pos[0] == "create" || pos[0] == "rotate" || pos[0] == "delete") {
		sub, pos = pos[0], pos[1:]
	}
	want := 2
	if sub == "list" {
		want = 1
	}
	if len(pos) != want {
		return errors.New("addon users: want [list] DB, create DB NAME [-role R] [-schema S] [-rotate-with-db], rotate DB NAME or delete DB NAME")
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(id) + "/users"
	type user struct {
		App          string `json:"app"`
		User         string `json:"user"`
		Role         string `json:"role"`
		Schema       string `json:"schema"`
		Manual       bool   `json:"manual"`
		RotateWithDB bool   `json:"rotate_with_addon"`
		By           string `json:"by"`
	}
	var made struct {
		User       user              `json:"user"`
		Password   string            `json:"password"`
		Connection map[string]string `json:"connection"`
	}
	switch sub {
	case "list":
		var out struct {
			Supported  bool   `json:"supported"`
			SharedUser string `json:"shared_user"`
			Users      []user `json:"users"`
		}
		raw, _, err := c.do("GET", base, nil)
		if err != nil {
			return err
		}
		if *asJSON {
			fmt.Println(string(raw))
			return nil
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		if !out.Supported {
			return errors.New("this database has no users of its own (postgres, mysql and mariadb do)")
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "USER\tROLE\tSCOPE\tFOR")
		fmt.Fprintf(tw, "%s\towner\t\tlinks without a role (shared)\n", out.SharedUser)
		for _, u := range out.Users {
			who := "app " + u.App
			if u.Manual {
				who = "made by " + u.By
				if u.RotateWithDB {
					who += ", rotates with the database"
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", u.User, u.Role, u.Schema, who)
		}
		return tw.Flush()
	case "create":
		body := map[string]any{"user": pos[1], "role": *role, "rotate_with_addon": *withDB}
		if *schema != "" {
			body["schema"] = *schema
		}
		if err := c.doJSON("POST", base, body, &made); err != nil {
			return err
		}
	case "rotate":
		if err := c.doJSON("POST", base+"/"+url.PathEscape(pos[1])+"/rotate", nil, &made); err != nil {
			return err
		}
	case "delete":
		if _, _, err := c.do("DELETE", base+"/"+url.PathEscape(pos[1]), nil); err != nil {
			return err
		}
		fmt.Printf("dropped %s of %s (its sessions ended)\n", pos[1], id)
		return nil
	}
	if *asJSON {
		b, _ := json.MarshalIndent(made, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("user      %s (%s)\npassword  %s\n", made.User.User, made.User.Role, made.Password)
	if u := made.Connection["url"]; u != "" {
		fmt.Printf("url       %s\n", u)
	}
	fmt.Fprintln(os.Stderr, "the password is shown only now; from your machine: flotila proxy "+strings.ReplaceAll(id, "--", "/"))
	return nil
}
