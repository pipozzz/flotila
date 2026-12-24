package compose

import (
	"maps"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// shareVolumes turns a compose volume mounted by several services of one
// app into one flotila volume owned by the first of them (the web service
// first) and shared by the others (`from`, app/sharedvolumes.go). Services
// of different apps cannot share a volume: each keeps its own, with a
// warning.
func (c *conv) shareVolumes(groups [][]*appSvc) {
	appsOf := map[string][]string{} // compose volume → flotila apps mounting it
	for _, g := range groups {
		owner := map[string]*appSvc{} // compose volume → its owning service
		for _, a := range g {
			for _, src := range slices.Sorted(maps.Keys(a.vols)) {
				if !slices.Contains(appsOf[src], a.app) {
					appsOf[src] = append(appsOf[src], a.app)
				}
				o := owner[src]
				if o == nil {
					owner[src] = a
					continue
				}
				oname, name := o.vols[src], a.vols[src]
				i := slices.IndexFunc(a.svc.Volumes, func(v app.Volume) bool { return v.Name == name })
				if i < 0 {
					continue
				}
				if oname != name && slices.ContainsFunc(a.svc.Volumes, func(v app.Volume) bool { return v.Name == oname }) {
					c.warn(a.compose, "volume %s: also mounted by %s, but the name %s is taken in this service: it gets its own empty volume", src, o.compose, oname)
					continue
				}
				a.svc.Volumes[i].Name, a.svc.Volumes[i].From, a.svc.Volumes[i].UID, a.svc.Volumes[i].Seed = oname, o.svc.Name, 0, false
				a.vols[src] = oname
				c.warn(a.compose, "volume %s: shared from service %s of app %s (one volume, both run on its node)", src, o.svc.Name, a.app)
			}
		}
	}
	for _, src := range slices.Sorted(maps.Keys(appsOf)) {
		if apps := appsOf[src]; len(apps) > 1 {
			c.warn("", "volume %s is mounted by the apps %s: flotila shares a volume only between services of one app, so each app gets its own empty volume", src, strings.Join(apps, ", "))
		}
	}
}
