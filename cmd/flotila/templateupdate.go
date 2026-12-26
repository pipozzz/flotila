package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
)

type tmplChange struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	Item        bool   `json:"item"`
	From        string `json:"from"`
	To          string `json:"to"`
	Hidden      bool   `json:"hidden"`
	UserChanged bool   `json:"user_changed"`
	Secret      bool   `json:"secret"`
	Default     bool   `json:"default"`
}

// appsTemplateUpdate: flotila apps template-update [-a] APP [-apply
// [-change PATH]... [-all] [-backup]]. Without -apply it shows what the
// template's newer version would change.
func appsTemplateUpdate(args []string) error {
	a := newAppFlags("apps template-update", false)
	apply := a.fs.Bool("apply", false, "apply the changes (default: the ones not changed by you)")
	var changes []string
	a.fs.Func("change", "apply only this change (a path from the list; repeat)", func(v string) error { changes = append(changes, v); return nil })
	all := a.fs.Bool("all", false, "apply every change, also settings you changed since the deploy")
	backup := a.fs.Bool("backup", false, "back up the linked databases first (runs as a rollout)")
	override := a.fs.Bool("override-freeze", false, "admins: apply during a deploy freeze (audited)")
	asJSON := a.fs.Bool("json", false, "print the API's answer")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 {
		return fmt.Errorf("usage: flotila apps template-update [-a] APP [-apply]")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var v struct {
		Ref       string       `json:"ref"`
		Template  string       `json:"template"`
		Version   string       `json:"version"`
		Latest    string       `json:"latest"`
		Available bool         `json:"available"`
		Changes   []tmplChange `json:"changes"`
		Databases []struct {
			Name, From, To, Note string
		} `json:"databases"`
		Error string `json:"error"`
	}
	if err := c.getJSON(appPath(id, "/template-update"), &v); err != nil {
		return err
	}
	if !*apply {
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(v)
		}
		printTemplateUpdate(id, v.Ref, v.Version, v.Latest, v.Available, v.Error, v.Changes)
		for _, d := range v.Databases {
			fmt.Printf("database %s: the template uses %s (runs %s): %s\n", d.Name, d.To, d.From, d.Note)
		}
		return nil
	}
	if v.Error != "" {
		return fmt.Errorf("%s", v.Error)
	}
	body := map[string]any{"backup": *backup}
	switch {
	case len(changes) > 0:
		body["changes"] = changes
	case *all:
		list := []string{}
		for _, ch := range v.Changes {
			if !ch.Secret {
				list = append(list, ch.Path)
			}
		}
		body["changes"] = list
	}
	path := appPath(id, "/template-update")
	if *override {
		path += "?override_freeze=true"
	}
	var res struct {
		Status   string       `json:"status"`
		Version  string       `json:"version"`
		Changes  []tmplChange `json:"changes"`
		Approval string       `json:"approval"`
		Rollout  string       `json:"rollout"`
		Warnings []string     `json:"warnings"`
	}
	if err := c.doJSON("POST", path, body, &res); err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	shown := strings.ReplaceAll(id, "--", "/")
	switch res.Status {
	case "pending approval":
		fmt.Printf("%s: the update to %s waits for an approval (%s)\n", shown, res.Version, res.Approval)
	case "rollout":
		fmt.Printf("%s: updating to %s with backups first: rollout %s\n", shown, res.Version, res.Rollout)
	case "up to date":
		fmt.Printf("%s: up to date with %s %s\n", shown, v.Template, res.Version)
	default:
		fmt.Printf("%s: %d changes of %s %s applied\n", shown, len(res.Changes), v.Template, res.Version)
	}
	for _, w := range res.Warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

func printTemplateUpdate(id, ref, version, latest string, available bool, errMsg string, changes []tmplChange) {
	shown := strings.ReplaceAll(id, "--", "/")
	at := version
	if at == "" {
		at = "no version"
	}
	fmt.Printf("%s: from template %s (%s)", shown, ref, at)
	switch {
	case errMsg != "":
		fmt.Printf(": %s\n", errMsg)
		return
	case available && latest != "":
		fmt.Printf(", %s available\n", latest)
	case available:
		fmt.Printf(", the template changed\n")
	default:
		fmt.Printf(", up to date\n")
	}
	if len(changes) == 0 {
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APPLY\tSETTING\tCHANGE\tVALUE\tNOTE")
	for _, ch := range changes {
		mark := "no"
		if ch.Default {
			mark = "yes"
		}
		val := ch.From + " → " + ch.To
		if ch.Hidden {
			val = "(env value hidden)"
		} else if ch.From == "" {
			val = ch.To
		}
		var note []string
		if ch.UserChanged {
			note = append(note, "you changed this (-all or -change to apply)")
		}
		if ch.Secret {
			note = append(note, "needs a secret param: set it by hand")
		}
		kind := ch.Kind
		if ch.Item {
			kind += " (entry)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", mark, ch.Path, kind, val, strings.Join(note, "; "))
	}
	tw.Flush()
}
