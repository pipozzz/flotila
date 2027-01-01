package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestSameRequest(t *testing.T) {
	a := &store.Approval{Status: store.ApprovalPending, RequestedBy: "ann", Project: "p", Environment: "e", Method: "PATCH", Path: "/api/apps/p--e--web", Body: `{"image":"web:2"}`, Base: "x"}
	for name, change := range map[string]func(*store.Approval){
		"decided": func(b *store.Approval) { b.Status = store.ApprovalRejected },
		"user":    func(b *store.Approval) { b.RequestedBy = "bob" },
		"body":    func(b *store.Approval) { b.Body = `{"image":"web:3"}` },
		"target":  func(b *store.Approval) { b.Base = "y" }, // changed meanwhile: that one is stale
		"path":    func(b *store.Approval) { b.Path += "?override_freeze=true" },
	} {
		b := *a
		if !sameRequest(a, &b) {
			t.Fatal("the same change is not the same")
		}
		if change(&b); sameRequest(a, &b) {
			t.Errorf("%s differs, yet the same", name)
		}
	}
}

func TestImageOr(t *testing.T) {
	line := "change app p/e/web"
	if got := imageOr(line, "p/e/web", map[string]any{"image": "web:2"}, []string{"image"}); got != "deploy web:2 to p/e/web" {
		t.Error(got)
	}
	if got := imageOr(line, "p/e/web", map[string]any{"image": "web:2", "env": nil}, []string{"env.A", "image"}); got != line {
		t.Error(got)
	}
}
