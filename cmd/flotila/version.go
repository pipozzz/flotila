package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/server"
)

// cmdVersion: flotila version [-check] [-json] prints this CLI's release
// and, when signed in, the control plane's; -check adds the result of the
// control plane's daily update check (GET /api/system/update) and exits 1
// when a newer release is available.
func cmdVersion(args []string) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	check := fs.Bool("check", false, "show whether a newer release is published (the control plane's daily check); exit 1 when one is")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errors.New("usage: flotila version [-check] [-json]")
	}
	out := versionInfo{CLI: server.Version}
	c, cerr := newClient()
	if cerr == nil {
		var sys struct {
			Version string `json:"version"`
		}
		if err := c.getJSON("/api/system", &sys); err == nil {
			out.Server = sys.Version
		} else if *check {
			return err
		}
	} else if *check {
		return cerr
	}
	if *check {
		var u versionUpdate
		if err := c.getJSON("/api/system/update", &u); err != nil {
			return err
		}
		out.Update = &u
	}
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.Encode(out)
	} else {
		printVersion(os.Stdout, out)
	}
	if out.Update != nil && out.Update.Available {
		return exitCode(1)
	}
	return nil
}

type versionInfo struct {
	CLI    string         `json:"cli"`
	Server string         `json:"server,omitempty"`
	Update *versionUpdate `json:"update,omitempty"`
}

// versionUpdate: the parts of GET /api/system/update printed.
type versionUpdate struct {
	Enabled    bool      `json:"enabled"`
	Configured bool      `json:"configured"`
	Checked    time.Time `json:"checked,omitzero"`
	OK         time.Time `json:"ok,omitzero"`
	Error      string    `json:"error,omitempty"`
	Available  bool      `json:"available"`
	Releases   []struct {
		Version   string    `json:"version"`
		URL       string    `json:"url,omitempty"`
		Published time.Time `json:"published,omitzero"`
		Breaking  string    `json:"breaking,omitempty"`
	} `json:"releases"`
	ReleasesURL string `json:"releases_url"`
}

func printVersion(w io.Writer, v versionInfo) {
	fmt.Fprintf(w, "flotila CLI     %s\n", v.CLI)
	if v.Server != "" {
		fmt.Fprintf(w, "control plane   %s\n", v.Server)
	}
	u := v.Update
	if u == nil {
		return
	}
	fmt.Fprintln(w)
	switch {
	case !u.Configured:
		fmt.Fprintln(w, "The update check is off on this control plane (dev mode or FLOTILA_UPDATE_CHECK_URL=off).")
	case !u.Enabled:
		fmt.Fprintln(w, "The update check is turned off (System page).")
	case u.Available:
		fmt.Fprintf(w, "flotila %s is available (%d newer release(s)):\n", u.Releases[0].Version, len(u.Releases))
		for _, r := range u.Releases {
			fmt.Fprintf(w, "\n  %s", r.Version)
			if !r.Published.IsZero() {
				fmt.Fprintf(w, " (%s)", r.Published.Format("2006-01-02"))
			}
			if r.URL != "" {
				fmt.Fprintf(w, "  %s", r.URL)
			}
			fmt.Fprintln(w)
			if r.Breaking != "" {
				fmt.Fprintln(w, "  Breaking / action needed:")
				for _, l := range strings.Split(r.Breaking, "\n") {
					fmt.Fprintf(w, "    %s\n", l)
				}
			}
		}
		fmt.Fprintf(w, "\nUpgrading: https://flotila.dev/guide/upgrading\n")
	case u.OK.IsZero() && u.Error != "":
		fmt.Fprintf(w, "The update check has not succeeded yet: %s\n", u.Error)
	case u.OK.IsZero():
		fmt.Fprintln(w, "Not checked for updates yet (the control plane checks once a day).")
	default:
		fmt.Fprintf(w, "Up to date (checked %s).\n", u.OK.Local().Format("2006-01-02 15:04"))
	}
}
