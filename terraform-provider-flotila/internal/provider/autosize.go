package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// autoSizeModel: bounds within which flotila sets a service's memory and
// CPU (docs: Right-sizing).
type autoSizeModel struct {
	MinMemoryMB types.Int64 `tfsdk:"min_memory_mb"`
	MaxMemoryMB types.Int64 `tfsdk:"max_memory_mb"`
	MinCPU      types.Int64 `tfsdk:"min_cpu"`
	MaxCPU      types.Int64 `tfsdk:"max_cpu"`
}

type apiAutoSize struct {
	MinMemoryMB int64 `json:"min_memory_mb,omitempty"`
	MaxMemoryMB int64 `json:"max_memory_mb,omitempty"`
	MinCPU      int64 `json:"min_cpu,omitempty"`
	MaxCPU      int64 `json:"max_cpu,omitempty"`
}

func autoSizeSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Let flotila set the service's memory and CPU within these bounds (docs: Right-sizing). cpu and memory_mb are the size to start with: a size flotila chose within the bounds is no difference, but another change to the app sends them again.",
		Attributes: map[string]schema.Attribute{
			"min_memory_mb": schema.Int64Attribute{Optional: true, Description: "Least memory, MB. Without memory bounds the memory stays."},
			"max_memory_mb": schema.Int64Attribute{Optional: true, Description: "Most memory, MB."},
			"min_cpu":       schema.Int64Attribute{Optional: true, Description: "Least CPU, MHz. Without CPU bounds the CPU stays."},
			"max_cpu":       schema.Int64Attribute{Optional: true, Description: "Most CPU, MHz."},
		}}
}

func autoSizeBody(z *autoSizeModel) apiAutoSize {
	return apiAutoSize{MinMemoryMB: z.MinMemoryMB.ValueInt64(), MaxMemoryMB: z.MaxMemoryMB.ValueInt64(), MinCPU: z.MinCPU.ValueInt64(), MaxCPU: z.MaxCPU.ValueInt64()}
}

func autoSizeState(a *apiAutoSize, prior *autoSizeModel) *autoSizeModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &autoSizeModel{}
	}
	return &autoSizeModel{MinMemoryMB: optInt(a.MinMemoryMB, prior.MinMemoryMB), MaxMemoryMB: optInt(a.MaxMemoryMB, prior.MaxMemoryMB),
		MinCPU: optInt(a.MinCPU, prior.MinCPU), MaxCPU: optInt(a.MaxCPU, prior.MaxCPU)}
}

// startSize keeps the configured size while flotila's own is within the
// same bounds.
func startSize(got, lo, hi int64, prior types.Int64) types.Int64 {
	if p := prior.ValueInt64(); hi > 0 && p >= lo && p <= hi && got >= lo && got <= hi {
		return prior
	}
	return types.Int64Value(got)
}
