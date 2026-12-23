package main

// flotila link: a directory remembers its app in .flotila/link, so the
// commands run inside it need no -a. Without a link, the single app of
// ./flotila.yaml is the default. And the browser login: flotila login
// without a token asks the server for a request, opens the UI where a
// signed-in user approves it, and collects the token sealed to a key only
// this process has.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/yamlx"
	"golang.org/x/term"
)

const linkFile = ".flotila/link"

// appLink is what .flotila/link holds.
type appLink struct {
	URL         string `json:"url,omitempty"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	App         string `json:"app"`
}

func (l appLink) id() string { return app.MakeID(l.Project, l.Environment, l.App) }

func (l appLink) String() string { return l.Project + "/" + l.Environment + "/" + l.App }

// findLink looks for .flotila/link in the working directory and its
// parents (like git), returning the link and its file ("" when none).
func findLink() (appLink, string) {
	dir, err := os.Getwd()
	if err != nil {
		return appLink{}, ""
	}
	for {
		p := filepath.Join(dir, linkFile)
		if b, err := os.ReadFile(p); err == nil {
			var l appLink
			if json.Unmarshal(b, &l) == nil && l.Project != "" && l.Environment != "" && l.App != "" {
				return l, p
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return appLink{}, ""
		}
		dir = parent
	}
}

// writeLink writes dir/.flotila/link.
func writeLink(dir string, l appLink) (string, error) {
	p := filepath.Join(dir, linkFile)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	return p, os.WriteFile(p, append(b, '\n'), 0o644)
}

// yamlApp is the single app of ./flotila.yaml ("" when there is no file,
// or more than one app).
func yamlApp() string {
	b, err := os.ReadFile("flotila.yaml")
	if err != nil {
		return ""
	}
	j, err := yamlx.ToJSON(b)
	if err != nil {
		return ""
	}
	var doc struct {
		Project      string `json:"project"`
		Environments map[string]struct {
			Apps map[string]json.RawMessage `json:"apps"`
		} `json:"environments"`
	}
	if json.Unmarshal(j, &doc) != nil || doc.Project == "" {
		return ""
	}
	id := ""
	for env, e := range doc.Environments {
		for name := range e.Apps {
			if id != "" {
				return ""
			}
			id = app.MakeID(doc.Project, env, name)
		}
	}
	return id
}

// implicitApp: the app commands use without -a or FLOTILA_APP: the link,
// else the single app of ./flotila.yaml. from says where it came from. A
// link to another server than the one signed in to is not used.
func implicitApp() (id, from string) {
	if l, p := findLink(); p != "" {
		if base := currentBase(); l.URL != "" && base != "" && strings.TrimRight(l.URL, "/") != strings.TrimRight(base, "/") {
			fmt.Fprintf(os.Stderr, "warning: %s links %s on %s, but you are signed in to %s: not used (flotila link again, or -a)\n", p, l, l.URL, base)
		} else {
			return l.id(), p
		}
	}
	if id := yamlApp(); id != "" {
		return id, "flotila.yaml"
	}
	return "", ""
}

// currentBase: the server commands talk to.
func currentBase() string {
	if b := os.Getenv("FLOTILA_URL"); b != "" {
		return b
	}
	return loadConfig().URL
}

// cmdLink: flotila link [APP] [-p P] [-e E] [-n NAME] [-dir D].
func cmdLink(args []string) error {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	project := fs.String("p", "", "project")
	env := fs.String("e", "", "environment")
	name := fs.String("n", "", "app name")
	dir := fs.String("dir", ".", "the directory to link")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New("usage: flotila link [APP] [-p PROJECT] [-e ENV] [-n NAME]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var apps []struct{ ID, Project, Environment, Name string }
	if err := c.getJSON("/api/apps", &apps); err != nil {
		return err
	}
	var want string
	if len(pos) == 1 {
		want = pos[0]
		if strings.Count(want, "/") == 2 {
			want = strings.ReplaceAll(want, "/", app.Sep)
		}
	}
	var cands []appLink
	for _, a := range apps {
		l := appLink{Project: a.Project, Environment: a.Environment, App: a.Name}
		switch {
		case want != "" && a.ID != want:
		case *project != "" && a.Project != *project:
		case *env != "" && a.Environment != *env:
		case *name != "" && a.Name != *name:
		default:
			cands = append(cands, l)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].String() < cands[j].String() })
	var l appLink
	switch {
	case len(cands) == 0:
		return errors.New("link: no app you can see matches (flotila apps lists them)")
	case len(cands) == 1:
		l = cands[0]
	case !term.IsTerminal(int(os.Stdin.Fd())):
		return fmt.Errorf("link: %d apps match; name one (flotila link PROJECT/ENV/NAME, or -p -e -n)", len(cands))
	default:
		if l, err = pickApp(cands); err != nil {
			return err
		}
	}
	l.URL = c.base
	p, err := writeLink(*dir, l)
	if err != nil {
		return err
	}
	fmt.Printf("Linked %s to %s (%s). Commands here now default to it; flotila unlink removes the link.\n", filepath.Dir(filepath.Dir(p)), l, p)
	if gi := filepath.Join(*dir, ".gitignore"); !gitignored(gi) {
		fmt.Println("Tip: add .flotila/ to .gitignore (the link is yours, not the repository's).")
	}
	return nil
}

// pickApp asks for one of apps by number, grouped by project/environment.
func pickApp(apps []appLink) (appLink, error) {
	in := bufio.NewReader(os.Stdin)
	last := ""
	for i, a := range apps {
		if g := a.Project + "/" + a.Environment; g != last {
			fmt.Printf("%s\n", g)
			last = g
		}
		fmt.Printf("  %3d  %s\n", i+1, a.App)
	}
	for {
		fmt.Printf("App to link (1-%d): ", len(apps))
		line, err := in.ReadString('\n')
		n, convErr := strconv.Atoi(strings.TrimSpace(line))
		if convErr == nil && n >= 1 && n <= len(apps) {
			return apps[n-1], nil
		}
		if err != nil {
			return appLink{}, errors.New("link: nothing picked")
		}
	}
}

// gitignored: the .gitignore file names .flotila/.
func gitignored(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		switch strings.TrimSpace(l) {
		case ".flotila", ".flotila/", "/.flotila", "/.flotila/":
			return true
		}
	}
	return false
}

// ensureGitignore adds .flotila/ to dir/.gitignore (made when missing).
func ensureGitignore(dir string) (bool, error) {
	p := filepath.Join(dir, ".gitignore")
	if gitignored(p) {
		return false, nil
	}
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	b = append(b, "# flotila link (per checkout)\n.flotila/\n"...)
	return true, os.WriteFile(p, b, 0o644)
}

// cmdUnlink: flotila unlink removes the link found from here.
func cmdUnlink([]string) error {
	l, p := findLink()
	if p == "" {
		return errors.New("unlink: no .flotila/link here or above")
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	os.Remove(filepath.Dir(p)) // only when empty
	fmt.Printf("Unlinked %s (%s).\n", l, p)
	return nil
}

// browserLogin runs the device flow against base and returns the token.
func browserLogin(base string, open bool) (string, error) {
	key, err := seal.NewKey()
	if err != nil {
		return "", err
	}
	host, _ := os.Hostname()
	cl := newClientFrom(base, "")
	var req struct {
		Code, Secret, URL, Name string
		ExpiresIn               int `json:"expires_in"`
		Interval                int
	}
	if err := cl.doJSON("POST", "/api/cli-auth", map[string]string{"host": host, "public_key": key.Public}, &req); err != nil {
		return "", fmt.Errorf("browser login: %w (flotila login -token pastes a token instead)", err)
	}
	if req.Code == "" || req.Secret == "" {
		return "", errors.New("browser login: the server did not start a request (an older flotila? use flotila login -token)")
	}
	link := req.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		link = strings.TrimRight(base, "/") + "/#/cli-auth?code=" + url.QueryEscape(req.Code)
	}
	fmt.Fprintf(os.Stderr, "Your code: %s\n", req.Code)
	opened := false
	if open {
		opened = openBrowser(link) == nil
	}
	if opened {
		fmt.Fprintf(os.Stderr, "Approve the login in the browser that just opened (check that it shows %s), or open:\n  %s\n", req.Code, link)
	} else {
		fmt.Fprintf(os.Stderr, "Open this link signed in to flotila and approve the code %s:\n  %s\n", req.Code, link)
	}
	fmt.Fprintln(os.Stderr, "Waiting for approval (Ctrl-C to stop)…")
	every := time.Duration(max(req.Interval, 1)) * time.Second
	body, _ := json.Marshal(map[string]string{"code": req.Code, "secret": req.Secret})
	// The deadline by this machine's clock, which need not match the server's.
	life := time.Duration(req.ExpiresIn) * time.Second
	if life <= 0 || life > time.Hour {
		life = 10 * time.Minute
	}
	deadline := time.Now().Add(life + 30*time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(every)
		b, code, err := cl.do("POST", "/api/cli-auth/poll", body)
		switch {
		case code == 202:
			continue
		case code == 429 || code >= 500 || code == 0:
			time.Sleep(5 * time.Second) // keep trying until the request expires
			continue
		case err != nil:
			return "", fmt.Errorf("browser login: %w", err)
		}
		var out struct {
			Status      string `json:"status"`
			SealedToken string `json:"sealed_token"`
			User        string `json:"user"`
		}
		if err := json.Unmarshal(b, &out); err != nil || out.Status != "approved" {
			return "", errors.New("browser login: unexpected answer")
		}
		p, _, err := seal.Open([]seal.Key{key}, out.SealedToken)
		if err != nil || p.Key != "FLOTILA_TOKEN" || p.Value == "" {
			return "", errors.New("browser login: the token does not open with this login's key")
		}
		return p.Value, nil
	}
	return "", errors.New("browser login: not approved within 10 minutes; run flotila login again")
}
