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

// Log drain: a project's app logs shipped by the log collector to Loki,
// Datadog, Better Stack, syslog or an HTTP endpoint.
type logDrainResource struct{ c *client }

func newLogDrainResource() resource.Resource { return &logDrainResource{} }

type logDrainModel struct {
	ID           types.String `tfsdk:"id"`
	Project      types.String `tfsdk:"project"`
	Name         types.String `tfsdk:"name"`
	Kind         types.String `tfsdk:"kind"`
	URL          types.String `tfsdk:"url"`
	User         types.String `tfsdk:"user"`
	Password     types.String `tfsdk:"password"`
	Token        types.String `tfsdk:"token"`
	Site         types.String `tfsdk:"site"`
	Tenant       types.String `tfsdk:"tenant"`
	Environments types.List   `tfsdk:"environments"`
	Apps         types.List   `tfsdk:"apps"`
	MinLevel     types.String `tfsdk:"min_level"`
	Disabled     types.Bool   `tfsdk:"disabled"`
}

type apiLogDrain struct {
	Project      string   `json:"project"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	URL          string   `json:"url"`
	User         string   `json:"user"`
	Site         string   `json:"site"`
	Tenant       string   `json:"tenant"`
	Environments []string `json:"environments"`
	Apps         []string `json:"apps"`
	MinLevel     string   `json:"min_level"`
	Disabled     bool     `json:"disabled"`
}

func (r *logDrainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_log_drain"
}

func (r *logDrainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A log drain: the log collector on every node sends the project's app logs (optionally only some environments, apps or levels) to Grafana Loki, Datadog, Better Stack, a syslog server or an HTTP endpoint. Needs the admin role in the project. The token and password are write-only: changes made outside Terraform are not detected.",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}, Description: "project/name"},
			"project": schema.StringAttribute{Required: true, PlanModifiers: replace},
			"name":    schema.StringAttribute{Required: true, PlanModifiers: replace},
			"kind":    schema.StringAttribute{Required: true, Description: "loki, datadog, betterstack, syslog or http."},
			"url": schema.StringAttribute{Optional: true,
				Description: "loki: the base URL; http: the endpoint (NDJSON); datadog: an intake URL instead of the site's (optional); betterstack: the source's ingesting host (optional); syslog: tcp://, udp:// or tls://host:port."},
			"user":     schema.StringAttribute{Optional: true, Description: "Basic auth user (loki, http)."},
			"password": schema.StringAttribute{Optional: true, Sensitive: true, Description: "Basic auth password (loki, http)."},
			"token":    schema.StringAttribute{Optional: true, Sensitive: true, Description: "Bearer token (loki, http, betterstack) or the Datadog API key."},
			"site":     schema.StringAttribute{Optional: true, Description: "Datadog site: datadoghq.com (default), datadoghq.eu, ..."},
			"tenant":   schema.StringAttribute{Optional: true, Description: "Loki tenant (X-Scope-OrgID)."},
			"environments": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Only these environments (default: all)."},
			"apps": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Only these apps, by name (default: all)."},
			"min_level": schema.StringAttribute{Optional: true, Description: "info, warn or error; unset sends every line."},
			"disabled":  schema.BoolAttribute{Optional: true, Description: "Paused: kept, nothing sent."},
		},
	}
}

func (r *logDrainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func logDrainPath(project, name string) string {
	return "/api/projects/" + url.PathEscape(project) + "/log-drains/" + url.PathEscape(name)
}

func (r *logDrainResource) fill(d *apiLogDrain, m *logDrainModel) {
	m.ID = types.StringValue(d.Project + "/" + d.Name)
	m.Project, m.Name, m.Kind = types.StringValue(d.Project), types.StringValue(d.Name), types.StringValue(d.Kind)
	m.URL, m.User = optString(d.URL, m.URL), optString(d.User, m.User)
	m.Site, m.Tenant, m.MinLevel = optString(d.Site, m.Site), optString(d.Tenant, m.Tenant), optString(d.MinLevel, m.MinLevel)
	m.Environments, m.Apps = listOf(d.Environments, m.Environments), listOf(d.Apps, m.Apps)
	if d.Disabled || !m.Disabled.IsNull() {
		m.Disabled = types.BoolValue(d.Disabled)
	}
}

func (r *logDrainResource) write(ctx context.Context, m *logDrainModel) error {
	body := map[string]any{
		"kind": m.Kind.ValueString(), "url": m.URL.ValueString(), "user": m.User.ValueString(),
		"site": m.Site.ValueString(), "tenant": m.Tenant.ValueString(), "min_level": m.MinLevel.ValueString(),
		"environments": strList(ctx, m.Environments), "apps": strList(ctx, m.Apps), "disabled": m.Disabled.ValueBool(),
		// Terraform owns the credentials: unset clears them.
		"token": m.Token.ValueString(), "password": m.Password.ValueString(),
	}
	var out struct {
		Drain apiLogDrain `json:"drain"`
	}
	if err := r.c.do(ctx, "PUT", logDrainPath(m.Project.ValueString(), m.Name.ValueString()), body, &out); err != nil {
		return err
	}
	r.fill(&out.Drain, m)
	return nil
}

func (r *logDrainResource) read(ctx context.Context, m *logDrainModel) error {
	project, name, ok := strings.Cut(m.ID.ValueString(), "/")
	if !ok {
		return fmt.Errorf("log drain ID %q: want project/name", m.ID.ValueString())
	}
	var out struct {
		Drain apiLogDrain `json:"drain"`
	}
	if err := r.c.do(ctx, "GET", logDrainPath(project, name), nil, &out); err != nil {
		return err
	}
	r.fill(&out.Drain, m)
	return nil
}

func (r *logDrainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m logDrainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create log drain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *logDrainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m logDrainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read log drain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *logDrainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m logDrainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update log drain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *logDrainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m logDrainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", logDrainPath(m.Project.ValueString(), m.Name.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete log drain", err.Error())
	}
}

// ImportState takes project/name; the token and password stay unknown to
// Terraform until set in the configuration.
func (r *logDrainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	m := logDrainModel{ID: types.StringValue(req.ID), URL: types.StringNull(), User: types.StringNull(), Password: types.StringNull(), Token: types.StringNull(),
		Site: types.StringNull(), Tenant: types.StringNull(), MinLevel: types.StringNull(), Disabled: types.BoolNull(),
		Environments: types.ListNull(types.StringType), Apps: types.ListNull(types.StringType)}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import log drain", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
