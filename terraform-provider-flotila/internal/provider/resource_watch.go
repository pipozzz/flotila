package provider

import (
	"context"
	"errors"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type watchResource struct{ c *client }

func newWatchResource() resource.Resource { return &watchResource{} }

type watchRolloutModel struct {
	BatchSize   types.Int64 `tfsdk:"batch_size"`
	FirstBatch  types.Int64 `tfsdk:"first_batch"`
	WaitSeconds types.Int64 `tfsdk:"wait_seconds"`
	Backup      types.Bool  `tfsdk:"backup"`
}

type watchModel struct {
	ID          types.String       `tfsdk:"id"`
	Name        types.String       `tfsdk:"name"`
	Labels      types.Map          `tfsdk:"labels"`
	Project     types.String       `tfsdk:"project"`
	Environment types.String       `tfsdk:"environment"`
	Policy      types.String       `tfsdk:"policy"`
	Action      types.String       `tfsdk:"action"`
	Every       types.Int64        `tfsdk:"every_minutes"`
	Rollout     *watchRolloutModel `tfsdk:"rollout"`
}

type apiWatch struct {
	Name     string `json:"name"`
	Selector struct {
		Labels      map[string]string `json:"labels"`
		Project     string            `json:"project,omitempty"`
		Environment string            `json:"environment,omitempty"`
	} `json:"selector"`
	Policy  string `json:"policy"`
	Action  string `json:"action"`
	Every   int64  `json:"every_minutes"`
	Rollout struct {
		BatchSize  int64  `json:"batch_size,omitempty"`
		FirstBatch int64  `json:"first_batch,omitempty"`
		Wait       *int64 `json:"wait_seconds,omitempty"`
		Backup     bool   `json:"backup"`
	} `json:"rollout"`
}

func (r *watchResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_watch"
}

func (r *watchResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks for newer image tags of labelled apps and notifies or starts a rollout.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":        schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"labels":      schema.MapAttribute{Required: true, ElementType: types.StringType, Description: "Apps with all these labels."},
			"project":     schema.StringAttribute{Optional: true},
			"environment": schema.StringAttribute{Optional: true},
			"policy": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("minor"),
				Description: "patch, minor or major."},
			"action": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("notify"),
				Description: "notify or rollout."},
			"every_minutes": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(360)},
			"rollout": schema.SingleNestedAttribute{Optional: true, Description: "Settings of the rollouts the watch starts.",
				Attributes: map[string]schema.Attribute{
					"batch_size":   schema.Int64Attribute{Optional: true},
					"first_batch":  schema.Int64Attribute{Optional: true},
					"wait_seconds": schema.Int64Attribute{Optional: true},
					"backup":       schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
				}},
		},
	}
}

func (r *watchResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *watchResource) write(ctx context.Context, m *watchModel) error {
	sel := map[string]any{"labels": strMap(ctx, m.Labels)}
	if p := strPtr(m.Project); p != nil {
		sel["project"] = *p
	}
	if p := strPtr(m.Environment); p != nil {
		sel["environment"] = *p
	}
	b := map[string]any{"selector": sel, "policy": m.Policy.ValueString(), "action": m.Action.ValueString(), "every_minutes": m.Every.ValueInt64()}
	if m.Rollout != nil {
		ro := map[string]any{"backup": m.Rollout.Backup.ValueBool()}
		for k, v := range map[string]types.Int64{"batch_size": m.Rollout.BatchSize, "first_batch": m.Rollout.FirstBatch, "wait_seconds": m.Rollout.WaitSeconds} {
			if p := intPtr(v); p != nil {
				ro[k] = *p
			}
		}
		b["rollout"] = ro
	}
	if err := r.c.do(ctx, "PUT", "/api/watches/"+url.PathEscape(m.Name.ValueString()), b, nil); err != nil {
		return err
	}
	return r.read(ctx, m.Name.ValueString(), m)
}

func (r *watchResource) read(ctx context.Context, name string, m *watchModel) error {
	var w apiWatch
	if err := r.c.do(ctx, "GET", "/api/watches/"+url.PathEscape(name), nil, &w); err != nil {
		return err
	}
	m.ID, m.Name = types.StringValue(w.Name), types.StringValue(w.Name)
	m.Labels = mapOf(w.Selector.Labels, m.Labels)
	m.Project = optString(w.Selector.Project, m.Project)
	m.Environment = optString(w.Selector.Environment, m.Environment)
	m.Policy, m.Action, m.Every = types.StringValue(w.Policy), types.StringValue(w.Action), types.Int64Value(w.Every)
	ro := w.Rollout
	if m.Rollout == nil && ro.BatchSize == 0 && ro.FirstBatch == 0 && ro.Wait == nil && !ro.Backup {
		return nil
	}
	prior := m.Rollout
	if prior == nil {
		prior = &watchRolloutModel{BatchSize: types.Int64Null(), FirstBatch: types.Int64Null(), WaitSeconds: types.Int64Null()}
	}
	wait := types.Int64Null()
	if ro.Wait != nil {
		wait = types.Int64Value(*ro.Wait)
	}
	m.Rollout = &watchRolloutModel{BatchSize: optInt(ro.BatchSize, prior.BatchSize), FirstBatch: optInt(ro.FirstBatch, prior.FirstBatch),
		WaitSeconds: wait, Backup: types.BoolValue(ro.Backup)}
	return nil
}

func (r *watchResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m watchModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create watch", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *watchResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m watchModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, m.ID.ValueString(), &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read watch", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *watchResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m watchModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update watch", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *watchResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m watchModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/watches/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete watch", err.Error())
	}
}

func (r *watchResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}
