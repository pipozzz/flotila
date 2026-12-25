package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// review is the answer of PUT/PATCH /api/apps/{id}?dry_run=true.
type review struct {
	New       bool `json:"new"`
	Unchanged bool `json:"unchanged"`
	Changes   []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"changes"`
	Env struct {
		Added   []string `json:"added"`
		Changed []string `json:"changed"`
		Removed []string `json:"removed"`
	} `json:"env"`
	Impact struct {
		Kind    string `json:"kind"`
		Summary string `json:"summary"`
	} `json:"impact"`
	Warnings []string `json:"warnings"`
	Approval *struct {
		Message string `json:"message"`
	} `json:"approval"`
	Freeze *struct {
		Message string `json:"message"`
		Blocks  bool   `json:"blocks"`
	} `json:"freeze"`
}

// printReview prints a dry run's answer: what would change and happen.
func printReview(w io.Writer, body []byte) error {
	var r review
	if err := json.Unmarshal(body, &r); err != nil {
		return err
	}
	fmt.Fprintln(w, "Dry run: nothing was changed.")
	if r.Unchanged {
		fmt.Fprintln(w, "No changes.")
	}
	for _, c := range r.Changes {
		switch c.Kind {
		case "added":
			fmt.Fprintf(w, "  + %s = %s\n", c.Path, c.To)
		case "removed":
			fmt.Fprintf(w, "  - %s (was %s)\n", c.Path, c.From)
		default:
			fmt.Fprintf(w, "  ~ %s: %s -> %s\n", c.Path, c.From, c.To)
		}
	}
	var env []string
	for _, k := range r.Env.Added {
		env = append(env, "+"+k)
	}
	for _, k := range r.Env.Changed {
		env = append(env, "~"+k)
	}
	for _, k := range r.Env.Removed {
		env = append(env, "-"+k)
	}
	if len(env) > 0 {
		fmt.Fprintf(w, "  env: %s\n", strings.Join(env, " "))
	}
	if r.Impact.Summary != "" {
		fmt.Fprintf(w, "Deploy: %s\n", r.Impact.Summary)
	}
	for _, m := range r.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", m)
	}
	if r.Approval != nil {
		fmt.Fprintf(w, "Approval: %s\n", r.Approval.Message)
	}
	if r.Freeze != nil {
		note := "it waits for an approval"
		if r.Freeze.Blocks {
			note = "the change would be refused"
		}
		fmt.Fprintf(w, "Freeze: %s; %s\n", r.Freeze.Message, note)
	}
	return nil
}
