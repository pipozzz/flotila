package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
)

// cmdDBQuery: flotila addon query DB SQL|- [-write] [-explain plan|analyze]
// [-json] [-csv] runs a statement in the SQL console (read-only unless
// -write), or prints its plan as a tree with the expensive nodes and
// hints. -saved NAME [-p k=v]... runs a saved or built-in query with its
// parameters, -list lists them.
func cmdDBQuery(args []string) error {
	fs := flag.NewFlagSet("addon query", flag.ContinueOnError)
	write := fs.Bool("write", false, "run as the superuser (the project's admins)")
	explain := fs.String("explain", "", "the plan instead of the rows: plan or analyze (runs it, rolled back)")
	database := fs.String("database", "", "a database inside the add-on (default: the main one)")
	asJSON := jsonFlag(fs)
	asCSV := fs.Bool("csv", false, "print the rows as CSV")
	saved := fs.String("saved", "", "run a saved or built-in query by name or ID")
	list := fs.Bool("list", false, "list the database's saved and built-in queries")
	var params paramFlags
	fs.Var(&params, "p", "a saved query's parameter: name=value (repeat for more)")
	sf := addSessionFlags(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if *explain != "" && *explain != "plan" && *explain != "analyze" {
		return usagef("addon query: -explain takes plan or analyze, not %q: -explain plan DB SQL", *explain)
	}
	if (*saved != "" || *list) && len(pos) != 1 {
		return usagef("addon query: want DB with -saved or -list")
	}
	if *saved == "" && !*list && len(pos) != 2 {
		return usagef("addon query: want DB SQL (or - to read it from stdin)")
	}
	if len(params) > 0 && *saved == "" {
		return usagef("addon query: -p goes with -saved")
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	if *list || *saved != "" {
		c, err := newClient()
		if err != nil {
			return err
		}
		var lr struct {
			Queries []cliSavedQuery `json:"queries"`
		}
		if err := c.doJSON("GET", "/api/addons/"+url.PathEscape(id)+"/queries", nil, &lr); err != nil {
			return err
		}
		if *list {
			if *asJSON {
				return json.NewEncoder(os.Stdout).Encode(lr)
			}
			printSavedQueries(os.Stdout, lr.Queries)
			return nil
		}
		q, err := findCLISavedQuery(lr.Queries, *saved)
		if err != nil {
			return fmt.Errorf("addon query: %w", err)
		}
		if q == nil {
			return fmt.Errorf("addon query: no saved query %q for %s (-list shows them)", *saved, id)
		}
		if *write {
			return usagef("addon query: a saved query runs with its own write flag; leave out -write")
		}
		if q.Write {
			if err := c.sessionReady("addons", id, sf); err != nil {
				return err
			}
		}
		body := map[string]any{"saved": q.ID}
		if *database != "" {
			body["database"] = *database
		}
		if len(params) > 0 {
			body["params"] = map[string]string(params)
		}
		if *explain != "" {
			body["explain"] = *explain
		}
		return runConsole(c, id, body, *explain != "", *asJSON, *asCSV)
	}
	sql := pos[1]
	if sql == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10+1))
		if err != nil {
			return err
		}
		sql = string(b)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *write {
		if err := c.sessionReady("addons", id, sf); err != nil {
			return err
		}
	}
	body := map[string]any{"sql": sql, "write": *write}
	if *database != "" {
		body["database"] = *database
	}
	if *explain != "" {
		body["explain"] = *explain
	}
	return runConsole(c, id, body, *explain != "", *asJSON, *asCSV)
}

// runConsole sends a console request and prints its answer.
func runConsole(c *client, id string, body map[string]any, explain, asJSON, asCSV bool) error {
	var raw json.RawMessage
	if err := c.doJSON("POST", "/api/addons/"+url.PathEscape(id)+"/query", body, &raw); err != nil {
		return err
	}
	if asJSON {
		fmt.Println(string(raw))
		return nil
	}
	if explain {
		var e cliExplain
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		printExplain(os.Stdout, e)
		return nil
	}
	var res struct {
		Columns   []string   `json:"columns"`
		Rows      [][]string `json:"rows"`
		Truncated bool       `json:"truncated"`
		Message   string     `json:"message"`
		MS        int64      `json:"ms"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return err
	}
	if asCSV && len(res.Columns) > 0 {
		cw := csv.NewWriter(os.Stdout)
		cw.Write(res.Columns)
		cw.WriteAll(res.Rows)
		if res.Truncated {
			fmt.Fprintln(os.Stderr, "(truncated)")
		}
		return cw.Error()
	}
	if len(res.Columns) > 0 {
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, strings.Join(res.Columns, "\t"))
		for _, r := range res.Rows {
			for i := range r {
				r[i] = strings.NewReplacer("\t", " ", "\n", " ").Replace(r[i])
			}
			fmt.Fprintln(tw, strings.Join(r, "\t"))
		}
		tw.Flush()
		more, rows := "", "rows"
		if len(res.Rows) == 1 {
			rows = "row"
		}
		if res.Truncated {
			more = ", truncated"
		}
		fmt.Fprintf(os.Stderr, "(%d %s%s, %d ms)\n", len(res.Rows), rows, more, res.MS)
	} else if res.Message != "" {
		fmt.Println(res.Message)
	}
	return nil
}

// paramFlags collects -p name=value.
type paramFlags map[string]string

func (p *paramFlags) String() string { return "" }

func (p *paramFlags) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" {
		return usagef("want name=value")
	}
	if *p == nil {
		*p = paramFlags{}
	}
	(*p)[k] = val
	return nil
}

type cliSavedQuery struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Write       bool   `json:"write"`
	Shared      bool   `json:"shared"`
	Builtin     bool   `json:"builtin"`
	Database    string `json:"addon"`
	Params      []struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Default string `json:"default"`
	} `json:"params"`
}

// findCLISavedQuery finds a query by ID, else by a name only one query
// has, like the server.
func findCLISavedQuery(list []cliSavedQuery, ref string) (*cliSavedQuery, error) {
	for i := range list {
		if list[i].ID == ref {
			return &list[i], nil
		}
	}
	var found *cliSavedQuery
	for i := range list {
		if strings.EqualFold(list[i].Name, ref) {
			if found != nil {
				return nil, fmt.Errorf("several saved queries are named %q: give its ID (-list -json shows them)", ref)
			}
			found = &list[i]
		}
	}
	return found, nil
}

func printSavedQueries(w io.Writer, list []cliSavedQuery) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tWHERE\tPARAMS\tDESCRIPTION")
	for _, q := range list {
		where := "own"
		switch {
		case q.Builtin:
			where = "built-in"
		case q.Shared:
			where = "shared"
		}
		if !q.Builtin && q.Database == "" {
			where += " (kind)"
		}
		if q.Write {
			where += ", writes"
		}
		var ps []string
		for _, p := range q.Params {
			s := p.Name + ":" + p.Type
			if p.Default != "" {
				s += "=" + p.Default
			}
			ps = append(ps, s)
		}
		desc := []rune(q.Description)
		if len(desc) > 70 {
			desc = append(desc[:67], []rune("...")...)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", q.Name, where, strings.Join(ps, " "), string(desc))
	}
	tw.Flush()
}

type cliPlanNode struct {
	ID         int            `json:"id"`
	Type       string         `json:"type"`
	Relation   string         `json:"relation"`
	Index      string         `json:"index"`
	Rows       *float64       `json:"rows"`
	Cost       *float64       `json:"cost"`
	ActualRows *float64       `json:"actual_rows"`
	ActualMS   *float64       `json:"actual_ms"`
	Loops      *float64       `json:"loops"`
	Share      float64        `json:"share"`
	Hot        bool           `json:"hot"`
	Children   []*cliPlanNode `json:"children"`
}

type cliExplain struct {
	Explain     string       `json:"explain"`
	Plan        *cliPlanNode `json:"plan"`
	Unit        string       `json:"unit"`
	PlanningMS  *float64     `json:"planning_ms"`
	ExecutionMS *float64     `json:"execution_ms"`
	Hints       []struct {
		Node    int    `json:"node"`
		Message string `json:"message"`
	} `json:"hints"`
}

// fnum prints a number of a plan with at most three decimals.
func fnum(f float64) string {
	if r := math.Round(f*1000) / 1000; r != 0 || f == 0 {
		return strconv.FormatFloat(r, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', 2, 64)
}

// printExplain prints the tree, one node a line: type on relation using
// index, estimates, what ANALYZE measured, its share; hot nodes with "*".
func printExplain(w io.Writer, e cliExplain) {
	hinted := map[int]bool{}
	for _, h := range e.Hints {
		hinted[h.Node] = true
	}
	var walk func(n *cliPlanNode, indent string)
	walk = func(n *cliPlanNode, indent string) {
		mark := "  "
		if n.Hot {
			mark = "* "
		}
		line := n.Type
		if n.Relation != "" {
			line += " on " + n.Relation
		}
		if n.Index != "" {
			line += " using " + n.Index
		}
		var parts []string
		if n.Rows != nil {
			parts = append(parts, "rows="+fnum(*n.Rows))
		}
		if n.Cost != nil {
			parts = append(parts, "cost="+fnum(*n.Cost))
		}
		if n.ActualRows != nil {
			a := "actual rows=" + fnum(*n.ActualRows)
			if n.Loops != nil && *n.Loops != 1 {
				a += " loops=" + fnum(*n.Loops)
			}
			parts = append(parts, a)
		}
		if n.ActualMS != nil {
			parts = append(parts, "time="+fnum(*n.ActualMS)+"ms")
		}
		if n.Share > 0 {
			parts = append(parts, fmt.Sprintf("%.1f%%", n.Share))
		}
		if hinted[n.ID] {
			parts = append(parts, "!")
		}
		fmt.Fprintf(w, "%s%s%s  (%s)\n", mark, indent, line, strings.Join(parts, ", "))
		for _, c := range n.Children {
			walk(c, indent+"  ")
		}
	}
	if e.Plan != nil {
		walk(e.Plan, "")
	}
	if e.PlanningMS != nil || e.ExecutionMS != nil {
		var t []string
		if e.PlanningMS != nil {
			t = append(t, "planning "+fnum(*e.PlanningMS)+" ms")
		}
		if e.ExecutionMS != nil {
			t = append(t, "execution "+fnum(*e.ExecutionMS)+" ms")
		}
		fmt.Fprintln(w, strings.Join(t, ", "))
	}
	for _, h := range e.Hints {
		fmt.Fprintf(w, "! %s\n", h.Message)
	}
}
