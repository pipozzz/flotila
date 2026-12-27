package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
)

// flotila env matrix: one app's env keys across the project's
// environments (GET /api/projects/{p}/env-matrix), and copying a key's
// value from one environment to others on the server.

type matrixCell struct {
	State     string   `json:"state"`
	Source    string   `json:"source"`
	Group     string   `json:"group"`
	Overrides bool     `json:"overrides"`
	Database  string   `json:"addon"`
	Ref       bool     `json:"ref"`
	Class     int      `json:"class"`
	SameAs    []string `json:"same_as"`
}

type envMatrixOut struct {
	Project      string `json:"project"`
	App          string `json:"app"`
	Environments []struct {
		Name      string `json:"name"`
		App       string `json:"app"`
		Protected bool   `json:"protected"`
		Set       int    `json:"set"`
		Missing   int    `json:"missing"`
	} `json:"environments"`
	Keys []struct {
		Key    string                `json:"key"`
		Secret bool                  `json:"secret"`
		Same   bool                  `json:"same"`
		Cells  map[string]matrixCell `json:"cells"`
	} `json:"keys"`
}

// matrixTarget: the app's name and project from APP (a name or
// project/env/name), else from FLOTILA_APP / the link / flotila.yaml;
// -p wins for the project.
func matrixTarget(project *string, arg string) string {
	if p, _, n, ok := splitAppArg(arg); ok {
		if *project == "" {
			*project = p
		}
		return n
	}
	id := os.Getenv("FLOTILA_APP")
	if id == "" {
		id, _ = implicitApp()
	}
	p, _, n, _ := splitAppArg(id)
	if *project == "" {
		*project = p
	}
	if arg != "" {
		return arg
	}
	return n
}

// splitAppArg reads project/env/name or an app ID.
func splitAppArg(s string) (project, env, name string, ok bool) {
	parts := strings.Split(strings.ReplaceAll(s, "/", "--"), "--")
	if len(parts) == 3 && parts[0] != "" && parts[2] != "" {
		return parts[0], parts[1], parts[2], true
	}
	return "", "", "", false
}

// matrixCellText is one cell of the printed grid.
func matrixCellText(c matrixCell) string {
	switch c.State {
	case "no_app", "no_service":
		return "·"
	case "missing":
		return "MISSING"
	}
	s := "set"
	if c.State == "empty" {
		s = "empty"
	}
	if c.Class > 0 {
		s += fmt.Sprintf(" #%d", c.Class)
	}
	switch c.Source {
	case "group":
		s += " (group " + c.Group + ")"
	case "link":
		s += " (link " + c.Database + ")"
	case "app":
		if c.Overrides {
			s += " (over " + c.Group + ")"
		}
	}
	if c.Ref {
		s += " ref"
	}
	return s
}

func printEnvMatrix(w io.Writer, m envMatrixOut) {
	fmt.Fprintf(w, "%s / %s: equal values share a #number, values are never shown\n\n", m.Project, m.App)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprint(tw, "KEY")
	for _, e := range m.Environments {
		h := strings.ToUpper(e.Name)
		if e.Protected {
			h += " (protected)"
		}
		fmt.Fprint(tw, "\t"+h)
	}
	fmt.Fprintln(tw)
	for _, k := range m.Keys {
		name := k.Key
		if k.Secret {
			name += " 🔒"
		}
		if !k.Same {
			name = "* " + name
		} else {
			name = "  " + name
		}
		fmt.Fprint(tw, name)
		for _, e := range m.Environments {
			fmt.Fprint(tw, "\t"+matrixCellText(k.Cells[e.Name]))
		}
		fmt.Fprintln(tw)
	}
	tw.Flush()
	fmt.Fprintln(w, "\n* differs or missing somewhere; · no app (or service) there")
}

func cmdEnvMatrix(args []string) error {
	if len(args) > 0 && args[0] == "copy" {
		return cmdEnvMatrixCopy(args[1:])
	}
	fs := flag.NewFlagSet("env matrix", flag.ContinueOnError)
	project := projectFlag(fs)
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usagef("env matrix: want [-p PROJECT] [APP] (APP: a name, project/env/name, or the linked app)")
	}
	arg := ""
	if len(pos) == 1 {
		arg = pos[0]
	}
	name := matrixTarget(project, arg)
	if name == "" || *project == "" {
		return usagef("env matrix: want [-p PROJECT] [APP] (APP: a name, project/env/name, or the linked app)")
	}
	return envMatrixShow(*project, name, *asJSON)
}

func envMatrixShow(project, name string, asJSON bool) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/projects/" + url.PathEscape(project) + "/env-matrix?" + url.Values{"app": {name}}.Encode()
	if asJSON {
		b, _, err := c.do("GET", path, nil)
		if err != nil {
			return err
		}
		os.Stdout.Write(b)
		return nil
	}
	var m envMatrixOut
	if err := c.getJSON(path, &m); err != nil {
		return err
	}
	printEnvMatrix(os.Stdout, m)
	return nil
}

func cmdEnvMatrixCopy(args []string) error {
	fs := flag.NewFlagSet("env matrix copy", flag.ContinueOnError)
	project := projectFlag(fs)
	from := fs.String("from", "", "the environment to copy the value from")
	to := fs.String("to", "", "environments to copy to, comma-separated (default: every other one with the app)")
	dry := fs.Bool("dry-run", false, "only show what would change")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	var name, key string
	switch len(pos) {
	case 1:
		key, name = pos[0], matrixTarget(project, "")
	case 2:
		key, name = pos[1], matrixTarget(project, pos[0])
	}
	if name == "" || key == "" || *project == "" || *from == "" {
		return usagef("env matrix copy: want [-p PROJECT] -from ENV [-to ENV,...] [-dry-run] [APP] KEY (KEY or service:KEY)")
	}
	body := map[string]any{"app": name, "key": key, "from": *from, "dry_run": *dry}
	if *to != "" {
		body["to"] = strings.Split(*to, ",")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(body)
	raw, _, err := c.do("POST", "/api/projects/"+url.PathEscape(*project)+"/env-matrix/copy", b)
	if err != nil {
		return err
	}
	var out struct {
		Results []struct {
			Environment string `json:"environment"`
			Status      string `json:"status"`
			Approval    string `json:"approval"`
			Error       string `json:"error"`
		} `json:"results"`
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
		line := fmt.Sprintf("%-16s %s", r.Environment, r.Status)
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
		return fmt.Errorf("%d of %d failed", failed, len(out.Results))
	}
	if held > 0 {
		return exitCode(exitApproval)
	}
	return nil
}
