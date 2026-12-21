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

// Deploy hook: a secret URL that deploys one app. The token exists only
// in the create answer, so it lives in the state (sensitive); changing
// the name replaces the hook (a new URL). Tags and the signing secret
// change in place (PATCH); the secret is never read back.
type deployHookResource struct{ c *client }

func newDeployHookResource() resource.Resource { return &deployHookResource{} }

type deployHookModel struct {
	ID     types.String `tfsdk:"id"`
	App    types.String `tfsdk:"app"`
	Name   types.String `tfsdk:"name"`
	URL    types.String `tfsdk:"url"`
	Token  types.String `tfsdk:"token"`
	Tags   types.List   `tfsdk:"tags"`
	Secret types.String `tfsdk:"secret"`
}

type apiDeployHook struct {
	ID     string   `json:"id"`
	App    string   `json:"app"`
	Name   string   `json:"name"`
	Tags   []string `json:"tags"`
	Signed bool     `json:"signed"`
}

func (r *deployHookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deploy_hook"
}

func (r *deployHookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		Description: "A deploy hook: a secret URL that deploys an app when POSTed to (an image app: ?tag= sets its image tag, without one it is redeployed; a git app builds its branch or ?ref=) or that a registry's push webhook calls (Docker Hub, GitHub package events, Harbor, Quay, a generic {image, tag}): the pushed tag deploys when the repository is the app's image. Calls go through approvals, freezes and policies as hook:<app>/<name>. Needs the deployer role in the app's project. The token is known only at creation: an imported hook has none.",
		Attributes: map[string]schema.Attribute{
			"id":     schema.StringAttribute{Computed: true, PlanModifiers: keep, Description: "app/name"},
			"app":    schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "The app's ID (project--environment--name)."},
			"name":   schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Lowercase letters, digits and dashes, unique per app."},
			"url":    schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep, Description: "The URL to POST to (flotila's public URL, else the path)."},
			"token":  schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep, Description: "The hook's secret token."},
			"tags":   schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Globs (like v* or 1.*.*) a deployed tag must match, at most 10; a registry push of another tag is ignored, a call with ?tag= refused. Unset: any tag."},
			"secret": schema.StringAttribute{Optional: true, Sensitive: true, Description: "A signing secret (16-256 characters without spaces): every call must then carry X-Hub-Signature-256 (an HMAC-SHA256 of the body, GitHub's webhook secret) or the secret as its Authorization header (Harbor's auth header, optionally Bearer). Never read back: a change made outside Terraform is not detected."},
		},
	}
}

func (r *deployHookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func hooksPath(appID string) string { return "/api/apps/" + url.PathEscape(appID) + "/hooks" }

func (r *deployHookResource) read(ctx context.Context, m *deployHookModel) error {
	appID, name, ok := strings.Cut(m.ID.ValueString(), "/")
	if !ok {
		return fmt.Errorf("deploy hook ID %q: want app/name", m.ID.ValueString())
	}
	var list []apiDeployHook
	if err := r.c.do(ctx, "GET", hooksPath(appID), nil, &list); err != nil {
		return err
	}
	for _, h := range list {
		if h.Name == name {
			m.App, m.Name = types.StringValue(h.App), types.StringValue(h.Name)
			m.Tags = listOf(h.Tags, m.Tags)
			if !h.Signed {
				m.Secret = types.StringNull()
			}
			return nil
		}
	}
	return errNotFound
}

func (r *deployHookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m deployHookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out struct {
		Hook  apiDeployHook `json:"hook"`
		Token string        `json:"token"`
		URL   string        `json:"url"`
	}
	body := map[string]any{"name": m.Name.ValueString(), "tags": strList(ctx, m.Tags)}
	if s := m.Secret.ValueString(); s != "" {
		body["secret"] = s
	}
	if err := r.c.do(ctx, "POST", hooksPath(m.App.ValueString()), body, &out); err != nil {
		resp.Diagnostics.AddError("create deploy hook", err.Error())
		return
	}
	u := out.URL
	if strings.HasPrefix(u, "/") {
		u = strings.TrimRight(r.c.base, "/") + u
	}
	m.ID = types.StringValue(out.Hook.App + "/" + out.Hook.Name)
	m.URL, m.Token = types.StringValue(u), types.StringValue(out.Token)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *deployHookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m deployHookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read deploy hook", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update changes tags and the secret in place (app and name replace).
func (r *deployHookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m deployHookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tags := strList(ctx, m.Tags)
	if tags == nil {
		tags = []string{}
	}
	body := map[string]any{"tags": tags, "secret": m.Secret.ValueString()}
	if err := r.c.do(ctx, "PATCH", hooksPath(m.App.ValueString())+"/"+url.PathEscape(m.Name.ValueString()), body, nil); err != nil {
		resp.Diagnostics.AddError("update deploy hook", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *deployHookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m deployHookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.do(ctx, "DELETE", hooksPath(m.App.ValueString())+"/"+url.PathEscape(m.Name.ValueString()), nil, nil)
	if err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete deploy hook", err.Error())
	}
}

// ImportState takes app/name (the token stays unknown: create a new hook
// to get one).
func (r *deployHookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	m := deployHookModel{ID: types.StringValue(req.ID), URL: types.StringNull(), Token: types.StringNull(), Tags: types.ListNull(types.StringType), Secret: types.StringNull()}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import deploy hook", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
