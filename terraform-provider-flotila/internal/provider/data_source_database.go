package provider

import (
	"context"
	"errors"
	"net"
	"net/url"
	"sort"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// apiDBSummary is an entry of GET /api/addons and the summary of GET /api/addons/{id}.
type apiDBSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	Status      string `json:"status"`
	Running     int64  `json:"running"`
	Node        string `json:"node"`
}

type databaseDataSource struct{ c *client }

func newDatabaseDataSource() datasource.DataSource { return &databaseDataSource{} }

type databaseDataModel struct {
	ID          types.String `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Environment types.String `tfsdk:"environment"`
	Name        types.String `tfsdk:"name"`
	Credentials types.Bool   `tfsdk:"credentials"`
	Kind        types.String `tfsdk:"kind"`
	Version     types.String `tfsdk:"version"`
	Replicas    types.Int64  `tfsdk:"replicas"`
	Status      types.String `tfsdk:"status"`
	Running     types.Int64  `tfsdk:"running"`
	Node        types.String `tfsdk:"node"`
	LinkedApps  types.List   `tfsdk:"linked_apps"`
	Host        types.String `tfsdk:"host"`
	Port        types.Int64  `tfsdk:"port"`
	URL         types.String `tfsdk:"url"`
}

func (d *databaseDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_addon"
}

func (d *databaseDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An existing add-on: a database or service (postgres, mysql, redis, s3, ...). Set id, or project, environment and name. " +
			"host, port and url come from the credentials endpoint, which needs a deployer token of the project (with the addons scope if the token is limited to scopes); " +
			"without it they are null and the read warns.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Optional: true, Computed: true, Description: "<project>--<environment>--<name>."},
			"project":     schema.StringAttribute{Optional: true, Computed: true},
			"environment": schema.StringAttribute{Optional: true, Computed: true},
			"name":        schema.StringAttribute{Optional: true, Computed: true},
			"credentials": schema.BoolAttribute{Optional: true, Description: "Read host, port and url through the credentials endpoint. Default true; false skips it (no warning for a viewer token)."},
			"kind":        schema.StringAttribute{Computed: true},
			"version":     schema.StringAttribute{Computed: true},
			"replicas":    schema.Int64Attribute{Computed: true, Description: "Replicas besides the primary."},
			"status":      schema.StringAttribute{Computed: true, Description: "The Nomad job's status, or missing / restoring / failed."},
			"running":     schema.Int64Attribute{Computed: true, Description: "Database servers running."},
			"node":        schema.StringAttribute{Computed: true, Description: "The node with the data volume."},
			"linked_apps": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "IDs of the apps linked to it, sorted."},
			"host":        schema.StringAttribute{Computed: true, Description: "Cluster-internal address of the running primary; null while it does not run or without credentials."},
			"port":        schema.Int64Attribute{Computed: true},
			"url":         schema.StringAttribute{Computed: true, Sensitive: true, Description: "Connection URL with the password (cluster-internal); null while it does not run or without credentials."},
		},
	}
}

func (d *databaseDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *databaseDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m databaseDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, ok := resourceID(m.ID, m.Project, m.Environment, m.Name, &resp.Diagnostics)
	if !ok {
		return
	}
	var out struct {
		DB struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Project     string `json:"project"`
			Environment string `json:"environment"`
			Kind        string `json:"kind"`
			Version     string `json:"version"`
			Replicas    int64  `json:"replicas"`
		} `json:"addon"`
		Summary    apiDBSummary `json:"summary"`
		LinkedApps []string     `json:"linked_apps"`
	}
	err := d.c.do(ctx, "GET", "/api/addons/"+url.PathEscape(id), nil, &out)
	if errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("database not found", "No database "+id+" (or the token does not see it).")
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read database", err.Error())
		return
	}
	db := out.DB
	m.ID, m.Project, m.Environment, m.Name = types.StringValue(db.ID), types.StringValue(db.Project), types.StringValue(db.Environment), types.StringValue(db.Name)
	m.Kind, m.Version, m.Replicas = types.StringValue(db.Kind), types.StringValue(db.Version), types.Int64Value(db.Replicas)
	m.Status, m.Running, m.Node = types.StringValue(out.Summary.Status), types.Int64Value(out.Summary.Running), types.StringValue(out.Summary.Node)
	linked := append([]string{}, out.LinkedApps...)
	sort.Strings(linked)
	m.LinkedApps = stringList(linked)
	m.Host, m.Port, m.URL = types.StringNull(), types.Int64Null(), types.StringNull()

	if m.Credentials.IsNull() || m.Credentials.ValueBool() {
		var cred map[string]string
		err := d.c.do(ctx, "GET", "/api/addons/"+url.PathEscape(id)+"/credentials", nil, &cred)
		switch {
		case isDenied(err):
			resp.Diagnostics.AddWarning("database credentials not readable",
				"The token may not read the credentials of "+id+" (it needs the deployer role in the project, and the db scope if the token is limited to scopes), so host, port and url are null. Set credentials = false to skip them. "+err.Error())
		case err != nil:
			resp.Diagnostics.AddError("read database credentials", err.Error())
			return
		default:
			if host, port, err := net.SplitHostPort(cred["address"]); err == nil {
				m.Host = types.StringValue(host)
				if p, err := strconv.ParseInt(port, 10, 64); err == nil {
					m.Port = types.Int64Value(p)
				}
			}
			if u := cred["url"]; u != "" {
				m.URL = types.StringValue(u)
			}
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
