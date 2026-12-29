package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDBJobWhileMoving(t *testing.T) {
	held := 1
	d := &app.Database{ID: "p--e--db", Project: "p", Environment: "e", Name: "db", Kind: "postgres", Version: "17", Replicas: 1,
		Placement: &app.Placement{Pool: "old"}, Pooler: &app.DBPooler{Mode: "transaction", PoolSize: 5, MaxClients: 100},
		Move: &app.DBMove{Status: app.MoveMoving, Held: &held}}
	before := *d
	before.Move = nil
	b, j := DBJob(&before), DBJob(d)
	if *j.NodePool != "all" || *j.TaskGroups[0].Count != 1 || *j.TaskGroups[1].Count != 0 || *j.TaskGroups[2].Count != 1 {
		t.Fatalf("pool %s counts %d %d %d", *j.NodePool, *j.TaskGroups[0].Count, *j.TaskGroups[1].Count, *j.TaskGroups[2].Count)
	}
	if len(j.TaskGroups[0].Constraints) != 0 {
		t.Error("a server is held in a pool; its volume says where it runs")
	}
	if c := j.TaskGroups[2].Constraints; len(c) != 1 || c[0].RTarget != "old" {
		t.Errorf("pooler constraints %+v", c)
	}
	// Another meta would restart every server at once.
	if b.Meta["flotila.pools"] != "old" || j.Meta["flotila.pools"] != "old" {
		t.Errorf("meta %q, moving %q", b.Meta["flotila.pools"], j.Meta["flotila.pools"])
	}
	d.Move.Status, d.Placement, d.JobPools = app.MoveFinishing, &app.Placement{Pool: "new"}, ptr("old")
	if j = DBJob(d); *j.NodePool != "new" || *j.TaskGroups[1].Count != 1 || j.Meta["flotila.pools"] != "old" {
		t.Errorf("finishing: pool %s count %d meta %v", *j.NodePool, *j.TaskGroups[1].Count, j.Meta)
	}
}
