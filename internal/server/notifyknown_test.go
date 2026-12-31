package server

import (
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestChannelEvents(t *testing.T) {
	without := func(l []string, no ...string) []string {
		return slices.DeleteFunc(slices.Clone(l), func(e string) bool { return slices.Contains(no, e) })
	}
	old := &store.Channel{Events: without(defaultEvents, addedSince...)}
	got := channelEvents(old)
	for _, e := range addedSince {
		if !slices.Contains(got, e) {
			t.Errorf("a channel with every alert of 0.97 has no %s", e)
		}
	}
	if len(old.Events) == len(got) {
		t.Error("the record changed")
	}
	if c := (&store.Channel{Events: []string{"deploy_failed", "node_down"}}); len(channelEvents(c)) != 2 {
		t.Error("a channel with chosen events got more:", channelEvents(c))
	}
	// Left out on purpose, with every event known.
	c := &store.Channel{Events: without(defaultEvents, "storage_down"), Known: notifyEvents}
	if slices.Contains(channelEvents(c), "storage_down") {
		t.Error("an event that was left out came back")
	}
	c = &store.Channel{Events: without(defaultEvents, "storage_down"), Known: without(notifyEvents, "storage_down")}
	if !slices.Contains(channelEvents(c), "storage_down") {
		t.Error("a later event is missing")
	}
}

func TestColouredCalm(t *testing.T) {
	for msg, want := range map[string]bool{
		"[2026-12-31 20:00:00] \x1b[36mINFO\x1b[39m \"GET /assets/theme-limit-error-3f.js\" \x1b[32m200\x1b[39m": true,
		"[2026-12-31 20:00:00] \x1b[31mERROR\x1b[39m \"GET /\" 500":                                              false,
		"INFO error":                  false, // the collector saw this one
		"\x1b[31mTypeError: x\x1b[0m": false,
	} {
		if colouredCalm(msg) != want {
			t.Errorf("%q: not %v", msg, want)
		}
	}
}
