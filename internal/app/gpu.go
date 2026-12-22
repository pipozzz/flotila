package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// GPUs and ephemeral disk per service. A service's GPU asks Nomad for
// Count devices of type "gpu" (a device plugin such as nomad-device-nvidia
// fingerprints them on the node): Vendor narrows the request to that
// vendor's ("nvidia/gpu"), Model to device models containing the text (a
// device constraint on ${device.model}). The control plane refuses a
// request no node can satisfy (server/gpu.go). DiskMB is the task group's
// ephemeral disk (Nomad's ephemeral_disk: the allocation directory with
// the task's local/ and the logs), 0 = Nomad's default of 300 MB.

// GPU is a service's GPU request.
type GPU struct {
	Count  int    `json:"count"`
	Vendor string `json:"vendor,omitempty"` // e.g. nvidia; "" = any vendor
	Model  string `json:"model,omitempty"`  // part of the model name, e.g. A100
}

// GPU limits: devices per instance, ephemeral disk in MB.
const (
	GPUMax        = 8
	DiskMinMB     = 10
	DiskMaxMB     = 1 << 20 // 1 TiB
	DefaultDiskMB = 300     // Nomad's own default
)

// GPUDeviceType is the device type GPU plugins fingerprint.
const GPUDeviceType = "gpu"

// GPUPluginHint is what makes a node advertise its GPUs.
const GPUPluginHint = "install a GPU device plugin on the GPU nodes (for NVIDIA: nomad-device-nvidia with the NVIDIA container toolkit) and check the node's devices on the Cluster page"

var gpuVendorRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// DeviceName is the Nomad device request name: "gpu" or "<vendor>/gpu".
func (g *GPU) DeviceName() string {
	if g.Vendor == "" {
		return GPUDeviceType
	}
	return g.Vendor + "/" + GPUDeviceType
}

// String describes the request ("2 nvidia/gpu (model A100)").
func (g *GPU) String() string {
	s := fmt.Sprintf("%d %s", g.Count, g.DeviceName())
	if g.Model != "" {
		s += " (model " + g.Model + ")"
	}
	return s
}

// Matches: whether a device group of a node (vendor, type, model name)
// satisfies the request's vendor and model.
func (g *GPU) Matches(vendor, typ, model string) bool {
	if typ != GPUDeviceType || (g.Vendor != "" && !strings.EqualFold(g.Vendor, vendor)) {
		return false
	}
	return g.Model == "" || strings.Contains(strings.ToLower(model), strings.ToLower(g.Model))
}

// GPUs is what one instance of the service asks for (0 without a GPU).
func (sv *Service) GPUs() int {
	if sv.GPU == nil {
		return 0
	}
	return sv.GPU.Count
}

func (sv *Service) normalizeGPU() {
	if g := sv.GPU; g != nil {
		g.Vendor = strings.ToLower(strings.TrimSpace(g.Vendor))
		g.Model = strings.TrimSpace(g.Model)
	}
}

func (sv *Service) validateGPU(pre string) []error {
	var errs []error
	if g := sv.GPU; g != nil {
		if g.Count < 1 || g.Count > GPUMax {
			errs = append(errs, fmt.Errorf(pre+"gpu: count 1-%d", GPUMax))
		}
		if g.Vendor != "" && !gpuVendorRe.MatchString(g.Vendor) {
			errs = append(errs, errors.New(pre+"gpu: vendor: lowercase letters, digits, - and _ (e.g. nvidia)"))
		}
		if len(g.Model) > 100 || strings.ContainsAny(g.Model, "\"\\\x00\n\r\t") {
			errs = append(errs, errors.New(pre+"gpu: model: up to 100 characters, no quotes, backslashes or control characters"))
		}
	}
	if sv.DiskMB != 0 && (sv.DiskMB < DiskMinMB || sv.DiskMB > DiskMaxMB) {
		errs = append(errs, fmt.Errorf(pre+"disk_mb: 0 (Nomad's default of %d) or %d-%d", DefaultDiskMB, DiskMinMB, DiskMaxMB))
	}
	return errs
}
