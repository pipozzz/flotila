package render

import (
	"strings"
	"testing"
	"time"
)

func TestVolumeUsageJob(t *testing.T) {
	job := VolumeUsageJob(VolumeUsageJobID(time.Unix(100, 0)), "", map[string][]VolumeMount{
		"node-b": {{Name: "p--prod--pg-data", HostPath: "/opt/nomad/host_volumes/2"}},
		"node-a": {{Name: "p--prod--web.data-data", HostPath: "/opt/nomad/host_volumes/1"}, {Name: "p--prod--web.cache-data", HostPath: "/opt/nomad/host_volumes/3"}},
	}, nil)
	if *job.ID != "flotila-volume-usage-100" || *job.Namespace != SystemNamespace || *job.NodePool != "all" || len(job.TaskGroups) != 2 {
		t.Fatalf("job %s %s %d", *job.ID, *job.Namespace, len(job.TaskGroups))
	}
	tg := job.TaskGroups[0]
	if *tg.Name != "node-node-a" || tg.Constraints[0].RTarget != "node-a" {
		t.Fatalf("group %s %+v", *tg.Name, tg.Constraints[0])
	}
	task := tg.Tasks[0]
	binds := task.Config["volumes"].([]string)
	if len(binds) != 2 || binds[0] != "/opt/nomad/host_volumes/3:/v/p--prod--web.cache-data:ro" {
		t.Fatalf("binds %v", binds)
	}
	script := task.Config["args"].([]string)[0]
	if !strings.Contains(script, "for p in p--prod--web.cache-data:/v/p--prod--web.cache-data p--prod--web.data-data:/v/p--prod--web.data-data;") ||
		!strings.Contains(script, "$${k:-?}") || !strings.Contains(script, `df -kP "/v/p--prod--web.cache-data"`) {
		t.Fatalf("script %s", script)
	}
}

// A node with the alias plugin: its volumes directory is claimed read-only
// and each volume measured by its directory there; none bind-mounted.
func TestVolumeUsageJobAlias(t *testing.T) {
	job := VolumeUsageJob("u", "", map[string][]VolumeMount{
		"n1": {{Name: "p--prod--web.data-data", HostPath: "/opt/nomad/data/host_volumes/abc", Dir: "abc"}},
	}, map[string]string{"n1": NodeVolumesName("n1")})
	tg := job.TaskGroups[0]
	task := tg.Tasks[0]
	if _, ok := task.Config["volumes"]; ok {
		t.Fatalf("binds %v", task.Config["volumes"])
	}
	v := tg.Volumes["volumes"]
	if v == nil || v.Source != "flotila-volumes-n1" || !v.ReadOnly || v.AccessMode != "single-node-reader-only" ||
		len(task.VolumeMounts) != 1 || *task.VolumeMounts[0].Destination != "/hv" || !*task.VolumeMounts[0].ReadOnly {
		t.Fatalf("volume %+v mounts %+v", v, task.VolumeMounts)
	}
	if script := task.Config["args"].([]string)[0]; !strings.Contains(script, "for p in p--prod--web.data-data:/hv/abc;") {
		t.Fatalf("script %s", script)
	}
}

func TestParseVolumeUsage(t *testing.T) {
	r := ParseVolumeUsage("noise\n@@vol a-data 12\n@@vol b-data ?\n@@disk 1000 400\n")
	if r.KiB["a-data"] != 12 || r.KiB["b-data"] != -1 || !r.DiskParsed || r.TotalKiB != 1000 || r.AvailKiB != 400 {
		t.Fatalf("%+v", r)
	}
	if r := ParseVolumeUsage(""); len(r.KiB) != 0 || r.DiskParsed {
		t.Fatalf("empty %+v", r)
	}
}
