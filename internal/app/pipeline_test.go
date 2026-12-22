package app

import (
	"strings"
	"testing"
	"time"
)

func TestPipelineValidate(t *testing.T) {
	envs := []string{"dev", "staging", "production"}
	ok := &Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "30m"}, {Environment: "staging", Soak: "1d", MaxBurnRate: 2}, {Environment: "production"}}, Apps: []string{"web", "a"}}
	if err := ok.Validate(envs); err != nil {
		t.Fatal(err)
	}
	if ok.Stages[1].SoakTime() != 24*time.Hour || len(ok.Steps()) != 2 || ok.Steps()[1].To != "production" {
		t.Fatalf("soak %v steps %v", ok.Stages[1].SoakTime(), ok.Steps())
	}
	if !ok.Includes("web") || ok.Includes("api") || !(&Pipeline{}).Includes("api") {
		t.Fatal("includes")
	}
	for name, c := range map[string]struct {
		p    Pipeline
		want string
	}{
		"one stage":    {Pipeline{Stages: []PipelineStage{{Environment: "dev"}}}, "2-6 environments"},
		"unknown env":  {Pipeline{Stages: []PipelineStage{{Environment: "qa", Soak: "1h"}, {Environment: "dev"}}}, `no environment "qa"`},
		"twice":        {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "1h"}, {Environment: "dev"}}}, "dev twice"},
		"no soak":      {Pipeline{Stages: []PipelineStage{{Environment: "dev"}, {Environment: "staging"}}}, "soak: how long"},
		"short soak":   {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "30s"}, {Environment: "staging"}}}, "1 minute to 30 days"},
		"bad soak":     {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "soon"}, {Environment: "staging"}}}, "a duration"},
		"last soak":    {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "1h"}, {Environment: "staging", Soak: "1h"}}}, "promotes nowhere"},
		"burn":         {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "1h", MaxBurnRate: -1}, {Environment: "staging"}}}, "max_burn_rate"},
		"bad app":      {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "1h"}, {Environment: "staging"}}, Apps: []string{"Web"}}, "pipeline.apps"},
		"app twice":    {Pipeline{Stages: []PipelineStage{{Environment: "dev", Soak: "1h"}, {Environment: "staging"}}, Apps: []string{"web", "web"}}, "web twice"},
		"branch stage": {Pipeline{Stages: []PipelineStage{{Environment: "br-x", Soak: "1h"}, {Environment: "staging"}}}, "branch preview"},
	} {
		err := c.p.Validate(append(envs, "br-x"))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	var none *Pipeline
	if none.Validate(envs) != nil || !none.Empty() || !(&Pipeline{}).Empty() {
		t.Fatal("nil pipeline")
	}
}

func TestDropPipelineEnv(t *testing.T) {
	p := &Project{Environments: []string{"dev", "staging", "production"}, Pipeline: &Pipeline{Stages: []PipelineStage{
		{Environment: "dev", Soak: "1h"}, {Environment: "staging", Soak: "2h", AllowAlerts: true}, {Environment: "production"}}}}
	orig := p.Pipeline
	p.DropPipelineEnv("production")
	if len(p.Pipeline.Stages) != 2 || p.Pipeline.Stages[1].Soak != "" || p.Pipeline.Stages[1].AllowAlerts || len(orig.Stages) != 3 {
		t.Fatalf("dropped the last: %+v (original %+v)", p.Pipeline, orig)
	}
	if err := p.Pipeline.Validate(p.Environments); err != nil {
		t.Fatal(err)
	}
	p.DropPipelineEnv("dev")
	if p.Pipeline != nil {
		t.Fatalf("one stage left: %+v", p.Pipeline)
	}
}
