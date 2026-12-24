package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// sidecarModel: an extra task in a service's group (a sidecar, an init
// task or a post_stop task).
type sidecarModel struct {
	Name       types.String    `tfsdk:"name"`
	Image      types.String    `tfsdk:"image"`
	Command    types.List      `tfsdk:"command"`
	Entrypoint types.List      `tfsdk:"entrypoint"`
	Lifecycle  types.String    `tfsdk:"lifecycle"`
	Env        types.Map       `tfsdk:"env"`
	InheritEnv types.Bool      `tfsdk:"inherit_env"`
	CPU        types.Int64     `tfsdk:"cpu"`
	MemoryMB   types.Int64     `tfsdk:"memory_mb"`
	Container  *containerModel `tfsdk:"container"`
}

type apiSidecar struct {
	Name       string            `json:"name"`
	Image      string            `json:"image,omitempty"`
	Command    []string          `json:"command,omitempty"`
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Lifecycle  string            `json:"lifecycle,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	InheritEnv *bool             `json:"inherit_env,omitempty"`
	CPU        int64             `json:"cpu,omitempty"`
	MemoryMB   int64             `json:"memory_mb,omitempty"`
	Container  *apiContainer     `json:"container,omitempty"`
}

// The API's defaults of a sidecar (app.DefaultSidecarCPU/MemoryMB).
const (
	sidecarDefaultCPU    = 100
	sidecarDefaultMemory = 128
)

func sidecarsSchema() schema.Attribute {
	return schema.ListNestedAttribute{Optional: true,
		Description: "Extra tasks in the service's group (at most 5): a sidecar running next to the app, an init task that must exit 0 before the app starts, or a post_stop task run after it stops. They share the instance's network (localhost) and /alloc (docs: Sidecar and init tasks).",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"name":        schema.StringAttribute{Required: true, Description: "The task's name: lowercase letters, digits and dashes, at most 20 characters; not app or depends-on."},
			"image":       schema.StringAttribute{Optional: true, Description: "The task's image (pulled with its registry's credentials). Unset: the app's image, e.g. for migrations as an init task."},
			"command":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Replaces the image's CMD, e.g. [\"sh\", \"-c\", \"...\"]."},
			"entrypoint":  schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Replaces the image's ENTRYPOINT (and drops its CMD), e.g. [\"sh\", \"-c\"]."},
			"lifecycle":   schema.StringAttribute{Optional: true, Description: "sidecar (default), init or post_stop."},
			"env":         schema.MapAttribute{Optional: true, ElementType: types.StringType, Description: "The task's own env, stored in the app's spec (not secret)."},
			"inherit_env": schema.BoolAttribute{Optional: true, Description: "Also give the task the service's env: the app's env, env groups and database links (an inherited value wins over env). Unset: true for a task in the app's image (no image), else false."},
			"cpu":         schema.Int64Attribute{Optional: true, Description: "MHz reserved (default 100)."},
			"memory_mb":   schema.Int64Attribute{Optional: true, Description: "Memory reserved and its limit in MB (default 128)."},
			"container":   containerSchema(),
		}}}
}

func sidecarsBody(ctx context.Context, scs []sidecarModel) []map[string]any {
	var out []map[string]any
	for _, sc := range scs {
		m := map[string]any{"name": sc.Name.ValueString()}
		if v := sc.Image.ValueString(); v != "" {
			m["image"] = v
		}
		if c := strList(ctx, sc.Entrypoint); len(c) > 0 {
			m["entrypoint"] = c
		}
		if c := strList(ctx, sc.Command); len(c) > 0 {
			m["command"] = c
		}
		if v := sc.Lifecycle.ValueString(); v != "" {
			m["lifecycle"] = v
		}
		if e := strMap(ctx, sc.Env); len(e) > 0 {
			m["env"] = e
		}
		if !sc.InheritEnv.IsNull() && !sc.InheritEnv.IsUnknown() {
			m["inherit_env"] = sc.InheritEnv.ValueBool()
		}
		if p := intPtr(sc.CPU); p != nil {
			m["cpu"] = *p
		}
		if p := intPtr(sc.MemoryMB); p != nil {
			m["memory_mb"] = *p
		}
		if sc.Container != nil {
			if c := containerBody(ctx, sc.Container); len(c) > 0 {
				m["container"] = c
			}
		}
		out = append(out, m)
	}
	return out
}

// sidecarsState: defaults the API filled in (lifecycle, cpu, memory) stay
// null when they were not configured.
func sidecarsState(as []apiSidecar, prior []sidecarModel) []sidecarModel {
	var out []sidecarModel
	for i, sc := range as {
		p := sidecarModel{Image: types.StringNull(), Command: types.ListNull(types.StringType), Entrypoint: types.ListNull(types.StringType), Lifecycle: types.StringNull(), Env: types.MapNull(types.StringType),
			InheritEnv: types.BoolNull(), CPU: types.Int64Null(), MemoryMB: types.Int64Null()}
		if i < len(prior) && prior[i].Name.ValueString() == sc.Name {
			p = prior[i]
		}
		m := sidecarModel{Name: types.StringValue(sc.Name), Image: optString(sc.Image, p.Image), Command: listOf(sc.Command, p.Command), Entrypoint: listOf(sc.Entrypoint, p.Entrypoint),
			Lifecycle: optString(sc.Lifecycle, p.Lifecycle), Env: mapOf(sc.Env, p.Env), InheritEnv: inheritState(sc.InheritEnv, p.InheritEnv),
			CPU: optDefault(sc.CPU, sidecarDefaultCPU, p.CPU), MemoryMB: optDefault(sc.MemoryMB, sidecarDefaultMemory, p.MemoryMB),
			Container: containerState(sc.Container, p.Container)}
		if sc.Lifecycle == "" && p.Lifecycle.ValueString() == "sidecar" {
			m.Lifecycle = p.Lifecycle // the API leaves the default out
		}
		out = append(out, m)
	}
	if len(out) == 0 && prior != nil {
		out = []sidecarModel{}
	}
	return out
}

// inheritState: inherit_env as stored; unset stays null, except a
// configured false the API leaves out (older records).
func inheritState(v *bool, prior types.Bool) types.Bool {
	if v != nil {
		return types.BoolValue(*v)
	}
	if !prior.IsNull() && !prior.IsUnknown() && !prior.ValueBool() {
		return prior
	}
	return types.BoolNull()
}

// optDefault: the API's default stays null when it was not configured.
func optDefault(v, def int64, prior types.Int64) types.Int64 {
	if (v == 0 || v == def) && (prior.IsNull() || prior.IsUnknown()) {
		return types.Int64Null()
	}
	return types.Int64Value(v)
}
