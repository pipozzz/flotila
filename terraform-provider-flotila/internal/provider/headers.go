package provider

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// headersModel: response headers the edge sets or removes (docs: Edge,
// Response headers).
type headersModel struct {
	Set      types.Map             `tfsdk:"set"`
	Remove   types.List            `tfsdk:"remove"`
	Security *securityHeadersModel `tfsdk:"security"`
}

type securityHeadersModel struct {
	HSTSMaxAge        types.Int64  `tfsdk:"hsts_max_age"`
	IncludeSubdomains types.Bool   `tfsdk:"include_subdomains"`
	FrameOptions      types.String `tfsdk:"frame_options"`
	ReferrerPolicy    types.String `tfsdk:"referrer_policy"`
}

type apiHeaders struct {
	Set      map[string]string `json:"set,omitempty"`
	Remove   []string          `json:"remove,omitempty"`
	Security *struct {
		HSTSMaxAge        int64  `json:"hsts_max_age,omitempty"`
		IncludeSubdomains bool   `json:"include_subdomains,omitempty"`
		FrameOptions      string `json:"frame_options,omitempty"`
		ReferrerPolicy    string `json:"referrer_policy,omitempty"`
	} `json:"security,omitempty"`
}

func headersSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Response headers the edge sets or removes on the service's responses (docs: Edge, Response headers). Needs domains; at most 20 set and removed together.",
		Attributes: map[string]schema.Attribute{
			"set": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				Description: "Headers set on every response, replacing the app's own, e.g. Cache-Control. Values: printable ASCII without \" \\ { }, up to 400 bytes."},
			"remove": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Headers removed from every response, e.g. Server, X-Powered-By."},
			"security": schema.SingleNestedAttribute{Optional: true,
				Description: "The security preset: Strict-Transport-Security, X-Content-Type-Options: nosniff, Referrer-Policy and X-Frame-Options, each set only when the app sent none; set and remove override it. An empty block takes the defaults.",
				Attributes: map[string]schema.Attribute{
					"hsts_max_age":       schema.Int64Attribute{Optional: true, Description: "Strict-Transport-Security max-age in seconds (default 31536000, a year)."},
					"include_subdomains": schema.BoolAttribute{Optional: true, Description: "Add includeSubDomains to Strict-Transport-Security."},
					"frame_options":      schema.StringAttribute{Optional: true, Description: "X-Frame-Options: SAMEORIGIN (default) or DENY."},
					"referrer_policy":    schema.StringAttribute{Optional: true, Description: "Referrer-Policy (default strict-origin-when-cross-origin)."},
				}},
		}}
}

func headersBody(ctx context.Context, h *headersModel) map[string]any {
	m := map[string]any{}
	if s := strMap(ctx, h.Set); len(s) > 0 {
		m["set"] = s
	}
	if r := strList(ctx, h.Remove); len(r) > 0 {
		m["remove"] = r
	}
	if s := h.Security; s != nil {
		sm := map[string]any{}
		if v := s.HSTSMaxAge.ValueInt64(); v != 0 {
			sm["hsts_max_age"] = v
		}
		if s.IncludeSubdomains.ValueBool() {
			sm["include_subdomains"] = true
		}
		if v := s.FrameOptions.ValueString(); v != "" {
			sm["frame_options"] = v
		}
		if v := s.ReferrerPolicy.ValueString(); v != "" {
			sm["referrer_policy"] = v
		}
		m["security"] = sm
	}
	return m
}

// headersState keeps the configured spelling: the API writes header names
// canonically (cache-control -> Cache-Control), sorts and dedups remove and
// changes the case of the preset's values.
func headersState(ctx context.Context, a *apiHeaders, prior *headersModel) *headersModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &headersModel{Set: types.MapNull(types.StringType), Remove: types.ListNull(types.StringType)}
	}
	m := &headersModel{}
	set := a.Set
	if had := strMap(ctx, prior.Set); len(had) > 0 && len(set) > 0 {
		set = map[string]string{}
		for k, v := range a.Set {
			for pk, pv := range had {
				if http.CanonicalHeaderKey(strings.TrimSpace(pk)) == k && strings.TrimSpace(pv) == v {
					k, v = pk, pv
				}
			}
			set[k] = v
		}
	}
	m.Set = mapOf(set, prior.Set)
	m.Remove = listOf(a.Remove, prior.Remove)
	if had := strList(ctx, prior.Remove); len(had) > 0 {
		canon := make([]string, len(had))
		for i, k := range had {
			canon[i] = http.CanonicalHeaderKey(strings.TrimSpace(k))
		}
		slices.Sort(canon)
		if slices.Equal(slices.Compact(canon), a.Remove) {
			m.Remove = prior.Remove
		}
	}
	if s := a.Security; s != nil {
		var p securityHeadersModel
		if prior.Security != nil {
			p = *prior.Security
		} else {
			p = securityHeadersModel{HSTSMaxAge: types.Int64Null(), IncludeSubdomains: types.BoolNull(), FrameOptions: types.StringNull(), ReferrerPolicy: types.StringNull()}
		}
		sm := &securityHeadersModel{HSTSMaxAge: optInt(s.HSTSMaxAge, p.HSTSMaxAge), IncludeSubdomains: optBool(s.IncludeSubdomains, p.IncludeSubdomains),
			FrameOptions: optString(s.FrameOptions, p.FrameOptions), ReferrerPolicy: optString(s.ReferrerPolicy, p.ReferrerPolicy)}
		if strings.EqualFold(strings.TrimSpace(p.FrameOptions.ValueString()), s.FrameOptions) && s.FrameOptions != "" {
			sm.FrameOptions = p.FrameOptions
		}
		if strings.EqualFold(strings.TrimSpace(p.ReferrerPolicy.ValueString()), s.ReferrerPolicy) && s.ReferrerPolicy != "" {
			sm.ReferrerPolicy = p.ReferrerPolicy
		}
		m.Security = sm
	}
	return m
}
