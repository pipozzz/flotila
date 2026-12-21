package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// healthModel: a service's own health check (docs: Health checks).
type healthModel struct {
	Type        types.String `tfsdk:"type"`
	Path        types.String `tfsdk:"path"`
	Headers     types.Map    `tfsdk:"headers"`
	Host        types.String `tfsdk:"host"`
	GRPCService types.String `tfsdk:"grpc_service"`
	Command     types.List   `tfsdk:"command"`
	Interval    types.String `tfsdk:"interval"`
	Timeout     types.String `tfsdk:"timeout"`
	Failures    types.Int64  `tfsdk:"failures"`
	Grace       types.String `tfsdk:"grace"`
}

type apiHealth struct {
	Type        string            `json:"type,omitempty"`
	Path        string            `json:"path,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Host        string            `json:"host,omitempty"`
	GRPCService string            `json:"grpc_service,omitempty"`
	Command     []string          `json:"command,omitempty"`
	Interval    string            `json:"interval,omitempty"`
	Timeout     string            `json:"timeout,omitempty"`
	Failures    int64             `json:"failures,omitempty"`
	Grace       string            `json:"grace,omitempty"`
}

func healthSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "The service's own health check instead of an HTTP GET on health_path (docs: Health checks). health.path wins over health_path, which then only mirrors it.",
		Attributes: map[string]schema.Attribute{
			"type":         schema.StringAttribute{Optional: true, Description: "http (default), tcp, grpc (the gRPC health protocol) or command (run in the container, healthy on exit 0; the only type for a worker)."},
			"path":         schema.StringAttribute{Optional: true, Description: "Path of an http check (default health_path, else /); any 2xx passes."},
			"headers":      schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "Headers of an http check (X-Forwarded-Proto: https is sent unless set here)."},
			"host":         schema.StringAttribute{Optional: true, Description: "Host header of an http check."},
			"grpc_service": schema.StringAttribute{Optional: true, Description: "Service name asked of a grpc check (default: the server)."},
			"command":      schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Command of a command check, without a shell: [\"/bin/sh\", \"-c\", \"...\"] for one."},
			"interval":     schema.StringAttribute{Optional: true, Description: "Time between checks, 2s-5m (default 10s)."},
			"timeout":      schema.StringAttribute{Optional: true, Description: "Timeout of one check, 1s-1m and below the interval (default 3s)."},
			"failures":     schema.Int64Attribute{Optional: true, Description: "Failed checks in a row after which the instance is restarted, 1-20 (default: never restarted, only out of the edge's rotation)."},
			"grace":        schema.StringAttribute{Optional: true, Description: "How long after a start failures do not count, 0s-30m (default 30s; needs failures)."},
		}}
}

func healthBody(ctx context.Context, h *healthModel) map[string]any {
	m := map[string]any{}
	for k, x := range map[string]types.String{"type": h.Type, "path": h.Path, "host": h.Host, "grpc_service": h.GRPCService,
		"interval": h.Interval, "timeout": h.Timeout, "grace": h.Grace} {
		if x.ValueString() != "" {
			m[k] = x.ValueString()
		}
	}
	if hs := strMap(ctx, h.Headers); len(hs) > 0 {
		m["headers"] = hs
	}
	if c := strList(ctx, h.Command); len(c) > 0 {
		m["command"] = c
	}
	if h.Failures.ValueInt64() != 0 {
		m["failures"] = h.Failures.ValueInt64()
	}
	return m
}

// healthState keeps the prior spelling of unset optional fields: the API
// fills an http check's path (from health_path, else /) and drops type
// http, the default.
func healthState(a *apiHealth, prior *healthModel) *healthModel {
	if a == nil {
		return nil
	}
	p := prior
	if p == nil {
		p = &healthModel{Type: types.StringNull(), Path: types.StringNull(), Headers: types.MapNull(types.StringType), Host: types.StringNull(),
			GRPCService: types.StringNull(), Command: types.ListNull(types.StringType), Interval: types.StringNull(), Timeout: types.StringNull(),
			Failures: types.Int64Null(), Grace: types.StringNull()}
	}
	out := &healthModel{
		Type: optString(a.Type, p.Type), Path: optString(a.Path, p.Path), Headers: mapOf(a.Headers, p.Headers), Host: optString(a.Host, p.Host),
		GRPCService: optString(a.GRPCService, p.GRPCService), Command: listOf(a.Command, p.Command), Interval: optString(a.Interval, p.Interval),
		Timeout: optString(a.Timeout, p.Timeout), Failures: optInt(a.Failures, p.Failures), Grace: optString(a.Grace, p.Grace),
	}
	if a.Type == "" && p.Type.ValueString() == "http" {
		out.Type = p.Type
	}
	if prior != nil && p.Path.IsNull() {
		out.Path = p.Path // filled by the API
	}
	return out
}
