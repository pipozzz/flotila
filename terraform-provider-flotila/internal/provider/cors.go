package provider

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// corsModel: cross-origin requests answered at the edge (docs: Edge, CORS).
type corsModel struct {
	Origins     types.List  `tfsdk:"origins"`
	Methods     types.List  `tfsdk:"methods"`
	Headers     types.List  `tfsdk:"headers"`
	Expose      types.List  `tfsdk:"expose"`
	Credentials types.Bool  `tfsdk:"credentials"`
	MaxAge      types.Int64 `tfsdk:"max_age"`
}

type apiCORS struct {
	Origins     []string `json:"origins"`
	Methods     []string `json:"methods,omitempty"`
	Headers     []string `json:"headers,omitempty"`
	Expose      []string `json:"expose,omitempty"`
	Credentials bool     `json:"credentials,omitempty"`
	MaxAge      int64    `json:"max_age,omitempty"`
}

func corsSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "CORS at the edge (docs: Edge, CORS): preflight OPTIONS requests are answered by the edge with 204, responses to an allowed origin get Access-Control-Allow-Origin (the app's own Access-Control-* headers are replaced) and every response Vary: Origin. Needs domains.",
		Attributes: map[string]schema.Attribute{
			"origins": schema.ListAttribute{Required: true, ElementType: types.StringType,
				Description: "Allowed origins: https://app.example.com, https://*.example.com (one label below the domain), http://localhost:3000, or [\"*\"] alone for any origin. At most 20."},
			"methods": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Methods a preflight allows (default GET, HEAD, POST, PUT, PATCH, DELETE)."},
			"headers": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Request headers allowed (default: whatever the preflight asks for)."},
			"expose": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Response headers scripts may read (Access-Control-Expose-Headers)."},
			"credentials": schema.BoolAttribute{Optional: true,
				Description: "Allow cookies and Authorization (Access-Control-Allow-Credentials: true); not with \"*\"."},
			"max_age": schema.Int64Attribute{Optional: true,
				Description: "Seconds a browser caches a preflight (default 600, at most 86400)."},
		}}
}

func corsBody(ctx context.Context, c *corsModel) map[string]any {
	m := map[string]any{"origins": strList(ctx, c.Origins)}
	if l := strList(ctx, c.Methods); len(l) > 0 {
		m["methods"] = l
	}
	if l := strList(ctx, c.Headers); len(l) > 0 {
		m["headers"] = l
	}
	if l := strList(ctx, c.Expose); len(l) > 0 {
		m["expose"] = l
	}
	if c.Credentials.ValueBool() {
		m["credentials"] = true
	}
	if v := c.MaxAge.ValueInt64(); v != 0 {
		m["max_age"] = v
	}
	return m
}

// sameNormalized keeps the configured list when the API's is its
// normalized form (case, trailing slashes, repeats).
func sameNormalized(ctx context.Context, api []string, prior types.List, norm func(string) string) types.List {
	had := strList(ctx, prior)
	var n []string
	for _, v := range had {
		if v = norm(strings.TrimSpace(v)); v != "" && !slices.Contains(n, v) {
			n = append(n, v)
		}
	}
	if len(had) > 0 && slices.Equal(n, api) {
		return prior
	}
	return listOf(api, prior)
}

// corsState keeps the configured spelling of what the API normalizes.
func corsState(ctx context.Context, a *apiCORS, prior *corsModel) *corsModel {
	if a == nil {
		return nil
	}
	if prior == nil {
		prior = &corsModel{Origins: types.ListNull(types.StringType), Methods: types.ListNull(types.StringType), Headers: types.ListNull(types.StringType),
			Expose: types.ListNull(types.StringType), Credentials: types.BoolNull(), MaxAge: types.Int64Null()}
	}
	origin := func(s string) string { return strings.TrimRight(strings.ToLower(s), "/") }
	return &corsModel{
		Origins:     sameNormalized(ctx, a.Origins, prior.Origins, origin),
		Methods:     sameNormalized(ctx, a.Methods, prior.Methods, strings.ToUpper),
		Headers:     sameNormalized(ctx, a.Headers, prior.Headers, http.CanonicalHeaderKey),
		Expose:      sameNormalized(ctx, a.Expose, prior.Expose, http.CanonicalHeaderKey),
		Credentials: optBool(a.Credentials, prior.Credentials),
		MaxAge:      optInt(a.MaxAge, prior.MaxAge),
	}
}
