package tui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// row is one app or add-on of the table: its services summed up.
type row struct {
	Target
	project, env, name string
	addonKind          string
	services           []UsageRow
	state              state
	sum                UsageRow
}

// state is a word, a symbol and a colour: never the colour alone.
type state struct {
	word, symbol string
	style        func(string) string
	rank         int // the worst service names the app's state
}

func (s state) text() string { return s.symbol + " " + s.word }

func stateOf(r UsageRow) state {
	mk := func(word, symbol string, style func(string) string, rank int) state {
		return state{word, symbol, style, rank}
	}
	switch r.Status {
	case "running", "pending":
		switch {
		case r.Desired == 0:
			return mk("stopped", "○", faint.Styled, 1)
		case r.Running >= r.Desired:
			return mk("running", "●", green.Styled, 3)
		case r.Status == "pending":
			return mk("pending", "◌", yellow.Styled, 5)
		case r.Running == 0:
			return mk("down", "✗", red.Styled, 7)
		}
		return mk("degraded", "◐", yellow.Styled, 6)
	case "paused", "sleeping":
		return mk(r.Status, "○", faint.Styled, 2)
	case "updating":
		return mk("updating", "◐", cyan.Styled, 5)
	case "awaiting build":
		return mk("no build", "◌", cyan.Styled, 4)
	case "degraded": // the server's judgement: too few healthy instances
		return mk("degraded", "◐", yellow.Styled, 6)
	case "dead", "missing", "failed", "down":
		return mk(r.Status, "✗", red.Styled, 7)
	}
	return mk(cmp.Or(clean(r.Status), "unknown"), "◌", yellow.Styled, 4)
}

// makeRows groups the services by app: apps before add-ons, by name, so
// that rows do not jump between refreshes.
func makeRows(us []UsageRow) []row {
	var out []row
	at := map[string]int{}
	for _, u := range us {
		i, ok := at[u.Kind+" "+u.ID]
		if !ok {
			i = len(out)
			at[u.Kind+" "+u.ID] = i
			r := row{project: clean(u.Project), env: clean(u.Environment), name: clean(u.Name), addonKind: clean(u.AddonKind)}
			r.Target = Target{Kind: u.Kind, ID: u.ID, Name: r.project + "/" + r.env + "/" + r.name}
			out = append(out, r)
		}
		r := &out[i]
		r.services = append(r.services, u)
		if s := stateOf(u); len(r.services) == 1 || s.rank > r.state.rank {
			r.state = s
		}
		r.sum.Running += u.Running - u.Unhealthy // the ones that serve
		r.sum.Desired += u.Desired
		r.sum.Restarts += u.Restarts
		r.sum.CPUReserved += u.CPUReserved
		r.sum.MemoryReservedMB += u.MemoryReservedMB
		r.sum.CPU = add(r.sum.CPU, u.CPU)
		r.sum.MemoryMB = add(r.sum.MemoryMB, u.MemoryMB)
	}
	for i := range out {
		if r := &out[i]; r.state.word == "down" && r.sum.Running > 0 { // another service runs
			r.state = stateOf(UsageRow{Status: "running", Running: 1, Desired: 2})
		}
	}
	slices.SortStableFunc(out, func(a, b row) int {
		return cmp.Or(strings.Compare(a.project, b.project), strings.Compare(a.env, b.env),
			-strings.Compare(a.Kind, b.Kind), strings.Compare(a.name, b.name))
	})
	return out
}

func add(a, b *int) *int {
	switch {
	case b == nil:
		return a
	case a == nil:
		v := *b
		return &v
	}
	v := *a + *b
	return &v
}

func used(v *int, reserved int) string {
	if v == nil {
		return "-/" + strconv.Itoa(reserved)
	}
	return strconv.Itoa(*v) + "/" + strconv.Itoa(reserved)
}

func percent(v *int, reserved int) string {
	if v == nil || reserved <= 0 {
		return "-"
	}
	return strconv.Itoa((*v*100+reserved/2)/reserved) + "%"
}

// matches: the filter is in the name, kind or state.
func (r row) matches(filter string) bool {
	return filter == "" || strings.Contains(strings.ToLower(r.Name+" "+r.addonKind+" "+r.state.word), strings.ToLower(filter))
}

// alertsOf are the firing alerts about a record (keys are
// kind/<id>[/more][#rule]).
func alertsOf(all []Alert, id string) []Alert {
	var out []Alert
	for _, a := range all {
		_, rest, _ := strings.Cut(a.Key, "/")
		target, _, _ := strings.Cut(rest, "#")
		if target == id || strings.HasPrefix(target, id+"/") {
			out = append(out, a)
		}
	}
	return out
}
