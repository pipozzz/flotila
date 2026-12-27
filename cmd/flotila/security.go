package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
)

// secCheck and secReport: GET /api/apps/{id}/security (the parts printed).
type secCheck struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Status string         `json:"status"`
	Detail string         `json:"detail"`
	Fix    string         `json:"fix"`
	Patch  map[string]any `json:"patch"`
}

type secReport struct {
	App      string     `json:"app"`
	Score    int        `json:"score"`
	Grade    string     `json:"grade"`
	Pass     int        `json:"pass"`
	Warn     int        `json:"warn"`
	Fail     int        `json:"fail"`
	Checks   []secCheck `json:"checks"`
	Services []struct {
		Service string     `json:"service"`
		Checks  []secCheck `json:"checks"`
	} `json:"services"`
}

const securityUsage = "usage: flotila security [APP] [-a APP] [-fix] [-json] | flotila security -p PROJECT [-e ENV] [-json]"

// cmdSecurity: an app's security checklist, a project's apps by score,
// or -fix: the one-click fixes as one PATCH (approvals, freezes and
// policies apply as to any change).
func cmdSecurity(args []string) error {
	a := newAppFlags("security", false)
	project := a.fs.String("p", "", "a project's apps by score instead of one app")
	env := a.fs.String("e", "", "with -p: only this environment")
	fix := a.fs.Bool("fix", false, "apply the fixes that are safe as is (no-new-privileges, security headers) as one PATCH")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (len(pos) == 1 && *a.app != "" && *a.app != os.Getenv("FLOTILA_APP")) {
		return usagef(securityUsage)
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *project != "" {
		if *fix || len(pos) > 0 {
			return usagef(securityUsage)
		}
		q := url.Values{}
		if *env != "" {
			q.Set("environment", *env)
		}
		var out struct {
			Score *int   `json:"score"`
			Grade string `json:"grade"`
			Apps  []struct {
				Environment, Name, Grade string
				Score, Pass, Warn, Fail  int
				Failing                  []string
			} `json:"apps"`
		}
		path := "/api/projects/" + url.PathEscape(*project) + "/security?" + q.Encode()
		if *asJSON {
			return printJSONAt(c, path)
		}
		if err := c.getJSON(path, &out); err != nil {
			return err
		}
		if out.Score == nil {
			fmt.Println("(no apps)")
			return nil
		}
		fmt.Printf("Project %s: %d/100 (%s)\n", *project, *out.Score, out.Grade)
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ENVIRONMENT\tAPP\tSCORE\tPASS\tWARN\tFAIL\tFAILING")
		for _, r := range out.Apps {
			failing := strings.Join(r.Failing, "; ")
			if failing == "" {
				failing = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%d %s\t%d\t%d\t%d\t%s\n", r.Environment, r.Name, r.Score, r.Grade, r.Pass, r.Warn, r.Fail, failing)
		}
		return tw.Flush()
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	if *asJSON && !*fix {
		return printJSONAt(c, appPath(id, "/security"))
	}
	var rep secReport
	if err := c.getJSON(appPath(id, "/security"), &rep); err != nil {
		return err
	}
	if *fix {
		patch := map[string]any{}
		var titles []string
		for _, ch := range rep.all() {
			if ch.Patch != nil && ch.Status != "pass" {
				mergePatch(patch, ch.Patch)
				titles = append(titles, ch.Title)
			}
		}
		if len(titles) == 0 {
			if *asJSON {
				return printJSON(map[string]any{"fixed": []string{}})
			}
			fmt.Println("Nothing to fix in one click.")
			return nil
		}
		b, _ := json.Marshal(patch)
		// A protected environment answers 202: do returns that as an error.
		if _, _, err := c.do("PATCH", appPath(id), b); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("Fixed: %s\n", strings.Join(titles, ", "))
		return nil
	}
	printSecurity(rep)
	return nil
}

func printJSONAt(c *client, path string) error {
	var v any
	if err := c.getJSON(path, &v); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
	return nil
}

func (r secReport) all() []secCheck {
	out := append([]secCheck{}, r.Checks...)
	for _, s := range r.Services {
		out = append(out, s.Checks...)
	}
	return out
}

// mergePatch merges src into dst (objects recursively).
func mergePatch(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				mergePatch(dv, sv)
				continue
			}
			cp := map[string]any{}
			mergePatch(cp, sv)
			dst[k] = cp
			continue
		}
		dst[k] = v
	}
}

func printSecurity(r secReport) {
	fmt.Printf("%s: %d/100 (%s), %d pass, %d warn, %d fail\n", strings.ReplaceAll(r.App, "--", "/"), r.Score, r.Grade, r.Pass, r.Warn, r.Fail)
	fixes := 0
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tCHECK\tSTATUS\tDETAIL")
	row := func(svc string, ch secCheck) {
		mark := ""
		if ch.Patch != nil && ch.Status != "pass" {
			mark, fixes = " *", fixes+1
		}
		fmt.Fprintf(tw, "%s\t%s\t%s%s\t%s\n", svc, ch.Title, ch.Status, mark, ch.Detail)
	}
	for _, ch := range r.Checks {
		row("(image)", ch)
	}
	for _, s := range r.Services {
		for _, ch := range s.Checks {
			row(s.Service, ch)
		}
	}
	tw.Flush()
	var todo []string
	for _, ch := range r.all() {
		if ch.Status != "pass" && ch.Fix != "" && !slices.Contains(todo, ch.Fix) {
			todo = append(todo, ch.Fix)
		}
	}
	if len(todo) > 0 {
		fmt.Println("\nTo do:")
		for _, t := range todo {
			fmt.Println("  - " + t)
		}
	}
	if fixes > 0 {
		fmt.Println("\n* fixed in one click by flotila security -fix (a PATCH: approvals, freezes and policies apply)")
	}
}
