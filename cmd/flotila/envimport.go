package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// cmdEnvImport: flotila env import -a APP [-s SERVICE]|-g GROUP [-replace] [-dry-run] FILE|-
// The server parses the file and compares it with the stored env (key
// names only), then one PATCH env_import sets it: one env change.
func cmdEnvImport(args []string) error {
	a := newAppFlags("env import", true)
	*a.service = ""
	a.fs.Lookup("s").Usage = "service: import into its own env (over the app's)"
	group := a.fs.String("g", "", "env group: project/name or project/environment/name")
	replace := a.fs.Bool("replace", false, "also remove the variables the file does not set")
	dry := a.fs.Bool("dry-run", false, "show what would change, change nothing")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("env import: one .env file (or - for stdin)")
	}
	var raw []byte
	if pos[0] == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(pos[0])
	}
	if err != nil {
		return err
	}
	var path, preview string
	if *group != "" {
		if path, err = groupPath(*group); err != nil {
			return err
		}
		parts := strings.Split(strings.TrimSpace(*group), "/")
		q := url.Values{"project": {parts[0]}, "group": {parts[len(parts)-1]}}
		if len(parts) == 3 {
			q.Set("environment", parts[1])
		}
		preview = "/api/import/dotenv?" + q.Encode()
	} else {
		id, err := a.appID()
		if err != nil {
			return err
		}
		path, preview = appPath(id), "/api/import/dotenv?app="+url.QueryEscape(id)
		if *a.service != "" {
			preview += "&service=" + url.QueryEscape(*a.service)
		}
	}
	if *group != "" && *a.service != "" {
		return usagef("env import: -s names a service of an app (-a), not of an env group")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	out, _, err := c.do("POST", preview, raw)
	if err != nil {
		return err
	}
	var p struct {
		Keys []struct {
			Key        string `json:"key"`
			Line       int    `json:"line"`
			Status     string `json:"status"`
			Credential string `json:"credential"`
		} `json:"keys"`
		Errors []struct {
			Line  int    `json:"line"`
			Error string `json:"error"`
		} `json:"errors"`
		Duplicates []struct {
			Key   string `json:"key"`
			Lines []int  `json:"lines"`
		} `json:"duplicates"`
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return err
	}
	changes := 0
	for _, k := range p.Keys {
		mark := map[string]string{"added": "+", "changed": "~", "unchanged": "="}[k.Status]
		if mark != "=" {
			changes++
		}
		note := ""
		if k.Credential != "" {
			note = "  (looks like " + k.Credential + ": treated as a secret)"
		}
		sayf("%s %-32s line %d%s\n", mark, k.Key, k.Line, note)
	}
	for _, k := range p.Missing {
		if *replace {
			changes++
			sayf("- %s\n", k)
		}
	}
	if len(p.Missing) > 0 && !*replace {
		sayf("kept (not in the file; -replace removes them): %s\n", strings.Join(p.Missing, ", "))
	}
	for _, d := range p.Duplicates {
		var ls []string
		for _, l := range d.Lines {
			ls = append(ls, fmt.Sprint(l))
		}
		fmt.Fprintf(os.Stderr, "warning: %s is set on lines %s; the last one wins\n", d.Key, strings.Join(ls, ", "))
	}
	for _, e := range p.Errors {
		fmt.Fprintf(os.Stderr, "line %d: %s\n", e.Line, e.Error)
	}
	if len(p.Errors) > 0 {
		return fmt.Errorf("env import: %d line(s) of the file have errors; nothing changed", len(p.Errors))
	}
	if len(p.Keys) == 0 {
		return errors.New("env import: the file sets no variables")
	}
	if changes == 0 {
		if *asJSON {
			return printBody(out)
		}
		say("Nothing to change.")
		return nil
	}
	if *dry {
		if *asJSON {
			return printBody(out)
		}
		sayf("Dry run: %d change(s), nothing saved.\n", changes)
		return nil
	}
	imp := map[string]any{"dotenv": string(raw), "remove_missing": *replace}
	if *a.service != "" {
		imp["service"] = *a.service
	}
	b, _ := json.Marshal(map[string]any{"env_import": imp})
	out, _, err = c.do("PATCH", path, b)
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	msg := deployedMsg(out)
	if *group != "" {
		msg = groupMsg(out)
	}
	sayf("Imported %d change(s); %s\n", changes, msg)
	printWarnings(out)
	return nil
}
