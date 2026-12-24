package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestFreeTCPPort(t *testing.T) {
	used := map[int]string{app.TCPPortMin: "a", app.TCPPortMin + 1: "b"}
	p, err := freeTCPPort(used, "c")
	if err != nil || p != app.TCPPortMin+2 || used[p] != "c" {
		t.Fatalf("got %d %v", p, err)
	}
	for q := app.TCPPortMin; q <= app.TCPPortMax; q++ {
		used[q] = "x"
	}
	if _, err := freeTCPPort(used, "d"); err != errNoTCPPort {
		t.Fatalf("full range: %v", err)
	}
}

func TestAssignAutoPorts(t *testing.T) {
	old := &app.App{ID: "a", Services: []app.Service{{Name: "web", TCPPort: 10005,
		ExtraPorts: []app.ExtraPort{{Name: "smtp", TCPPort: 10001}}}}}
	a := &app.App{ID: "a", Services: []app.Service{{Name: "web", TCPPort: app.AutoPort, UDPPort: 10000,
		ExtraPorts: []app.ExtraPort{{Name: "smtp", TCPPort: app.AutoPort}, {Name: "rtmp", UDPPort: app.AutoPort}}}}}
	// 10001 went to another app meanwhile: smtp takes a new one.
	used := map[int]string{10001: "other", 10002: "other"}
	if err := assignAutoPorts(a, old, used); err != nil {
		t.Fatal(err)
	}
	sv := a.Services[0]
	if sv.TCPPort != 10005 || sv.UDPPort != 10000 || sv.ExtraPorts[0].TCPPort != 10003 || sv.ExtraPorts[1].UDPPort != 10004 || a.HasAutoPort() {
		t.Fatalf("%+v", sv)
	}
	// A new app: the lowest free ports in turn.
	b := &app.App{ID: "b", Services: []app.Service{{Name: "web", TCPPort: app.AutoPort, UDPPort: app.AutoPort}}}
	if err := assignAutoPorts(b, nil, map[int]string{10000: "x"}); err != nil || b.Services[0].TCPPort != 10001 || b.Services[0].UDPPort != 10002 {
		t.Fatalf("%+v %v", b.Services[0], err)
	}
}
