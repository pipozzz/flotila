package app

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Cron chains: a cron entry's After names other entries of the same app;
// each run of one of them that ends the way On asks for starts this entry
// once (server/cronchain.go). An entry with After may also keep its own
// schedule; without one it runs only after its upstream entries (rendered
// as a parameterized job that the control plane dispatches).

// CronAfter is one upstream entry of a cron entry.
type CronAfter struct {
	Entry string `json:"entry"`
	// On: success (default), failure or always.
	On string `json:"on,omitempty"`
}

// Cron chain values and bounds.
const (
	CronOnSuccess = "success"
	CronOnFailure = "failure"
	CronOnAlways  = "always"
	// CronChainMax: entries joined by after (directly or not); CronChainDepth:
	// entries on the longest path through a chain.
	CronChainMax   = 10
	CronChainDepth = 5
)

// OnOrDefault is On with the default filled in.
func (c CronAfter) OnOrDefault() string {
	if c.On == "" {
		return CronOnSuccess
	}
	return c.On
}

// Triggers reports whether a run of the upstream entry that ended with
// status (succeeded, failed, lost) starts the downstream one.
func (c CronAfter) Triggers(status string) bool {
	switch c.OnOrDefault() {
	case CronOnSuccess:
		return status == "succeeded"
	case CronOnFailure:
		return status == "failed" || status == "lost"
	case CronOnAlways:
		return status == "succeeded" || status == "failed" || status == "lost"
	}
	return false
}

// Scheduled: the entry has its own schedule (else it runs only after its
// upstream entries).
func (c *Cron) Scheduled() bool { return c.Schedule != "" }

// AfterSpec is After as one line ("import:success,load:always"), sorted:
// the cron job's meta (flotila.after), which tells the loop which entries
// to look at without reading the app.
func (c *Cron) AfterSpec() string {
	var parts []string
	for _, a := range c.After {
		parts = append(parts, a.Entry+":"+a.OnOrDefault())
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// AfterOf returns the downstream entry's link to the upstream one.
func (c *Cron) AfterOf(upstream string) *CronAfter {
	for i := range c.After {
		if c.After[i].Entry == upstream {
			return &c.After[i]
		}
	}
	return nil
}

// Downstream lists the entries that run after the named one.
func (a *App) Downstream(entry string) []string {
	var out []string
	for _, c := range a.Cron {
		if c.AfterOf(entry) != nil {
			out = append(out, c.Name)
		}
	}
	return out
}

// normalizeCronAfter fills On's default (Defaults).
func (c *Cron) normalizeCronAfter() {
	for i := range c.After {
		c.After[i].On = c.After[i].OnOrDefault()
	}
}

// validateCronChains checks every entry's after: entries of this app, not
// itself, each once, on success/failure/always; no cycles, at most
// CronChainMax entries per chain and CronChainDepth on a path.
func (a *App) validateCronChains() []error {
	var errs []error
	edges := map[string][]string{} // entry -> its upstream entries
	for _, c := range a.Cron {
		pre := "cron " + c.Name + ": after: "
		if len(c.After) > CronChainMax {
			errs = append(errs, fmt.Errorf(pre+"at most %d entries", CronChainMax))
			continue
		}
		seen := map[string]bool{}
		for _, af := range c.After {
			switch {
			case af.Entry == c.Name:
				errs = append(errs, errors.New(pre+"an entry cannot run after itself"))
			case !a.HasCron(af.Entry):
				errs = append(errs, fmt.Errorf(pre+"no cron entry %q in this app", af.Entry))
			case seen[af.Entry]:
				errs = append(errs, fmt.Errorf(pre+"%q twice", af.Entry))
			default:
				edges[c.Name] = append(edges[c.Name], af.Entry)
			}
			seen[af.Entry] = true
			if !slices.Contains([]string{"", CronOnSuccess, CronOnFailure, CronOnAlways}, af.On) {
				errs = append(errs, fmt.Errorf(pre+"%s: on: success, failure or always (got %q)", af.Entry, af.On))
			}
		}
		if !c.Scheduled() && c.Grace != "" {
			errs = append(errs, errors.New("cron "+c.Name+": grace needs a schedule (an entry that runs only after others has no time to miss)"))
		}
	}
	if len(errs) > 0 || len(edges) == 0 {
		return errs
	}
	// Cycles and depth: the longest path ending at each entry.
	depth := map[string]int{}
	state := map[string]int{} // 1 visiting, 2 done
	var cycle []string
	var visit func(n string, path []string) int
	visit = func(n string, path []string) int {
		switch state[n] {
		case 1:
			if cycle == nil {
				i := slices.Index(path, n)
				cycle = append(slices.Clone(path[i:]), n)
			}
			return 0
		case 2:
			return depth[n]
		}
		state[n] = 1
		d := 1
		for _, up := range edges[n] {
			d = max(d, visit(up, append(path, n))+1)
		}
		state[n], depth[n] = 2, d
		return d
	}
	names := make([]string, 0, len(a.Cron))
	for _, c := range a.Cron {
		names = append(names, c.Name)
	}
	for _, n := range names {
		visit(n, nil)
	}
	if cycle != nil {
		return []error{fmt.Errorf("cron: after makes a cycle: %s", strings.Join(cycle, " -> "))}
	}
	for _, n := range names {
		if depth[n] > CronChainDepth {
			errs = append(errs, fmt.Errorf("cron %s: after: a chain is at most %d entries deep", n, CronChainDepth))
			break
		}
	}
	// Chains: entries joined by after in either direction.
	parent := map[string]string{}
	var find func(string) string
	find = func(n string) string {
		if p, ok := parent[n]; ok && p != n {
			r := find(p)
			parent[n] = r
			return r
		}
		parent[n] = n
		return n
	}
	for n, ups := range edges {
		for _, up := range ups {
			parent[find(n)] = find(up)
		}
	}
	size := map[string]int{}
	for _, n := range names {
		if _, ok := parent[n]; ok {
			size[find(n)]++
		}
	}
	for _, n := range names {
		if _, ok := parent[n]; ok && size[find(n)] > CronChainMax {
			errs = append(errs, fmt.Errorf("cron %s: after: a chain is at most %d entries", n, CronChainMax))
			break
		}
	}
	return errs
}
