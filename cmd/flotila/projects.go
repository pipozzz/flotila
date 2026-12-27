package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// cliArchive is a project's archive as the API returns it.
type cliArchive struct {
	At          time.Time           `json:"at"`
	By          string              `json:"by"`
	Reason      string              `json:"reason"`
	KeepBackups bool                `json:"keep_backups"`
	Apps        []string            `json:"apps"`
	Cron        map[string][]string `json:"cron"`
	Databases   []struct {
		ID     string    `json:"id"`
		Status string    `json:"status"`
		Since  time.Time `json:"since"`
		Error  string    `json:"error"`
	} `json:"addons"`
	Errors []string `json:"errors"`
}

// cmdProjects: flotila projects [list] [-archived|-active] | archive
// PROJECT [-reason R] [-keep-backups] [-yes] | unarchive PROJECT | status
// PROJECT.
func cmdProjects(args []string) error {
	if ok, err := recordCmd("project", args); ok {
		return err
	}
	fs := flag.NewFlagSet("projects", flag.ContinueOnError)
	archived := fs.Bool("archived", false, "list: archived projects only")
	active := fs.Bool("active", false, "list: projects that are not archived")
	reason := fs.String("reason", "", "archive: why (shown on the project)")
	keep := fs.Bool("keep-backups", false, "archive: databases with scheduled backups keep running with them")
	yes := fs.Bool("yes", false, "archive: do not ask")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		pos = []string{"list"}
	}
	usage := usagef("usage: flotila projects [list] [-archived|-active] | archive PROJECT [-reason R] [-keep-backups] [-yes] | unarchive PROJECT | status PROJECT | create|edit|delete PROJECT")
	c, err := newClient()
	if err != nil {
		return err
	}
	switch pos[0] {
	case "list":
		q := ""
		if *archived {
			q = "?archived=true"
		} else if *active {
			q = "?archived=false"
		}
		var ps []struct {
			Name         string         `json:"name"`
			Environments []string       `json:"environments"`
			Apps         map[string]int `json:"apps"`
			DBs          map[string]int `json:"addons"`
			Archived     *cliArchive    `json:"archived"`
		}
		b, _, err := c.do("GET", "/api/projects"+q, nil)
		if err != nil {
			return err
		}
		if *asJSON {
			return printBody(b)
		}
		if err := json.Unmarshal(b, &ps); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "PROJECT\tSTATE\tENVIRONMENTS\tAPPS\tDATABASES")
		for _, p := range ps {
			na, nd := 0, 0
			for _, n := range p.Apps {
				na += n
			}
			for _, n := range p.DBs {
				nd += n
			}
			state := "active"
			if p.Archived != nil {
				state = "archived " + p.Archived.At.Local().Format("2006-01-02")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\n", p.Name, state, strings.Join(p.Environments, " "), na, nd)
		}
		return tw.Flush()
	case "archive", "unarchive", "status":
		if len(pos) != 2 {
			return usage
		}
		project := pos[1]
		path := "/api/projects/" + url.PathEscape(project) + "/archive"
		var view struct {
			Archived   *cliArchive `json:"archived"`
			Unarchived *struct {
				At     time.Time `json:"at"`
				By     string    `json:"by"`
				Errors []string  `json:"errors"`
			} `json:"unarchived"`
			Preview *struct {
				Apps []struct {
					ID        string `json:"id"`
					Paused    bool   `json:"paused"`
					Instances int    `json:"instances"`
				} `json:"apps"`
				Databases []struct {
					ID      string `json:"id"`
					Kind    string `json:"kind"`
					Backups bool   `json:"backups"`
				} `json:"addons"`
				CronSuspended int      `json:"cron_suspended"`
				Blocked       []string `json:"blocked"`
			} `json:"preview"`
		}
		switch pos[0] {
		case "status":
			b, _, err := c.do("GET", path, nil)
			if err != nil {
				return err
			}
			if *asJSON {
				return printBody(b)
			}
			if err := json.Unmarshal(b, &view); err != nil {
				return err
			}
			if view.Archived == nil {
				fmt.Printf("%s is not archived\n", project)
				return nil
			}
			printArchive(project, view.Archived)
			return nil
		case "archive":
			if err := c.getJSON(path, &view); err != nil {
				return err
			}
			if view.Archived != nil {
				return fmt.Errorf("%s is archived already (since %s)", project, view.Archived.At.Local().Format(time.RFC3339))
			}
			if pv := view.Preview; pv != nil && !*yes {
				if len(pv.Blocked) > 0 {
					return errors.New(strings.Join(pv.Blocked, "; "))
				}
				running, inst := 0, 0
				for _, a := range pv.Apps {
					if !a.Paused {
						running++
						inst += a.Instances
					}
				}
				sayf("Archiving %s pauses %d app(s) (%d instance(s)), suspends %d cron entr(ies)\n", project, running, inst, pv.CronSuspended)
				for _, d := range pv.Databases {
					what := "stops"
					if d.Backups && *keep {
						what = "keeps running with its backups"
					} else if d.Backups {
						what = "stops after a final backup"
					}
					sayf("  database %s (%s) %s\n", strings.ReplaceAll(d.ID, "--", "/"), d.Kind, what)
				}
				say("and makes the project read-only until it is unarchived. Volumes and backups stay.")
				if !confirmPrompt("Archive " + project + "?") {
					return errors.New("not archived")
				}
			}
			var out struct {
				Archived *cliArchive `json:"archived"`
			}
			if err := c.doJSON("POST", path, map[string]any{"reason": *reason, "keep_backups": *keep}, &out); err != nil {
				return err
			}
			if *asJSON {
				return c.printAnswer()
			}
			if out.Archived != nil {
				printArchive(project, out.Archived)
			}
			return nil
		default: // unarchive
			if err := c.doJSON("POST", "/api/projects/"+url.PathEscape(project)+"/unarchive", map[string]any{}, &view); err != nil {
				return err
			}
			if *asJSON {
				return c.printAnswer()
			}
			sayf("unarchived %s: databases started, then the apps the archive paused\n", project)
			if view.Unarchived != nil {
				for _, e := range view.Unarchived.Errors {
					say("  problem:", e)
				}
			}
			return nil
		}
	}
	return usage
}

func printArchive(project string, ar *cliArchive) {
	fmt.Printf("%s archived %s by %s", project, ar.At.Local().Format(time.RFC3339), ar.By)
	if ar.Reason != "" {
		fmt.Printf(" (%s)", ar.Reason)
	}
	fmt.Println()
	apps := slices.Clone(ar.Apps)
	slices.Sort(apps)
	fmt.Printf("  %d app(s) paused by the archive\n", len(apps))
	for _, d := range ar.Databases {
		line := fmt.Sprintf("  database %s: %s", strings.ReplaceAll(d.ID, "--", "/"), strings.ReplaceAll(d.Status, "_", " "))
		if d.Error != "" {
			line += " (" + d.Error + ")"
		}
		fmt.Println(line)
	}
	for _, e := range ar.Errors {
		fmt.Println("  problem:", e)
	}
}

// confirmPrompt asks on the terminal; only "yes" is accepted.
func confirmPrompt(q string) bool {
	fmt.Fprint(textOut(), q+" Only 'yes' is accepted: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line) == "yes"
}
