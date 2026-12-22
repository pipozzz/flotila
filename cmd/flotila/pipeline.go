package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// flotila pipeline status [-p PROJECT | PROJECT] [-json]: each app of the
// project's release pipeline in each stage and where its move to the
// next stage stands.

type cliPipelineMove struct {
	To        string    `json:"to"`
	Status    string    `json:"status"`
	Hold      string    `json:"hold"`
	Reason    string    `json:"reason"`
	Soak      string    `json:"soak"`
	SoakUntil time.Time `json:"soak_until"`
	Approval  string    `json:"approval"`
	Promoted  time.Time `json:"promoted"`
}

type cliPipelineStage struct {
	Environment  string           `json:"environment"`
	Image        string           `json:"image"`
	Deploy       string           `json:"deploy"`
	DeployReason string           `json:"deploy_reason"`
	HealthySince time.Time        `json:"healthy_since"`
	Next         *cliPipelineMove `json:"next"`
}

type cliPipeline struct {
	Pipeline *struct {
		Stages []struct {
			Environment string `json:"environment"`
			Soak        string `json:"soak"`
		} `json:"stages"`
		Paused bool `json:"paused"`
	} `json:"pipeline"`
	Checked time.Time `json:"checked"`
	Apps    []struct {
		Name   string             `json:"name"`
		Stages []cliPipelineStage `json:"stages"`
	} `json:"apps"`
}

func cmdPipeline(args []string) error {
	fs := flag.NewFlagSet("pipeline", flag.ContinueOnError)
	project := projectFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 && pos[0] == "status" {
		pos = pos[1:]
	}
	if len(pos) == 1 {
		*project = pos[0]
	} else if len(pos) > 1 {
		return errors.New("usage: flotila pipeline status [-p PROJECT | PROJECT] [-json]")
	}
	if *project == "" {
		return errors.New("pipeline: which project? (-p PROJECT)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	b, _, err := c.do("GET", "/api/projects/"+url.PathEscape(*project)+"/pipeline", nil)
	if err != nil {
		return err
	}
	if *asJSON {
		os.Stdout.Write(b)
		fmt.Println()
		return nil
	}
	var v cliPipeline
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Pipeline == nil {
		fmt.Printf("project %s has no release pipeline (set \"pipeline\" in its settings)\n", *project)
		return nil
	}
	var envs []string
	for _, s := range v.Pipeline.Stages {
		e := s.Environment
		if s.Soak != "" {
			e += " (soak " + s.Soak + ")"
		}
		envs = append(envs, e)
	}
	fmt.Println(strings.Join(envs, " → "))
	if v.Pipeline.Paused {
		fmt.Println("paused: nothing is promoted")
	}
	if len(v.Apps) == 0 {
		fmt.Println("no apps in its stages")
		return nil
	}
	now := time.Now()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP\tSTAGE\tIMAGE\tDEPLOY\tNEXT\tSTATUS")
	for _, a := range v.Apps {
		for _, s := range a.Stages {
			next, status := "-", "-"
			if m := s.Next; m != nil {
				next, status = m.To, pipelineStatusText(m, now)
			}
			deploy := s.Deploy
			if s.Deploy == "healthy" && !s.HealthySince.IsZero() {
				deploy += " for " + agoText(now.Sub(s.HealthySince))
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, s.Environment, orDash(s.Image), deploy, next, status)
		}
	}
	return tw.Flush()
}

// pipelineStatusText describes a move for the terminal.
func pipelineStatusText(m *cliPipelineMove, now time.Time) string {
	switch m.Status {
	case "soaking":
		return "soaking, " + agoText(m.SoakUntil.Sub(now)) + " left"
	case "held":
		return "held (" + m.Hold + "): " + m.Reason
	case "pending_approval":
		return "waits for approval " + m.Approval
	case "none":
		return "-"
	case "in_sync", "ready":
		return strings.ReplaceAll(m.Status, "_", " ")
	}
	if m.Reason != "" {
		return strings.ReplaceAll(m.Status, "_", " ") + ": " + m.Reason
	}
	return strings.ReplaceAll(m.Status, "_", " ")
}

// agoText is a duration rounded for reading: 45s, 12m, 3h10m, 2d4h.
func agoText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}
