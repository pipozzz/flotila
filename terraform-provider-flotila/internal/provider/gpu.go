package provider

import (
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// gpuModel: GPUs per instance of a service (docs: Concepts, GPUs and
// ephemeral disk).
type gpuModel struct {
	Count  types.Int64  `tfsdk:"count"`
	Vendor types.String `tfsdk:"vendor"`
	Model  types.String `tfsdk:"model"`
}

type apiGPU struct {
	Count  int64  `json:"count"`
	Vendor string `json:"vendor,omitempty"`
	Model  string `json:"model,omitempty"`
}

func gpuSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "GPUs each instance asks Nomad for (docs: Concepts, GPUs and ephemeral disk), from a node whose device plugin advertises them; saving is refused while no ready node has enough.",
		Attributes: map[string]schema.Attribute{
			"count": schema.Int64Attribute{Required: true, Description: "GPUs per instance (1-8), from one group of identical devices on a node."},
			"vendor": schema.StringAttribute{Optional: true,
				Description: "Only this vendor's GPUs, e.g. nvidia (the device \"nvidia/gpu\"). Default: any vendor."},
			"model": schema.StringAttribute{Optional: true,
				Description: "Only GPUs whose model name contains this text, case ignored, e.g. A100."},
		}}
}

func gpuBody(g *gpuModel) map[string]any {
	m := map[string]any{"count": g.Count.ValueInt64()}
	if v := strings.TrimSpace(g.Vendor.ValueString()); v != "" {
		m["vendor"] = v
	}
	if v := strings.TrimSpace(g.Model.ValueString()); v != "" {
		m["model"] = v
	}
	return m
}

// gpuState keeps the configured spelling of the vendor (lower-cased by the API).
func gpuState(a *apiGPU, prior *gpuModel) *gpuModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &gpuModel{Vendor: types.StringNull(), Model: types.StringNull()}
	}
	g := &gpuModel{Count: types.Int64Value(a.Count), Vendor: optString(a.Vendor, prior.Vendor), Model: optString(a.Model, prior.Model)}
	if strings.EqualFold(strings.TrimSpace(prior.Vendor.ValueString()), a.Vendor) && a.Vendor != "" {
		g.Vendor = prior.Vendor
	}
	if strings.TrimSpace(prior.Model.ValueString()) == a.Model && a.Model != "" {
		g.Model = prior.Model
	}
	return g
}
