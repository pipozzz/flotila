package main

import (
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// cmdEnvironment: flotila env create|extend|keep|delete, environments of
// a project (not env variables):
//
//	flotila env create PROJECT NAME -from staging [-ttl 8h] [-data previews]
//	flotila env extend PROJECT NAME -ttl 4h     (expires 4h from now)
//	flotila env keep PROJECT NAME               (no expiry)
//	flotila env delete PROJECT NAME [-purge] [-yes]   (shows what goes first and asks)
func cmdEnvironment(sub string, args []string) error {
	fs := flag.NewFlagSet("env "+sub, flag.ContinueOnError)
	from := fs.String("from", "", "create: the environment to copy")
	ttl := fs.String("ttl", "", "create/extend: lifetime, e.g. 8h or 3d (10m-30d); removed when it runs out")
	data := fs.String("data", "", "create: \"previews\" fills the databases like the project's previews (backup or seed)")
	purge := fs.Bool("purge", false, "delete: also delete the databases' volumes")
	yes := fs.Bool("yes", false, "delete: do not show what goes and ask")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("env %s: want PROJECT NAME", sub)
	}
	project, name := pos[0], pos[1]
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/projects/" + url.PathEscape(project) + "/environments"
	var out struct {
		Created []struct {
			Kind, ID, Error string
			Dropped         []string `json:"dropped"`
			Domains         []string `json:"domains"`
		} `json:"created"`
		Deleted []struct {
			Kind, ID, Error string
		} `json:"deleted"`
		Ephemeral *struct {
			Expires time.Time `json:"expires"`
		} `json:"ephemeral"`
		Data map[string]string `json:"data"`
	}
	failed := 0
	switch sub {
	case "create":
		if *from == "" {
			return usagef("env create: -from is required")
		}
		body := map[string]any{"name": name, "from": *from}
		if *ttl != "" {
			body["ttl"] = *ttl
		}
		if *data != "" {
			body["data"] = *data
		}
		if err := c.doJSON("POST", base, body, &out); err != nil {
			return err
		}
		for _, x := range out.Created {
			if x.Error != "" {
				failed++
				sayf("  %s %s: %s\n", x.Kind, x.ID, x.Error)
			}
		}
		sayf("created %s/%s from %s: %d apps and add-ons", project, name, *from, len(out.Created)-failed)
		if failed > 0 {
			sayf(", %d failed", failed)
		}
		say()
		for _, x := range out.Created {
			for _, d := range x.Domains {
				sayf("  %s: https://%s\n", x.ID, d)
			}
			if len(x.Dropped) > 0 {
				sayf("  %s: left out without a domain: %s\n", x.ID, strings.Join(x.Dropped, ", "))
			}
		}
		for db, st := range out.Data {
			sayf("  data for %s: %s\n", db, st)
		}
	case "extend":
		if *ttl == "" {
			return usagef("env extend: -ttl is required")
		}
		if err := c.doJSON("PATCH", base+"/"+url.PathEscape(name), map[string]any{"ttl": *ttl}, &out); err != nil {
			return err
		}
	case "keep":
		if err := c.doJSON("PATCH", base+"/"+url.PathEscape(name), map[string]any{"ttl": ""}, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		sayf("%s/%s is kept (no expiry)\n", project, name)
		return nil
	case "delete":
		q := ""
		if *purge {
			q = "?purge_data=true"
		}
		if !*yes {
			if err := previewDelete(c, base+"/"+url.PathEscape(name)+q, project+"/"+name,
				fmt.Sprintf("Tear down %s/%s with all its apps and add-ons?", project, name)); err != nil {
				return err
			}
		}
		if err := c.doJSON("DELETE", base+"/"+url.PathEscape(name)+q, nil, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		sayf("deleted %s/%s (%d apps and add-ons)\n", project, name, len(out.Deleted))
		return nil
	}
	if *asJSON {
		if err := c.printAnswer(); err != nil {
			return err
		}
	}
	if out.Ephemeral != nil {
		sayf("%s/%s expires %s (in %s)\n", project, name, out.Ephemeral.Expires.Local().Format("2006-01-02 15:04"), time.Until(out.Ephemeral.Expires).Round(time.Minute))
	}
	if failed > 0 {
		return exitCode(exitFailed)
	}
	return nil
}
