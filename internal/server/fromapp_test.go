package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestFromAppHelpers(t *testing.T) {
	if p := onePort(&app.App{Services: []app.Service{{Name: "web", Port: 3000}, {Name: "worker"}, {Name: "api", Port: 3000}}}); p != 3000 {
		t.Fatalf("one port: %d", p)
	}
	if p := onePort(&app.App{Services: []app.Service{{Name: "web", Port: 3000}, {Name: "api", Port: 8080}}}); p != 0 {
		t.Fatalf("two ports: %d", p)
	}
	if !strings.Contains(followerError("shop--staging--web").Error(), "shop--staging--web") {
		t.Fatal("follower error")
	}
	// Apply creates followers after the apps they follow.
	if cmpFollows(map[string]any{"source": map[string]any{"from_app": "shop--staging--web"}}) != 1 ||
		cmpFollows(map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web"}}) != 0 ||
		cmpFollows(map[string]any{"image": "nginx"}) != 0 || cmpFollows(nil) != 0 {
		t.Fatal("cmpFollows")
	}
}
