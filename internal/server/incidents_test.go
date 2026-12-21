package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestIncidentTimelineCap(t *testing.T) {
	now := time.Now().UTC()
	in := &store.OncallIncident{}
	in.Add(store.OncallNote{Time: now, Kind: "opened", Text: "opened by rule x"})
	for i := range 300 {
		in.Add(store.OncallNote{Time: now.Add(time.Duration(i) * time.Second), Kind: "note", Text: "note"})
	}
	if len(in.Log) != store.OncallLogMax || in.Log[0].Kind != "opened" || in.LogDropped != 101 {
		t.Fatalf("entries %d, first %q, dropped %d", len(in.Log), in.Log[0].Kind, in.LogDropped)
	}
	if !in.Log[len(in.Log)-1].Time.Equal(now.Add(299 * time.Second)) {
		t.Fatal("the newest entry was dropped")
	}
	// Long notes: capped by size, not count.
	big := &store.OncallIncident{}
	big.Add(store.OncallNote{Time: now, Kind: "opened", Text: "opened"})
	for range 100 {
		big.Add(store.OncallNote{Time: now, Kind: "note", Text: strings.Repeat("x", incidentNoteMax)})
	}
	size := 0
	for _, n := range big.Log {
		size += len(n.Text) + 100
	}
	if size > store.OncallLogBytes+incidentNoteMax || big.Log[0].Kind != "opened" || big.LogDropped == 0 {
		t.Fatalf("size %d, dropped %d", size, big.LogDropped)
	}
}

func TestIncidentStats(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ins := []*store.OncallIncident{
		{Project: "shop", Started: t0, Acked: t0.Add(2 * time.Minute), Resolved: t0.Add(30 * time.Minute)},
		{Project: "shop", Started: t0.Add(time.Hour), Acked: t0.Add(time.Hour + 4*time.Minute), Resolved: t0.Add(2 * time.Hour)},
		{Project: "shop", Started: t0.Add(2 * time.Hour)},                                      // open, not acked
		{Project: "shop", Started: t0.Add(-48 * time.Hour), Resolved: t0.Add(-47 * time.Hour)}, // before the period
		{Project: "blog", Started: t0, Resolved: t0.Add(10 * time.Minute)},
		{Project: "hidden", Started: t0},
	}
	st := incidentStats(ins, t0.Add(-time.Hour), t0.Add(24*time.Hour), func(p string) bool { return p != "hidden" })
	if len(st) != 2 || st[0].Project != "blog" || st[1].Project != "shop" {
		t.Fatalf("stats %+v", st)
	}
	if s := st[1]; s.Incidents != 3 || s.Acknowledged != 2 || s.Resolved != 2 || s.Open != 1 || s.MTTA != 180 || s.MTTR != 45*60 {
		t.Fatalf("shop %+v", s)
	}
	if b := st[0]; b.MTTA != 0 || b.MTTR != 600 {
		t.Fatalf("blog %+v", b)
	}
}

func TestIncidentFilter(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	open := &store.OncallIncident{Project: "shop", Started: now.Add(-time.Hour)}
	acked := &store.OncallIncident{Project: "shop", Started: now.Add(-time.Hour), Acked: now}
	old := &store.OncallIncident{Project: "blog", Started: now.Add(-40 * 24 * time.Hour), Resolved: now.Add(-39 * 24 * time.Hour)}
	for _, c := range []struct {
		q    map[string][]string
		want []bool // open, acked, old
	}{
		{map[string][]string{}, []bool{true, true, false}},
		{map[string][]string{"all": {"true"}}, []bool{true, true, true}},
		{map[string][]string{"state": {"acknowledged"}}, []bool{false, true, false}},
		{map[string][]string{"state": {"unacknowledged"}}, []bool{true, false, false}},
		{map[string][]string{"state": {"all"}, "days": {"30"}}, []bool{true, true, false}},
		{map[string][]string{"state": {"resolved"}, "project": {"blog"}}, []bool{false, false, true}},
		{map[string][]string{"state": {"all"}, "until": {now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)}}, []bool{false, false, true}},
	} {
		f, err := parseIncidentFilter(c.q, now)
		if err != nil {
			t.Fatal(c.q, err)
		}
		for i, in := range []*store.OncallIncident{open, acked, old} {
			if f.match(in) != c.want[i] {
				t.Errorf("%v: incident %d: %v", c.q, i, !c.want[i])
			}
		}
	}
	for _, q := range []map[string][]string{{"state": {"closed"}}, {"days": {"0"}}, {"since": {"yesterday"}}} {
		if _, err := parseIncidentFilter(q, now); err == nil {
			t.Errorf("%v accepted", q)
		}
	}
}

func TestValidPostmortem(t *testing.T) {
	pm := &store.Postmortem{Summary: "  The **database** was full. ", Actions: []store.ActionItem{{Text: " Alert at 80% ", Owner: "eva"}}}
	if err := validPostmortem(pm); err != nil || pm.Status != "draft" || pm.Summary != "The **database** was full." || pm.Actions[0].Text != "Alert at 80%" {
		t.Fatalf("%v %+v", err, pm)
	}
	for name, bad := range map[string]*store.Postmortem{
		"status":       {Status: "final"},
		"no summary":   {Status: "published"},
		"long":         {RootCause: strings.Repeat("x", postmortemTextMax+1)},
		"empty action": {Actions: []store.ActionItem{{Owner: "eva"}}},
		"many actions": {Actions: make([]store.ActionItem, postmortemActionsMax+1)},
	} {
		if err := validPostmortem(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPostmortemMessage(t *testing.T) {
	pm := &store.Postmortem{Summary: "## What\nThe **disk** filled up, see [the graph](https://grafana.example/d/1).", Impact: "Checkout `500`s for 12 min.",
		Actions: []store.ActionItem{{Text: "Alert on disk"}}}
	m := postmortemMessage(pm)
	want := "Postmortem: What\nThe disk filled up, see the graph (https://grafana.example/d/1).\n\nImpact: Checkout 500s for 12 min.\n\nFollow-ups:\n- Alert on disk"
	if m != want {
		t.Fatalf("%q", m)
	}
	pm.Summary = strings.Repeat("y", 3*messageMax)
	if m := postmortemMessage(pm); len(m) > messageMax+3 {
		t.Fatalf("message of %d bytes", len(m))
	}
}
