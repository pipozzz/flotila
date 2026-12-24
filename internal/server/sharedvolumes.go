package server

import (
	"fmt"
	"slices"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Shared volumes between services of an app (#672, app/sharedvolumes.go):
// the borrowing service claims the owner's host volume, both in the
// single-node-multi-writer mode, which the volume must offer.

// volumeCapabilities are the access modes of a new service or database
// volume: the single writer volumes always had, and the multi-writer mode
// for a volume shared by services.
func volumeCapabilities() []*api.HostVolumeCapability {
	return []*api.HostVolumeCapability{
		{AttachmentMode: api.HostVolumeAttachmentModeFilesystem, AccessMode: api.HostVolumeAccessModeSingleNodeSingleWriter},
		{AttachmentMode: api.HostVolumeAttachmentModeFilesystem, AccessMode: api.HostVolumeAccessModeSingleNodeMultiWriter},
	}
}

// ensureMultiWriter adds the multi-writer access mode to a volume made
// before volumes offered it (Nomad updates a dynamic host volume created
// again with its ID; the single-writer mode stays for its current claim).
func (s *Server) ensureMultiWriter(name string) error {
	stub, err := s.findVolume(name)
	if err != nil || stub == nil {
		return err
	}
	hv, _, err := s.nomad.HostVolumes().Get(stub.ID, &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return err
	}
	if slices.ContainsFunc(hv.RequestedCapabilities, func(c *api.HostVolumeCapability) bool {
		return c != nil && c.AccessMode == api.HostVolumeAccessModeSingleNodeMultiWriter
	}) {
		return nil
	}
	_, _, err = s.nomad.HostVolumes().Create(&api.HostVolumeCreateRequest{Volume: &api.HostVolume{
		Namespace: "default", ID: hv.ID, Name: hv.Name, NodeID: hv.NodeID, NodePool: hv.NodePool,
		PluginID: hv.PluginID, Parameters: hv.Parameters, Constraints: hv.Constraints,
		RequestedCapacityMinBytes: hv.RequestedCapacityMinBytes, RequestedCapacityMaxBytes: hv.RequestedCapacityMaxBytes,
		RequestedCapabilities: volumeCapabilities(),
	}}, nil)
	if err != nil {
		return fmt.Errorf("allow several services to mount it: %w", err)
	}
	return nil
}

// sharedVolumeUID is the uid a service's volume is made with: the owning
// service's for a shared one (whichever service makes it first).
func sharedVolumeUID(a *app.App, svc string, v app.Volume) int {
	if v.From == "" {
		return v.UID
	}
	if o := a.Service(v.From); o != nil {
		for _, ov := range o.Volumes {
			if ov.Name == v.Name {
				return ov.UID
			}
		}
	}
	return 0
}
