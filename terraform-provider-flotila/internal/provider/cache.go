package provider

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// cacheModel: the edge's response cache for a web service (docs: Edge,
// Response cache).
type cacheModel struct {
	Enabled types.Bool   `tfsdk:"enabled"`
	TTL     types.String `tfsdk:"ttl"`
	Exclude types.List   `tfsdk:"exclude"`
}

type apiCache struct {
	Enabled bool     `json:"enabled"`
	TTL     string   `json:"ttl,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

func cacheSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Response cache at the edge (docs: Edge, HTTP cache): GET and HEAD responses are kept as long as their Cache-Control allows, ttl when they say nothing, never with no-store, private or Set-Cookie; each deploy starts with an empty cache. Needs domains.",
		Attributes: map[string]schema.Attribute{
			"enabled": schema.BoolAttribute{Required: true, Description: "Cache responses."},
			"ttl": schema.StringAttribute{Optional: true,
				Description: "How long a response without its own freshness is kept, e.g. 5m, 1h or 1d (1s-7d, default 5m)."},
			"exclude": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Paths never cached: an exact path, or * at the start or end (/api/*, *.json)."},
		}}
}

func cacheBody(ctx context.Context, c *cacheModel) map[string]any {
	m := map[string]any{"enabled": c.Enabled.ValueBool()}
	if v := strings.TrimSpace(c.TTL.ValueString()); v != "" {
		m["ttl"] = v
	}
	if l := strList(ctx, c.Exclude); len(l) > 0 {
		m["exclude"] = l
	}
	return m
}

// trimmed is a list's entries trimmed, blanks dropped (as the API does).
func trimmed(ctx context.Context, l types.List) []string {
	var out []string
	for _, v := range strList(ctx, l) {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// cacheTTL parses a ttl like the API (a "d" suffix for days).
func cacheTTL(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok && n != "" && !strings.ContainsAny(n, "hms") {
		d, err := time.ParseDuration(n + "h")
		return d * 24, err
	}
	return time.ParseDuration(s)
}

// cacheState keeps the configured spelling of what the API normalizes
// (1d -> 24h, 300s -> 5m) and a configured cache that is off and empty,
// which the API does not store.
func cacheState(ctx context.Context, a *apiCache, prior *cacheModel) *cacheModel {
	if prior == nil {
		prior = &cacheModel{Enabled: types.BoolNull(), TTL: types.StringNull(), Exclude: types.ListNull(types.StringType)}
	}
	if a == nil {
		if !prior.Enabled.IsNull() && !prior.Enabled.ValueBool() && strings.TrimSpace(prior.TTL.ValueString()) == "" && len(trimmed(ctx, prior.Exclude)) == 0 {
			return prior
		}
		return nil
	}
	ttl := optString(a.TTL, prior.TTL)
	if p, err := cacheTTL(prior.TTL.ValueString()); err == nil && a.TTL != "" {
		if d, err := cacheTTL(a.TTL); err == nil && d == p {
			ttl = prior.TTL
		}
	}
	return &cacheModel{
		Enabled: types.BoolValue(a.Enabled),
		TTL:     ttl,
		Exclude: samePaths(ctx, a.Exclude, prior.Exclude),
	}
}

// samePaths keeps the configured exclude list when the API's is it
// trimmed (repeats kept, like the API).
func samePaths(ctx context.Context, api []string, prior types.List) types.List {
	if !prior.IsNull() && !prior.IsUnknown() && slices.Equal(trimmed(ctx, prior), api) {
		return prior
	}
	return listOf(api, prior)
}

// geoModel: countries a web service serves or refuses at the edge.
type geoModel struct {
	Allow types.List `tfsdk:"allow"`
	Deny  types.List `tfsdk:"deny"`
}

type apiGeo struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

func geoSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Countries at the edge (docs: Edge, Country rules): allow lists the only countries served, deny the countries refused (one of the two; ISO 3166-1 alpha-2 codes such as DE). Other clients get 403. The country comes from the client IP in the edge's country database (geo_db_url on the Edge page). Needs domains.",
		Attributes: map[string]schema.Attribute{
			"allow": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "The only countries served (at most 100)."},
			"deny":  schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Countries refused (at most 100)."},
		}}
}

func geoBody(ctx context.Context, g *geoModel) map[string]any {
	m := map[string]any{}
	if l := strList(ctx, g.Allow); len(l) > 0 {
		m["allow"] = l
	}
	if l := strList(ctx, g.Deny); len(l) > 0 {
		m["deny"] = l
	}
	return m
}

// geoCodes keeps the configured list when the API's is its normalized
// form (upper case, sorted, no repeats).
func geoCodes(ctx context.Context, api []string, prior types.List) types.List {
	var n []string
	for _, c := range trimmed(ctx, prior) {
		if c = strings.ToUpper(c); !slices.Contains(n, c) {
			n = append(n, c)
		}
	}
	slices.Sort(n)
	if !prior.IsNull() && !prior.IsUnknown() && slices.Equal(n, api) {
		return prior
	}
	return listOf(api, prior)
}

// geoState keeps the configured spelling, and a configured geo with
// empty lists, which the API does not store.
func geoState(ctx context.Context, a *apiGeo, prior *geoModel) *geoModel {
	if a == nil {
		if prior != nil && len(trimmed(ctx, prior.Allow)) == 0 && len(trimmed(ctx, prior.Deny)) == 0 {
			return prior
		}
		return nil
	}
	if prior == nil {
		prior = &geoModel{Allow: types.ListNull(types.StringType), Deny: types.ListNull(types.StringType)}
	}
	return &geoModel{Allow: geoCodes(ctx, a.Allow, prior.Allow), Deny: geoCodes(ctx, a.Deny, prior.Deny)}
}
