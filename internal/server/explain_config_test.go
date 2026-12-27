package server

import (
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
)

func TestConfigFailure(t *testing.T) {
	al := &api.AllocationListStub{TaskGroup: "web", TaskStates: map[string]*api.TaskState{"app": {Events: []*api.TaskEvent{{
		Type:            api.TaskFailedValidation,
		ValidationError: "2 errors occurred:\n\t* failed to parse config:\n\t* Invalid template control keyword: \"http_code\"\n\n",
	}}}}}
	e := &explanation{}
	if !configFailure(e, nil, al) || e.Kind != "config" || e.Service != "web" {
		t.Fatalf("not explained: %+v", e)
	}
	if !strings.HasSuffix(e.Reason, `: failed to parse config: Invalid template control keyword: "http_code"`) {
		t.Fatalf("reason: %q", e.Reason)
	}
	al.TaskStates["app"].Events[0].Type = api.TaskTerminated
	if configFailure(&explanation{}, nil, al) {
		t.Fatal("a crash is not a config failure")
	}
}
