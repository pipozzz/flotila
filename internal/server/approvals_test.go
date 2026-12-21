package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Every gated operation maps back to its handler from the stored record.
func TestApprovalOps(t *testing.T) {
	s := &Server{}
	ops := s.gateOps()
	method := map[string]string{"app.put": "PUT", "app.patch": "PATCH", "app.delete": "DELETE", "db.put": "PUT",
		"group.put": "PUT", "group.patch": "PATCH", "group.delete": "DELETE", "rollout": "POST", "release": "POST", "build.deploy": "POST"}
	for op := range ops {
		a := &store.Approval{Kind: approvalKind(op), Method: method[op], Action: actionOf(op, method[op])}
		if got := opOf(a); got != op {
			t.Errorf("%s: kind %s method %s -> %s", op, a.Kind, a.Method, got)
		}
	}
	if len(ops) != len(method) {
		t.Errorf("ops %d, test knows %d", len(ops), len(method))
	}
	if actionOf("app.delete", http.MethodDelete) != "delete" || actionOf("app.patch", http.MethodPatch) != "update" {
		t.Error("actions")
	}
}

func TestApprovalView(t *testing.T) {
	a := &store.Approval{ID: "ap-1", Body: `{"env":{"SECRET":"x"}}`, PathValues: map[string]string{"name": "a"}, Status: store.ApprovalPending, Base: "0123abcd"}
	b, _ := json.Marshal(viewApproval(a))
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "path_values") || strings.Contains(string(b), "0123abcd") || !strings.Contains(string(b), `"expires"`) {
		t.Fatalf("view: %s", b)
	}
}

// Partial approvals become approval_partial events; the approval that
// applied the change is the decision, which names every approver.
func TestApprovalEventsPartial(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	waiting := &store.Approval{ID: "ap-1", Project: "shop", Environment: "production", Target: "shop--production--web",
		Summary: "change app shop/production/web", RequestedBy: "dev", Requested: t0, Status: store.ApprovalPending, Required: 2,
		Approvals: []store.ApprovalVote{{User: "alice", At: t0.Add(time.Minute)}}}
	done := &store.Approval{ID: "ap-2", Project: "shop", Environment: "production", Target: "shop--production--api",
		Summary: "change app shop/production/api", RequestedBy: "dev", Requested: t0, Status: store.ApprovalApproved, Required: 2,
		DecidedBy: "bob", Decided: t0.Add(3 * time.Minute),
		Approvals: []store.ApprovalVote{{User: "alice", At: t0.Add(2 * time.Minute)}, {User: "bob", At: t0.Add(3 * time.Minute)}}}
	evs := approvalEventsOf([]*store.Approval{waiting, done}, t0.Add(30*time.Second))
	var got []string
	for _, e := range evs {
		got = append(got, e.Event+" "+e.Key+" | "+e.Detail)
	}
	want := []string{
		"approval_partial approval/ap-1/approved/alice | change app shop/production/web in production: approved by alice (1 of 2), 1 more approval needed (ap-1; asked by dev)",
		"approval_partial approval/ap-2/approved/alice | change app shop/production/api in production: approved by alice (1 of 2), 1 more approval needed (ap-2; asked by dev)",
		"approval_decided approval/ap-2/decided | change app shop/production/api in production: approved (alice, bob; asked by dev)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !waiting.ApprovedBy("alice") || waiting.ApprovedBy("bob") {
		t.Error("ApprovedBy")
	}
	if missingNote(2) != "2 more approvals needed" {
		t.Error(missingNote(2))
	}
}
