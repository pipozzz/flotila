package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// cliNodeMaint is a maintenance window as /api/cluster/maintenance returns it.
type cliNodeMaint struct {
	ID       string    `json:"id"`
	Node     string    `json:"node_id"`
	NodeName string    `json:"node_name"`
	Reason   string    `json:"reason"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Status   string    `json:"status"`
	EndedBy  string    `json:"ended_by"`
	Waiting  string    `json:"waiting"`
	Error    string    `json:"error"`
}

// cmdNodes: flotila nodes [list] (admin): the cluster's nodes; nodes
// maintenance [list|add|end|cancel]: scheduled maintenance windows; nodes
// meta: a node's meta keys.
func cmdNodes(args []string) error {
	if len(args) == 0 || args[0] == "list" || strings.HasPrefix(args[0], "-") {
		return listNodes(args)
	}
	if len(args) > 0 && args[0] == "meta" {
		return cmdNodeMeta(args[1:])
	}
	if args[0] != "maintenance" {
		return errArgs
	}
	fs := flag.NewFlagSet("nodes maintenance", flag.ContinueOnError)
	node := fs.String("node", "", "list: only this node's windows (ID or name)")
	start := fs.String("start", "", "add: when it starts, RFC 3339 (2026-12-24T02:00:00Z) or in a while (+30m); default now")
	duration := fs.String("duration", "", "add: how long, e.g. 2h or 90m")
	reason := fs.String("reason", "", "add: why (shown on the Cluster page and in notifications)")
	deadline := fs.Duration("deadline", 10*time.Minute, "add: the drain's deadline: what has not moved by then is stopped (0: at once)")
	force := fs.Bool("force", false, "add: drain even when no other node can take its work")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0 || (len(pos) == 1 && pos[0] == "list"):
		var list []cliNodeMaint
		path := "/api/cluster/maintenance"
		if *node != "" {
			path += "?node=" + url.QueryEscape(*node)
		}
		if err := c.getJSON(path, &list); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		if len(list) == 0 {
			fmt.Println("no maintenance windows: flotila nodes maintenance add NODE -duration 2h")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNODE\tSTART\tEND\tSTATUS\tREASON")
		for _, m := range list {
			st := m.Status
			if m.Waiting != "" {
				st += " (" + m.Waiting + ")"
			} else if m.Error != "" {
				st += ": " + m.Error
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.ID, m.NodeName, dayOr(m.Start, ""), dayOr(m.End, ""), st, m.Reason)
		}
		return tw.Flush()
	case len(pos) == 2 && pos[0] == "add":
		if *duration == "" {
			return usagef("add: -duration is required (e.g. 2h)")
		}
		id, err := nodeID(c, pos[1])
		if err != nil {
			return err
		}
		body := map[string]any{"duration": *duration, "reason": *reason, "deadline_seconds": int(deadline.Seconds()), "force": *force}
		if *start != "" {
			if d, ok := strings.CutPrefix(*start, "+"); ok {
				dd, err := time.ParseDuration(d)
				if err != nil {
					return fmt.Errorf("-start %s: %w", *start, err)
				}
				body["start"] = time.Now().Add(dd).UTC().Format(time.RFC3339)
			} else {
				body["start"] = *start
			}
		}
		var out cliNodeMaint
		if err := c.doJSON("POST", "/api/cluster/nodes/"+url.PathEscape(id)+"/maintenance", body, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("maintenance %s of %s: %s to %s\n", out.ID, out.NodeName, dayOr(out.Start, ""), dayOr(out.End, ""))
		return nil
	case len(pos) == 2 && pos[0] == "end":
		var out cliNodeMaint
		if err := c.doJSON("POST", "/api/cluster/maintenance/"+url.PathEscape(pos[1])+"/end", nil, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("maintenance %s of %s: %s\n", out.ID, out.NodeName, out.Status)
		return nil
	case len(pos) == 2 && pos[0] == "cancel":
		if _, _, err := c.do("DELETE", "/api/cluster/maintenance/"+url.PathEscape(pos[1]), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("maintenance %s cancelled\n", pos[1])
		return nil
	}
	return errArgs
}

func listNodes(args []string) error {
	fs := flag.NewFlagSet("nodes", flag.ContinueOnError)
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || len(pos) == 1 && pos[0] != "list" {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var cl struct {
		Nodes []cliNode `json:"nodes"`
	}
	if err := c.getJSON("/api/cluster", &cl); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tID\tSTATE\tROLES\tPOOL\tADDRESS\tCPU\tMEMORY\tNOMAD")
	for _, n := range cl.Nodes {
		fmt.Fprintf(tw, "%s\t%.8s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", n.Name, n.ID, n.state(), n.roles(), n.Pool, n.Address, usedPercent(n.CPUUsed, n.CPU), usedPercent(n.MemoryUsed, n.Memory), n.Nomad)
	}
	return tw.Flush()
}

// cliNode is a node of /api/cluster.
type cliNode struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Address    string    `json:"address"`
	Pool       string    `json:"pool"`
	Status     string    `json:"status"`
	Eligible   bool      `json:"eligible"`
	Drain      *struct{} `json:"drain"`
	Server     bool      `json:"server"`
	Edge       bool      `json:"edge"`
	Nomad      string    `json:"nomad_version"`
	CPU        int64     `json:"cpu"`
	CPUUsed    int64     `json:"cpu_used"`
	Memory     int64     `json:"memory_mb"`
	MemoryUsed int64     `json:"memory_used_mb"`
}

func (n cliNode) state() string {
	switch {
	case n.Drain != nil:
		return n.Status + ", draining"
	case n.Status == "ready" && !n.Eligible:
		return "ready, takes no new work"
	}
	return n.Status
}

func (n cliNode) roles() string {
	var r []string
	if n.Server {
		r = append(r, "server")
	}
	if n.Edge {
		r = append(r, "edge")
	}
	if len(r) == 0 {
		return "-"
	}
	return strings.Join(r, ",")
}

// usedPercent is the reserved share of a node's resource.
func usedPercent(used, total int64) string {
	if total <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d%%", used*100/total)
}

// nodeID finds a node by ID, ID prefix or name.
func nodeID(c *client, ref string) (string, error) {
	var cl struct {
		Nodes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"nodes"`
	}
	if err := c.getJSON("/api/cluster", &cl); err != nil {
		return "", err
	}
	var hits []string
	for _, n := range cl.Nodes {
		if n.ID == ref || n.Name == ref {
			return n.ID, nil
		}
		if strings.HasPrefix(n.ID, ref) {
			hits = append(hits, n.ID)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		return "", fmt.Errorf("node %q: more than one node ID starts with it", ref)
	}
	return "", fmt.Errorf("node %q not found", ref)
}

// cliNodeMeta is a node's meta as /api/cluster/nodes/{id}/meta returns it.
type cliNodeMeta struct {
	Node    string `json:"node"`
	Entries []struct {
		Key       string  `json:"key"`
		Value     string  `json:"value"`
		Source    string  `json:"source"`
		Overrides *string `json:"overrides"`
		Removed   bool    `json:"removed"`
		Reserved  bool    `json:"reserved"`
	} `json:"entries"`
}

// parseNodeMetaArgs turns key=value and key- arguments into a change.
func parseNodeMetaArgs(args []string) (set map[string]string, unset []string, err error) {
	set = map[string]string{}
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok {
			if k == "" {
				return nil, nil, usagef("%q: key=value", a)
			}
			set[k] = v
		} else if k, ok := strings.CutSuffix(a, "-"); ok && k != "" {
			unset = append(unset, k)
		} else {
			return nil, nil, usagef("%q: key=value sets a key, key- removes it", a)
		}
	}
	return set, unset, nil
}

// cmdNodeMeta: flotila nodes meta NODE [key=value|key- ...] (admin).
func cmdNodeMeta(args []string) error {
	fs := flag.NewFlagSet("nodes meta", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "change reserved keys (flotila_*, connect.*) too")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	id, err := nodeID(c, pos[0])
	if err != nil {
		return err
	}
	path := "/api/cluster/nodes/" + url.PathEscape(id) + "/meta"
	var out cliNodeMeta
	if len(pos) == 1 {
		if err := c.getJSON(path, &out); err != nil {
			return err
		}
	} else {
		set, unset, err := parseNodeMetaArgs(pos[1:])
		if err != nil {
			return err
		}
		if err := c.doJSON("PATCH", path, map[string]any{"set": set, "unset": unset, "confirm": *yes}, &out); err != nil {
			return err
		}
	}
	if *asJSON {
		return c.printAnswer()
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE")
	for _, e := range out.Entries {
		src := e.Source
		switch {
		case e.Removed:
			src = "config, removed"
		case e.Overrides != nil:
			src += " (config: " + *e.Overrides + ")"
		}
		if e.Reserved {
			src += ", reserved"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Key, e.Value, src)
	}
	return tw.Flush()
}
