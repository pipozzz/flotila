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
