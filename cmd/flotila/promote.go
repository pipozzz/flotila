package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
)

// flotila env diff and flotila promote: comparing two environments of a
// project and promoting apps from one to the other.
//
//	flotila env diff [-p PROJECT] staging production [-json]   (or PROJECT staging production)
//	flotila promote [-p PROJECT] staging production [APP...] [-resources] [-env keys|values] [-dry-run]

// projectFlag is -p, by default the project of FLOTILA_APP.
func projectFlag(fs *flag.FlagSet) *string {
	def := ""
	if a := os.Getenv("FLOTILA_APP"); a != "" {
		def, _, _ = strings.Cut(strings.ReplaceAll(a, "--", "/"), "/")
	}
	return fs.String("p", def, "project (default: the project of FLOTILA_APP)")
}

type cmpChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

type cmpSide struct {
	ID      string `json:"id"`
	Image   string `json:"image"`
	Commit  string `json:"commit"`
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

type cmpItem struct {
	Name    string      `json:"name"`
	Status  string      `json:"status"`
	Image   string      `json:"image"`
	From    *cmpSide    `json:"from"`
	To      *cmpSide    `json:"to"`
	Changes []cmpChange `json:"changes"`
}

// describe a change for the terminal: env keys without values.
func (c cmpChange) line(from, to string) string {
	switch c.Kind {
	case "only_from":
		if c.From == "" {
			return fmt.Sprintf("  - %s: only in %s", c.Path, from)
		}
		return fmt.Sprintf("  - %s: %s (only in %s)", c.Path, c.From, from)
	case "only_to":
		if c.To == "" {
			return fmt.Sprintf("  + %s: only in %s", c.Path, to)
		}
		return fmt.Sprintf("  + %s: %s (only in %s)", c.Path, c.To, to)
	}
	if c.From == "" && c.To == "" {
		return fmt.Sprintf("  ~ %s: values differ", c.Path)
	}
	return fmt.Sprintf("  ~ %s: %s → %s", c.Path, c.From, c.To)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func cmdEnvDiff(args []string) error {
	fs := flag.NewFlagSet("env diff", flag.ContinueOnError)
	project := projectFlag(fs)
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 3 {
		*project, pos = pos[0], pos[1:]
	}
	if len(pos) != 2 || *project == "" {
		return usagef("env diff: want [-p PROJECT] FROM TO")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	q := url.Values{"from": {pos[0]}, "to": {pos[1]}}
	path := "/api/projects/" + url.PathEscape(*project) + "/compare?" + q.Encode()
	if *asJSON {
		b, _, err := c.do("GET", path, nil)
		if err != nil {
			return err
		}
		os.Stdout.Write(b)
		return nil
	}
	var out struct {
		Apps      []cmpItem      `json:"apps"`
		Databases []cmpItem      `json:"addons"`
		Summary   map[string]int `json:"summary"`
	}
	if err := c.getJSON(path, &out); err != nil {
		return err
	}
	from, to := pos[0], pos[1]
	fmt.Printf("%s: %s → %s\n\n", *project, from, to)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "APP\tSTATUS\t%s\t%s\n", strings.ToUpper(from), strings.ToUpper(to))
	img := func(s *cmpSide) string {
		if s == nil {
			return "-"
		}
		if s.Commit != "" {
			return s.Image + " (" + short(s.Commit) + ")"
		}
		return s.Image
	}
	for _, a := range out.Apps {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, statusText(a.Status, from, to), img(a.From), img(a.To))
	}
	tw.Flush()
	for _, a := range out.Apps {
		if len(a.Changes) == 0 {
			continue
		}
		fmt.Printf("\n%s:\n", a.Name)
		for _, ch := range a.Changes {
			fmt.Println(ch.line(from, to))
		}
	}
	if len(out.Databases) > 0 {
		fmt.Println()
		tw = tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintf(tw, "ADD-ON\tSTATUS\t%s\t%s\n", strings.ToUpper(from), strings.ToUpper(to))
		db := func(s *cmpSide) string {
			if s == nil {
				return "-"
			}
			return s.Kind + " " + s.Version
		}
		for _, d := range out.Databases {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.Name, statusText(d.Status, from, to), db(d.From), db(d.To))
		}
		tw.Flush()
		for _, d := range out.Databases {
			if len(d.Changes) == 0 {
				continue
			}
			fmt.Printf("\n%s:\n", d.Name)
			for _, ch := range d.Changes {
				fmt.Println(ch.line(from, to))
			}
		}
	}
	return nil
}

func statusText(s, from, to string) string {
	switch s {
	case "only_from":
		return "only in " + from
	case "only_to":
		return "only in " + to
	}
	return s
}

func cmdPromote(args []string) error {
	fs := flag.NewFlagSet("promote", flag.ContinueOnError)
	project := projectFlag(fs)
	resources := fs.Bool("resources", false, "also copy each service's cpu, memory_mb and memory_max_mb")
	env := fs.String("env", "", `"keys": add the env keys the target lacks (empty values); "values": with the source's values`)
	noImage := fs.Bool("no-image", false, "keep the target's image (only -resources / -env)")
	dry := fs.Bool("dry-run", false, "only show what would change")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 || *project == "" {
		return usagef("promote: want [-p PROJECT] FROM TO [APP...]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	body := map[string]any{"from": pos[0], "to": pos[1], "resources": *resources, "env": *env, "dry_run": *dry}
	if len(pos) > 2 {
		body["apps"] = pos[2:]
	}
	if *noImage {
		body["image"] = false
	}
	var out struct {
		Results []struct {
			App   string `json:"app"`
			ID    string `json:"id"`
			Image *struct {
				From       string `json:"from"`
				To         string `json:"to"`
				FromCommit string `json:"from_commit"`
				ToCommit   string `json:"to_commit"`
			} `json:"image"`
			Services []string `json:"services"`
			EnvKeys  []string `json:"env_keys"`
			Status   string   `json:"status"`
			Approval string   `json:"approval"`
			Error    string   `json:"error"`
		} `json:"results"`
	}
	b, _ := json.Marshal(body)
	raw, _, err := c.do("POST", "/api/projects/"+url.PathEscape(*project)+"/promote", b)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if *asJSON {
		if err := printBody(raw); err != nil {
			return err
		}
	}
	failed, held := 0, 0
	for _, r := range out.Results {
		var what []string
		if i := r.Image; i != nil {
			s := i.From + " → " + i.To
			if i.ToCommit != "" {
				s += " (" + short(i.ToCommit) + ")"
			}
			what = append(what, s)
		}
		if len(r.Services) > 0 {
			what = append(what, "resources of "+strings.Join(r.Services, ", "))
		}
		if len(r.EnvKeys) > 0 {
			what = append(what, "env "+strings.Join(r.EnvKeys, ", "))
		}
		line := fmt.Sprintf("%-16s %s", r.App, r.Status)
		if len(what) > 0 {
			line += ": " + strings.Join(what, "; ")
		}
		if r.Approval != "" {
			line += " (approval " + r.Approval + ", flotila approvals)"
		}
		if r.Error != "" {
			line += ": " + r.Error
		}
		switch r.Status {
		case "failed":
			failed++
		case "pending approval":
			held++
		}
		say(line)
	}
	if failed > 0 {
		return fmt.Errorf("%d app(s) failed", failed)
	}
	if held > 0 {
		return exitCode(exitApproval)
	}
	return nil
}
