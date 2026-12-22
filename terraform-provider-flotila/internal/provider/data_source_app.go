package provider

import (
	"context"
	"errors"
	"net/url"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// apiAppSummary is an entry of GET /api/apps.
type apiAppSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	Image       string   `json:"image"`
	Domains     []string `json:"domains"`
	Count       int64    `json:"count"`
	Running     int64    `json:"running"`
	Status      string   `json:"status"`
}

// appSummaries lists the apps of a project (of one environment if env is
// not ""). The API has no filter: it lists what the token sees.
func (c *client) appSummaries(ctx context.Context, project, env string) ([]apiAppSummary, error) {
	var all []apiAppSummary
	if err := c.do(ctx, "GET", "/api/apps", nil, &all); err != nil {
		return nil, err
	}
	out := []apiAppSummary{}
	for _, a := range all {
		if a.Project == project && (env == "" || a.Environment == env) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type appDataSource struct{ c *client }

func newAppDataSource() datasource.DataSource { return &appDataSource{} }

type appServiceDataModel struct {
	Name     types.String `tfsdk:"name"`
	Port     types.Int64  `tfsdk:"port"`
	Count    types.Int64  `tfsdk:"count"`
	CPU      types.Int64  `tfsdk:"cpu"`
	MemoryMB types.Int64  `tfsdk:"memory_mb"`
	Domains  types.List   `tfsdk:"domains"`
}

type appDataModel struct {
	ID          types.String          `tfsdk:"id"`
	Project     types.String          `tfsdk:"project"`
	Environment types.String          `tfsdk:"environment"`
	Name        types.String          `tfsdk:"name"`
	Image       types.String          `tfsdk:"image"`
	GitRepo     types.String          `tfsdk:"git_repo"`
	Domains     types.List            `tfsdk:"domains"`
	Status      types.String          `tfsdk:"status"`
	Version     types.Int64           `tfsdk:"version"`
	EnvKeys     types.List            `tfsdk:"env_keys"`
	Labels      types.Map             `tfsdk:"labels"`
	Services    []appServiceDataModel `tfsdk:"services"`
}

func (d *appDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app"
}

func (d *appDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An existing app: image, domains, services, status and the names of its environment variables (never their values). Set id, or project, environment and name.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Optional: true, Computed: true, Description: "<project>--<environment>--<name>."},
			"project":     schema.StringAttribute{Optional: true, Computed: true},
			"environment": schema.StringAttribute{Optional: true, Computed: true},
			"name":        schema.StringAttribute{Optional: true, Computed: true},
			"image":       schema.StringAttribute{Computed: true, Description: "The image deployed (for a git app: its latest build; empty before the first)."},
			"git_repo":    schema.StringAttribute{Computed: true, Description: "The repository of a git app; null for an image app."},
			"domains":     schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Domains of every service."},
			"status":      schema.StringAttribute{Computed: true, Description: "The Nomad job's status (running, pending, dead), or missing / awaiting build without a job."},
			"version":     schema.Int64Attribute{Computed: true, Description: "The job version; -1 without a job."},
			"env_keys":    schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Names of the app's environment variables, sorted."},
			"labels":      schema.MapAttribute{Computed: true, ElementType: types.StringType},
			"services": schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"name":      schema.StringAttribute{Computed: true},
				"port":      schema.Int64Attribute{Computed: true, Description: "0 for a worker."},
				"count":     schema.Int64Attribute{Computed: true},
				"cpu":       schema.Int64Attribute{Computed: true, Description: "MHz."},
				"memory_mb": schema.Int64Attribute{Computed: true},
				"domains":   schema.ListAttribute{Computed: true, ElementType: types.StringType},
			}}},
		},
	}
}

func (d *appDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *appDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m appDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, ok := resourceID(m.ID, m.Project, m.Environment, m.Name, &resp.Diagnostics)
	if !ok {
		return
	}
	var out struct {
		App struct {
			ID          string            `json:"id"`
			Name        string            `json:"name"`
			Project     string            `json:"project"`
			Environment string            `json:"environment"`
			Image       string            `json:"image"`
			Labels      map[string]string `json:"labels"`
			Source      *struct {
				Repo string `json:"repo"`
			} `json:"source"`
			Services []struct {
				Name     string   `json:"name"`
				Port     int64    `json:"port"`
				Count    int64    `json:"count"`
				CPU      int64    `json:"cpu"`
				MemoryMB int64    `json:"memory_mb"`
				Domains  []string `json:"domains"`
			} `json:"services"`
		} `json:"app"`
		EnvKeys []string `json:"env_keys"`
	}
	err := d.c.do(ctx, "GET", "/api/apps/"+url.PathEscape(id), nil, &out)
	if errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("app not found", "No app "+id+" (or the token does not see it).")
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read app", err.Error())
		return
	}
	a := out.App
	m.ID, m.Project, m.Environment, m.Name = types.StringValue(a.ID), types.StringValue(a.Project), types.StringValue(a.Environment), types.StringValue(a.Name)
	m.Image = types.StringValue(a.Image)
	m.GitRepo = types.StringNull()
	if a.Source != nil {
		m.GitRepo = types.StringValue(a.Source.Repo)
	}
	m.Services = []appServiceDataModel{}
	domains := []string{}
	for _, s := range a.Services {
		m.Services = append(m.Services, appServiceDataModel{Name: types.StringValue(s.Name), Port: types.Int64Value(s.Port), Count: types.Int64Value(s.Count),
			CPU: types.Int64Value(s.CPU), MemoryMB: types.Int64Value(s.MemoryMB), Domains: stringList(s.Domains)})
		domains = append(domains, s.Domains...)
	}
	m.Domains = stringList(domains)
	keys := append([]string{}, out.EnvKeys...)
	sort.Strings(keys)
	m.EnvKeys = stringList(keys)
	m.Labels = stringMap(a.Labels)

	var dep deployState
	switch err := d.c.do(ctx, "GET", "/api/apps/"+url.PathEscape(id)+"/deployment", nil, &dep); {
	case errors.Is(err, errNotFound):
		m.Status, m.Version = types.StringValue("missing"), types.Int64Value(-1)
		if a.Image == "" && a.Source != nil {
			m.Status = types.StringValue("awaiting build")
		}
	case err != nil:
		resp.Diagnostics.AddError("read app status", err.Error())
		return
	default:
		m.Status, m.Version = types.StringValue(dep.Status), types.Int64Value(int64(dep.Version))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type appsDataSource struct{ c *client }

func newAppsDataSource() datasource.DataSource { return &appsDataSource{} }

type appsItemModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Environment types.String `tfsdk:"environment"`
	Image       types.String `tfsdk:"image"`
	Domains     types.List   `tfsdk:"domains"`
	Status      types.String `tfsdk:"status"`
	Count       types.Int64  `tfsdk:"count"`
	Running     types.Int64  `tfsdk:"running"`
}

type appsDataModel struct {
	ID          types.String    `tfsdk:"id"`
	Project     types.String    `tfsdk:"project"`
	Environment types.String    `tfsdk:"environment"`
	IDs         types.List      `tfsdk:"ids"`
	Apps        []appsItemModel `tfsdk:"apps"`
}

func (d *appsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_apps"
}

func (d *appsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The apps of a project, or of one of its environments.",
		Attributes: map[string]schema.Attribute{
			"project":     schema.StringAttribute{Required: true},
			"environment": schema.StringAttribute{Optional: true, Description: "Only this environment's apps. Default: every environment."},
			"id":          schema.StringAttribute{Computed: true, Description: "<project> or <project>/<environment>."},
			"ids":         schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "App IDs, sorted."},
			"apps": schema.ListNestedAttribute{Computed: true, Description: "The apps, sorted by ID.", NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"id":          schema.StringAttribute{Computed: true},
				"name":        schema.StringAttribute{Computed: true},
				"environment": schema.StringAttribute{Computed: true},
				"image":       schema.StringAttribute{Computed: true},
				"domains":     schema.ListAttribute{Computed: true, ElementType: types.StringType},
				"status":      schema.StringAttribute{Computed: true, Description: "The Nomad job's status, or missing / awaiting build."},
				"count":       schema.Int64Attribute{Computed: true, Description: "Instances wanted now."},
				"running":     schema.Int64Attribute{Computed: true, Description: "Instances running."},
			}}},
		},
	}
}

func (d *appsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *appsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m appsDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, env := m.Project.ValueString(), m.Environment.ValueString()
	if _, err := d.c.projectView(ctx, project); errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("project not found", "No project "+project+" (or the token does not see it).")
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read project", err.Error())
		return
	}
	apps, err := d.c.appSummaries(ctx, project, env)
	if err != nil {
		resp.Diagnostics.AddError("list apps", err.Error())
		return
	}
	m.ID = types.StringValue(project)
	if env != "" {
		m.ID = types.StringValue(project + "/" + env)
	}
	ids := []string{}
	m.Apps = []appsItemModel{}
	for _, a := range apps {
		ids = append(ids, a.ID)
		m.Apps = append(m.Apps, appsItemModel{ID: types.StringValue(a.ID), Name: types.StringValue(a.Name), Environment: types.StringValue(a.Environment),
			Image: types.StringValue(a.Image), Domains: stringList(a.Domains), Status: types.StringValue(a.Status),
			Count: types.Int64Value(a.Count), Running: types.Int64Value(a.Running)})
	}
	m.IDs = stringList(ids)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
