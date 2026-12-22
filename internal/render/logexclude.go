package render

import (
	"fmt"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// LogKept is the collector's transform with the app lines left after the
// projects' exclusion filters: the central store's sink and every drain
// read it (deploy/jobs/log-collector.nomad.hcl defines a pass-through one
// while the variable is empty).
const LogKept = "logs_kept"

// LogCollector renders the collector's variable item (LogDrainsItem) for
// a collector whose job file reads LogKept: the projects' log exclusion
// filters as a chain of Vector transforms from "shape" to LogKept, then
// the drains on LogKept, so an excluded line reaches neither the store
// nor a drain.
func LogCollector(drains []*app.LogDrain, projects []*app.Project) string {
	return logCollector(drains, projects, true)
}

// logExclusions adds the exclusion chain to transforms and returns the
// name of its end (LogKept). Each rule is its own transform, a filter
// (or a sample with the rule as the lines it samples), so the collector's
// internal metrics count each rule's dropped lines
// (component_discarded_events_total of exclude__<project>__<id>).
func logExclusions(transforms map[string]any, projects []*app.Project) string {
	prev := "shape"
	for _, p := range projects {
		if p.Logs.Empty() {
			continue
		}
		for i := range p.Logs.Exclude {
			e := &p.Logs.Exclude[i]
			id := e.ComponentID(p.Name)
			if transforms[id] != nil {
				continue // the same rule twice (refused on save)
			}
			keep := "!(" + ExclusionCondition(p.Name, e) + ")"
			if e.Sample > 1 {
				transforms[id] = map[string]any{"type": "sample", "inputs": []string{prev}, "rate": e.Sample, "exclude": keep}
			} else {
				transforms[id] = map[string]any{"type": "filter", "inputs": []string{prev}, "condition": keep}
			}
			prev = id
		}
	}
	transforms[LogKept] = map[string]any{"type": "filter", "inputs": []string{prev}, "condition": "true"}
	return LogKept
}

// ExclusionCondition is the VRL condition true for the lines a rule
// matches: app lines (namespace default) of the project in its scope
// whose message matches its pattern. Names are validated segments;
// the pattern is written as a regex literal (app.VRLRegex).
func ExclusionCondition(project string, e *app.LogExclusion) string {
	conds := []string{`.namespace == "default"`, fmt.Sprintf(".project == %q", project)}
	for _, f := range []struct{ field, v string }{{"environment", e.Environment}, {"app", e.App}, {"group", e.Service}, {"stream", e.Stream}} {
		if f.v != "" {
			conds = append(conds, fmt.Sprintf(".%s == %q", f.field, f.v))
		}
	}
	conds = append(conds, `match(string(.message) ?? "", `+app.VRLRegex(e.Pattern())+`)`)
	return strings.Join(conds, " && ")
}
