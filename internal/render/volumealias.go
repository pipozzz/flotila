package render

import "github.com/hashicorp/nomad/api"

// Docker tasks cannot bind-mount host paths on nodes bootstrap.sh set up
// (the docker plugin's volumes are off unless --host-binds). The
// platform's jobs that need the host reach it through Nomad host volumes:
//
//   - flotila-alias, a dynamic host volume plugin bootstrap.sh installs: a
//     volume whose directory is another volume's (parameter source: its
//     volume ID) or the node's volumes directory (source "all"). Backups,
//     restores and volume usage claim these aliases in the system
//     namespace while the services keep their own volumes' claims.
//   - flotila-docker, a static host volume with the Docker socket (the log
//     collector and CrowdSec agents), on nodes with the meta
//     flotila_docker_volume.
//
// Nodes set up before keep the bind mounts (the control plane checks the
// node's plugin, the jobs the meta), until bootstrap.sh runs again there.

const (
	// AliasPlugin is the plugin's ID (node attribute
	// plugins.host_volume.flotila-alias.version).
	AliasPlugin = "flotila-alias"
	// AliasAll is the source naming the node's volumes directory.
	AliasAll = "all"
	// DockerVolume is the host volume with the Docker socket.
	DockerVolume = "flotila-docker"
	// DockerVolumeMeta is the node meta set where DockerVolume exists.
	DockerVolumeMeta = "flotila_docker_volume"
)

// AliasVolumeName names the alias of the volume with this ID.
func AliasVolumeName(volumeID string) string { return "flotila-vol-" + volumeID }

// NodeVolumesName names the alias of a node's volumes directory.
func NodeVolumesName(nodeID string) string { return "flotila-volumes-" + nodeID }

// aliasMount adds a dynamic host volume (an alias) to the group and
// mounts it into the task. Read-only claims take the reader mode, others
// the multi-writer mode (an alias is made with both).
func aliasMount(tg *api.TaskGroup, t *api.Task, key, source, dest string, readOnly bool) {
	mode := "single-node-multi-writer"
	if readOnly {
		mode = "single-node-reader-only"
	}
	hostMount(tg, t, key, source, dest, readOnly)
	tg.Volumes[key].AccessMode, tg.Volumes[key].AttachmentMode = mode, "file-system"
}

// hostMount adds a host volume to the group and mounts it into the task.
func hostMount(tg *api.TaskGroup, t *api.Task, key, source, dest string, readOnly bool) {
	if tg.Volumes == nil {
		tg.Volumes = map[string]*api.VolumeRequest{}
	}
	tg.Volumes[key] = &api.VolumeRequest{Name: key, Type: "host", Source: source, ReadOnly: readOnly}
	t.VolumeMounts = append(t.VolumeMounts, &api.VolumeMount{Volume: ptr(key), Destination: ptr(dest), ReadOnly: ptr(readOnly)})
}

// DockerSocketDir is where a task mounts DockerVolume; the socket is
// docker.sock in it.
const DockerSocketDir = "/run/flotila-docker"

// dockerSocketConstraint picks the nodes with DockerVolume (viaVolume) or
// those without (a bind mount of the socket, nodes bootstrap.sh has not
// set up again yet): a system job has a group of each.
func dockerSocketConstraint(viaVolume bool) *api.Constraint {
	if viaVolume {
		return &api.Constraint{LTarget: "${meta." + DockerVolumeMeta + "}", Operand: "=", RTarget: "true"}
	}
	return &api.Constraint{LTarget: "${meta." + DockerVolumeMeta + "}", Operand: "is_not_set"}
}
