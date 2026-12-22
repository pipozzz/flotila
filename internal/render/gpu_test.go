package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobGPUAndDisk(t *testing.T) {
	a := &app.App{ID: "shop--prod--ml", Project: "shop", Environment: "prod", Name: "ml", Image: "nginx",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64, DiskMB: 2048,
				GPU: &app.GPU{Count: 2, Vendor: "nvidia", Model: "A100 (40GB)"}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	if web.EphemeralDisk == nil || *web.EphemeralDisk.SizeMB != 2048 {
		t.Fatalf("disk %+v", web.EphemeralDisk)
	}
	if worker.EphemeralDisk != nil {
		t.Fatal("default disk rendered")
	}
	ds := web.Tasks[len(web.Tasks)-1].Resources.Devices
	if len(ds) != 1 || ds[0].Name != "nvidia/gpu" || *ds[0].Count != 2 {
		t.Fatalf("devices %+v", ds)
	}
	if c := ds[0].Constraints; len(c) != 1 || c[0].LTarget != "${device.model}" || c[0].Operand != "regexp" || c[0].RTarget != `(?i)A100 \(40GB\)` {
		t.Fatalf("constraint %+v", c)
	}
	if worker.Tasks[0].Resources.Devices != nil {
		t.Fatal("worker devices")
	}
}
