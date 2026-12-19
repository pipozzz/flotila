package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
