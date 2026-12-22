package provider

import (
	"context"
	"errors"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// GitOps: a project follows a flotila.yaml in a repository (or at a URL).
type gitopsResource struct{ c *client }

func newGitOpsResource() resource.Resource { return &gitopsResource{} }

type gitopsModel struct {
	ID         types.String `tfsdk:"id"`
	Project    types.String `tfsdk:"project"`
	Repo       types.String `tfsdk:"repo"`
	Branch     types.String `tfsdk:"branch"`
	Path       types.String `tfsdk:"path"`
	GitHub     types.String `tfsdk:"github"`
	Git        types.String `tfsdk:"git"`
	URL        types.String `tfsdk:"url"`
	Mode       types.String `tfsdk:"mode"`
	Role       types.String `tfsdk:"role"`
	SelfHeal   types.Bool   `tfsdk:"self_heal"`
	Prune      types.Bool   `tfsdk:"prune"`
	Interval   types.String `tfsdk:"interval"`
	Paused     types.Bool   `tfsdk:"paused"`
	PRComments types.Bool   `tfsdk:"pr_comments"`
}

type apiGitOpsConfig struct {
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Path       string `json:"path,omitempty"`
	GitHub     string `json:"github,omitempty"`
	Git        string `json:"git,omitempty"`
	URL        string `json:"url,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Role       string `json:"role,omitempty"`
	SelfHeal   bool   `json:"self_heal,omitempty"`
	Prune      bool   `json:"prune,omitempty"`
	Interval   string `json:"interval,omitempty"`
	Paused     bool   `json:"paused,omitempty"`
	PRComments *bool  `json:"pr_comments,omitempty"`
}

type apiGitOps struct {
	Project string           `json:"project"`
	Config  *apiGitOpsConfig `json:"config"`
}

func (r *gitopsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_gitops"
}

func (r *gitopsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Optional: true, Computed: true, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "GitOps: the project follows a flotila.yaml in a repository of a GitHub App or GitLab/Gitea connection (pushes sync at once) or at a URL, planned against the project and, in mode apply, applied (docs: GitOps). One per project; needs the admin role in it. Deleting it stops following the file; what was applied stays.",
		Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}, Description: "The project."},
			"project": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"repo":    schema.StringAttribute{Optional: true, Description: "The repository's https URL (with github or git)."},
			"branch":  computed("Branch to follow (default main)."),
			"path":    computed("The file in the repository (default flotila.yaml)."),
			"github":  schema.StringAttribute{Optional: true, Description: "A GitHub App connection that reads repo."},
			"git":     schema.StringAttribute{Optional: true, Description: "A GitLab or Gitea connection that reads repo."},
			"url":     schema.StringAttribute{Optional: true, Description: "The file's http(s) URL, instead of a repository."},
			"mode":    computed("plan (default: report drift) or apply (apply each new version of the file)."),
			"role":    computed("deployer (default: protected environments wait for approvals) or admin."),
			"self_heal": schema.BoolAttribute{Optional: true, Computed: true,
				Description: "Mode apply: also apply the file when the project drifted from it."},
			"prune":    schema.BoolAttribute{Optional: true, Computed: true, Description: "Delete what the file does not name, in the environments it names."},
			"interval": computed("Check interval besides pushes, 1m-24h (default 5m)."),
			"paused":   schema.BoolAttribute{Optional: true, Computed: true, Description: "Stop checking."},
			"pr_comments": schema.BoolAttribute{Optional: true, Computed: true,
				Description: "Pull/merge requests that change the file get its plan as a comment (updated on each push) and the commit status flotila/plan/<project>. Default true for a repository; not with url."},
		},
	}
}

func (r *gitopsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func gitopsPath(project string) string { return "/api/projects/" + url.PathEscape(project) + "/gitops" }

func (r *gitopsResource) fill(g *apiGitOps, m *gitopsModel) {
	c := g.Config
	m.ID, m.Project = types.StringValue(g.Project), types.StringValue(g.Project)
	m.Repo, m.GitHub, m.Git, m.URL = optString(c.Repo, m.Repo), optString(c.GitHub, m.GitHub), optString(c.Git, m.Git), optString(c.URL, m.URL)
	m.Branch, m.Path = types.StringValue(c.Branch), types.StringValue(c.Path)
	m.Mode, m.Role, m.Interval = types.StringValue(c.Mode), types.StringValue(c.Role), types.StringValue(c.Interval)
	m.SelfHeal, m.Prune, m.Paused = types.BoolValue(c.SelfHeal), types.BoolValue(c.Prune), types.BoolValue(c.Paused)
	m.PRComments = types.BoolValue(c.URL == "" && (c.PRComments == nil || *c.PRComments))
}

func (r *gitopsResource) write(ctx context.Context, m *gitopsModel) error {
	body := apiGitOpsConfig{Repo: m.Repo.ValueString(), Branch: m.Branch.ValueString(), Path: m.Path.ValueString(), GitHub: m.GitHub.ValueString(),
		Git: m.Git.ValueString(), URL: m.URL.ValueString(), Mode: m.Mode.ValueString(), Role: m.Role.ValueString(), Interval: m.Interval.ValueString(),
		SelfHeal: m.SelfHeal.ValueBool(), Prune: m.Prune.ValueBool(), Paused: m.Paused.ValueBool()}
	if !m.PRComments.IsNull() && !m.PRComments.IsUnknown() {
		v := m.PRComments.ValueBool()
		body.PRComments = &v
	}
	var g apiGitOps
	if err := r.c.do(ctx, "PUT", gitopsPath(m.Project.ValueString()), body, &g); err != nil {
		return err
	}
	r.fill(&g, m)
	return nil
}

func (r *gitopsResource) read(ctx context.Context, m *gitopsModel) error {
	var g apiGitOps
	if err := r.c.do(ctx, "GET", gitopsPath(m.ID.ValueString()), nil, &g); err != nil {
		return err
	}
	if g.Config == nil {
		return errNotFound
	}
	r.fill(&g, m)
	return nil
}

func (r *gitopsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m gitopsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create gitops", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *gitopsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m gitopsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read gitops", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *gitopsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m gitopsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update gitops", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *gitopsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m gitopsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", gitopsPath(m.Project.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete gitops", err.Error())
	}
}

// ImportState takes the project.
func (r *gitopsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	m := gitopsModel{ID: types.StringValue(req.ID), Repo: types.StringNull(), GitHub: types.StringNull(), Git: types.StringNull(), URL: types.StringNull()}
	if err := r.read(ctx, &m); err != nil {
		resp.Diagnostics.AddError("import gitops", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
