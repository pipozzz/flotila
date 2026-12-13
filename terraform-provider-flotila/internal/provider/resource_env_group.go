package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Env group: env variables shared by the apps of a project (all its
// environments, or one). Values are write-only, like an app's env.
type envGroupResource struct{ c *client }

func newEnvGroupResource() resource.Resource { return &envGroupResource{} }

type envGroupModel struct {
	ID          types.String `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Environment types.String `tfsdk:"environment"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Env         types.Map    `tfsdk:"env"`
}

func (r *envGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_env_group"
}

func (r *envGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "Env variables shared by the apps of a project: apps take a group in env_groups. " +
			"Changing a group redeploys the apps whose env it changes (a rollout).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description: "project/name, or project/environment/name for an environment's own group."},
			"project": schema.StringAttribute{Required: true, PlanModifiers: replace},
			"environment": schema.StringAttribute{Optional: true, PlanModifiers: replace,
				Description: "The environment the group belongs to; unset: every environment of the project. An environment's own group wins over a project-wide one of the same name."},
			"name":        schema.StringAttribute{Required: true, PlanModifiers: replace},
			"description": schema.StringAttribute{Optional: true},
			"env": schema.MapAttribute{Optional: true, Sensitive: true, ElementType: types.StringType,
				Description: "Variables. flotila never returns values: a refresh detects added or removed keys, not changed values."},
		},
	}
}

func (r *envGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// groupPath is the API path of a group by its ID.
func groupPath(id string) (string, error) {
	parts := strings.Split(id, "/")
	for _, p := range parts {
		if p == "" {
			parts = nil
		}
	}
	switch len(parts) {
	case 2:
		return "/api/projects/" + url.PathEscape(parts[0]) + "/env-groups/" + url.PathEscape(parts[1]), nil
	case 3:
		return "/api/projects/" + url.PathEscape(parts[0]) + "/env-groups/" + url.PathEscape(parts[2]) + "?environment=" + url.QueryEscape(parts[1]), nil
	}
	return "", fmt.Errorf("env group ID %q: want project/name or project/environment/name", id)
}

func envGroupID(m *envGroupModel) string {
	if env := m.Environment.ValueString(); env != "" {
		return m.Project.ValueString() + "/" + env + "/" + m.Name.ValueString()
	}
	return m.Project.ValueString() + "/" + m.Name.ValueString()
}

func (r *envGroupResource) write(ctx context.Context, m *envGroupModel) error {
	id := envGroupID(m)
	p, err := groupPath(id)
	if err != nil {
		return err
	}
	env := strMap(ctx, m.Env)
	if env == nil {
		env = map[string]string{} // sent: an omitted env keeps the values
	}
	if err := r.c.do(ctx, "PUT", p, map[string]any{"description": m.Description.ValueString(), "env": env}, nil); err != nil {
		return err
	}
	m.ID = types.StringValue(id)
	return nil
}

// read fills m from the API: keys from there, values from the prior state
// (a key added outside Terraform gets "", so a plan removes or sets it).
func (r *envGroupResource) read(ctx context.Context, m *envGroupModel) error {
	p, err := groupPath(m.ID.ValueString())
	if err != nil {
		return err
	}
	var g struct {
		Project     string   `json:"project"`
		Environment string   `json:"environment"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		EnvKeys     []string `json:"env_keys"`
	}
	if err := r.c.do(ctx, "GET", p, nil, &g); err != nil {
		return err
	}
	m.Project, m.Name = types.StringValue(g.Project), types.StringValue(g.Name)
	m.Environment = optString(g.Environment, m.Environment)
	m.Description = optString(g.Description, m.Description)
	prior := strMap(ctx, m.Env)
	env := map[string]string{}
	for _, k := range g.EnvKeys {
		env[k] = prior[k]
	}
	m.Env = mapOf(env, m.Env)
	return nil
}

func (r *envGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m envGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create env group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *envGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m envGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read env group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *envGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m envGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update env group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete fails while apps take the group.
func (r *envGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m envGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := groupPath(m.ID.ValueString())
	if err == nil {
		err = r.c.do(ctx, "DELETE", p, nil, nil)
	}
	if err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete env group", err.Error())
	}
}

// ImportState takes project/name or project/environment/name. Values are
// not readable: set them in the configuration (the next apply stores them).
func (r *envGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if _, err := groupPath(req.ID); err != nil {
		resp.Diagnostics.AddError("import env group", err.Error())
		return
	}
	m := envGroupModel{ID: types.StringValue(req.ID), Environment: types.StringNull(), Description: types.StringNull(), Env: types.MapNull(types.StringType)}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import env group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
