package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSharedVolumes(t *testing.T) {
	a := &app.App{ID: "shop--prod--blog", Project: "shop", Environment: "prod", Name: "blog", Image: "ghost:6",
		Backup: &app.Backup{Kind: app.BackupVolumes, Schedule: "0 3 * * *", KeepDaily: 7},
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 128,
			Volumes: []app.Volume{{Name: "data", Path: "/data", Storage: "shared"}}}}}
	tg := AppJob(a).TaskGroups[0]
	r := tg.Volumes["data"]
	if r == nil || r.Type != "csi" || r.Source != "shop--prod--blog.data-data" || r.ReadOnly || r.AccessMode != csiWriter {
		t.Fatalf("%+v", r)
	}
	if *tg.Update.Canary != 0 || len(tg.Constraints) != 0 {
		t.Errorf("canary %d, constraints %+v", *tg.Update.Canary, tg.Constraints)
	}
	if m := tg.Tasks[len(tg.Tasks)-1].VolumeMounts[0]; m.ReadOnly != nil {
		t.Errorf("mount %+v", m)
	}
	a.Services[0].Volumes[0].ReadOnly = true
	if ro := AppJob(a).TaskGroups[0]; ro.Tasks[len(ro.Tasks)-1].VolumeMounts[0].ReadOnly == nil || ro.Volumes["data"].ReadOnly {
		t.Error("read_only: the task's mount only")
	}
	many := *a
	many.Services = []app.Service{a.Services[0]}
	many.Services[0].ConcurrentVolumes, many.Services[0].Count = true, 3
	many.Services[0].Autoscale = &app.Autoscale{Min: 2, Max: 5, CPU: 70}
	if g := AppJob(&many).TaskGroups[0]; *g.Count < 2 || *g.Update.Canary != 1 || g.Scaling == nil || g.Volumes["data"].AccessMode != csiWriter {
		t.Errorf("several instances: %+v", g)
	}
	on := []VolumeLoc{{Service: "web", Volume: "data", Shared: SharedVolumeAlias("v1")}}
	b := VolumeBackupJob(a, on).TaskGroups[0]
	if v := b.Volumes["vol-data"]; v == nil || v.Type != "csi" || !v.ReadOnly || v.AccessMode != csiReader || len(b.Constraints) != 0 {
		t.Errorf("backup %+v %+v", v, b.Constraints)
	}
	if v := VolumeRestoreJob(a, "r", "abcdef12", "web", on).TaskGroups[0].Volumes["vol-data"]; v == nil || v.ReadOnly || v.AccessMode != csiWriter {
		t.Errorf("restore %+v", v)
	}
	host := []VolumeLoc{{Service: "web", Volume: "data", NodeID: "n1", HostPath: "/opt/v/x"}}
	for _, back := range []bool{false, true} {
		from, to, bind := host, on, "/opt/v/x:/from/data"
		if back {
			from, to, bind = on, host, "/opt/v/x:/to/data"
		}
		j := VolumeMoveJob(a, "m1", "web", from, to)
		g := j.TaskGroups[0]
		if len(g.Volumes) != 1 || len(g.Constraints) != 1 || g.Constraints[0].RTarget != "n1" || *j.NodePool != "all" {
			t.Errorf("move: %+v %+v", g.Volumes, g.Constraints)
		}
		if got := g.Tasks[0].Config["volumes"].([]string); len(got) != 1 || got[0] != bind {
			t.Errorf("binds %v", got)
		}
		if s := strings.Join(g.Tasks[0].Config["args"].([]string), " "); !strings.Contains(s, "cp -a /from/data/. /to/data/") || strings.Contains(s, "%!") {
			t.Errorf("script %s", s)
		}
	}
}
