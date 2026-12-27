package provider

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// CI trust rule: a project accepts a CI system's OIDC ID tokens whose
// claims match, exchanged for short-lived tokens (keyless CI deploys).
type ciTrustResource struct{ c *client }

func newCITrustResource() resource.Resource { return &ciTrustResource{} }

type ciTrustModel struct {
	ID       types.String `tfsdk:"id"`
	Project  types.String `tfsdk:"project"`
	Name     types.String `tfsdk:"name"`
	Issuer   types.String `tfsdk:"issuer"`
	Audience types.String `tfsdk:"audience"`
	Claims   types.Map    `tfsdk:"claims"`
	Role     types.String `tfsdk:"role"`
	TTL      types.Int64  `tfsdk:"ttl_minutes"`
	AllowIPs types.List   `tfsdk:"allow_ips"`
	Scopes   types.List   `tfsdk:"scopes"`
}

type apiCITrust struct {
	Name     string            `json:"name"`
	Project  string            `json:"project"`
	Issuer   string            `json:"issuer"`
	Audience string            `json:"audience"`
	Claims   map[string]string `json:"claims"`
	Role     string            `json:"role"`
	TTL      int64             `json:"ttl_minutes"`
	AllowIPs []string          `json:"allow_ips"`
	Scopes   []string          `json:"scopes"`
}

func (r *ciTrustResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ci_trust"
}

func (r *ciTrustResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A CI trust rule: jobs of a CI system (GitHub Actions, GitLab CI, any OIDC issuer) whose ID token matches the claims get a short-lived token for the project, so pipelines deploy without a stored API token. Needs the admin role in the project; deleting the rule revokes the tokens it gave.",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}, Description: "project/name"},
			"project": schema.StringAttribute{Required: true, PlanModifiers: replace},
			"name":    schema.StringAttribute{Required: true, PlanModifiers: replace},
			"issuer":  schema.StringAttribute{Required: true, Description: "github, gitlab, or the issuer's https URL (e.g. a self-hosted GitLab)."},
			"audience": schema.StringAttribute{Optional: true, Computed: true,
				Description: "The aud the CI requests for its token (default flotila)."},
			"claims": schema.MapAttribute{Required: true, ElementType: types.StringType,
				Description: "Claim patterns that must all match (* matches anything), e.g. {repository = \"acme/web\", ref = \"refs/heads/main\"}. One of sub, repository, repository_owner, project_path, namespace_path (or their _id) must be pinned."},
			"role":        schema.StringAttribute{Optional: true, Computed: true, Description: "viewer or deployer (default)."},
			"ttl_minutes": schema.Int64Attribute{Optional: true, Computed: true, Description: "Lifetime of the tokens it gives, 5-60 (default 15)."},
			"allow_ips": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "Up to 20 IPv4/IPv6 CIDR ranges or addresses the exchange and its tokens may be used from (empty: anywhere); requests from elsewhere get 403."},
			"scopes": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "What its tokens are for: read, deploy, env, logs, exec, addons, admin (empty: everything the role allows). read comes with any scope; e.g. [\"deploy\"] deploys but cannot read logs, exec or change env."},
		},
	}
}

func (r *ciTrustResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func ciTrustPath(project, name string) string {
	return "/api/projects/" + url.PathEscape(project) + "/ci-trust/" + url.PathEscape(name)
}

func (r *ciTrustResource) fill(t *apiCITrust, m *ciTrustModel) {
	m.ID = types.StringValue(t.Project + "/" + t.Name)
	m.Project, m.Name = types.StringValue(t.Project), types.StringValue(t.Name)
	// The server stores github/gitlab as their URLs: keep the short form.
	if !(m.Issuer.ValueString() == "github" && t.Issuer == "https://token.actions.githubusercontent.com") &&
		!(m.Issuer.ValueString() == "gitlab" && t.Issuer == "https://gitlab.com") {
		m.Issuer = types.StringValue(t.Issuer)
	}
	m.Audience, m.Role, m.TTL = types.StringValue(t.Audience), types.StringValue(t.Role), types.Int64Value(t.TTL)
	m.Claims = mapOf(t.Claims, m.Claims)
	// The server writes ranges canonically (203.0.113.7 → 203.0.113.7/32,
	// sorted): keep the configured form when it means the same.
	if !slices.Equal(canonicalCIDRs(strList(context.Background(), m.AllowIPs)), t.AllowIPs) {
		m.AllowIPs = listOf(t.AllowIPs, m.AllowIPs)
	}
	if !slices.Equal(canonicalScopes(strList(context.Background(), m.Scopes)), t.Scopes) {
		m.Scopes = listOf(t.Scopes, m.Scopes)
	}
}

// tokenScopes in the order the server stores them.
var tokenScopes = []string{"read", "deploy", "env", "logs", "exec", "addons", "admin"}

// canonicalScopes writes scopes as the server stores them (lower case,
// once each, in tokenScopes order; nil when none).
func canonicalScopes(in []string) []string {
	var out []string
	for _, sc := range tokenScopes {
		for _, v := range in {
			if strings.ToLower(strings.TrimSpace(v)) == sc {
				out = append(out, sc)
				break
			}
		}
	}
	return out
}

// canonicalCIDRs writes ranges as the server stores them.
func canonicalCIDRs(in []string) []string {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if p, err := netip.ParsePrefix(v); err == nil {
			out = append(out, p.Masked().String())
		} else if a, err := netip.ParseAddr(v); err == nil {
			a = a.Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()).String())
		} else {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (r *ciTrustResource) write(ctx context.Context, m *ciTrustModel) error {
	body := map[string]any{"issuer": m.Issuer.ValueString(), "claims": strMap(ctx, m.Claims)}
	if v := strPtr(m.Audience); v != nil && *v != "" {
		body["audience"] = *v
	}
	if v := strPtr(m.Role); v != nil && *v != "" {
		body["role"] = *v
	}
	if v := intPtr(m.TTL); v != nil {
		body["ttl_minutes"] = *v
	}
	body["allow_ips"] = strList(ctx, m.AllowIPs)
	body["scopes"] = strList(ctx, m.Scopes)
	var t apiCITrust
	if err := r.c.do(ctx, "PUT", ciTrustPath(m.Project.ValueString(), m.Name.ValueString()), body, &t); err != nil {
		return err
	}
	r.fill(&t, m)
	return nil
}

func (r *ciTrustResource) read(ctx context.Context, m *ciTrustModel) error {
	project, name, ok := strings.Cut(m.ID.ValueString(), "/")
	if !ok {
		return fmt.Errorf("CI trust ID %q: want project/name", m.ID.ValueString())
	}
	var list []apiCITrust
	if err := r.c.do(ctx, "GET", "/api/projects/"+url.PathEscape(project)+"/ci-trust", nil, &list); err != nil {
		return err
	}
	for i := range list {
		if list[i].Name == name {
			r.fill(&list[i], m)
			return nil
		}
	}
	return errNotFound
}

func (r *ciTrustResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m ciTrustModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create CI trust rule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ciTrustResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m ciTrustModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read CI trust rule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ciTrustResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m ciTrustModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update CI trust rule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ciTrustResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m ciTrustModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", ciTrustPath(m.Project.ValueString(), m.Name.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete CI trust rule", err.Error())
	}
}

// ImportState takes project/name.
func (r *ciTrustResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	m := ciTrustModel{ID: types.StringValue(req.ID), Issuer: types.StringNull(), Claims: types.MapNull(types.StringType)}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import CI trust rule", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
