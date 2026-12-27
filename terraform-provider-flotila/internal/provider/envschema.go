package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// envSchemaModel: one key of the app's env schema.
type envSchemaModel struct {
	Required    types.Bool   `tfsdk:"required"`
	Type        types.String `tfsdk:"type"`
	Enum        types.List   `tfsdk:"enum"`
	Pattern     types.String `tfsdk:"pattern"`
	Description types.String `tfsdk:"description"`
}

type apiEnvSchemaKey struct {
	Required    bool     `json:"required,omitempty"`
	Type        string   `json:"type,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Description string   `json:"description,omitempty"`
}

func envSchemaSchema() schema.Attribute {
	return schema.MapNestedAttribute{Optional: true,
		Description: "Env schema (docs: Env, Env schema): env key → what the app needs. Each save checks the keys the app will have (its env, services' env, env groups, links): problems are warnings, and a save that leaves a required key missing that was not missing before is refused. Referenced, linked and secret values are checked for presence only. At most 200 keys. Omitted keeps the stored schema (it is then not read back); {} removes it. An API token changes it only with the env scope.",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"required":    schema.BoolAttribute{Optional: true, Description: "The key must be set."},
			"type":        schema.StringAttribute{Optional: true, Description: "string (default), int, bool, url, email, enum or regexp."},
			"enum":        schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "type enum: the allowed values."},
			"pattern":     schema.StringAttribute{Optional: true, Description: "type regexp: an RE2 expression the whole value matches."},
			"description": schema.StringAttribute{Optional: true, Description: "What the key is for (shown in the UI)."},
		}}}
}

// envSchemaBody is env_schema for the API (sent only while configured: a
// PUT that omits it keeps the stored schema, {} removes it).
func envSchemaBody(ctx context.Context, m map[string]envSchemaModel) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		e := map[string]any{}
		if v.Required.ValueBool() {
			e["required"] = true
		}
		for f, x := range map[string]types.String{"type": v.Type, "pattern": v.Pattern, "description": v.Description} {
			if s := x.ValueString(); s != "" {
				e[f] = s
			}
		}
		if l := strList(ctx, v.Enum); len(l) > 0 {
			e["enum"] = l
		}
		out[k] = e
	}
	return out
}

// envSchemaState reads the schema back while it is managed here (prior
// set), keeping the prior spelling: unset fields, type "string" (stored
// as nothing) and the case of the type.
func envSchemaState(a map[string]*apiEnvSchemaKey, prior map[string]envSchemaModel) map[string]envSchemaModel {
	if prior == nil {
		return nil
	}
	out := map[string]envSchemaModel{}
	for k, v := range a {
		if v == nil {
			v = &apiEnvSchemaKey{}
		}
		p, ok := prior[k]
		if !ok {
			p = envSchemaModel{Required: types.BoolNull(), Type: types.StringNull(), Enum: types.ListNull(types.StringType), Pattern: types.StringNull(), Description: types.StringNull()}
		}
		typ := optString(v.Type, p.Type)
		if pt := strings.ToLower(strings.TrimSpace(p.Type.ValueString())); pt == v.Type || (pt == "string" && v.Type == "") {
			if !p.Type.IsNull() && !p.Type.IsUnknown() {
				typ = p.Type
			}
		}
		desc := optString(v.Description, p.Description)
		if strings.TrimSpace(p.Description.ValueString()) == v.Description && !p.Description.IsNull() && !p.Description.IsUnknown() {
			desc = p.Description
		}
		out[k] = envSchemaModel{Required: optBool(v.Required, p.Required), Type: typ, Enum: listOf(v.Enum, p.Enum),
			Pattern: optString(v.Pattern, p.Pattern), Description: desc}
	}
	return out
}
