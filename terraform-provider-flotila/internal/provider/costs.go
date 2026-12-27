package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// costsModel: a project's cost settings (anomaly detection).
type costsModel struct {
	Anomalies *costAnomaliesModel `tfsdk:"anomalies"`
}

type costAnomaliesModel struct {
	Enabled  types.Bool    `tfsdk:"enabled"`
	MinDaily types.Float64 `tfsdk:"min_daily"`
}

type apiCosts struct {
	Anomalies *struct {
		Enabled  *bool    `json:"enabled,omitempty"`
		MinDaily *float64 `json:"min_daily,omitempty"`
	} `json:"anomalies,omitempty"`
}

func costsSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Cost settings (docs: Costs, Cost anomalies). Omitted keeps what the project has; {} removes them. Setting it needs the admin role in the project.",
		Attributes: map[string]schema.Attribute{
			"anomalies": schema.SingleNestedAttribute{Optional: true,
				Description: "Cost anomaly detection: the last 24 hours of the project, an app or a database costing several times the median day of the 14 before (cost_anomaly alert).",
				Attributes: map[string]schema.Attribute{
					"enabled":   schema.BoolAttribute{Optional: true, Description: "Detect anomalies (default true)."},
					"min_daily": schema.Float64Attribute{Optional: true, Description: "The least daily increase a finding needs, in the pricing currency (default 1)."},
				}},
		}}
}

// costsBody is the project's costs for the API ({} removes them).
func costsBody(c *costsModel) map[string]any {
	out := map[string]any{}
	if a := c.Anomalies; a != nil {
		an := map[string]any{}
		if !a.Enabled.IsNull() && !a.Enabled.IsUnknown() {
			an["enabled"] = a.Enabled.ValueBool()
		}
		if !a.MinDaily.IsNull() && !a.MinDaily.IsUnknown() {
			an["min_daily"] = a.MinDaily.ValueFloat64()
		}
		out["anomalies"] = an
	}
	return out
}

// costsState reads the settings back while they are managed here (prior
// set), keeping an empty anomalies block the API does not store.
func costsState(a *apiCosts, prior *costsModel) *costsModel {
	if prior == nil {
		return nil
	}
	out := &costsModel{}
	if a != nil && a.Anomalies != nil {
		an := &costAnomaliesModel{Enabled: types.BoolNull(), MinDaily: types.Float64Null()}
		if v := a.Anomalies.Enabled; v != nil {
			an.Enabled = types.BoolValue(*v)
		}
		if v := a.Anomalies.MinDaily; v != nil {
			an.MinDaily = types.Float64Value(*v)
		}
		out.Anomalies = an
	} else if prior.Anomalies != nil {
		out.Anomalies = &costAnomaliesModel{Enabled: types.BoolNull(), MinDaily: types.Float64Null()}
	}
	return out
}
