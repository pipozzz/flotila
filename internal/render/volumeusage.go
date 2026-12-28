package render

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Volume usage: a batch job in the system namespace measures the dynamic
// host volumes with du, one task group per node with the alias of the
// node's volumes directory claimed read-only (NodeVolumesName; like volume
// backups: the running services hold the volumes' claims), or the volumes'
// host paths bind-mounted read-only on a node without the alias plugin.
// Each group prints, read back from its log:
//
//	@@vol <volume name> <KiB>       (for each volume; "?" when du failed)
//	@@disk <total KiB> <available KiB>   (the filesystem holding them)

// VolumeUsageJobPrefix starts the IDs of the measuring jobs.
const VolumeUsageJobPrefix = "flotila-volume-usage-"

// VolumeUsageJobID names a measuring job started at t.
func VolumeUsageJobID(t time.Time) string {
	return fmt.Sprintf("%s%d", VolumeUsageJobPrefix, t.Unix())
}

// VolumeMount is a host volume to measure: its name and host path. Dir is
// its directory's name in the node's volumes directory when the node's
// alias (VolumeUsageJob's aliases) holds it; "" binds the host path.
type VolumeMount struct {
	Name, HostPath, Dir string
}

// VolumeUsageJob measures the volumes of each node (node ID → volumes).
// aliases: node ID → the alias of its volumes directory, for the volumes
// with a Dir. image "" is the restic image (alpine: du and df).
func VolumeUsageJob(id, image string, byNode map[string][]VolumeMount, aliases map[string]string) *api.Job {
	if image == "" {
		image = resticImage
	}
	job := api.NewBatchJob(id, id, "", 30)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.NodePool = ptr("all") // the volumes' nodes, whatever their pool
	job.Meta = map[string]string{"flotila": "volume-usage"}
	nodes := make([]string, 0, len(byNode))
	for n := range byNode {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		vols := byNode[node]
		sort.Slice(vols, func(i, j int) bool { return vols[i].Name < vols[j].Name })
		tg := api.NewTaskGroup("node-"+node, 1)
		tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
		tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
		tg.Constraints = []*api.Constraint{{LTarget: "${node.unique.id}", Operand: "=", RTarget: node}}
		tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(10)}
		alias := aliases[node]
		var binds, pairs []string
		for _, v := range vols {
			if v.Dir != "" && alias != "" {
				pairs = append(pairs, v.Name+":/hv/"+v.Dir)
				continue
			}
			binds = append(binds, v.HostPath+":/v/"+v.Name+":ro")
			pairs = append(pairs, v.Name+":/v/"+v.Name)
		}
		first := pairs[0][strings.Index(pairs[0], ":")+1:]
		script := `for p in ` + strings.Join(pairs, " ") + `; do
  k=$(du -sk "${p#*:}" 2>/dev/null | tail -n 1 | cut -f 1)
  echo "@@vol ${p%%:*} ${k:-?}"
done
df -kP "` + first + `" | awk 'NR==2 {print "@@disk " $2 " " $4}'
exit 0`
		t := api.NewTask("du", "docker").
			SetConfig("image", image).
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", batchScript(literal(script)))
		if len(binds) > 0 {
			t.SetConfig("volumes", binds)
		}
		if alias != "" && len(binds) < len(vols) {
			aliasMount(tg, t, "volumes", alias, "/hv", true)
		}
		t.Resources = &api.Resources{CPU: ptr(100), MemoryMB: ptr(64)}
		// The output is a few lines; Nomad's default logs (10 x 10 MB) would
		// not fit in the group's small disk.
		t.LogConfig = &api.LogConfig{MaxFiles: ptr(1), MaxFileSizeMB: ptr(1)}
		tg.Tasks = []*api.Task{t}
		job.TaskGroups = append(job.TaskGroups, tg)
	}
	return job
}

// VolumeUsageOutput is what one group printed.
type VolumeUsageOutput struct {
	KiB        map[string]int64 // volume name → size; -1: du failed
	TotalKiB   int64
	AvailKiB   int64
	DiskParsed bool
}

// ParseVolumeUsage reads a group's output.
func ParseVolumeUsage(out string) VolumeUsageOutput {
	r := VolumeUsageOutput{KiB: map[string]int64{}}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "@@vol":
			var k int64 = -1
			if _, err := fmt.Sscan(f[2], &k); err != nil || k < 0 {
				k = -1
			}
			r.KiB[f[1]] = k
		case len(f) == 3 && f[0] == "@@disk":
			var t, a int64
			if _, err := fmt.Sscan(f[1], &t); err == nil {
				if _, err := fmt.Sscan(f[2], &a); err == nil {
					r.TotalKiB, r.AvailKiB, r.DiskParsed = t, a, true
				}
			}
		}
	}
	return r
}
