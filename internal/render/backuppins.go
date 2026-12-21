package render

import (
	"strings"

	"github.com/hashicorp/nomad/api"
)

// PinTag marks a pinned snapshot: every scheduled forget keeps it
// (KeepPinned), in both repositories.
const PinTag = "flotila-pinned"

// KeepPinned is the forget option that keeps pinned snapshots whatever
// the retention policy says.
const KeepPinned = "--keep-tag " + PinTag

// PinJobID tags or untags a name's snapshots; its own variable holds the
// second repository's COPY_* keys when copies are tagged too.
func PinJobID(name string) string { return "flotila-pin-" + name }

// PinJob adds (or with add false removes) the pin tag on snapshots of
// the first repository (ids) and of the second (copyIDs). restic rewrites
// a snapshot to change its tags: the new one has a new ID and keeps the
// first ID in "original". req makes every request a new job version.
func PinJob(name, req string, add bool, ids, copyIDs []string) *api.Job {
	id := PinJobID(name)
	job, tg := oneShot(id, map[string]string{"flotila": "pin", "flotila.app": name, "flotila.req": req})
	op := "--remove"
	if add {
		op = "--add"
	}
	var script string
	if len(ids) > 0 {
		script += `restic tag --retry-lock 5m --host flotila ` + op + ` ` + PinTag + ` ` + strings.Join(ids, " ") + `; `
	}
	if len(copyIDs) > 0 {
		script += `(` + CopyRepoEnv + `restic tag --retry-lock 5m --host flotila ` + op + ` ` + PinTag + ` ` + strings.Join(copyIDs, " ") + `); `
	}
	tmpl := repoCreds
	if len(copyIDs) > 0 {
		tmpl += optVar(id)
	}
	tg.Tasks = []*api.Task{resticTask("restic", script+`echo done`, tmpl)}
	return job
}
