package provider

import (
	"context"
	"errors"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Cloud account: the API token of a Hetzner Cloud project or a
// DigitalOcean team, which
// autoscaling groups name. flotila never returns the token.
type cloudResource struct{ c *client }

func newCloudResource() resource.Resource { return &cloudResource{} }

type cloudModel struct {
	ID       types.String `tfsdk:"id"`
	Name     types.String `tfsdk:"name"`
	Provider types.String `tfsdk:"provider_name"`
	Token    types.String `tfsdk:"token"`
}

func (r *cloudResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_account"
}

func (r *cloudResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "API token of a cloud project (Hetzner Cloud) or team (DigitalOcean) that autoscaling groups make servers in.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, PlanModifiers: replace},
			"provider_name": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("hetzner"),
				PlanModifiers: replace, Description: "hetzner or digitalocean."},
			"token": schema.StringAttribute{Required: true, Sensitive: true,
				Description: "API token (read & write). Checked with the provider; write-only: flotila never returns it."},
		},
	}
}

func (r *cloudResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *cloudResource) write(ctx context.Context, m *cloudModel) error {
	b := map[string]any{"provider": m.Provider.ValueString(), "token": m.Token.ValueString()}
	if err := r.c.do(ctx, "PUT", "/api/clouds/"+url.PathEscape(m.Name.ValueString()), b, nil); err != nil {
		return err
	}
	m.ID = m.Name
	return nil
}

func (r *cloudResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m cloudModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create cloud account", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *cloudResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m cloudModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var c struct {
		Name     string `json:"name"`
		Provider string `json:"provider"`
	}
	err := r.c.do(ctx, "GET", "/api/clouds/"+url.PathEscape(m.ID.ValueString()), nil, &c)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read cloud account", err.Error())
		return
	}
	m.Name, m.Provider = types.StringValue(c.Name), types.StringValue(c.Provider)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...) // token: kept from state
}

func (r *cloudResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m cloudModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update cloud account", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete fails while an autoscaling group uses the account.
func (r *cloudResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m cloudModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/clouds/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete cloud account", err.Error())
	}
}

// ImportState: the token is not readable, so set it in the configuration
// (the next apply stores it again).
func (r *cloudResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}
