package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"

	"github.com/hashicorp/nomad/api"
)

// SpecMeta is the job meta key holding SpecHash of the spec flotila
// registered: a reconcile after an upgrade compares it with what this
// release renders and re-registers the job only when they differ.
const SpecMeta = "flotila.spec"

// SpecHash is a short hash of a rendered job, SpecMeta itself left out.
func SpecHash(job *api.Job) string {
	cp := *job
	cp.Meta = maps.Clone(job.Meta)
	delete(cp.Meta, SpecMeta)
	b, _ := json.Marshal(&cp) // maps marshal in key order
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// Stamp records the job's SpecHash in its meta and returns it.
func Stamp(job *api.Job) *api.Job {
	h := SpecHash(job)
	if job.Meta == nil {
		job.Meta = map[string]string{}
	}
	job.Meta[SpecMeta] = h
	return job
}
