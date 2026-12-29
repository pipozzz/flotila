package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

func TestPickFailover(t *testing.T) {
	if _, ok := pickFailover(nil); ok {
		t.Fatal("picked from none")
	}
	a, _ := parseLSN("0/3000060")
	b, _ := parseLSN("1/10")
	if b <= a {
		t.Fatalf("lsn order: %x %x", a, b)
	}
	if m, _ := pickFailover([]failoverCandidate{{1, a}, {2, b}}); m != 2 {
		t.Fatalf("picked %d, want the most WAL", m)
	}
	if m, _ := pickFailover([]failoverCandidate{{2, a}, {1, a}}); m != 1 {
		t.Fatalf("tie: picked %d", m)
	}
	if _, ok := parseLSN("nonsense"); ok {
		t.Fatal("parsed nonsense")
	}
	if memberIndex("db-2") != 2 || memberIndex("db") != 0 || memberIndex("pool") != -1 {
		t.Fatal("memberIndex")
	}
}

func TestGTIDCount(t *testing.T) {
	my := `           Retrieved_Gtid_Set: cad07394-0351-11f2-a27c-1a5deb841f5d:5-640
            Executed_Gtid_Set: aaaaaaaa-0351-11f2-a27c-1a5deb841f5d:1-10:12,
cad07394-0351-11f2-a27c-1a5deb841f5d:1-632
                  Source_UUID: cad07394-0351-11f2-a27c-1a5deb841f5d`
	if n := gtidCount("mysql", my); n != 652 {
		t.Errorf("mysql: %d", n)
	}
	maria := "                 Gtid_IO_Pos: 0-1-632,2-1-5\n     Replicate_Do_Domain_Ids: \n        Seconds_Behind_Master: 0"
	if n := gtidCount("mariadb", maria); n != 637 {
		t.Errorf("mariadb: %d", n)
	}
	if gtidCount("mysql", "") != 0 || gtidCount("mariadb", "Gtid_IO_Pos: \nx 1-2-3") != 0 {
		t.Error("counted nothing as something")
	}
}

func TestFailoverCause(t *testing.T) {
	now := time.Now()
	drain := func(status api.DrainStatus) *api.DrainMetadata {
		return &api.DrainMetadata{StartedAt: now.Add(-time.Minute), Status: status}
	}
	ineligible, eligible := api.NodeSchedulingIneligible, api.NodeSchedulingEligible
	for name, c := range map[string]struct {
		n       api.Node
		stopped bool
		due     bool
		planned bool
	}{
		"ready":               {api.Node{Status: "ready", SchedulingEligibility: eligible}, false, false, false},
		"down, too short":     {api.Node{Status: "down", StatusUpdatedAt: now.Add(-20 * time.Second).Unix()}, true, false, false},
		"down":                {api.Node{Status: "down", StatusUpdatedAt: now.Add(-40 * time.Second).Unix()}, true, true, false},
		"draining":            {api.Node{Status: "ready", SchedulingEligibility: ineligible, DrainStrategy: &api.DrainStrategy{}, LastDrain: drain(api.DrainStatusDraining)}, false, true, true},
		"drained":             {api.Node{Status: "ready", SchedulingEligibility: ineligible, LastDrain: drain(api.DrainStatusComplete)}, true, true, true},
		"paused later":        {api.Node{Status: "ready", SchedulingEligibility: ineligible, LastDrain: drain(api.DrainStatusComplete)}, false, false, false},
		"drain ended":         {api.Node{Status: "ready", SchedulingEligibility: eligible, LastDrain: drain(api.DrainStatusComplete)}, true, false, false},
		"cancelled, paused":   {api.Node{Status: "ready", SchedulingEligibility: ineligible, LastDrain: drain(api.DrainStatusCanceled)}, true, false, false},
		"rebooted for longer": {api.Node{Status: "down", StatusUpdatedAt: now.Add(-time.Hour).Unix(), LastDrain: drain(api.DrainStatusComplete)}, true, true, false},
	} {
		why, planned := failoverCause(&c.n, c.stopped, 30, now)
		if (why != "") != c.due || planned != c.planned {
			t.Errorf("%s: %q planned %v", name, why, planned)
		}
	}
}

func TestKeptUp(t *testing.T) {
	drain := time.Now()
	h := func(ago time.Duration, r store.ReplicaLag) *store.DBHealth {
		return &store.DBHealth{Measured: drain.Add(-ago), Replicas: []store.ReplicaLag{r}}
	}
	ok := store.ReplicaLag{Member: 1, Streaming: true, Seconds: 1}
	if !keptUp(h(time.Minute, ok), 1, drain) || !keptUp(h(-time.Minute, ok), 1, drain) {
		t.Error("a replica that followed refused")
	}
	for name, x := range map[string]*store.DBHealth{
		"never measured": nil, "old": h(10*time.Minute, ok), "another": h(0, store.ReplicaLag{Member: 2, Streaming: true}),
		"stopped": h(0, store.ReplicaLag{Member: 1}), "behind": h(0, store.ReplicaLag{Member: 1, Streaming: true, Seconds: 90}),
	} {
		if keptUp(x, 1, drain) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A replica that shuts down frees the lease at once and takes it no more.
func TestReleaseFailover(t *testing.T) {
	c, stop := fakeVars(t)
	defer stop()
	s := &Server{store: store.New(c), nomad: c}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if ok, err := s.store.TakeFailoverLease(replicaID, now, now.Add(time.Minute)); !ok || err != nil {
		t.Fatalf("take: %v %v", ok, err)
	}
	if ok, _ := s.store.TakeFailoverLease("other", now, now.Add(time.Minute)); ok {
		t.Fatal("two holders")
	}
	s.ReleaseFailover()
	s.failoverOnce(t.Context(), time.Now().UTC())
	later := time.Now().UTC()
	if ok, _ := s.store.TakeFailoverLease("other", later, later.Add(time.Minute)); !ok {
		t.Fatal("the lease is still held")
	}
}
