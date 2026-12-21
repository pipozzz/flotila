package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// redirectModel: a path redirect at the edge (docs: Edge, Redirects and rewrites).
type redirectModel struct {
	From types.String `tfsdk:"from"`
	To   types.String `tfsdk:"to"`
	Code types.Int64  `tfsdk:"code"`
}

// rewriteModel: a path rewrite at the edge.
type rewriteModel struct {
	From types.String `tfsdk:"from"`
	To   types.String `tfsdk:"to"`
}

type apiRedirect struct {
	From string `json:"from"`
	To   string `json:"to"`
	Code int64  `json:"code,omitempty"`
}

type apiRewrite struct {
	From string `json:"from"`
	To   string `json:"to"`
}

const ruleFromDesc = "A path like /old, or a prefix ending in * like /blog/* (matched case-insensitively; with path routing it starts with the service's path)."

func redirectsSchema() schema.Attribute {
	return schema.ListNestedAttribute{Optional: true,
		Description: "Path redirects answered at the edge before the request reaches the app, after the access rules; the first matching one answers. At most 100 redirects and rewrites together. Needs domains (docs: Edge, Redirects and rewrites).",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"from": schema.StringAttribute{Required: true, Description: ruleFromDesc},
			"to": schema.StringAttribute{Required: true,
				Description: "A path or an http(s):// URL; {path} in it is the rest the * matched (/blog/* to https://blog.example.com/{path})."},
			"code": schema.Int64Attribute{Optional: true, Description: "301 (default), 302, 307 or 308."},
		}}}
}

func rewritesSchema() schema.Attribute {
	return schema.ListNestedAttribute{Optional: true,
		Description: "Path rewrites at the edge: the app gets the request at another path (the query string stays). Applied in order after the redirects, each on the path the ones before it left, before strip_prefix. Needs domains.",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"from": schema.StringAttribute{Required: true, Description: ruleFromDesc},
			"to":   schema.StringAttribute{Required: true, Description: "A path; {path} in it is the rest the * matched (/v1/* to /api/v1/{path})."},
		}}}
}

func redirectsBody(rs []redirectModel) []map[string]any {
	var out []map[string]any
	for _, r := range rs {
		m := map[string]any{"from": r.From.ValueString(), "to": r.To.ValueString()}
		if p := intPtr(r.Code); p != nil && *p != 0 {
			m["code"] = *p
		}
		out = append(out, m)
	}
	return out
}

func rewritesBody(rs []rewriteModel) []map[string]any {
	var out []map[string]any
	for _, r := range rs {
		out = append(out, map[string]any{"from": r.From.ValueString(), "to": r.To.ValueString()})
	}
	return out
}

func redirectsState(as []apiRedirect, prior []redirectModel) []redirectModel {
	var out []redirectModel
	for i, r := range as {
		code := types.Int64Null()
		if i < len(prior) {
			code = prior[i].Code
		}
		if code.IsNull() && r.Code != 301 || !code.IsNull() && code.ValueInt64() != r.Code {
			code = types.Int64Value(r.Code) // the API's default (301) stays unset
		}
		out = append(out, redirectModel{From: types.StringValue(r.From), To: types.StringValue(r.To), Code: code})
	}
	if len(out) == 0 && prior != nil {
		out = []redirectModel{}
	}
	return out
}

func rewritesState(as []apiRewrite, prior []rewriteModel) []rewriteModel {
	var out []rewriteModel
	for _, r := range as {
		out = append(out, rewriteModel{From: types.StringValue(r.From), To: types.StringValue(r.To)})
	}
	if len(out) == 0 && prior != nil {
		out = []rewriteModel{}
	}
	return out
}
