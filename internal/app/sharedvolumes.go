package app

import (
	"fmt"
	"slices"
)

// Shared volumes (#672): a service's volume may name another service of the
// same app in `from`; it then mounts that service's volume of the same name
// (at its own path) instead of a volume of its own. The model is a field on
// the volume rather than an app-level list so a service's mounts stay in
// one place and the owner keeps everything a volume has (backups, usage,
// quotas, restores): the borrower only claims it. Both task groups claim
// the one Nomad host volume in the single-node-multi-writer mode, so they
// run on the volume's node; each still runs one instance.

// VolumeOwnerService is the service whose volume v of service svc is: the
// service itself, or the one it shares the volume from.
func VolumeOwnerService(svc string, v Volume) string {
	if v.From != "" {
		return v.From
	}
	return svc
}

// VolumeSource is the host volume a service's volume claims: its own, or
// the owning service's when shared.
func (a *App) VolumeSource(svc string, v Volume) string {
	return a.VolumeName(VolumeOwnerService(svc, v), v.Name)
}

// OwnVolumes are the service's volumes that are its own (not shared from
// another service): what backups, volume usage, quotas and costs count.
func (sv *Service) OwnVolumes() []Volume {
	var out []Volume
	for _, v := range sv.Volumes {
		if v.From == "" {
			out = append(out, v)
		}
	}
	return out
}

// VolumeShared reports whether the volume vol of service svc is claimed by
// more than one service (svc shares it from another, or another shares it
// from svc): such claims take the multi-writer access mode.
func (a *App) VolumeShared(svc string, v Volume) bool {
	if v.From != "" {
		return true
	}
	return len(a.VolumeBorrowers(svc, v.Name)) > 0
}

// VolumeBorrowers are the services that share the volume vol of svc.
func (a *App) VolumeBorrowers(svc, vol string) []string {
	var out []string
	for _, o := range a.Services {
		if slices.ContainsFunc(o.Volumes, func(v Volume) bool { return v.From == svc && v.Name == vol }) {
			out = append(out, o.Name)
		}
	}
	return out
}

// borrowsFrom reports whether service svc shares a volume of owner.
func (a *App) borrowsFrom(svc, owner string) bool {
	sv := a.Service(svc)
	return sv != nil && slices.ContainsFunc(sv.Volumes, func(v Volume) bool { return v.From == owner })
}

// SharedVolumeCount is how many of the app's volume mounts are shared from
// another service.
func (a *App) SharedVolumeCount() int {
	n := 0
	for _, sv := range a.Services {
		n += len(sv.Volumes) - len(sv.OwnVolumes())
	}
	return n
}

// validateSharedVolumes checks the volumes with `from`: the owning service
// exists, is another service, has a volume of that name of its own (no
// chains), runs in the same node pool, and the borrower sets no uid (the
// owner's decides).
func (a *App) validateSharedVolumes() []error {
	var errs []error
	for _, sv := range a.Services {
		pre := "service " + sv.Name + ": "
		for _, v := range sv.Volumes {
			if v.From == "" {
				continue
			}
			p := fmt.Sprintf("%svolume %s: from %q: ", pre, v.Name, v.From)
			owner := a.Service(v.From)
			switch {
			case v.From == sv.Name:
				errs = append(errs, fmt.Errorf("%sa service cannot share its own volume", p))
				continue
			case owner == nil:
				errs = append(errs, fmt.Errorf("%sno such service in this app", p))
				continue
			}
			i := slices.IndexFunc(owner.Volumes, func(o Volume) bool { return o.Name == v.Name })
			switch {
			case i < 0:
				errs = append(errs, fmt.Errorf("%sservice %s has no volume %s", p, v.From, v.Name))
			case owner.Volumes[i].From != "":
				errs = append(errs, fmt.Errorf("%sservice %s shares %s itself (from %s): name the owner %s", p, v.From, v.Name, owner.Volumes[i].From, owner.Volumes[i].From))
			}
			if i >= 0 && owner.Volumes[i].Shared() {
				errs = append(errs, fmt.Errorf("%sit is on shared storage, which one service mounts at a time: keep it on a node (storage: node)", p))
			}
			if v.UID != 0 {
				errs = append(errs, fmt.Errorf("%suid is the owning service's (set it on %s)", p, v.From))
			}
			if v.Seed {
				errs = append(errs, fmt.Errorf("%sseed is the owning service's (set it on %s)", p, v.From))
			}
			if volumePool(owner.Placement) != volumePool(sv.Placement) {
				errs = append(errs, fmt.Errorf("%sthe service must run in the node pool of %s (the volume lives on one node)", p, v.From))
			}
		}
	}
	return errs
}

// volumePool is the pool a placement pins to, the default pool for none.
func volumePool(p *Placement) string {
	if r := p.RequiredPool(); r != "" {
		return r
	}
	return DefaultPool
}
