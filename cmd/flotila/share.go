package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

const shareUsage = `usage: flotila share logs [-a APP | -p P [-e E]] [-service S] [-level L] [-q TEXT] [-trace ID] [-range 1h] [-limit 500] [options]
       flotila share trace TRACE_ID -p P [-start TIME] [options]
       flotila share deploy [-a APP] [-from N] [-to N] [options]
       flotila share error GROUP [-a APP] [options]
       flotila share list [-p P] [-json]
       flotila share revoke ID
options: -expires 24h (1h-7d) -public -title T -json`

type shareItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Project     string    `json:"project"`
	Title       string    `json:"title"`
	MembersOnly bool      `json:"members_only"`
	Public      bool      `json:"public"`
	Expired     bool      `json:"expired"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
	By          string    `json:"by"`
	Views       int       `json:"views"`
}

// cmdShare: flotila share makes a share link of logs, a trace, a deploy
// diff or an error group (a frozen, masked snapshot; docs/guide/ui.md),
// lists the caller's (or a project's) links and revokes one.
func cmdShare(args []string) error {
	if len(args) == 0 {
		return errors.New(shareUsage)
	}
	verb := args[0]
	a := newAppFlags("share", false)
	project := a.fs.String("p", "", "project (logs, trace; list: the project's links, admins)")
	env := a.fs.String("e", "", "environment (logs)")
	service := a.fs.String("service", "", "service (logs)")
	level := a.fs.String("level", "", "error, warn or info and worse (logs)")
	text := a.fs.String("q", "", "text in the line (logs)")
	trace := a.fs.String("trace", "", "lines of this trace ID (logs)")
	rng := a.fs.String("range", "1h", "15m, 1h, 6h, 24h or 7d (logs)")
	limit := a.fs.Int("limit", 500, "lines, at most 1000 (logs)")
	start := a.fs.String("start", "", "the trace's start, RFC 3339 (narrows the search)")
	from := a.fs.Int("from", 0, "deploy number to compare from (default: the one before -to)")
	to := a.fs.Int("to", 0, "deploy number (default: the latest)")
	expires := a.fs.String("expires", "24h", "how long the link works: 1h to 7d")
	public := a.fs.Bool("public", false, "anyone with the link (when an admin allows public shares); default: signed-in members of the project")
	title := a.fs.String("title", "", "the page's title (default: generated)")
	asJSON := a.fs.Bool("json", false, "print the answer as JSON")
	pos, err := parseInterleaved(a.fs, args[1:])
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	body := map[string]any{"expires_in": *expires, "members_only": !*public}
	if *title != "" {
		body["title"] = *title
	}
	switch verb {
	case "list":
		if len(pos) != 0 {
			return errors.New(shareUsage)
		}
		path := "/api/shares"
		if *project != "" {
			path = "/api/projects/" + url.PathEscape(*project) + "/shares"
		}
		if *asJSON {
			return printJSONAt(c, path)
		}
		var l struct {
			Shares []shareItem `json:"shares"`
		}
		if err := c.getJSON(path, &l); err != nil {
			return err
		}
		printShares(os.Stdout, l.Shares, time.Now())
		return nil
	case "revoke":
		if len(pos) != 1 {
			return errors.New(shareUsage)
		}
		if _, _, err := c.do("DELETE", "/api/shares/"+url.PathEscape(pos[0]), nil); err != nil {
			return err
		}
		fmt.Printf("share %s revoked\n", pos[0])
		return nil
	case "logs":
		if len(pos) != 0 {
			return errors.New(shareUsage)
		}
		q := map[string]string{"range": *rng, "limit": strconv.Itoa(*limit), "service": *service, "level": *level, "q": *text, "trace": *trace}
		p, e := *project, *env
		if p == "" {
			id, err := a.appID()
			if err != nil {
				return fmt.Errorf("%w (or -p PROJECT for the logs of a whole project)", err)
			}
			parts := strings.Split(id, "--")
			if len(parts) != 3 {
				return fmt.Errorf("app %s: give it as project/environment/name", id)
			}
			p, e, q["app"] = parts[0], parts[1], parts[2]
		} else if *a.app != "" {
			// -p with -a: the app by name, or a whole ID of that project.
			name := *a.app
			if parts := strings.Split(strings.ReplaceAll(name, "/", "--"), "--"); len(parts) == 3 {
				if parts[0] != p {
					return fmt.Errorf("app %s is not in project %s", name, p)
				}
				e, name = parts[1], parts[2]
			} else if len(parts) != 1 {
				return fmt.Errorf("app %s: give its name or project/environment/name", name)
			}
			q["app"] = name
		}
		q["environment"] = e
		for k, v := range q {
			if v == "" {
				delete(q, k)
			}
		}
		body["kind"], body["project"], body["query"] = "logs", p, q
	case "trace":
		if len(pos) != 1 || *project == "" {
			return errors.New(shareUsage)
		}
		body["kind"], body["project"], body["trace_id"] = "trace", *project, pos[0]
		if *start != "" {
			body["start"] = *start
		}
	case "deploy", "error":
		id, err := a.appID()
		if err != nil {
			return err
		}
		body["kind"], body["app"] = verb, id
		if verb == "error" {
			if len(pos) != 1 {
				return errors.New(shareUsage)
			}
			body["group"] = pos[0]
		} else {
			if len(pos) != 0 {
				return errors.New(shareUsage)
			}
			body["from"], body["to"] = *from, *to
		}
	default:
		return errors.New(shareUsage)
	}
	var res struct {
		Share     shareItem `json:"share"`
		Path      string    `json:"path"`
		URL       string    `json:"url"`
		Truncated bool      `json:"truncated"`
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	out, _, err := c.do("POST", "/api/shares", raw)
	if err != nil {
		return err
	}
	if *asJSON {
		os.Stdout.Write(append(out, '\n'))
		return nil
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return err
	}
	link := res.URL
	if link == "" {
		link = strings.TrimRight(c.base, "/") + res.Path
	}
	fmt.Println(link)
	who := "signed-in members of " + res.Share.Project
	if res.Share.Public {
		who = "anyone with the link"
	}
	fmt.Fprintf(os.Stderr, "%s, for %s, until %s (shown once: revoke with flotila share revoke %s)\n",
		res.Share.Title, who, res.Share.Expires.Local().Format("2006-01-02 15:04"), res.Share.ID)
	if res.Truncated {
		fmt.Fprintln(os.Stderr, "the snapshot was cut: more matched than it holds")
	}
	return nil
}

func printShares(w io.Writer, shs []shareItem, now time.Time) {
	if len(shs) == 0 {
		fmt.Fprintln(w, "no share links")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tPROJECT\tTITLE\tACCESS\tVIEWS\tEXPIRES\tBY")
	for _, s := range shs {
		access := "members"
		if s.Public {
			access = "public"
		} else if !s.MembersOnly {
			access = "members (public off)"
		}
		exp := "in " + s.Expires.Sub(now).Round(time.Minute).String()
		if s.Expired {
			exp = "expired"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", s.ID, s.Kind, s.Project, s.Title, access, s.Views, exp, s.By)
	}
	tw.Flush()
}
