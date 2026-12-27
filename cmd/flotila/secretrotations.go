package main

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// envRotateSchedule: flotila env rotate -schedule [-p PROJECT|-a APP]
// lists what the project's secrets.auto_rotate rules rotate and when
// (GET /api/projects/{p}/secret-rotations); never values.
func envRotateSchedule(project, appArg string, asJSON bool) error {
	only := ""
	if appArg != "" {
		id, err := appArgs{app: &appArg}.appID()
		if err != nil {
			return err
		}
		only = id
		if p, _, ok := strings.Cut(id, "--"); ok {
			project = p
		}
	}
	if project == "" { // the linked app's project (flotila link)
		if id, err := (appArgs{app: &appArg}).appID(); err == nil {
			project, _, _ = strings.Cut(id, "--")
		}
	}
	if project == "" {
		return usagef("env rotate -schedule: which project? -p PROJECT (or -a APP)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var out struct {
		Rules []struct {
			EveryDays int `json:"every_days"`
		} `json:"rules"`
		Items []struct {
			App         string    `json:"app"`
			Environment string    `json:"environment"`
			Name        string    `json:"name"`
			Key         string    `json:"key"`
			EveryDays   int       `json:"every_days"`
			Next        time.Time `json:"next"`
			Due         bool      `json:"due"`
			Skip        string    `json:"skip"`
			Status      string    `json:"status"`
			Reason      string    `json:"reason"`
		} `json:"items"`
	}
	if err := c.getJSON("/api/projects/"+url.PathEscape(project)+"/secret-rotations", &out); err != nil {
		return err
	}
	if asJSON {
		return c.printAnswer()
	}
	if len(out.Rules) == 0 {
		fmt.Printf("Project %s has no scheduled rotation (secrets.auto_rotate in the project's settings).\n", project)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tKEY\tEVERY\tNEXT\tSTATUS")
	n := 0
	for _, it := range out.Items {
		if only != "" && it.App != only {
			continue
		}
		n++
		next, status := "", it.Status
		switch {
		case it.Skip != "":
			next, status = "-", "skipped: "+it.Skip
		case it.Status == "pending_approval":
			next = "waits"
		case it.Due:
			next = "due now"
		default:
			next = it.Next.Local().Format("2006-01-02 15:04")
		}
		if it.Reason != "" && it.Skip == "" {
			status += ": " + it.Reason
		}
		fmt.Fprintf(w, "%s/%s\t%s\t%dd\t%s\t%s\n", it.Environment, it.Name, it.Key, it.EveryDays, next, status)
	}
	w.Flush()
	if n == 0 {
		fmt.Println("No env key matches the rules.")
	}
	return nil
}
