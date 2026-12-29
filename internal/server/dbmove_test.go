package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func moveSnap(nodes ...app.CapNode) *capSnapshot {
	s := &capSnapshot{Pools: map[string]int{}}
	for _, n := range nodes {
		n.ID, n.CPU, n.DiskMB = "id-"+n.Name, 10000, 100000
		s.Nodes = append(s.Nodes, capNode{CapNode: n})
		s.Pools[n.Pool]++
	}
	return s
}

func moveDB(kind string, replicas int) *app.Database {
	return &app.Database{ID: "p--e--db", Project: "p", Environment: "e", Name: "db", Kind: kind, Version: "17", CPU: 200, MemoryMB: 1000, Replicas: replicas}
}

func TestPlanTargets(t *testing.T) {
	one, two := 1, 2
	snap := func() *capSnapshot {
		return moveSnap(app.CapNode{Name: "a", Pool: "default", MemoryMB: 5000}, app.CapNode{Name: "b", Pool: "default", MemoryMB: 4000},
			app.CapNode{Name: "x", Pool: "db", MemoryMB: 8000}, app.CapNode{Name: "y", Pool: "db", MemoryMB: 6000}, app.CapNode{Name: "z", Pool: "db", MemoryMB: 500})
	}
	on := func(ns ...string) map[int]string {
		m := map[int]string{}
		for i, n := range ns {
			m[i] = "id-" + n
		}
		return m
	}
	for _, c := range []struct {
		name string
		d    *app.Database
		to   app.DBMoveTarget
		vols map[int]string
		want string // members' nodes, or a part of the error
		pool string // the new placement's
		size int64
	}{
		{name: "one server, a node", d: moveDB("postgres", 0), to: app.DBMoveTarget{Node: "b"}, vols: on("a"), want: "b a"},
		{name: "one server, a node of another pool", d: moveDB("mysql", 0), to: app.DBMoveTarget{Node: "y"}, vols: on("a"), want: "y x", pool: "db"},
		{name: "one server, a pool", d: moveDB("postgres", 0), to: app.DBMoveTarget{Pool: "db"}, vols: on("a"), want: "x y", pool: "db"},
		{name: "mongodb gets two", d: moveDB("mongodb", 0), to: app.DBMoveTarget{Pool: "db"}, vols: on("a"), want: "x y y", pool: "db"},
		{name: "replicas, a pool", d: moveDB("postgres", 1), to: app.DBMoveTarget{Pool: "db"}, vols: on("a", "b"), want: "x y", pool: "db"},
		{name: "what is there stays", d: moveDB("postgres", 1), to: app.DBMoveTarget{Pool: "db"}, vols: on("a", "x"), want: "y x", pool: "db"},
		{name: "too few nodes", d: moveDB("postgres", 2), to: app.DBMoveTarget{Pool: "db"}, vols: on("a", "b", "b"), want: "pool db has no node for db-2: node x holds another server of it; node y holds another server of it; node z has"},
		{name: "one member", d: moveDB("postgres", 1), to: app.DBMoveTarget{Node: "b", Member: &one}, vols: on("a", "a"), want: "a b"},
		{name: "a node twice", d: moveDB("postgres", 1), to: app.DBMoveTarget{Node: "a", Member: &one}, vols: on("a", "b"), want: "holds db already"},
		{name: "a member to another pool", d: moveDB("postgres", 1), to: app.DBMoveTarget{Node: "x", Member: &one}, vols: on("a", "b"), want: "move all of them to the pool"},
		{name: "which member", d: moveDB("postgres", 1), to: app.DBMoveTarget{Node: "x"}, vols: on("a", "b"), want: "say which one"},
		{name: "no such member", d: moveDB("postgres", 1), to: app.DBMoveTarget{Node: "x", Member: &two}, vols: on("a", "b"), want: "member 2 does not exist"},
		{name: "there already", d: moveDB("postgres", 0), to: app.DBMoveTarget{Node: "a"}, vols: on("a"), want: "on node a already"},
		{name: "in the pool already", d: moveDB("postgres", 0), to: app.DBMoveTarget{Pool: "default"}, vols: on("a"), want: "in pool default already"},
		{name: "no room", d: moveDB("postgres", 0), to: app.DBMoveTarget{Node: "z"}, vols: on("a"), want: "node z has 500 MB of memory"},
		{name: "no disk", d: moveDB("postgres", 0), to: app.DBMoveTarget{Node: "b"}, vols: on("a"), size: 90 << 30, want: "of disk free"},
		{name: "no such node", d: moveDB("postgres", 0), to: app.DBMoveTarget{Node: "q"}, vols: on("a"), want: "not there"},
		{name: "no such pool", d: moveDB("postgres", 0), to: app.DBMoveTarget{Pool: "q"}, vols: on("a"), want: `no node is in pool "q"`},
		{name: "nowhere", d: moveDB("postgres", 0), vols: on("a"), want: "where to"},
	} {
		mv, _, err := planTargets(c.d, c.to, c.vols, snap(), c.size, map[string]int64{"id-b": 100 << 30})
		if err != nil {
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want %q", c.name, err, c.want)
			}
			continue
		}
		var got []string
		for i := range len(mv.Nodes) {
			got = append(got, strings.TrimPrefix(mv.Nodes[i], "id-"))
		}
		pool := ""
		if mv.Placement != nil {
			pool = mv.Placement.Pool
		}
		if strings.Join(got, " ") != c.want || pool != c.pool {
			t.Errorf("%s: %v pool %q, want %s %q", c.name, got, pool, c.want, c.pool)
		}
	}

	// A node autoscaling made holds no data.
	s := snap()
	s.Homes = []string{"id-a"}
	if _, code, err := planTargets(moveDB("postgres", 0), app.DBMoveTarget{Node: "b"}, on("a"), s, 0, nil); code != 422 || !strings.Contains(err.Error(), "autoscaling") {
		t.Errorf("autoscaled node: %d %v", code, err)
	}
	// A move that stopped goes elsewhere: its temporary replica stays.
	d := moveDB("postgres", 1)
	held := 0
	d.Move = &app.DBMove{Status: app.MoveStopped, Temp: 1, Held: &held, Moved: true, Nodes: on("b", "a")}
	d.Primary = 1
	mv, _, err := planTargets(d, app.DBMoveTarget{Node: "x"}, map[int]string{1: "id-a"}, snap(), 0, nil)
	if err != nil || mv.Nodes[0] != "id-x" || mv.Nodes[1] != "id-a" || len(mv.Nodes) != 2 {
		t.Errorf("continued elsewhere: %+v %v", mv, err)
	}
}

// TestPlanMove runs whole moves against a model of the members: which hold
// the data, and that at least one other always does.
func TestPlanMove(t *testing.T) {
	for _, c := range []struct {
		kind  string
		reps  int // of the database
		temps int
		steps string
	}{
		{"postgres", 0, 1, "promote 1, hold 0, replace 0, release 0, promote 0, finish 0"},
		{"mongodb", 0, 2, "promote 1, hold 0, replace 0, release 0, promote 0, finish 0"},
		{"mysql", 1, 0, "hold 1, replace 1, release 1, promote 1, hold 0, replace 0, release 0, finish 0"},
		{"postgres", 2, 0, "hold 1, replace 1, release 1, hold 2, replace 2, release 2, promote 1, hold 0, replace 0, release 0, finish 0"},
	} {
		d := moveDB(c.kind, c.reps+c.temps)
		d.Move = &app.DBMove{Status: app.MoveMoving, Temp: c.temps, Nodes: map[int]string{}}
		vols, data := map[int]string{}, map[int]bool{} // data: a full copy that runs
		for i := range d.Members() {
			vols[i], d.Move.Nodes[i] = fmt.Sprint("old", i), fmt.Sprint("new", i)
			if i > c.reps {
				d.Move.Nodes[i] = vols[i]
			}
			data[i] = i <= c.reps
		}
		var steps []string
		for range 60 {
			var ms []dbMember
			for i := range d.Members() {
				m := dbMember{Member: i, Primary: i == d.Primary}
				if !d.Move.Holds(i) {
					m.Role, m.Streaming = "replica", data[i]
					if m.Primary {
						m.Role, m.Streaming = "primary", false
					}
				}
				ms = append(ms, m)
			}
			st := planMove(d, vols, ms)
			if st.do != "wait" {
				steps = append(steps, fmt.Sprint(st.do, " ", st.member))
			}
			switch st.do {
			case "wait": // a copy gets done
				for i := range d.Members() {
					if !data[i] && !d.Move.Holds(i) {
						data[i] = true
						break
					}
				}
			case "hold":
				if st.member == d.Primary {
					t.Fatalf("%s: the primary is stopped: %v", c.kind, steps)
				}
				data[st.member], d.Move.Held = false, &st.member
			case "replace":
				vols[st.member] = d.Move.Nodes[st.member]
			case "release":
				d.Move.Held = nil
			case "promote":
				if !data[st.member] {
					t.Fatalf("%s: member %d has no data and is promoted: %v", c.kind, st.member, steps)
				}
				old := d.Primary
				d.Primary = st.member
				if c.kind != "mongodb" { // the others copy again
					for i := range data {
						data[i] = i == st.member
					}
				}
				_ = old
			}
			if !data[d.Primary] {
				t.Fatalf("%s: the primary lost the data: %v", c.kind, steps)
			}
			if st.do == "finish" {
				break
			}
		}
		if got := strings.Join(steps, ", "); got != c.steps {
			t.Errorf("%s with %d replicas:\n got %s\nwant %s", c.kind, c.reps, got, c.steps)
		}
	}
}

func TestMoveUnplaced(t *testing.T) {
	job := &api.Job{TaskGroups: []*api.TaskGroup{{Name: new("db")}}}
	evals := []*api.Evaluation{
		{ID: "1", Status: "complete", BlockedEval: "2", FailedTGAllocs: map[string]*api.AllocationMetric{"db": {NodesEvaluated: 3, NodesFiltered: 3, ConstraintFiltered: map[string]int{"missing compatible host volumes": 3}}}},
		{ID: "2", Status: "blocked"},
	}
	if got := unplaced(job, evals); got != "db cannot start on its node: 3 nodes filtered by missing compatible host volumes; check that the node is up, eligible and has room" {
		t.Error(got)
	}
	if got := unplaced(job, evals[1:]); got != "" {
		t.Error(got)
	}
}

func TestMemberReady(t *testing.T) {
	for _, c := range []struct {
		kind string
		m    dbMember
		want bool
	}{
		{"postgres", dbMember{Primary: true, Role: "primary"}, true},
		{"postgres", dbMember{Primary: true, Role: "replica", Streaming: true}, false},
		{"postgres", dbMember{Role: "primary"}, false},
		{"postgres", dbMember{Role: "replica", Streaming: true, LagSeconds: 900}, true}, // idle
		{"postgres", dbMember{Role: "replica", Streaming: true, LagSeconds: 900, LagBytes: 5}, false},
		{"mysql", dbMember{Role: "replica", Streaming: true, LagSeconds: 900}, false},
		{"mysql", dbMember{Role: "replica"}, false},
		{"mysql", dbMember{}, false},
	} {
		if got := memberReady(c.kind, c.m); got != c.want {
			t.Errorf("%s %+v: %v", c.kind, c.m, got)
		}
	}
}

func TestMoveBlockedRoutes(t *testing.T) {
	pats := make([]string, 0, len(moveBlocked))
	for p := range moveBlocked {
		pats = append(pats, p)
	}
	slices.Sort(pats)
	for _, p := range pats {
		if _, ok := routeScopes[p]; !ok {
			t.Errorf("%s is no route", p)
		}
	}
}
