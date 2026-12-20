package main

// flotila open: an app's page in the UI, or its site, in the browser.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// cmdOpen: flotila open [APP] [-logs|-metrics|-deploys|-site] [-print]
// opens the app's page in the UI (or its site) in the browser.
func cmdOpen(args []string) error {
	a := newAppFlags("open", false)
	logs := a.fs.Bool("logs", false, "the Logs tab")
	metrics := a.fs.Bool("metrics", false, "the overview's performance charts")
	deploys := a.fs.Bool("deploys", false, "the Deploys tab")
	site := a.fs.Bool("site", false, "the app's first domain instead of the UI")
	printOnly := a.fs.Bool("print", false, "print the URL instead of opening it")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	switch len(pos) {
	case 0:
	case 1:
		*a.app = pos[0]
	default:
		return errors.New("open: one app")
	}
	n := 0
	for _, b := range []bool{*logs, *metrics, *deploys, *site} {
		if b {
			n++
		}
	}
	if n > 1 {
		return errors.New("open: one of -logs, -metrics, -deploys or -site")
	}
	var u string
	if *site {
		id, err := a.appID()
		if err != nil {
			return err
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		var res struct {
			App app.App `json:"app"`
		}
		if err := c.getJSON(appPath(id), &res); err != nil {
			return err
		}
		if u = siteURL(&res.App); u == "" {
			return fmt.Errorf("open: %s has no domain", id)
		}
	} else {
		base := os.Getenv("FLOTILA_URL")
		if base == "" {
			base = loadConfig().URL
		}
		if base == "" {
			return errors.New("no server: run flotila login, or set FLOTILA_URL")
		}
		id := ""
		if strings.TrimSpace(*a.app) != "" {
			if id, err = a.appID(); err != nil {
				return err
			}
		}
		tab := ""
		switch {
		case *logs:
			tab = "logs"
		case *deploys:
			tab = "deploys"
		}
		if id == "" && (*logs || *metrics || *deploys) {
			return errors.New("which app? flotila open APP (or -a, FLOTILA_APP)")
		}
		u = uiURL(base, id, tab)
	}
	if *printOnly {
		fmt.Println(u)
		return nil
	}
	if err := openBrowser(u); err != nil {
		fmt.Println(u)
		return fmt.Errorf("open: %w (the URL is above)", err)
	}
	return nil
}

// uiURL: the UI's page of an app (hash routes, see web/src/lib/router.svelte.js),
// or the overview without one. The overview tab holds the metrics.
func uiURL(base, id, tab string) string {
	u := strings.TrimRight(base, "/") + "/#/"
	if id == "" {
		return u
	}
	u += "apps/" + url.PathEscape(id)
	if tab != "" {
		u += "/" + tab
	}
	return u
}

// siteURL: https:// and the app's first domain that is not a wildcard.
func siteURL(a *app.App) string {
	for _, d := range a.AllDomains() {
		if d != "" && !strings.HasPrefix(d, "*") {
			return "https://" + d
		}
	}
	return ""
}

// openBrowser starts the desktop's browser on u (a variable for tests).
var openBrowser = func(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}
