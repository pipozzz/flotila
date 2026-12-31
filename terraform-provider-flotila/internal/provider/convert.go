package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Conversions between Terraform values and API values. API "empty" and
// Terraform null/empty are kept as the prior value had them, so a refresh
// never shows a diff for domains = [] vs. no domains.

func strList(ctx context.Context, l types.List) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []string
	l.ElementsAs(ctx, &out, false)
	return out
}

func listOf(vals []string, prior types.List) types.List {
	if len(vals) == 0 {
		if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
			return prior
		}
		return types.ListNull(types.StringType)
	}
	el := make([]attr.Value, len(vals))
	for i, v := range vals {
		el[i] = types.StringValue(v)
	}
	return types.ListValueMust(types.StringType, el)
}

// domainsOf is listOf for a service's domains: "auto" stays as written where
// the server answers with the name it gave (a name under the apps domain), or
// every plan would show a change.
func domainsOf(vals []string, prior types.List) types.List {
	out := listOf(vals, prior)
	if prior.IsNull() || prior.IsUnknown() || len(prior.Elements()) != len(vals) {
		return out
	}
	el := out.Elements()
	for i, p := range prior.Elements() {
		if s, ok := p.(types.String); ok && s.ValueString() == "auto" {
			el[i] = s
		}
	}
	return types.ListValueMust(types.StringType, el)
}

func strMap(ctx context.Context, m types.Map) map[string]string {
	if m.IsNull() || m.IsUnknown() {
		return nil
	}
	out := map[string]string{}
	m.ElementsAs(ctx, &out, false)
	return out
}

func mapOf(vals map[string]string, prior types.Map) types.Map {
	if len(vals) == 0 {
		if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
			return prior
		}
		return types.MapNull(types.StringType)
	}
	el := map[string]attr.Value{}
	for k, v := range vals {
		el[k] = types.StringValue(v)
	}
	return types.MapValueMust(types.StringType, el)
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// optString: "" from the API is null unless the prior value was "".
func optString(v string, prior types.String) types.String {
	if v == "" && (prior.IsNull() || prior.IsUnknown()) {
		return types.StringNull()
	}
	return types.StringValue(v)
}

// linkRole is a link's role; owner is what one with a database of its own
// has when the configuration names none.
func linkRole(role, database string, prior types.String) types.String {
	if database != "" && role == "owner" && (prior.IsNull() || prior.IsUnknown()) {
		return types.StringNull()
	}
	return optString(role, prior)
}

func optInt(v int64, prior types.Int64) types.Int64 {
	if v == 0 && (prior.IsNull() || prior.IsUnknown()) {
		return types.Int64Null()
	}
	return types.Int64Value(v)
}

func intPtr(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	x := v.ValueInt64()
	return &x
}

func strPtr(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	x := v.ValueString()
	return &x
}
