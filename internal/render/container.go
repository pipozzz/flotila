package render

import (
	"maps"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// container renders a service's or sidecar's container options
// (app/container.go) as the Docker driver's: the task's user, work_dir,
// init, hostname, shm_size, tmpfs mounts, ulimit and extra_hosts. Tmpfs
// mounts are the only mounts a user's spec renders (type tmpfs: memory in
// the container, nothing of the host; render/hostaccess_test.go).
func container(task *api.Task, c *app.Container) {
	if c == nil {
		return
	}
	if c.User != "" {
		task.User = c.User
	}
	if c.WorkingDir != "" {
		task.SetConfig("work_dir", c.WorkingDir)
	}
	if c.Init {
		task.SetConfig("init", true)
	}
	if c.Hostname != "" {
		task.SetConfig("hostname", c.Hostname)
	}
	if c.ShmSizeMB > 0 {
		task.SetConfig("shm_size", int64(c.ShmSizeMB)<<20)
	}
	if len(c.Tmpfs) > 0 {
		var mounts []map[string]any
		for _, t := range c.Tmpfs {
			mounts = append(mounts, map[string]any{"type": "tmpfs", "target": t.Path, "readonly": false,
				"tmpfs_options": map[string]any{"size": int64(t.SizeMB) << 20}})
		}
		task.SetConfig("mount", mounts)
	}
	if len(c.Ulimits) > 0 {
		// The driver's ulimit is a list(map(string)) of "soft:hard".
		task.SetConfig("ulimit", []map[string]string{maps.Clone(c.Ulimits)})
	}
	if len(c.ExtraHosts) > 0 {
		task.SetConfig("extra_hosts", literalAll(c.ExtraHosts))
	}
}
