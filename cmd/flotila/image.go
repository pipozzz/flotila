package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// imageInfo is GET /api/images/inspect's answer (the parts printed).
type imageInfo struct {
	Image        string            `json:"image"`
	Digest       string            `json:"digest"`
	Platform     string            `json:"platform"`
	Platforms    []string          `json:"platforms"`
	Size         int64             `json:"size"`
	User         string            `json:"user"`
	WorkingDir   string            `json:"working_dir"`
	ExposedPorts []string          `json:"exposed_ports"`
	Volumes      []string          `json:"volumes"`
	Entrypoint   []string          `json:"entrypoint"`
	Cmd          []string          `json:"cmd"`
	EnvKeys      []string          `json:"env_keys"`
	Labels       map[string]string `json:"labels"`
	Hints        struct {
		Summary []string `json:"summary"`
	} `json:"hints"`
}

// cmdImage: flotila image inspect IMAGE [-p project] [-json]
func cmdImage(args []string) error {
	if len(args) == 0 || args[0] != "inspect" {
		return errors.New("usage: flotila image inspect IMAGE [-p PROJECT] [-json]")
	}
	fs := flag.NewFlagSet("image inspect", flag.ContinueOnError)
	project := fs.String("p", "", "the project the image is for (images of the build registry need it)")
	asJSON := fs.Bool("json", false, "print the whole answer as JSON")
	rest := args[1:]
	var image string
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		image, rest = rest[0], rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if image == "" && fs.NArg() == 1 {
		image = fs.Arg(0)
	} else if image == "" || fs.NArg() != 0 {
		return errors.New("usage: flotila image inspect IMAGE [-p PROJECT] [-json]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	q := url.Values{"image": {image}}
	if *project != "" {
		q.Set("project", *project)
	}
	var raw json.RawMessage
	if err := c.getJSON("/api/images/inspect?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *asJSON {
		_, err := os.Stdout.Write(append(raw, '\n'))
		return err
	}
	var in imageInfo
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	fmt.Print(formatImageInfo(in))
	return nil
}

func formatImageInfo(in imageInfo) string {
	var b strings.Builder
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%-12s %s\n", k, v)
		}
	}
	row("image", in.Image)
	row("digest", in.Digest)
	plat := in.Platform
	if len(in.Platforms) > 1 {
		plat += " (of " + strings.Join(in.Platforms, ", ") + ")"
	}
	row("platform", plat)
	if in.Size > 0 {
		row("size", fmt.Sprintf("%.1f MB", float64(in.Size)/1e6))
	}
	row("user", in.User)
	row("workdir", in.WorkingDir)
	row("ports", strings.Join(in.ExposedPorts, ", "))
	row("volumes", strings.Join(in.Volumes, ", "))
	row("entrypoint", strings.Join(in.Entrypoint, " "))
	row("cmd", strings.Join(in.Cmd, " "))
	row("env", strings.Join(in.EnvKeys, ", "))
	row("source", in.Labels["org.opencontainers.image.source"])
	row("version", in.Labels["org.opencontainers.image.version"])
	if len(in.Hints.Summary) > 0 {
		row("for the app", strings.Join(in.Hints.Summary, ", "))
	}
	return b.String()
}
