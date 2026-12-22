package provider

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Data sources read what exists in flotila (made by hand, in the UI, by
// flotila.yaml or by another Terraform state) without managing it. They
// use the same endpoints as the UI, so a token sees only its projects.

// apiProjectView is an entry of GET /api/projects.
type apiProjectView struct {
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	Environments []string       `json:"environments"`
	Apps         map[string]int `json:"apps"`
	DBs          map[string]int `json:"dbs"`
	Protected    []struct {
		Environment string `json:"environment"`
	} `json:"protected,omitempty"`
	Frozen    map[string]json.RawMessage `json:"frozen,omitempty"`
	Ephemeral map[string]struct {
		Expires time.Time `json:"expires"`
	} `json:"ephemeral,omitempty"`
}

// projectView finds a project the token sees (errNotFound otherwise).
func (c *client) projectView(ctx context.Context, name string) (*apiProjectView, error) {
	var list []apiProjectView
	if err := c.do(ctx, "GET", "/api/projects", nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, errNotFound
}

func (p *apiProjectView) protected(env string) bool {
	for _, x := range p.Protected {
		if x.Environment == env {
			return true
		}
	}
	return false
}

func intMapOf(m map[string]int) types.Map {
	el := map[string]attr.Value{}
	for k, v := range m {
		el[k] = types.Int64Value(int64(v))
	}
	return types.MapValueMust(types.Int64Type, el)
}

func stringMap(m map[string]string) types.Map {
	el := map[string]attr.Value{}
	for k, v := range m {
		el[k] = types.StringValue(v)
	}
	return types.MapValueMust(types.StringType, el)
}

func stringList(vals []string) types.List {
	el := make([]attr.Value, len(vals))
	for i, v := range vals {
		el[i] = types.StringValue(v)
	}
	return types.ListValueMust(types.StringType, el)
}

type projectDataSource struct{ c *client }

func newProjectDataSource() datasource.DataSource { return &projectDataSource{} }

type projectDataModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	Environments types.List   `tfsdk:"environments"`
	Protected    types.List   `tfsdk:"protected_environments"`
	Apps         types.Map    `tfsdk:"apps"`
	Databases    types.Map    `tfsdk:"databases"`
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An existing project: its environments and how many apps and databases each has.",
		Attributes: map[string]schema.Attribute{
			"name":                   schema.StringAttribute{Required: true, Description: "Project name."},
			"id":                     schema.StringAttribute{Computed: true, Description: "The project name."},
			"description":            schema.StringAttribute{Computed: true},
			"environments":           schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Environments in order."},
			"protected_environments": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Environments whose deploys need an approval."},
			"apps":                   schema.MapAttribute{Computed: true, ElementType: types.Int64Type, Description: "Number of apps per environment."},
			"databases":              schema.MapAttribute{Computed: true, ElementType: types.Int64Type, Description: "Number of databases per environment."},
		},
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m projectDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := d.c.projectView(ctx, m.Name.ValueString())
	if errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("project not found", "No project "+m.Name.ValueString()+" (or the token does not see it).")
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read project", err.Error())
		return
	}
	m.ID, m.Name, m.Description = types.StringValue(p.Name), types.StringValue(p.Name), types.StringValue(p.Description)
	m.Environments = stringList(p.Environments)
	var prot []string
	for _, e := range p.Environments {
		if p.protected(e) {
			prot = append(prot, e)
		}
	}
	m.Protected = stringList(prot)
	m.Apps, m.Databases = intMapOf(p.Apps), intMapOf(p.DBs)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type environmentDataSource struct{ c *client }

func newEnvironmentDataSource() datasource.DataSource { return &environmentDataSource{} }

type environmentDataModel struct {
	ID        types.String `tfsdk:"id"`
	Project   types.String `tfsdk:"project"`
	Name      types.String `tfsdk:"name"`
	Protected types.Bool   `tfsdk:"protected"`
	Frozen    types.Bool   `tfsdk:"frozen"`
	Expires   types.String `tfsdk:"expires"`
	Apps      types.List   `tfsdk:"apps"`
	Databases types.List   `tfsdk:"databases"`
}

func (d *environmentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_environment"
}

func (d *environmentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An existing environment of a project: its apps and databases.",
		Attributes: map[string]schema.Attribute{
			"project":   schema.StringAttribute{Required: true},
			"name":      schema.StringAttribute{Required: true, Description: "Environment name."},
			"id":        schema.StringAttribute{Computed: true, Description: "<project>/<environment>."},
			"protected": schema.BoolAttribute{Computed: true, Description: "Deploys need an approval."},
			"frozen":    schema.BoolAttribute{Computed: true, Description: "A deploy freeze is in force now."},
			"expires":   schema.StringAttribute{Computed: true, Description: "When an ephemeral environment is removed (RFC 3339); null for a permanent one."},
			"apps":      schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Names of the environment's apps, sorted."},
			"databases": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Names of the environment's databases, sorted."},
		},
	}
}

func (d *environmentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *environmentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m environmentDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, env := m.Project.ValueString(), m.Name.ValueString()
	p, err := d.c.projectView(ctx, project)
	if errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("project not found", "No project "+project+" (or the token does not see it).")
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read project", err.Error())
		return
	}
	found := false
	for _, e := range p.Environments {
		found = found || e == env
	}
	if !found {
		resp.Diagnostics.AddError("environment not found", "Project "+project+" has no environment "+env+".")
		return
	}
	apps, err := d.c.appSummaries(ctx, project, env)
	if err != nil {
		resp.Diagnostics.AddError("list apps", err.Error())
		return
	}
	var dbs []apiDBSummary
	if err := d.c.do(ctx, "GET", "/api/dbs", nil, &dbs); err != nil {
		resp.Diagnostics.AddError("list databases", err.Error())
		return
	}
	var appNames, dbNames []string
	for _, a := range apps {
		appNames = append(appNames, a.Name)
	}
	for _, x := range dbs {
		if x.Project == project && x.Environment == env {
			dbNames = append(dbNames, x.Name)
		}
	}
	sort.Strings(appNames)
	sort.Strings(dbNames)
	m.ID = types.StringValue(project + "/" + env)
	m.Protected = types.BoolValue(p.protected(env))
	_, frozen := p.Frozen[env]
	m.Frozen = types.BoolValue(frozen)
	m.Expires = types.StringNull()
	if e, ok := p.Ephemeral[env]; ok && !e.Expires.IsZero() {
		m.Expires = types.StringValue(e.Expires.UTC().Format(time.RFC3339))
	}
	m.Apps, m.Databases = stringList(appNames), stringList(dbNames)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// resourceID is the ID of an app or database from id or from project,
// environment and name; ok is false (with an error added) when neither is
// complete.
func resourceID(id, project, env, name types.String, diags interface{ AddError(string, string) }) (string, bool) {
	if v := id.ValueString(); v != "" {
		return v, true
	}
	if project.ValueString() == "" || env.ValueString() == "" || name.ValueString() == "" {
		diags.AddError("missing arguments", "Set id, or project, environment and name.")
		return "", false
	}
	return project.ValueString() + "--" + env.ValueString() + "--" + name.ValueString(), true
}
