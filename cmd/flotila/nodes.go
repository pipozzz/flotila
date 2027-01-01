package main

import (
	"cmp"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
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
// add|remove; nodes maintenance [list|add|end|cancel]: scheduled maintenance windows; nodes
// meta: a node's meta keys.
func cmdNodes(args []string) error {
	if len(args) == 0 || args[0] == "list" || strings.HasPrefix(args[0], "-") {
		return listNodes(args)
	}
	if len(args) > 0 && args[0] == "meta" {
		return cmdNodeMeta(args[1:])
	}
	if args[0] == "add" {
		return addNode(args[1:])
	}
	if args[0] == "drain" || args[0] == "resume" {
		return drainNode(args[0], args[1:])
	}
	if args[0] == "remove" {
		return removeNode(args[1:])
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
		Nodes    []cliNode    `json:"nodes"`
		Machines []cliMachine `json:"machines"`
	}
	if err := c.getJSON("/api/cluster", &cl); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tID\tSTATE\tROLES\tPOOL\tADDRESS\tCPU\tMEMORY\tNOMAD\tSERVER")
	for _, n := range cl.Nodes {
		fmt.Fprintf(tw, "%s\t%.8s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", n.Name, n.ID, n.state(), n.roles(), n.Pool, n.Address, usedPercent(n.CPUUsed, n.CPU), usedPercent(n.MemoryUsed, n.Memory), n.Nomad, n.Machine)
	}
	for _, m := range cl.Machines {
		st := "joining"
		if m.Late {
			st = "has not joined"
		}
		fmt.Fprintf(tw, "%s\t-\t%s\t-\t%s\t-\t-\t-\t-\t%s\n", m.Name, st, m.Pool, &m)
	}
	return tw.Flush()
}

// cliMachine is a cloud server flotila made for a node that has not joined.
type cliMachine struct {
	Name  string `json:"name"`
	Pool  string `json:"pool"`
	Late  bool   `json:"late"`
	Cloud string `json:"cloud"`
	Type  string `json:"type"`
	Group string `json:"group"` // the autoscaling group that made it
}

// String says which server flotila can delete with the node; "-": none.
func (m *cliMachine) String() string {
	switch {
	case m == nil:
		return "-"
	case m.Group != "":
		return fmt.Sprintf("%s in %s, group %s", m.Type, m.Cloud, m.Group)
	}
	return fmt.Sprintf("%s in %s", m.Type, m.Cloud)
}

// addNode: flotila nodes add (admin): a client node in a cloud account, or
// without -cloud the command that joins a machine of one's own.
func addNode(args []string) error {
	fs := flag.NewFlagSet("nodes add", flag.ContinueOnError)
	cloud := fs.String("cloud", "", "make a server in this cloud account (flotila api /api/clouds lists them)")
	typ := fs.String("type", "", "with -cloud: the server's size; without it the sizes and prices are listed")
	location := fs.String("location", "", "with -cloud: where; default where most of the cluster is")
	pool := fs.String("pool", "default", "the node pool it joins")
	edge := fs.Bool("edge", false, "run the edge on it (public ports 80 and 443)")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errArgs
	}
	if *cloud == "" && (*typ != "" || *location != "") {
		return usagef("-type and -location need -cloud")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if *cloud == "" {
		var out struct {
			Command string    `json:"command"`
			Expires time.Time `json:"expires"`
		}
		if err := c.doJSON("POST", "/api/cluster/join", map[string]any{"pool": *pool, "edge": *edge}, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Fprintf(os.Stderr, "Run this as root on the new machine before %s. It lets a machine into the cluster: keep it to yourself.\n", dayOr(out.Expires, "tomorrow"))
		fmt.Println(out.Command)
		return nil
	}
	if *typ == "" || *location == "" {
		var o cliCloudOffer
		if err := c.getJSON("/api/cluster/clouds/"+url.PathEscape(*cloud), &o); err != nil {
			return err
		}
		if *location == "" {
			*location = o.Location
		}
		if *typ == "" {
			if *asJSON {
				return c.printAnswer()
			}
			return o.print(*cloud, *location)
		}
	}
	var out struct {
		Name string `json:"name"`
	}
	if err := c.doJSON("POST", "/api/cluster/nodes", map[string]any{"cloud": *cloud, "type": *typ, "location": *location, "pool": *pool, "edge": *edge}, &out); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("%s is being made; it joins in a few minutes (flotila nodes)\n", out.Name)
	return nil
}

// cliCloudOffer is what a cloud account has for a new node.
type cliCloudOffer struct {
	Location  string `json:"location"`
	Locations []struct {
		Name string `json:"name"`
	} `json:"locations"`
	Types []cliCloudType `json:"types"`
}

type cliCloudType struct {
	Name     string             `json:"name"`
	Cores    int                `json:"cores"`
	MemoryGB float64            `json:"memory_gb"`
	DiskGB   int                `json:"disk_gb"`
	Prices   map[string]float64 `json:"prices"`
	Currency string             `json:"currency"`
}

func (o *cliCloudOffer) print(cloud, location string) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TYPE\tCPU\tMEMORY\tDISK\tPER MONTH")
	slices.SortStableFunc(o.Types, func(a, b cliCloudType) int { return cmp.Compare(a.Prices[location], b.Prices[location]) })
	for _, t := range o.Types {
		if p, ok := t.Prices[location]; ok {
			fmt.Fprintf(tw, "%s\t%d\t%g GB\t%d GB\t%.2f %s\n", t.Name, t.Cores, t.MemoryGB, t.DiskGB, p, t.Currency)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	var ls []string
	for _, l := range o.Locations {
		ls = append(ls, l.Name)
	}
	fmt.Fprintf(os.Stderr, "\nIn %s (locations: %s). Make one: flotila nodes add -cloud %s -location %s -type TYPE\n", location, strings.Join(ls, ", "), cloud, location)
	return nil
}

// drainNode: flotila nodes drain NODE moves its instances to other nodes;
// nodes resume NODE lets it take instances again (admin).
func drainNode(sub string, args []string) error {
	fs := flag.NewFlagSet("nodes "+sub, flag.ContinueOnError)
	var deadline *time.Duration
	if sub == "drain" {
		deadline = fs.Duration("deadline", 10*time.Minute, "what has not moved by then is stopped (0: at once)")
	}
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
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
	path, done := "/api/cluster/nodes/"+url.PathEscape(id)+"/drain", pos[0]+" takes instances again"
	if sub == "drain" {
		err = c.doJSON("POST", path, map[string]any{"deadline_seconds": int(deadline.Seconds())}, nil)
		done = pos[0] + " is draining (flotila nodes); flotila nodes resume " + pos[0] + " ends it"
	} else {
		_, _, err = c.do("DELETE", path, nil)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Println(done)
	return nil
}

// removeNode: flotila nodes remove NODE (admin): a node that is down, or one
// whose server flotila made, with the server.
func removeNode(args []string) error {
	fs := flag.NewFlagSet("nodes remove", flag.ContinueOnError)
	force := fs.Bool("force", false, "delete its server although volumes are on it: their data is lost")
	yes := fs.Bool("yes", false, "do not ask")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var cl struct {
		Machines []cliMachine `json:"machines"`
	}
	if err := c.getJSON("/api/cluster", &cl); err != nil {
		return err
	}
	path := ""
	for _, m := range cl.Machines {
		if m.Name == pos[0] {
			path = "/api/cluster/machines/" + url.PathEscape(m.Name)
		}
	}
	if path == "" {
		id, err := nodeID(c, pos[0])
		if err != nil {
			return err
		}
		path = "/api/cluster/nodes/" + url.PathEscape(id)
		if *force {
			path += "?force=true"
		}
	}
	if !*yes && !confirmPrompt("Remove "+pos[0]+"? A server flotila made for it is deleted.") {
		return fmt.Errorf("not removed")
	}
	if _, _, err := c.do("DELETE", path, nil); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("%s removed\n", pos[0])
	return nil
}

// cliNode is a node of /api/cluster.
type cliNode struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Address    string      `json:"address"`
	Pool       string      `json:"pool"`
	Status     string      `json:"status"`
	Eligible   bool        `json:"eligible"`
	Drain      *struct{}   `json:"drain"`
	Server     bool        `json:"server"`
	Edge       bool        `json:"edge"`
	Nomad      string      `json:"nomad_version"`
	CPU        int64       `json:"cpu"`
	CPUUsed    int64       `json:"cpu_used"`
	Memory     int64       `json:"memory_mb"`
	MemoryUsed int64       `json:"memory_used_mb"`
	Machine    *cliMachine `json:"machine"`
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
