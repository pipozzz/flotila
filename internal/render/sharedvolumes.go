package render

import "github.com/pipozzz/flotila/internal/app"

// volumeAccessMode is the access mode of a service's volume claim: a
// volume several services of the app mount (app/sharedvolumes.go) takes
// the multi-writer mode, so Nomad lets both task groups claim it on its
// node; any other the single-writer mode volumes always had.
func volumeAccessMode(a *app.App, svc string, v app.Volume) string {
	if a.VolumeShared(svc, v) {
		return "single-node-multi-writer"
	}
	return "single-node-single-writer"
}
