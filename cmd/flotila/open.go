package main

// flotila open: an app's page in the UI, or its site, in the browser.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// cmdOpen: flotila open [APP|TERM] [-logs|-metrics|-deploys|-activity|-site] [-print]
// opens the app's page in the UI (or its site) in the browser; a TERM
// that is not an app ID is searched for (a project, database, domain, …).
func cmdOpen(args []string) error {
	a := newAppFlags("open", false)
	logs := a.fs.Bool("logs", false, "the Logs tab")
	metrics := a.fs.Bool("metrics", false, "the Metrics tab")
	deploys := a.fs.Bool("deploys", false, "the Deploys tab")
	activity := a.fs.Bool("activity", false, "the Activity tab")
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
		return usagef("open: one app")
	}
	n := 0
	for _, b := range []bool{*logs, *metrics, *deploys, *activity, *site} {
		if b {
			n++
		}
	}
	if n > 1 {
		return usagef("open: one of -logs, -metrics, -deploys, -activity or -site")
	}
	// A term that is not an app's ID (project/environment/name or
	// p--e--n) is looked up with the API's search.
	var found *searchHit
	if term := strings.TrimSpace(*a.app); term != "" && !looksLikeAppID(term) {
		if found, err = resolveTerm(term, *logs || *metrics || *deploys || *activity || *site); err != nil {
			return err
		}
		if found.Type == "app" {
			*a.app, found = found.ID, nil
		}
	}
	var u string
	if found != nil {
		base, err := uiBase()
		if err != nil {
			return err
		}
		u = strings.TrimRight(base, "/") + "/" + found.URL
	} else if *site {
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
		base, err := uiBase()
		if err != nil {
			return err
		}
		id := ""
		if strings.TrimSpace(*a.app) != "" {
			if id, err = a.appID(); err != nil {
				return err
			}
		} else {
			id, _ = implicitApp() // the linked app, if any
		}
		tab := ""
		switch {
		case *logs:
			tab = "logs"
		case *deploys:
			tab = "deploys"
		case *metrics:
			tab = "metrics"
		case *activity:
			tab = "activity"
		}
		if id == "" && (*logs || *metrics || *deploys || *activity) {
			return usagef("which app? flotila open APP (or -a, FLOTILA_APP)")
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

func uiBase() (string, error) {
	base := os.Getenv("FLOTILA_URL")
	if base == "" {
		base = loadConfig().URL
	}
	if base == "" {
		return "", errors.New("no server: run flotila login, or set FLOTILA_URL")
	}
	return base, nil
}

// looksLikeAppID: project/environment/name or an ID with "--".
func looksLikeAppID(s string) bool {
	return strings.Count(s, "/") == 2 || strings.Contains(s, app.Sep)
}

// searchHit is one result of GET /api/search.
type searchHit struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	URL      string `json:"url"`
	Match    string `json:"match"`
}

// resolveTerm finds what a search term names: the only result, or the
// only exact match (apps first); appOnly keeps apps (for -logs, -site, …).
// Several candidates are an error that lists them.
func resolveTerm(term string, appOnly bool) (*searchHit, error) {
	c, err := newClient()
	if err != nil {
		return nil, err
	}
	var res struct {
		Results []searchHit `json:"results"`
	}
	if err := c.getJSON("/api/search?"+url.Values{"q": {term}, "limit": {"20"}}.Encode(), &res); err != nil {
		return nil, err
	}
	hits := res.Results
	if appOnly {
		hits = slices.DeleteFunc(hits, func(h searchHit) bool { return h.Type != "app" })
	}
	if len(hits) == 0 {
		return nil, fmt.Errorf("open: nothing matches %q", term)
	}
	if len(hits) == 1 {
		return &hits[0], nil
	}
	var exact []searchHit
	for _, h := range hits {
		if h.Match == "exact" {
			exact = append(exact, h)
		}
	}
	if apps := slices.DeleteFunc(slices.Clone(exact), func(h searchHit) bool { return h.Type != "app" }); len(apps) == 1 {
		return &apps[0], nil
	}
	if len(exact) == 1 {
		return &exact[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "open: %q matches several; name one of them:", term)
	for _, h := range hits {
		name := h.Title
		if h.Type == "app" {
			name = strings.ReplaceAll(h.ID, app.Sep, "/")
		}
		fmt.Fprintf(&b, "\n  %-12s %s  (%s)", h.Type, name, h.Subtitle)
	}
	return nil, errors.New(b.String())
}

// uiURL: the UI's page of an app (hash routes, see web/src/lib/router.svelte.js),
// or the overview without one.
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
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // flotila ui runs on: leave no zombie
	return nil
}
