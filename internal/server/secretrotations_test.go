package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestDigestSecretRotations(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 7)
	st := &store.SecretRotationState{Project: "shop", Items: map[string]*store.SecretRotation{
		"a": {App: "shop--prod--web", Key: "API_KEY", Last: from.Add(time.Hour), Status: "rotated"},
		"b": {App: "shop--prod--web", Key: "OLD_KEY", Last: from.Add(-time.Hour)},
		"c": {App: "shop--prod--api", Key: "worker:TOKEN", Status: "failed"},
		"d": {App: "shop--prod--api", Key: "S_KEY", Status: "pending_approval"},
	}}
	d := digestSecretRotations(st, from, to)
	if d == nil || d.Rotated != 1 || d.Waiting != 1 || len(d.Failed) != 1 || d.Failed[0] != "shop/prod/api worker:TOKEN" {
		t.Fatalf("got %+v", d)
	}
	if digestSecretRotations(&store.SecretRotationState{Items: map[string]*store.SecretRotation{"b": st.Items["b"]}}, from, to) != nil {
		t.Fatal("nothing happened: no line")
	}
}

func TestRotationIdentity(t *testing.T) {
	id := rotationIdentity("shop")
	if id.Via != "rotation" || !strings.HasPrefix(id.Name, "rotation:") || !id.sees("shop") || id.sees("other") {
		t.Fatalf("identity %+v", id)
	}
	if userKind(id.Via) != "rotation" {
		t.Fatal("trace user kind")
	}
}
