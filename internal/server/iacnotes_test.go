package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// A new add-on without backups is said in the plan, and a link written the
// old or a wrong way names the field to use.
func TestPlanAddonHints(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc), token: "root-token"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	do := func(file string) (int, string, string) {
		req := httptest.NewRequest("POST", "/api/plan", strings.NewReader(file))
		req.Header.Set("Authorization", "Bearer root-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var pl plan
		json.Unmarshal(rec.Body.Bytes(), &pl)
		return rec.Code, strings.Join(pl.Notes, "\n"), rec.Body.String()
	}
	head := "project: shop\nenvironments:\n  prod:\n    addons:\n"
	code, notes, body := do(head + "      pg: {kind: postgres}\n      bus: {kind: nats}\n      kept: {kind: redis, backup: {schedule: \"0 3 * * *\"}}\n")
	if code != 200 || strings.Count(notes, "no backups") != 1 || !strings.Contains(notes, "shop--prod--pg: no backups") {
		t.Fatalf("plan: %d %q\n%s", code, notes, body)
	}
	code, _, body = do(head + "      pg: {kind: postgres}\n    apps:\n      web: {image: nginx:1.29, addons: [{name: pg}], services: [{name: web, port: 80}]}\n")
	if code == 200 || !strings.Contains(body, "each entry needs addon:") {
		t.Fatalf("link without addon: %d %s", code, body)
	}
}
