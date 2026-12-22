// Package provider implements the flotila Terraform provider.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func New(version string) func() provider.Provider {
	return func() provider.Provider { return &flotilaProvider{version: version} }
}

type flotilaProvider struct{ version string }

type providerModel struct {
	URL      types.String `tfsdk:"url"`
	Token    types.String `tfsdk:"token"`
	Insecure types.Bool   `tfsdk:"insecure"`
}

func (p *flotilaProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "flotila"
	resp.Version = p.version
}

func (p *flotilaProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage flotila projects, databases, apps and image watches.",
		Attributes: map[string]schema.Attribute{
			"url":      schema.StringAttribute{Optional: true, Description: "flotila URL, e.g. https://admin.example.com. Default: FLOTILA_URL."},
			"token":    schema.StringAttribute{Optional: true, Sensitive: true, Description: "API token. Default: FLOTILA_TOKEN."},
			"insecure": schema.BoolAttribute{Optional: true, Description: "Skip TLS verification (tests only). Default: FLOTILA_INSECURE=true."},
		},
	}
}

func (p *flotilaProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	url, token := os.Getenv("FLOTILA_URL"), os.Getenv("FLOTILA_TOKEN")
	insecure := os.Getenv("FLOTILA_INSECURE") == "true"
	if !m.URL.IsNull() && !m.URL.IsUnknown() {
		url = m.URL.ValueString()
	}
	if !m.Token.IsNull() && !m.Token.IsUnknown() {
		token = m.Token.ValueString()
	}
	if !m.Insecure.IsNull() && !m.Insecure.IsUnknown() {
		insecure = m.Insecure.ValueBool()
	}
	if url == "" {
		resp.Diagnostics.AddError("flotila URL missing", "Set url in the provider block or FLOTILA_URL.")
		return
	}
	c := newClient(url, token, insecure)
	resp.ResourceData, resp.DataSourceData = c, c
}

func (p *flotilaProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{newProjectResource, newDatabaseResource, newAppResource, newWatchResource, newCloudResource, newGroupResource, newEnvGroupResource, newCITrustResource, newLogDrainResource, newGitOpsResource, newDeployHookResource, newDatabaseUserResource}
}

func (p *flotilaProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newProjectDataSource, newEnvironmentDataSource, newAppDataSource, newAppsDataSource, newDatabaseDataSource}
}

// clientFrom is the Configure step shared by the resources.
func clientFrom(data any, diags interface{ AddError(string, string) }) *client {
	if data == nil {
		return nil // provider not configured yet (validation)
	}
	c, ok := data.(*client)
	if !ok {
		diags.AddError("internal error", "unexpected provider data")
	}
	return c
}
