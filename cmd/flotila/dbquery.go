package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
)

// cmdDBQuery: flotila db query DB SQL|- [-write] [-explain plan|analyze]
// [-json] runs a statement in the SQL console (read-only unless -write),
// or prints its plan as a tree with the expensive nodes and hints.
func cmdDBQuery(args []string) error {
	fs := flag.NewFlagSet("db query", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	write := fs.Bool("write", false, "run as the superuser (the project's admins)")
	explain := fs.String("explain", "", "the plan instead of the rows: plan or analyze (runs it, rolled back)")
	asJSON := fs.Bool("json", false, "print the API's answer")
	sf := addSessionFlags(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("db query: want DB SQL (or - to read it from stdin)")
	}
	id, sql := pos[0], pos[1]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	if sql == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10+1))
		if err != nil {
			return err
		}
		sql = string(b)
	}
	if *explain != "" && *explain != "plan" && *explain != "analyze" {
		return errors.New("db query: -explain plan or analyze")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *write {
		if err := c.sessionReady("dbs", id, sf); err != nil {
			return err
		}
	}
	body := map[string]any{"sql": sql, "write": *write}
	if *explain != "" {
		body["explain"] = *explain
	}
	var raw json.RawMessage
	if err := c.doJSON("POST", "/api/dbs/"+url.PathEscape(id)+"/query", body, &raw); err != nil {
		return err
	}
	if *asJSON {
		fmt.Println(string(raw))
		return nil
	}
	if *explain != "" {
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
		more := ""
		if res.Truncated {
			more = ", truncated"
		}
		fmt.Fprintf(os.Stderr, "(%d rows%s, %d ms)\n", len(res.Rows), more, res.MS)
	} else if res.Message != "" {
		fmt.Println(res.Message)
	}
	return nil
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

func fnum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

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
