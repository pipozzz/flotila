package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/sharedfs"
)

// Volumes on shared storage (internal/sharedfs): CSI volumes of Nomad that
// any node mounts. Nomad's own limits on writers are left open: which node
// holds a volume is the storage daemon's to say, also after a node is lost.

const (
	csiWriter = "multi-node-multi-writer"
	csiReader = "multi-node-reader-only"
)

// SharedVolumeAlias is the volume in the system namespace, where the backup,
// restore and move jobs run (a job claims volumes of its own namespace only).
func SharedVolumeAlias(external string) string { return "flotila-shared-" + external }

// SharedVolume is the registration of a volume of shared storage in Nomad.
func SharedVolume(namespace, id, external string, uid int) *api.CSIVolume {
	v := &api.CSIVolume{Namespace: namespace, ID: id, Name: id, ExternalID: external, PluginID: sharedfs.PluginID}
	for _, m := range []api.CSIVolumeAccessMode{csiWriter, csiReader} {
		v.RequestedCapabilities = append(v.RequestedCapabilities, &api.CSIVolumeCapability{AccessMode: m, AttachmentMode: api.CSIVolumeAttachmentModeFilesystem})
	}
	if uid > 0 {
		v.Context = map[string]string{"uid": fmt.Sprint(uid)}
	}
	return v
}

func csiRequest(name, source string, readOnly bool) *api.VolumeRequest {
	mode := csiWriter
	if readOnly {
		mode = csiReader
	}
	return &api.VolumeRequest{Name: name, Type: "csi", Source: source, ReadOnly: readOnly, AccessMode: mode, AttachmentMode: "file-system"}
}

// mountLoc mounts a service volume into a job of the system namespace; a bind
// mount of its host path is returned for a node without the alias plugin.
func mountLoc(tg *api.TaskGroup, t *api.Task, key string, l VolumeLoc, dest string, readOnly bool) (bind string) {
	switch {
	case l.Shared != "":
		if tg.Volumes == nil {
			tg.Volumes = map[string]*api.VolumeRequest{}
		}
		tg.Volumes[key] = csiRequest(key, l.Shared, readOnly)
		t.VolumeMounts = append(t.VolumeMounts, &api.VolumeMount{Volume: ptr(key), Destination: ptr(dest), ReadOnly: ptr(readOnly)})
	case l.Alias != "":
		aliasMount(tg, t, key, l.Alias, dest, readOnly)
	case readOnly:
		return l.HostPath + ":" + dest + ":ro"
	default:
		return l.HostPath + ":" + dest
	}
	return ""
}

func onNode(node string) []*api.Constraint {
	if node == "" {
		return nil
	}
	return []*api.Constraint{{LTarget: "${node.unique.id}", Operand: "=", RTarget: node}}
}

// VolumeMoveJobID is the one-shot copy job of a volume move.
func VolumeMoveJobID(id string) string { return "flotila-volmove-" + id }

// VolumeMoveJob copies a stopped service's volumes from one kind of storage
// to the other and compares the copy, file by file, with its source. from and
// to hold the same volumes in the same order; what to has is replaced.
func VolumeMoveJob(a *app.App, moveID, svc string, from, to []VolumeLoc) *api.Job {
	job, tg := oneShot(VolumeMoveJobID(a.ID), map[string]string{"flotila": "volume-move", "flotila.app": a.ID, "flotila.move": moveID, "flotila.service": svc})
	job.NodePool = ptr("all") // where the volume is
	t := api.NewTask("copy", "docker").SetConfig("image", resticImage).SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	var binds []string
	b := strings.Builder{}
	b.WriteString(`set -e
list() { cd "$1"; find . -mindepth 1 -exec stat -c '%n|%F|%a|%u|%g' {} + >"$2.l"; find . -type f -exec sha256sum {} + >"$2.s"; find . -type l -exec sh -c 'for f; do echo "$f -> $(readlink "$f")"; done' sh {} + >"$2.t"; cat "$2.l" "$2.s" "$2.t" >"$2.a"; sort -o "$2" "$2.a"; rm "$2".?; cd /; }
`)
	for i := range from {
		n := from[i].Volume
		src, dst := "/from/"+n, "/to/"+n
		if to[i].Volume != n {
			panic("volume move: the volumes differ")
		}
		// Through the same key order; the writer's claim also for the source:
		// it waits until the stopped service's mount has ended.
		for _, m := range []struct {
			key, dest string
			l         VolumeLoc
		}{{"from-" + n, src, from[i]}, {"to-" + n, dst, to[i]}} {
			if bind := mountLoc(tg, t, m.key, m.l, m.dest, false); bind != "" {
				binds = append(binds, bind)
			}
			if m.l.NodeID != "" {
				tg.Constraints = onNode(m.l.NodeID)
			}
		}
		fmt.Fprintf(&b, `echo "flotila: copying volume %[1]s"
find %[3]s -mindepth 1 -delete
cp -a %[2]s/. %[3]s/
chown "$(stat -c %%u:%%g %[2]s)" %[3]s; chmod "$(stat -c %%a %[2]s)" %[3]s
sync
list %[2]s /tmp/a; list %[3]s /tmp/b
if ! cmp -s /tmp/a /tmp/b; then echo "flotila: the copy of %[1]s differs from its source:" >&2; diff /tmp/a /tmp/b | head -20 >&2; exit 1; fi
echo "flotila: volume %[1]s copied: $(du -sh %[3]s | cut -f1), $(wc -l </tmp/a) lines compared"
`, n, src, dst)
	}
	b.WriteString("echo 'flotila: move finished'\n")
	if len(binds) > 0 {
		t.SetConfig("volumes", binds)
	}
	t.SetConfig("args", batchScript(b.String()))
	burst(t, 500, 512)
	tg.Tasks = []*api.Task{t}
	return job
}
