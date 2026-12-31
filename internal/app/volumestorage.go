package app

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Where a volume's data is: on the disk of one node, which the service then
// has to run on, or on shared storage (docs/guide/shared-storage.md), which
// any node mounts: one at a time, or several when the service allows it
// (ConcurrentVolumes). A service's volumes are all of one kind.
const (
	StorageNode   = "node" // stored as ""
	StorageShared = "shared"
)

// Shared reports whether the volume is on shared storage.
func (v Volume) Shared() bool { return v.Storage == StorageShared }

// SharedStorage reports whether the service's volumes are on shared storage,
// so that it is not bound to a node.
func (sv *Service) SharedStorage() bool { return len(sv.Volumes) > 0 && sv.Volumes[0].Shared() }

// NodeVolumes reports whether the service is bound to a node by its volumes.
func (sv *Service) NodeVolumes() bool { return len(sv.Volumes) > 0 && !sv.Volumes[0].Shared() }

// OneWriter reports whether the service has volumes only one instance may use
// at a time: no second one, no new version beside the old.
func (sv *Service) OneWriter() bool {
	return len(sv.Volumes) > 0 && !(sv.ConcurrentVolumes && sv.SharedStorage())
}

const concurrentHint = ", or put its volumes on shared storage and set concurrent_volumes"

// VolumeMove is a move of a service's volumes to another kind of storage:
// the service stops, a job copies the files and compares them, the service
// starts on the copy and the source is deleted (server/volumemove.go).
type VolumeMove struct {
	Service  string    `json:"service"`
	To       string    `json:"to"`     // shared, node
	ID       string    `json:"id"`     // of the copy job (flotila.move)
	Status   string    `json:"status"` // copying, done, failed
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	By       string    `json:"by,omitempty"`
	// Delete: volumes still to be deleted, on the storage DeleteOn: the
	// source of a finished move, the copy of a failed one.
	Delete   []string `json:"delete,omitempty"`
	DeleteOn string   `json:"delete_on,omitempty"`
}

// MaxVolumeGB bounds a volume's size_gb.
const MaxVolumeGB = 100_000

// Active reports whether the move still copies.
func (m *VolumeMove) Active() bool { return m != nil && m.Status == "copying" }

func (sv *Service) validateStorage(pre string) []error {
	var errs []error
	if sv.ConcurrentVolumes && !sv.SharedStorage() {
		errs = append(errs, errors.New(pre+"concurrent_volumes: only for volumes on shared storage (storage: shared)"))
	}
	for _, v := range sv.Volumes {
		switch {
		case v.Storage != "" && v.Storage != StorageNode && v.Storage != StorageShared:
			errs = append(errs, fmt.Errorf("%svolume %s: storage must be node or shared", pre, v.Name))
		case v.From != "" && v.Storage != "":
			errs = append(errs, fmt.Errorf("%svolume %s: storage is its owner's (from %s): leave it out", pre, v.Name, v.From))
		case v.SizeGB < 0 || v.SizeGB > MaxVolumeGB:
			errs = append(errs, fmt.Errorf("%svolume %s: size_gb must be 1-%d (0: no limit)", pre, v.Name, MaxVolumeGB))
		case v.SizeGB > 0 && !v.Shared():
			errs = append(errs, fmt.Errorf("%svolume %s: size_gb works only on shared storage; a volume on a node is a directory on its disk", pre, v.Name))
		case v.Shared() != sv.Volumes[0].Shared():
			errs = append(errs, fmt.Errorf("%svolumes %s and %s: a service's volumes are all on shared storage or all on a node", pre, sv.Volumes[0].Name, v.Name))
		}
	}
	return errs
}

// DefaultVolumeStorage fills the storage of volumes that name none: the
// stored one's for a volume the app has, the other volumes' of the service,
// and for the first volume of a service shared storage when the cluster has it
// (ready is asked only then). "node" becomes "".
func (a *App) DefaultVolumeStorage(old *App, ready func() bool) {
	for i := range a.Services {
		sv := &a.Services[i]
		var prev *Service
		if old != nil {
			prev = old.Service(sv.Name)
		}
		known := func(v Volume) (string, bool) {
			if v.From != "" {
				return StorageNode, true
			}
			if v.Storage != "" {
				return v.Storage, true
			}
			if len(a.VolumeBorrowers(sv.Name, v.Name)) > 0 {
				return StorageNode, true // several services need it at once
			}
			if prev != nil {
				if j := slices.IndexFunc(prev.Volumes, func(o Volume) bool { return o.Name == v.Name && o.From == "" }); j >= 0 {
					if prev.Volumes[j].Shared() {
						return StorageShared, true
					}
					return StorageNode, true
				}
			}
			return "", false
		}
		kind := ""
		for _, v := range sv.Volumes {
			if k, ok := known(v); ok {
				kind = k
				break
			}
		}
		if kind == "" && len(sv.Volumes) > 0 {
			if kind = StorageNode; ready != nil && ready() {
				kind = StorageShared
			}
		}
		for j := range sv.Volumes {
			v := &sv.Volumes[j]
			if v.From == "" && v.Storage == "" {
				v.Storage = kind
			}
			if v.Storage == StorageNode {
				v.Storage = ""
			}
		}
	}
}

// StorageChanged names a volume of a service that old has on the other kind
// of storage: that takes a move, not a save.
func (a *App) StorageChanged(old *App) (service, volume, to string) {
	if old == nil {
		return
	}
	for _, sv := range a.Services {
		prev := old.Service(sv.Name)
		if prev == nil {
			continue
		}
		for _, v := range sv.OwnVolumes() {
			for _, o := range prev.OwnVolumes() {
				if o.Name == v.Name && o.Shared() != v.Shared() {
					if to = StorageNode; v.Shared() {
						to = StorageShared
					}
					return sv.Name, v.Name, to
				}
			}
		}
	}
	return
}
