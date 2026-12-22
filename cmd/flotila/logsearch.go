package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
)

// flotila logs search: central logs (all apps of a project, environment,
// or the platform's jobs) with the log search's filters, or a saved
// search by name; -save stores the filters as a saved search, -list shows
// the saved ones.

type savedSearch struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Shared      bool   `json:"shared,omitempty"`
	Owner       string `json:"owner,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Service     string `json:"service,omitempty"`
	Level       string `json:"level,omitempty"`
	Q           string `json:"q,omitempty"`
	Trace       string `json:"trace,omitempty"`
	Range       string `json:"range,omitempty"`
	Query       string `json:"query,omitempty"`
	Error       string `json:"error,omitempty"`
}

type centralLine struct {
	Time    string `json:"time"`
	Message string `json:"message"`
	Level   string `json:"level"`
	App     string `json:"app"`
	Service string `json:"service"`
	Project string `json:"project"`
	Env     string `json:"environment"`
	Job     string `json:"job"`
}

func cmdLogSearch(args []string) error {
	fs := flag.NewFlagSet("logs search", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	saved := fs.String("saved", "", "run the saved search of this name (other flags change it)")
	save := fs.String("save", "", "save the filters as a search of this name")
	shared := fs.Bool("shared", false, "with -save: share it with the project (-p; its deployers)")
	list := fs.Bool("list", false, "list the saved searches (of -p's project only, if given)")
	scope := fs.String("scope", "", "apps (default), platform or all (admins)")
	project := fs.String("p", "", "project")
	env := fs.String("e", "", "environment")
	appName := fs.String("app", "", "app or database name")
	service := fs.String("s", "", "service (task group)")
	level := fs.String("level", "", "error, warn or info: that level and worse")
	text := fs.String("q", "", "text in the line (any case)")
	trace := fs.String("trace", "", "lines of this trace ID")
	rng := fs.String("range", "", "15m, 1h (default), 6h, 24h or 7d")
	limit := fs.Int("n", 200, "lines, newest first (1 to 1000)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("logs search: no arguments (filters are flags)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *list {
		var out struct {
			Searches []savedSearch `json:"searches"`
		}
		if err := c.getJSON("/api/logs/searches?"+url.Values{"project": {*project}}.Encode(), &out); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out.Searches)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSHARED\tOWNER\tFILTER")
		for _, s := range out.Searches {
			f := s.Query
			if s.Error != "" {
				f = "(" + s.Error + ")"
			}
			fmt.Fprintf(tw, "%s\t%v\t%s\t%s\n", s.Name, s.Shared, s.Owner, f)
		}
		return tw.Flush()
	}
	var ls savedSearch
	if *saved != "" {
		var out struct {
			Searches []savedSearch `json:"searches"`
		}
		if err := c.getJSON("/api/logs/searches", &out); err != nil {
			return err
		}
		// A name both own and shared: the own one.
		i := slices.IndexFunc(out.Searches, func(s savedSearch) bool { return strings.EqualFold(s.Name, *saved) && !s.Shared })
		if i < 0 {
			i = slices.IndexFunc(out.Searches, func(s savedSearch) bool { return strings.EqualFold(s.Name, *saved) })
		}
		if i < 0 {
			return fmt.Errorf("no saved search %q (flotila logs search -list)", *saved)
		}
		ls = out.Searches[i]
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for name, p := range map[string]struct {
		dst *string
		v   string
	}{"scope": {&ls.Scope, *scope}, "p": {&ls.Project, *project}, "e": {&ls.Environment, *env}, "app": {&ls.App, *appName},
		"s": {&ls.Service, *service}, "level": {&ls.Level, *level}, "q": {&ls.Q, *text}, "trace": {&ls.Trace, *trace}, "range": {&ls.Range, *rng}} {
		if set[name] {
			*p.dst = p.v
		}
	}
	if *save != "" {
		body := ls
		body.ID, body.Owner, body.Query, body.Error = "", "", "", ""
		body.Name, body.Shared = *save, *shared
		var out savedSearch
		if err := c.doJSON("POST", "/api/logs/searches", body, &out); err != nil {
			return err
		}
		where := "yours"
		if out.Shared {
			where = "shared with project " + out.Project
		}
		fmt.Fprintf(os.Stderr, "Saved search %q (%s): %s\n", out.Name, where, out.Query)
	}
	q := url.Values{"limit": {fmt.Sprint(*limit)}}
	for k, v := range map[string]string{"scope": ls.Scope, "project": ls.Project, "environment": ls.Environment, "app": ls.App,
		"service": ls.Service, "level": ls.Level, "q": ls.Q, "trace": ls.Trace, "range": ls.Range} {
		if v != "" {
			q.Set(k, v)
		}
	}
	var res struct {
		Entries []centralLine `json:"entries"`
		More    bool          `json:"more"`
	}
	if err := c.getJSON("/api/logs?"+q.Encode(), &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(res.Entries)
	}
	// Oldest first, like a terminal.
	for i := len(res.Entries) - 1; i >= 0; i-- {
		e := res.Entries[i]
		src := e.Job
		if e.App != "" {
			src = e.Project + "/" + e.Env + "/" + e.App
			if e.Service != "" {
				src += "/" + e.Service
			}
		}
		fmt.Printf("%s %s %s\n", e.Time, src, strings.TrimRight(e.Message, "\n"))
	}
	if res.More {
		fmt.Fprintf(os.Stderr, "(more lines before these: a narrower filter or -n)\n")
	}
	return nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
