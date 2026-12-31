package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// digestModel: a project's weekly or daily summary.
type digestModel struct {
	Frequency  types.String `tfsdk:"frequency"`
	Day        types.String `tfsdk:"day"`
	Hour       types.Int64  `tfsdk:"hour"`
	TimeZone   types.String `tfsdk:"time_zone"`
	Channels   types.List   `tfsdk:"channels"`
	CostReport types.Bool   `tfsdk:"cost_report"`
}

type apiDigest struct {
	Frequency  string   `json:"frequency"`
	Day        string   `json:"day,omitempty"`
	Hour       int64    `json:"hour"`
	TimeZone   string   `json:"time_zone,omitempty"`
	Channels   []string `json:"channels"`
	CostReport bool     `json:"cost_report,omitempty"`
}

func digestSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "The project's digest: deploys, alerts, uptime, cost and what expires, sent to notification channels (docs: Notifications, Digests). Omitted keeps what the project has. Setting it needs the admin role in the project.",
		Attributes: map[string]schema.Attribute{
			"frequency":   schema.StringAttribute{Required: true, Description: "`weekly` or `daily`."},
			"day":         schema.StringAttribute{Optional: true, Description: "Weekly: the day, `monday` to `sunday` (default monday)."},
			"hour":        schema.Int64Attribute{Required: true, Description: "The hour it is sent (0-23, in time_zone)."},
			"time_zone":   schema.StringAttribute{Optional: true, Description: "IANA time zone, e.g. `Europe/Bratislava` (default UTC)."},
			"channels":    schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "Names of notification channels (1-10)."},
			"cost_report": schema.BoolAttribute{Optional: true, Description: "Also send each finished month's cost report to the channels, on the 1st."},
		}}
}

// digestBody is the project's digest for the API.
func digestBody(d *digestModel, channels []string) *apiDigest {
	return &apiDigest{Frequency: d.Frequency.ValueString(), Day: d.Day.ValueString(), Hour: d.Hour.ValueInt64(), TimeZone: d.TimeZone.ValueString(),
		Channels: channels, CostReport: d.CostReport.ValueBool()}
}

// digestState reads the digest back while it is managed here (prior set).
func digestState(a *apiDigest, prior *digestModel) *digestModel {
	if a == nil || prior == nil {
		return nil
	}
	out := &digestModel{Frequency: types.StringValue(a.Frequency), Day: optString(a.Day, prior.Day), Hour: types.Int64Value(a.Hour),
		TimeZone: optString(a.TimeZone, prior.TimeZone), Channels: listOf(a.Channels, prior.Channels), CostReport: prior.CostReport}
	if a.CostReport || !prior.CostReport.IsNull() {
		out.CostReport = types.BoolValue(a.CostReport)
	}
	return out
}
