package provider

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func tfStrs(v ...string) types.List {
	el := make([]attr.Value, len(v))
	for i, s := range v {
		el[i] = types.StringValue(s)
	}
	return types.ListValueMust(types.StringType, el)
}

func TestCacheState(t *testing.T) {
	ctx := context.Background()
	prior := &cacheModel{Enabled: types.BoolValue(true), TTL: types.StringValue("1d"), Exclude: tfStrs("/api/*")}
	if b := cacheBody(ctx, prior); b["enabled"] != true || b["ttl"] != "1d" || len(b["exclude"].([]string)) != 1 {
		t.Fatalf("body %v", b)
	}
	got := cacheState(ctx, &apiCache{Enabled: true, TTL: "24h", Exclude: []string{"/api/*"}}, prior)
	if !got.TTL.Equal(prior.TTL) || !got.Exclude.Equal(prior.Exclude) || !got.Enabled.ValueBool() {
		t.Fatalf("state %+v", got)
	}
	if got := cacheState(ctx, &apiCache{Enabled: true, TTL: "1h"}, prior); got.TTL.ValueString() != "1h" || !got.Exclude.IsNull() {
		t.Fatalf("drift hidden %+v", got)
	}
	// Off and empty is not stored: the block stays.
	off := &cacheModel{Enabled: types.BoolValue(false), TTL: types.StringNull(), Exclude: types.ListNull(types.StringType)}
	offBlank := &cacheModel{Enabled: types.BoolValue(false), TTL: types.StringNull(), Exclude: tfStrs("")}
	if cacheState(ctx, nil, offBlank) != offBlank {
		t.Fatal("off with a blank exclude")
	}
	dup := &cacheModel{Enabled: types.BoolValue(true), TTL: types.StringNull(), Exclude: tfStrs("/a", " /a")}
	if got := cacheState(ctx, &apiCache{Enabled: true, Exclude: []string{"/a", "/a"}}, dup); !got.Exclude.Equal(dup.Exclude) {
		t.Fatalf("repeats %+v", got)
	}
	if cacheState(ctx, nil, off) != off || cacheState(ctx, nil, prior) != nil || cacheState(ctx, nil, nil) != nil {
		t.Fatal("nil cache")
	}
}

func TestGeoState(t *testing.T) {
	ctx := context.Background()
	prior := &geoModel{Allow: tfStrs("sk", "CZ", "sk"), Deny: types.ListNull(types.StringType)}
	got := geoState(ctx, &apiGeo{Allow: []string{"CZ", "SK"}}, prior)
	if !got.Allow.Equal(prior.Allow) || !got.Deny.IsNull() {
		t.Fatalf("state %+v", got)
	}
	if got := geoState(ctx, &apiGeo{Allow: []string{"CZ"}}, prior); got.Allow.Equal(prior.Allow) {
		t.Fatal("drift hidden")
	}
	if geoState(ctx, nil, prior) != nil {
		t.Fatal("removed geo kept")
	}
	// Blank or empty lists are not stored: the block stays as configured.
	blank := &geoModel{Allow: tfStrs(" "), Deny: types.ListNull(types.StringType)}
	if geoState(ctx, nil, blank) != blank {
		t.Fatal("blank geo")
	}
	mixed := &geoModel{Allow: tfStrs("de"), Deny: tfStrs("")}
	if got := geoState(ctx, &apiGeo{Allow: []string{"DE"}}, mixed); !got.Deny.Equal(mixed.Deny) || !got.Allow.Equal(mixed.Allow) {
		t.Fatalf("mixed %+v", got)
	}
}

func TestEnvSchemaState(t *testing.T) {
	ctx := context.Background()
	prior := map[string]envSchemaModel{
		"PORT":  {Required: types.BoolValue(true), Type: types.StringValue("Int"), Enum: types.ListNull(types.StringType), Pattern: types.StringNull(), Description: types.StringNull()},
		"NAME":  {Required: types.BoolNull(), Type: types.StringValue("string"), Enum: types.ListNull(types.StringType), Pattern: types.StringNull(), Description: types.StringValue("Who ")},
		"LEVEL": {Required: types.BoolNull(), Type: types.StringValue("enum"), Enum: tfStrs("debug", "info"), Pattern: types.StringNull(), Description: types.StringNull()},
	}
	b := envSchemaBody(ctx, prior)
	if p := b["PORT"].(map[string]any); p["required"] != true || p["type"] != "Int" {
		t.Fatalf("body %v", b)
	}
	if n := b["NAME"].(map[string]any); n["required"] != nil {
		t.Fatalf("body %v", b)
	}
	if len(envSchemaBody(ctx, nil)) != 0 {
		t.Fatal("{} removes the schema")
	}
	api := map[string]*apiEnvSchemaKey{
		"PORT":  {Required: true, Type: "int"},
		"NAME":  {Description: "Who"},
		"LEVEL": {Type: "enum", Enum: []string{"debug", "info"}},
		"NEW":   {Required: true},
	}
	got := envSchemaState(api, prior)
	if !got["PORT"].Type.Equal(prior["PORT"].Type) || !got["NAME"].Type.Equal(prior["NAME"].Type) ||
		!got["NAME"].Description.Equal(prior["NAME"].Description) || !got["NAME"].Required.IsNull() ||
		!got["LEVEL"].Enum.Equal(prior["LEVEL"].Enum) || !got["NEW"].Required.ValueBool() || !got["NEW"].Type.IsNull() {
		t.Fatalf("state %+v", got)
	}
	if envSchemaState(api, nil) != nil || len(envSchemaState(nil, prior)) != 0 || envSchemaState(nil, map[string]envSchemaModel{}) == nil {
		t.Fatal("not managed here / removed / empty")
	}
}

func TestCostsState(t *testing.T) {
	on, min := true, 2.5
	prior := &costsModel{Anomalies: &costAnomaliesModel{Enabled: types.BoolValue(true), MinDaily: types.Float64Value(2.5)}}
	b := costsBody(prior)
	if an := b["anomalies"].(map[string]any); an["enabled"] != true || an["min_daily"] != 2.5 {
		t.Fatalf("body %v", b)
	}
	if len(costsBody(&costsModel{})) != 0 {
		t.Fatal("{} removes them")
	}
	api := &apiCosts{}
	api.Anomalies = &struct {
		Enabled  *bool    `json:"enabled,omitempty"`
		MinDaily *float64 `json:"min_daily,omitempty"`
	}{Enabled: &on, MinDaily: &min}
	if got := costsState(api, prior); !got.Anomalies.Enabled.ValueBool() || got.Anomalies.MinDaily.ValueFloat64() != 2.5 {
		t.Fatalf("state %+v", got)
	}
	if costsState(api, nil) != nil {
		t.Fatal("not managed here")
	}
	empty := &costsModel{Anomalies: &costAnomaliesModel{Enabled: types.BoolNull(), MinDaily: types.Float64Null()}}
	if got := costsState(nil, empty); got.Anomalies == nil || !got.Anomalies.Enabled.IsNull() {
		t.Fatalf("empty anomalies %+v", got)
	}
	if got := costsState(nil, &costsModel{}); got == nil || got.Anomalies != nil {
		t.Fatal("costs {}")
	}
}

func TestDigestState(t *testing.T) {
	prior := &digestModel{Frequency: types.StringValue("weekly"), Day: types.StringNull(), Hour: types.Int64Value(8), TimeZone: types.StringNull(),
		Channels: listOf([]string{"team"}, types.ListNull(types.StringType)), CostReport: types.BoolNull()}
	b := digestBody(prior, []string{"team"})
	if got := digestState(b, prior); !reflect.DeepEqual(got, prior) {
		t.Fatalf("%+v, want %+v", got, prior)
	}
	if digestState(b, nil) != nil || digestState(nil, prior) != nil {
		t.Fatal("not managed here / removed")
	}
}
