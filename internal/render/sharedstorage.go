package render

import (
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/sharedfs"
)

const (
	// StorageCSIJob is shared storage's CSI plugin in Nomad.
	StorageCSIJob = "flotila-storage-csi"
	// StorageVolume is the host volume with the socket of the storage
	// daemon; only nodes that run the daemon have it.
	StorageVolume = "flotila-storage"
)

// StorageCSI renders the plugin: a task on every node with the daemon that
// passes Nomad's calls to it. The daemon is outside Nomad and makes the
// mounts, so this task may restart at any time and needs no privileges.
func StorageCSI(image string) *api.Job {
	job := api.NewSystemJob(StorageCSIJob, StorageCSIJob, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.NodePool = ptr("all")
	job.Meta = map[string]string{"flotila": "shared-storage"}
	tg := api.NewTaskGroup("node", 1)
	// A node may get this task before its agent has installed the daemon: it
	// tries on, since a system job's failed task comes back much later.
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(20), Interval: ptr(10 * time.Minute), Delay: ptr(15 * time.Second), Mode: ptr("delay")}
	t := api.NewTask("csi", "docker").SetConfig("image", image)
	t.SetConfig("args", []string{"storage-csi", "/csi/csi.sock", "/storage/node.sock"})
	t.User = "0" // the daemon's socket is root's
	t.Resources = &api.Resources{CPU: ptr(50), MemoryMB: ptr(64)}
	t.CSIPluginConfig = &api.TaskCSIPluginConfig{ID: sharedfs.PluginID, Type: api.CSIPluginTypeNode, MountDir: "/csi"}
	hostMount(tg, t, "storage", StorageVolume, "/storage", false)
	tg.Tasks = []*api.Task{t}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}
