package render

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func globalApp() *app.App {
	a := &app.App{ID: "ops--prod--agent", Project: "ops", Environment: "prod", Name: "agent", Image: "acme/agent:1",
		Env: map[string]string{"A": "1"},
		Services: []app.Service{
			{Name: "shipper", Mode: app.ModeGlobal, Command: []string{"ship"}, Placement: &app.Placement{Pool: "edge"}},
			{Name: "exporter", Mode: app.ModeGlobal, Port: 9100, TCPPort: 10100},
		},
	}
	a.Defaults()
	return a
}

func TestGlobalAppJob(t *testing.T) {
	a := globalApp()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	job := AppJob(a)
	if *job.Type != api.JobTypeSystem || *job.ID != a.ID {
		t.Fatalf("job %s of type %s, want the app's ID as a system job", *job.ID, *job.Type)
	}
	if job.Meta["flotila"] != "app" || job.Meta["flotila.name"] != "agent" {
		t.Errorf("meta %v", job.Meta)
	}
	if len(job.TaskGroups) != 2 {
		t.Fatalf("%d groups", len(job.TaskGroups))
	}
	for _, tg := range job.TaskGroups {
		if *tg.Count != 1 || tg.Spreads != nil || tg.Affinities != nil || tg.Scaling != nil {
			t.Errorf("%s: count %d spreads %v affinities %v scaling %v", *tg.Name, *tg.Count, tg.Spreads, tg.Affinities, tg.Scaling)
		}
		if *tg.Update.Canary != 0 || *tg.Update.AutoRevert || *tg.Update.AutoPromote {
			t.Errorf("%s: update %+v", *tg.Name, tg.Update)
		}
		for _, c := range tg.Constraints {
			if c.RTarget == NowhereNode {
				t.Errorf("%s: a running app is constrained to no node", *tg.Name)
			}
		}
	}
	// The pool is honoured (one service requires edge, the other default).
	if job.NodePool == nil || *job.NodePool != "all" {
		t.Errorf("node pool %v", job.NodePool)
	}
	// Env and links read from the app's own variables, as for a
	// replicated app: the job ID is the app's.
	tmpl := *job.TaskGroups[0].Tasks[0].Templates[0].EmbeddedTmpl
	if want := `nomad/jobs/ops--prod--agent`; !strings.Contains(tmpl, want) {
		t.Errorf("env template %q lacks %s", tmpl, want)
	}
	// The exporter is a Consul service with the edge's TCP tag.
	if s := job.TaskGroups[1].Services; len(s) == 0 || !slices.Contains(s[0].Tags, TCPTag+"10100") {
		t.Errorf("exporter services %+v", s)
	}
}

func TestGlobalAppPaused(t *testing.T) {
	a := globalApp()
	a.Paused = &app.Pause{At: time.Now()}
	for _, tg := range AppJob(a).TaskGroups {
		found := false
		for _, c := range tg.Constraints {
			found = found || c.LTarget == "${node.unique.id}" && c.RTarget == NowhereNode
		}
		if !found || *tg.Count != 1 {
			t.Errorf("%s: paused global service: constraints %v count %d", *tg.Name, tg.Constraints, *tg.Count)
		}
	}
}
