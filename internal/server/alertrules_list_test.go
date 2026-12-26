package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /api/alerts lists every built-in rule, wherever its kind sits in
// alertKinds among the custom kinds (a custom kind before a built-in one
// once made it index out of range).
func TestListAlertsBuiltins(t *testing.T) {
	s := writableNomad(t)
	w := httptest.NewRecorder()
	s.listAlerts(w, httptest.NewRequest("GET", "/api/alerts", nil))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, r := range builtinRules() {
		if !strings.Contains(w.Body.String(), `"name":"`+r.Name+`"`) {
			t.Errorf("rule %s missing", r.Name)
		}
	}
}
