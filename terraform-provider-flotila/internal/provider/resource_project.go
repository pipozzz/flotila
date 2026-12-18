package provider

import (
	"context"
	"errors"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type projectResource struct{ c *client }

func newProjectResource() resource.Resource { return &projectResource{} }

type previewsModel struct {
	From   types.String `tfsdk:"from"`
	Domain types.String `tfsdk:"domain"`
	Max    types.Int64  `tfsdk:"max"`
	// SleepAfter: the previews' web services sleep when idle this long.
	SleepAfter types.String `tfsdk:"sleep_after"`
}

type protectedModel struct {
	Environment types.String `tfsdk:"environment"`
	Approvers   types.String `tfsdk:"approvers"`
}

type projectModel struct {
	ID           types.String     `tfsdk:"id"`
	Name         types.String     `tfsdk:"name"`
	Description  types.String     `tfsdk:"description"`
	Environments types.List       `tfsdk:"environments"`
	Previews     *previewsModel   `tfsdk:"previews"`
	Protected    []protectedModel `tfsdk:"protected"`
}

type apiProject struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Environments []string `json:"environments"`
	Previews     *struct {
		From       string `json:"from"`
		Domain     string `json:"domain"`
		Max        int64  `json:"max,omitempty"`
		SleepAfter string `json:"sleep_after,omitempty"`
	} `json:"previews,omitempty"`
	Protected []struct {
		Environment string `json:"environment"`
		Approvers   string `json:"approvers,omitempty"`
	} `json:"protected,omitempty"`
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A project with its environments. Deleting it needs it to be empty; an environment can be removed from the list only when it is empty.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, Description: "Lowercase letters, digits and -.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"description":  schema.StringAttribute{Optional: true},
			"environments": schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "e.g. [\"production\", \"staging\"]"},
			"previews": schema.SingleNestedAttribute{Optional: true, Description: "PR previews: copy an environment per pull request.",
				Attributes: map[string]schema.Attribute{
					"from":        schema.StringAttribute{Required: true, Description: "Environment to copy, e.g. staging."},
					"domain":      schema.StringAttribute{Required: true, Description: "Services get pr-<n>-<app>[-<service>].<domain>."},
					"max":         schema.Int64Attribute{Optional: true, Computed: true, Description: "Open previews at most (default 5)."},
					"sleep_after": schema.StringAttribute{Optional: true, Description: "The previews' web services sleep after this long without requests (e.g. 30m), unless they set their own sleep_after."},
				}},
			"protected": schema.ListNestedAttribute{Optional: true,
				Description: "Protected environments: what a deployer changes there waits for an approval by a project admin or a member of approvers. Omitted keeps what the project has; an empty list removes them. Setting it needs the admin role in the project.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"environment": schema.StringAttribute{Required: true},
					"approvers":   schema.StringAttribute{Optional: true, Description: "A team whose members approve too (project admins always do)."},
				}}},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *projectResource) body(ctx context.Context, m *projectModel) map[string]any {
	b := map[string]any{"description": m.Description.ValueString(), "environments": strList(ctx, m.Environments)}
	if m.Previews != nil {
		p := map[string]any{"from": m.Previews.From.ValueString(), "domain": m.Previews.Domain.ValueString()}
		if v := intPtr(m.Previews.Max); v != nil {
			p["max"] = *v
		}
		if v := strPtr(m.Previews.SleepAfter); v != nil && *v != "" {
			p["sleep_after"] = *v
		}
		b["previews"] = p
	}
	if m.Protected != nil {
		prot := []map[string]any{}
		for _, pe := range m.Protected {
			e := map[string]any{"environment": pe.Environment.ValueString()}
			if v := strPtr(pe.Approvers); v != nil && *v != "" {
				e["approvers"] = *v
			}
			prot = append(prot, e)
		}
		b["protected"] = prot
	}
	return b
}

func (r *projectResource) get(ctx context.Context, name string) (*apiProject, error) {
	var list []apiProject
	if err := r.c.do(ctx, "GET", "/api/projects", nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, errNotFound
}

func (r *projectResource) fill(p *apiProject, m *projectModel) {
	m.ID, m.Name = types.StringValue(p.Name), types.StringValue(p.Name)
	m.Description = optString(p.Description, m.Description)
	m.Environments = listOf(p.Environments, m.Environments)
	if p.Previews == nil {
		m.Previews = nil
	} else {
		sleep := types.StringNull()
		if m.Previews != nil {
			sleep = m.Previews.SleepAfter
		}
		m.Previews = &previewsModel{From: types.StringValue(p.Previews.From), Domain: types.StringValue(p.Previews.Domain), Max: types.Int64Value(p.Previews.Max),
			SleepAfter: optString(p.Previews.SleepAfter, sleep)}
	}
	if m.Protected != nil { // only when managed here
		prot := []protectedModel{}
		for i, pe := range p.Protected {
			appr := types.StringNull()
			if i < len(m.Protected) {
				appr = m.Protected[i].Approvers
			}
			prot = append(prot, protectedModel{Environment: types.StringValue(pe.Environment), Approvers: optString(pe.Approvers, appr)})
		}
		m.Protected = prot
	}
}

func (r *projectResource) write(ctx context.Context, m *projectModel) error {
	name := m.Name.ValueString()
	// The answer is the stored project (a list right after may not have it).
	var p apiProject
	if err := r.c.do(ctx, "PUT", "/api/projects/"+url.PathEscape(name), r.body(ctx, m), &p); err != nil {
		return err
	}
	r.fill(&p, m)
	return nil
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create project", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.get(ctx, m.ID.ValueString())
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read project", err.Error())
		return
	}
	r.fill(p, &m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update project", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/projects/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete project", err.Error())
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}
