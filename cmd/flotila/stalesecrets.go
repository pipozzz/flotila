package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// flotila env stale: env keys of a project's apps and env groups older
// than its secrets policy allows (GET /api/projects/{p}/stale-secrets), or
// with -a the age of every key of one app (GET /api/apps/{id}/env/ages).
// Key names and ages only: values are never returned.

type keyAge struct {
	Key       string    `json:"key"`
	Changed   time.Time `json:"changed"`
	AgeDays   int       `json:"age_days"`
	Estimated bool      `json:"estimated"`
	Secret    bool      `json:"secret"`
	Stale     bool      `json:"stale"`
}

func (k keyAge) age() string {
	if k.Estimated {
		return fmt.Sprintf(">=%dd", k.AgeDays)
	}
	return fmt.Sprintf("%dd", k.AgeDays)
}

func cmdEnvStale(args []string) error {
	fs := flag.NewFlagSet("env stale", flag.ContinueOnError)
	project := projectFlag(fs)
	appArg := fs.String("a", "", "app: project/environment/name (every key's age)")
	all := fs.Bool("all", false, "every secret key with its age, not only the stale ones")
	asJSON := fs.Bool("json", false, "print the API's answer")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 && *appArg == "" {
		*project = pos[0]
	} else if len(pos) > 0 {
		return errors.New("env stale: want [-p PROJECT] [-all] or -a APP")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := ""
	if *appArg != "" {
		id, err := appArgs{app: appArg}.appID()
		if err != nil {
			return err
		}
		path = appPath(id, "/env/ages")
	} else {
		if *project == "" {
			return errors.New("env stale: which project? -p PROJECT (or -a APP)")
		}
		path = "/api/projects/" + url.PathEscape(*project) + "/stale-secrets"
		if *all {
			path += "?all=true"
		}
	}
	if *asJSON {
		b, _, err := c.do("GET", path, nil)
		if err != nil {
			return err
		}
		os.Stdout.Write(b)
		return nil
	}
	if *appArg != "" {
		var out struct {
			MaxAgeDays int      `json:"max_age_days"`
			Keys       []keyAge `json:"keys"`
		}
		if err := c.getJSON(path, &out); err != nil {
			return err
		}
		for _, k := range out.Keys {
			mark := ""
			switch {
			case k.Stale:
				mark = "stale"
			case k.Secret:
				mark = "secret"
			}
			fmt.Printf("%-32s %-8s %s  %s\n", k.Key, k.age(), k.Changed.Local().Format("2006-01-02"), mark)
		}
		if out.MaxAgeDays == 0 {
			fmt.Println("(the project has no secrets policy: nothing is stale)")
		}
		return nil
	}
	var out struct {
		Configured bool     `json:"configured"`
		MaxAgeDays int      `json:"max_age_days"`
		Patterns   []string `json:"patterns"`
		Stale      int      `json:"stale"`
		Apps       []struct {
			ID   string   `json:"id"`
			Keys []keyAge `json:"keys"`
		} `json:"apps"`
		Groups []struct {
			Environment string   `json:"environment"`
			Name        string   `json:"name"`
			Keys        []keyAge `json:"keys"`
		} `json:"groups"`
	}
	if err := c.getJSON(path, &out); err != nil {
		return err
	}
	if !out.Configured {
		fmt.Printf("project %s has no secrets policy (secrets.max_age_days); ages only\n", *project)
	} else {
		fmt.Printf("%d stale key(s), older than %d days (%s)\n", out.Stale, out.MaxAgeDays, strings.Join(out.Patterns, " "))
	}
	line := func(owner string, k keyAge) {
		mark := ""
		if k.Stale {
			mark = "stale"
		}
		fmt.Printf("%-36s %-32s %-8s %s\n", owner, k.Key, k.age(), mark)
	}
	for _, a := range out.Apps {
		for _, k := range a.Keys {
			line(strings.ReplaceAll(a.ID, "--", "/"), k)
		}
	}
	for _, g := range out.Groups {
		name := "group " + g.Name
		if g.Environment != "" {
			name = "group " + g.Environment + "/" + g.Name
		}
		for _, k := range g.Keys {
			line(name, k)
		}
	}
	return nil
}
