package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestServiceEnvJob(t *testing.T) {
	a := &app.App{ID: "p--e--x", Name: "x", Project: "p", Environment: "e", Image: "x:1",
		Env: map[string]string{"A": "1"},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 128, Health: "/"},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 128, Env: map[string]string{"JOBS": "${{jobs.URL}}"}},
		}}
	a.Resolved = &app.ResolvedEnv{Env: map[string]string{"A": "1"},
		Services: map[string]*app.ServiceResolvedEnv{"worker": {Env: map[string]string{"A": "1"},
			Links: []app.DBLink{{DB: "p--e--jobs", Name: "jobs", Kind: "postgres", Env: "JOBS"}}}}}
	a.Resolved.SetDigest()
	job := AppJob(a)
	if job.Meta["flotila.envref"] != a.Resolved.Digest {
		t.Fatalf("meta %v", job.Meta)
	}
	for _, tg := range job.TaskGroups {
		var tmpls []string
		for _, tm := range tg.Tasks[len(tg.Tasks)-1].Templates {
			tmpls = append(tmpls, *tm.EmbeddedTmpl)
		}
		all := strings.Join(tmpls, "\n")
		// Every service reads the resolved env of its own link variable.
		if !strings.Contains(all, LinkPath(a.ID, *tg.Name)) || !strings.Contains(all, ResolvedEnvKey) {
			t.Fatalf("%s: no resolved env template: %s", *tg.Name, all)
		}
		hasJobs := strings.Contains(all, "JOBS=")
		if hasJobs != (*tg.Name == "worker") {
			t.Fatalf("%s: the worker's database reference: %v", *tg.Name, hasJobs)
		}
	}
}
