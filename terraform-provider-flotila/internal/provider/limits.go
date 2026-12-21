package provider

import (
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// limitsModel: the request body limit and proxy timeouts at the edge
// (docs: Edge, Limits and timeouts).
type limitsModel struct {
	MaxBody      types.String `tfsdk:"max_body"`
	DialTimeout  types.String `tfsdk:"dial_timeout"`
	ReadTimeout  types.String `tfsdk:"read_timeout"`
	WriteTimeout types.String `tfsdk:"write_timeout"`
}

type apiLimits struct {
	MaxBody      string `json:"max_body,omitempty"`
	DialTimeout  string `json:"dial_timeout,omitempty"`
	ReadTimeout  string `json:"read_timeout,omitempty"`
	WriteTimeout string `json:"write_timeout,omitempty"`
}

func limitsSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Request body limit and proxy timeouts at the edge (docs: Edge, Limits and timeouts). Needs domains.",
		Attributes: map[string]schema.Attribute{
			"max_body": schema.StringAttribute{Optional: true,
				Description: "The largest request body, e.g. 10MB or 512KiB (1KiB-10GiB); larger ones are answered 413. Default: no limit."},
			"dial_timeout": schema.StringAttribute{Optional: true,
				Description: "How long the edge waits to connect to an instance before it tries another (100ms-1m, default 1s)."},
			"read_timeout": schema.StringAttribute{Optional: true,
				Description: "The longest wait for the next read from the service: its response headers or the next part of the response (1s-24h, default none). A response that has not started by then is answered 504."},
			"write_timeout": schema.StringAttribute{Optional: true,
				Description: "The longest wait for the next write of the request to the service (1s-24h, default none)."},
		}}
}

func limitsBody(l *limitsModel) map[string]any {
	m := map[string]any{}
	for k, v := range map[string]types.String{"max_body": l.MaxBody, "dial_timeout": l.DialTimeout, "read_timeout": l.ReadTimeout, "write_timeout": l.WriteTimeout} {
		if s := v.ValueString(); s != "" {
			m[k] = s
		}
	}
	return m
}

// limitsState keeps the configured spelling of what the API normalizes
// (10mb -> 10MB, 90s -> 1m30s).
func limitsState(a *apiLimits, prior *limitsModel) *limitsModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &limitsModel{MaxBody: types.StringNull(), DialTimeout: types.StringNull(), ReadTimeout: types.StringNull(), WriteTimeout: types.StringNull()}
	}
	size := func(v string, p types.String) types.String {
		if norm := strings.ToLower(strings.ReplaceAll(p.ValueString(), " ", "")); v != "" && norm == strings.ToLower(v) {
			return p
		}
		return optString(v, p)
	}
	dur := func(v string, p types.String) types.String {
		if a, err := time.ParseDuration(strings.TrimSpace(p.ValueString())); err == nil && v != "" {
			if b, err := time.ParseDuration(v); err == nil && a == b {
				return p
			}
		}
		return optString(v, p)
	}
	return &limitsModel{
		MaxBody:      size(a.MaxBody, prior.MaxBody),
		DialTimeout:  dur(a.DialTimeout, prior.DialTimeout),
		ReadTimeout:  dur(a.ReadTimeout, prior.ReadTimeout),
		WriteTimeout: dur(a.WriteTimeout, prior.WriteTimeout),
	}
}
