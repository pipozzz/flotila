package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSuggestMoves(t *testing.T) {
	snap := moveSnap(app.CapNode{Name: "full", Pool: "default", MemoryMB: 9000}, app.CapNode{Name: "b", Pool: "default", MemoryMB: 4000},
		app.CapNode{Name: "c", Pool: "default", MemoryMB: 6000}, app.CapNode{Name: "x", Pool: "db", MemoryMB: 20000})
	small, big, ha := moveDB("postgres", 0), moveDB("postgres", 0), moveDB("postgres", 1)
	small.ID, small.Name, big.ID, big.Name, ha.ID, ha.Name = "p--e--small", "small", "p--e--big", "big", "p--e--ha", "ha"
	cand := func(d *app.Database, member int, size int64, on ...string) moveCand {
		c := moveCand{db: d, member: member, vols: map[int]string{}, size: size}
		for i, n := range on {
			c.vols[i] = "id-" + n
		}
		return c
	}
	disks := map[string]int64{"id-full": 1 << 30, "id-b": 100 << 30, "id-c": 100 << 30}
	full := []moveNode{{id: "id-full", name: "full", used: 91}}

	// The largest one, to the node with the most free memory in its pool.
	items := suggestMoves(full, []moveCand{cand(small, 0, 1<<30, "full"), cand(big, 0, 20<<30, "full")}, snap, disks)
	if len(items) != 1 || items[0].Title != "Move big from full to c" || items[0].Link != "#/addons/p--e--big?move=c" || items[0].Level != "warn" || !strings.Contains(items[0].Detail, "91% full") {
		t.Fatalf("full disk: %+v", items)
	}
	// Too large for any disk: the next one.
	items = suggestMoves(full, []moveCand{cand(small, 0, 1<<30, "full"), cand(big, 0, 200<<30, "full")}, snap, disks)
	if len(items) != 1 || !strings.Contains(items[0].Title, "small") {
		t.Fatalf("no room for the largest: %+v", items)
	}
	// A server of a database with replicas, not beside another of its own.
	off := []moveNode{{id: "id-full", name: "full", off: true}}
	items = suggestMoves(off, []moveCand{cand(ha, 1, 0, "c", "full")}, snap, disks)
	if len(items) != 1 || items[0].Title != "Move a server of ha from full to b" || items[0].Link != "#/addons/p--e--ha?member=1&move=b" || !strings.Contains(items[0].Detail, "takes no new work") {
		t.Fatalf("a member: %+v", items)
	}
	// Never to another node that should be left.
	all := []moveNode{{id: "id-full", used: 99}, {id: "id-b", used: 90}, {id: "id-c", used: 90}}
	if items := suggestMoves(all, []moveCand{cand(small, 0, 1, "full")}, snap, disks); len(items) != 0 {
		t.Fatalf("nowhere to go: %+v", items)
	}
	if disks["id-c"] != 100<<30 {
		t.Fatal("the free disk was changed")
	}
}
