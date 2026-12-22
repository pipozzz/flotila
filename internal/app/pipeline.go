package app

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Pipeline is a project's release pipeline (server/pipelines.go): an
// ordered list of environments. An app's image moves from each stage to
// the next once its deploy there stayed healthy for the stage's soak
// time and the stage's conditions hold; the promotion is the promote
// path's PATCH as pipeline:<project>, so protected environments ask for
// an approval and freezes make it wait.
type Pipeline struct {
	Stages []PipelineStage `json:"stages"`
	// Apps: the apps (names) the pipeline moves; none: every app.
	Apps []string `json:"apps,omitempty"`
	// Paused: nothing is promoted (the status is still shown).
	Paused bool `json:"paused,omitempty"`
}

// PipelineStage is one environment of a pipeline. Soak and the
// conditions say when an image leaves it for the next stage; the last
// stage has none.
type PipelineStage struct {
	Environment string `json:"environment"`
	// Soak: how long the deploy here must stay healthy (a Go duration or
	// days, "30m", "2h", "1d"; 1 minute to 30 days).
	Soak string `json:"soak,omitempty"`
	// AllowAlerts: a firing alert of the app does not hold the promotion.
	AllowAlerts bool `json:"allow_alerts,omitempty"`
	// MaxBurnRate: the promotion waits while an SLO objective of the app
	// burns its error budget faster than this (1h burn rate); 0: not
	// checked.
	MaxBurnRate float64 `json:"max_burn_rate,omitempty"`
}

const (
	MaxPipelineStages = 6
	MaxPipelineApps   = 100
	MinPipelineSoak   = time.Minute
	MaxPipelineSoak   = 30 * 24 * time.Hour
	MaxPipelineBurn   = 1000
)

// Empty: no stages ({} removes the pipeline).
func (p *Pipeline) Empty() bool { return p == nil || len(p.Stages) == 0 }

// SoakTime is the stage's soak parsed (0 when unset or invalid).
func (st PipelineStage) SoakTime() time.Duration {
	if st.Soak == "" {
		return 0
	}
	d, _ := ParseAge(st.Soak)
	return d
}

// Includes says whether the pipeline moves the app named name.
func (p *Pipeline) Includes(name string) bool {
	return p != nil && (len(p.Apps) == 0 || slices.Contains(p.Apps, name))
}

// Steps are the moves between consecutive stages: the stage an image
// leaves (with its soak and conditions) and the environment it goes to.
func (p *Pipeline) Steps() []PipelineStep {
	if p == nil {
		return nil
	}
	var out []PipelineStep
	for i := 0; i+1 < len(p.Stages); i++ {
		out = append(out, PipelineStep{From: p.Stages[i], To: p.Stages[i+1].Environment})
	}
	return out
}

// PipelineStep is a move from one stage to the next.
type PipelineStep struct {
	From PipelineStage
	To   string
}

// Validate checks the pipeline against the project's environments.
func (p *Pipeline) Validate(envs []string) error {
	if p == nil {
		return nil
	}
	var errs []error
	if len(p.Stages) < 2 || len(p.Stages) > MaxPipelineStages {
		errs = append(errs, fmt.Errorf("pipeline.stages: 2-%d environments, in the order an image moves", MaxPipelineStages))
	}
	for i, st := range p.Stages {
		at := fmt.Sprintf("pipeline.stages[%d]", i)
		switch {
		case !slices.Contains(envs, st.Environment):
			errs = append(errs, fmt.Errorf("%s: no environment %q in the project", at, st.Environment))
		case slices.ContainsFunc(p.Stages[:i], func(o PipelineStage) bool { return o.Environment == st.Environment }):
			errs = append(errs, fmt.Errorf("%s: %s twice", at, st.Environment))
		}
		if IsBranchPreviewEnv(st.Environment) {
			errs = append(errs, fmt.Errorf("%s: %s is a branch preview", at, st.Environment))
		}
		last := i == len(p.Stages)-1
		if last {
			if st.Soak != "" || st.AllowAlerts || st.MaxBurnRate != 0 {
				errs = append(errs, fmt.Errorf("%s: the last stage promotes nowhere: no soak or conditions", at))
			}
			continue
		}
		if st.Soak == "" {
			errs = append(errs, fmt.Errorf("%s.soak: how long a deploy in %s stays healthy before the next stage gets it, e.g. 1h or 1d", at, st.Environment))
		} else if d, err := ParseAge(st.Soak); err != nil {
			errs = append(errs, fmt.Errorf("%s.soak: %w", at, err))
		} else if d < MinPipelineSoak || d > MaxPipelineSoak {
			errs = append(errs, fmt.Errorf("%s.soak: 1 minute to 30 days", at))
		}
		if st.MaxBurnRate < 0 || st.MaxBurnRate > MaxPipelineBurn || math.IsNaN(st.MaxBurnRate) {
			errs = append(errs, fmt.Errorf("%s.max_burn_rate: 0 (not checked) to %d", at, MaxPipelineBurn))
		}
	}
	if len(p.Apps) > MaxPipelineApps {
		errs = append(errs, fmt.Errorf("pipeline.apps: at most %d", MaxPipelineApps))
	}
	for i, n := range p.Apps {
		if err := ValidSegment("pipeline.apps: app", n); err != nil {
			errs = append(errs, err)
		} else if slices.Contains(p.Apps[:i], n) {
			errs = append(errs, fmt.Errorf("pipeline.apps: %s twice", n))
		}
	}
	return errors.Join(errs...)
}

// DropPipelineEnv takes the environment out of the pipeline (it is being
// removed): the stage goes, the new last stage loses its soak and
// conditions, and fewer than two stages remove the pipeline.
func (p *Project) DropPipelineEnv(env string) {
	if p.Pipeline == nil {
		return
	}
	kept := *p.Pipeline
	kept.Stages = slices.DeleteFunc(slices.Clone(p.Pipeline.Stages), func(st PipelineStage) bool { return st.Environment == env })
	if len(kept.Stages) < 2 {
		p.Pipeline = nil
		return
	}
	last := &kept.Stages[len(kept.Stages)-1]
	last.Soak, last.AllowAlerts, last.MaxBurnRate = "", false, 0
	p.Pipeline = &kept
}
