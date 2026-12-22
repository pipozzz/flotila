package app

import (
	"errors"
	"math"
	"regexp"
	"strings"
)

// Pricing turns what a project reserves or uses into a monthly cost
// estimate (server/costs.go): a price per vCPU-GHz (1000 MHz of Nomad CPU),
// per GB of memory and per GB of volume, each for a month. Node derives
// the CPU and memory prices from one server's monthly price instead (half
// of it for its CPU, half for its memory). A volume counts with its
// measured size (server/volumeusage.go), one not measured yet as
// VolumeSizeGB. A GPU is priced per hour (a month: HoursPerMonth).
type Pricing struct {
	Currency     string     `json:"currency"`             // e.g. EUR, USD
	CPU          float64    `json:"cpu_ghz_month"`        // per 1000 MHz
	Memory       float64    `json:"memory_gb_month"`      // per GB (1024 MB)
	Volume       float64    `json:"volume_gb_month"`      // per GB
	VolumeSizeGB float64    `json:"volume_size_gb"`       // assumed size of a volume not measured yet (default 10)
	GPU          float64    `json:"gpu_hour,omitempty"`   // per GPU and hour (gpu.go)
	Node         *NodePrice `json:"node,omitempty"`       // or: derived from a server's price
	UpdatedBy    string     `json:"updated_by,omitempty"` //
}

// NodePrice is one server type: its monthly price, CPU and memory.
type NodePrice struct {
	Name     string  `json:"name,omitempty"` // e.g. "Hetzner CCX23"
	Monthly  float64 `json:"monthly"`
	CPUGHz   float64 `json:"cpu_ghz"` // the CPU Nomad sees (vCPUs × GHz)
	MemoryGB float64 `json:"memory_gb"`
}

// DefaultVolumeSizeGB is a volume's assumed size.
const DefaultVolumeSizeGB = 10

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// Normalize trims and upper-cases the currency, derives the unit prices
// from Node, and fills the volume size.
func (p *Pricing) Normalize() {
	p.Currency = strings.ToUpper(strings.TrimSpace(p.Currency))
	if p.Currency == "" {
		p.Currency = "EUR"
	}
	if n := p.Node; n != nil && n.CPUGHz > 0 && n.MemoryGB > 0 {
		p.CPU = round4(n.Monthly / 2 / n.CPUGHz)
		p.Memory = round4(n.Monthly / 2 / n.MemoryGB)
	}
	if p.VolumeSizeGB == 0 {
		p.VolumeSizeGB = DefaultVolumeSizeGB
	}
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

func (p *Pricing) Validate() error {
	if !currencyRe.MatchString(p.Currency) {
		return errors.New("currency: a three-letter code such as EUR or USD")
	}
	for _, f := range []float64{p.CPU, p.Memory, p.Volume, p.VolumeSizeGB, p.GPU} {
		if f < 0 || f > 1e6 || math.IsNaN(f) {
			return errors.New("prices: 0 to 1,000,000")
		}
	}
	if n := p.Node; n != nil {
		if n.Monthly <= 0 || n.CPUGHz <= 0 || n.MemoryGB <= 0 || n.Monthly > 1e6 || n.CPUGHz > 1e4 || n.MemoryGB > 1e5 {
			return errors.New("node: a monthly price, its CPU in GHz and its memory in GB, all above 0")
		}
		if len(n.Name) > 100 {
			return errors.New("node: a name of at most 100 characters")
		}
	}
	if p.CPU == 0 && p.Memory == 0 && p.Volume == 0 && p.GPU == 0 {
		return errors.New("set at least one price (or a node)")
	}
	return nil
}

// Cost is a monthly estimate, per resource and in total.
type Cost struct {
	CPU     float64 `json:"cpu"`
	Memory  float64 `json:"memory"`
	Volumes float64 `json:"volumes"`
	GPUs    float64 `json:"gpus,omitempty"`
	Total   float64 `json:"total"`
}

// HoursPerMonth turns a GPU's hourly price into a monthly one (365×24/12).
const HoursPerMonth = 730

// Cost prices what u reserves for a month: CPU, memory, its volumes
// (VolumeGB) and its GPUs.
func (p *Pricing) Cost(u Usage) Cost {
	c := p.Monthly(u.CPU, u.MemoryMB, p.VolumeGB(u))
	if u.GPUs > 0 {
		c.GPUs = round2(float64(u.GPUs) * HoursPerMonth * p.GPU)
		c.Total = round2(c.Total + c.GPUs)
	}
	return c
}

// GiB is the GB prices are per (like memory: 1024 MB).
const GiB = 1 << 30

// VolumeGB is the size the volumes of u are priced at: the measured ones
// as measured, the others as VolumeSizeGB each.
func (p *Pricing) VolumeGB(u Usage) float64 {
	return float64(u.VolumeBytes)/GiB + float64(max(0, u.Volumes-u.VolumesSized))*p.VolumeSizeGB
}

// Monthly prices cpu MHz, memory MB and volumes of volumeGB for a month.
func (p *Pricing) Monthly(cpuMHz, memMB int, volumeGB float64) Cost {
	c := Cost{
		CPU:     round2(float64(cpuMHz) / 1000 * p.CPU),
		Memory:  round2(float64(memMB) / 1024 * p.Memory),
		Volumes: round2(volumeGB * p.Volume),
	}
	c.Total = round2(c.CPU + c.Memory + c.Volumes)
	return c
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// Add sums two costs.
func (c Cost) Add(o Cost) Cost {
	return Cost{CPU: round2(c.CPU + o.CPU), Memory: round2(c.Memory + o.Memory), Volumes: round2(c.Volumes + o.Volumes), GPUs: round2(c.GPUs + o.GPUs), Total: round2(c.Total + o.Total)}
}

// Scale multiplies a cost (a share of a month, an average).
func (c Cost) Scale(f float64) Cost {
	o := Cost{CPU: round2(c.CPU * f), Memory: round2(c.Memory * f), Volumes: round2(c.Volumes * f), GPUs: round2(c.GPUs * f)}
	o.Total = round2(o.CPU + o.Memory + o.Volumes + o.GPUs)
	return o
}
