package render

import (
	"regexp"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// gpuDevice is a service's GPU request as a Nomad device block on the app
// task: "gpu" or "<vendor>/gpu", the count, and a model as a constraint
// on ${device.model} (any model whose name contains it, case ignored).
func gpuDevice(g *app.GPU) *api.RequestedDevice {
	d := &api.RequestedDevice{Name: g.DeviceName(), Count: ptr(uint64(g.Count))}
	if g.Model != "" {
		d.Constraints = []*api.Constraint{{LTarget: "${device.model}", Operand: "regexp", RTarget: "(?i)" + regexp.QuoteMeta(g.Model)}}
	}
	return d
}
