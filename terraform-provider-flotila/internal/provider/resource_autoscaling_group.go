package provider

import (
	"context"
	"errors"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Cluster autoscaling group. The desired node count is the autoscaler's:
// Terraform sets min and max and leaves desired alone.
type groupResource struct{ c *client }

func newGroupResource() resource.Resource { return &groupResource{} }

type groupModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Enabled         types.Bool   `tfsdk:"enabled"`
	NodePool        types.String `tfsdk:"node_pool"`
	Cloud           types.String `tfsdk:"cloud"`
	ServerTypes     types.List   `tfsdk:"server_types"`
	Location        types.String `tfsdk:"location"`
	Image           types.String `tfsdk:"image"`
	Network         types.String `tfsdk:"network"`
	Firewalls       types.List   `tfsdk:"firewalls"`
	SSHKeys         types.List   `tfsdk:"ssh_keys"`
	Min             types.Int64  `tfsdk:"min"`
	Max             types.Int64  `tfsdk:"max"`
	ScaleUpCPU      types.Int64  `tfsdk:"scale_up_cpu"`
	ScaleUpMemory   types.Int64  `tfsdk:"scale_up_memory"`
	ScaleDownCPU    types.Int64  `tfsdk:"scale_down_cpu"`
	ScaleDownMemory types.Int64  `tfsdk:"scale_down_memory"`
	Cooldown        types.Int64  `tfsdk:"cooldown_seconds"`
	DrainDeadline   types.Int64  `tfsdk:"drain_deadline_seconds"`
	AllowVolumes    types.Bool   `tfsdk:"allow_volumes"`
	BootstrapArgs   types.String `tfsdk:"bootstrap_args"`
	DigitalOcean    *doModel     `tfsdk:"digitalocean"`
}

// doModel is a group's DigitalOcean droplets (instead of the Hetzner
// attributes).
type doModel struct {
	Sizes   types.List   `tfsdk:"sizes"`
	Region  types.String `tfsdk:"region"`
	Image   types.String `tfsdk:"image"`
	VPC     types.String `tfsdk:"vpc"`
	Tags    types.List   `tfsdk:"tags"`
	SSHKeys types.List   `tfsdk:"ssh_keys"`
}

type apiDO struct {
	Sizes   []string `json:"sizes"`
	Region  string   `json:"region"`
	Image   string   `json:"image"`
	VPC     string   `json:"vpc"`
	Tags    []string `json:"tags"`
	SSHKeys []string `json:"ssh_keys"`
}

type apiGroup struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	NodePool string `json:"node_pool"`
	Cloud    string `json:"cloud"`
	Hetzner  struct {
		ServerTypes []string `json:"server_types"`
		Location    string   `json:"location"`
		Image       string   `json:"image"`
		Network     string   `json:"network"`
		Firewalls   []string `json:"firewalls"`
		SSHKeys     []string `json:"ssh_keys"`
	} `json:"hetzner"`
	DigitalOcean    *apiDO `json:"digitalocean"`
	Min             int64  `json:"min"`
	Max             int64  `json:"max"`
	Desired         int64  `json:"desired"`
	ScaleUpCPU      int64  `json:"scale_up_cpu"`
	ScaleUpMemory   int64  `json:"scale_up_memory"`
	ScaleDownCPU    int64  `json:"scale_down_cpu"`
	ScaleDownMemory int64  `json:"scale_down_memory"`
	Cooldown        int64  `json:"cooldown_seconds"`
	DrainDeadline   int64  `json:"drain_deadline_seconds"`
	AllowVolumes    bool   `json:"allow_volumes"`
	BootstrapArgs   string `json:"bootstrap_args"`
}

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_autoscaling_group"
}

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	pct := func(d int64, desc string) schema.Int64Attribute {
		return schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(d), Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "Adds between min and max Hetzner Cloud servers or DigitalOcean droplets to a Nomad node pool by its load (cluster autoscaling). " +
			"A Hetzner group sets server_types, location and network; a DigitalOcean group sets the digitalocean block instead.",
		Attributes: map[string]schema.Attribute{
			"id":        schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":      schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"enabled":   schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
			"node_pool": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("default")},
			"cloud": schema.StringAttribute{Required: true,
				Description: "Name of the flotila_cloud_account (Hetzner Cloud project or DigitalOcean team) the servers are made in."},
			"server_types":           schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Hetzner: tried in order, e.g. [\"cpx32\", \"cpx42\"]."},
			"location":               schema.StringAttribute{Optional: true, Description: "Hetzner: e.g. nbg1, fsn1, hel1."},
			"image":                  schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("ubuntu-24.04"), Description: "Hetzner: system image name or snapshot ID."},
			"network":                schema.StringAttribute{Optional: true, Description: "Hetzner: ID of the cluster's private network."},
			"firewalls":              schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Hetzner firewall IDs."},
			"ssh_keys":               schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Hetzner SSH key names or IDs."},
			"min":                    schema.Int64Attribute{Required: true, Description: "Fewest servers the group keeps. Nodes you added to the pool yourself are not counted (flotila v0.90.0 and newer)."},
			"max":                    schema.Int64Attribute{Required: true, Description: "Most servers the group makes."},
			"scale_up_cpu":           pct(80, "Reserved CPU % at which a node is added."),
			"scale_up_memory":        pct(75, "Reserved memory % at which a node is added."),
			"scale_down_cpu":         pct(25, "Reserved CPU % at or below which (with memory) a node is removed."),
			"scale_down_memory":      pct(25, "Reserved memory % at or below which (with CPU) a node is removed."),
			"cooldown_seconds":       pct(300, "Seconds between changes."),
			"drain_deadline_seconds": pct(600, "Drain deadline of a node being removed."),
			"allow_volumes": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				Description: "Let new databases and volumes go to the group's servers. A server that holds data is never removed."},
			"bootstrap_args": schema.StringAttribute{Optional: true, Description: "More bootstrap.sh flags for new nodes."},
			"digitalocean": schema.SingleNestedAttribute{Optional: true,
				Description: "DigitalOcean droplets (for a cloud account of provider digitalocean). Droplets get the tags flotila-autoscaling and flotila-group:<name>; only those are ever deleted.",
				Attributes: map[string]schema.Attribute{
					"sizes":    schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "Size slugs tried in order, e.g. [\"s-4vcpu-8gb\"]."},
					"region":   schema.StringAttribute{Required: true, Description: "Region slug, e.g. fra1."},
					"image":    schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("ubuntu-24-04-x64"), Description: "Distribution slug or snapshot ID."},
					"vpc":      schema.StringAttribute{Required: true, Description: "UUID of the cluster's VPC (in the region)."},
					"tags":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "More droplet tags, e.g. one a cloud firewall applies to (not starting with flotila)."},
					"ssh_keys": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "SSH key IDs or fingerprints."},
				}},
		},
	}
}

func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *groupResource) write(ctx context.Context, m *groupModel) error {
	b := map[string]any{
		"enabled": m.Enabled.ValueBool(), "node_pool": m.NodePool.ValueString(), "cloud": m.Cloud.ValueString(),
		"min": m.Min.ValueInt64(), "max": m.Max.ValueInt64(),
		"scale_up_cpu": m.ScaleUpCPU.ValueInt64(), "scale_up_memory": m.ScaleUpMemory.ValueInt64(),
		"scale_down_cpu": m.ScaleDownCPU.ValueInt64(), "scale_down_memory": m.ScaleDownMemory.ValueInt64(),
		"cooldown_seconds": m.Cooldown.ValueInt64(), "drain_deadline_seconds": m.DrainDeadline.ValueInt64(), "allow_volumes": m.AllowVolumes.ValueBool(),
		"bootstrap_args": m.BootstrapArgs.ValueString(),
	}
	if d := m.DigitalOcean; d != nil {
		b["digitalocean"] = map[string]any{
			"sizes": strList(ctx, d.Sizes), "region": d.Region.ValueString(), "image": d.Image.ValueString(),
			"vpc": d.VPC.ValueString(), "tags": strList(ctx, d.Tags), "ssh_keys": strList(ctx, d.SSHKeys),
		}
	} else {
		b["hetzner"] = map[string]any{
			"server_types": strList(ctx, m.ServerTypes), "location": m.Location.ValueString(), "image": m.Image.ValueString(),
			"network": m.Network.ValueString(), "firewalls": strList(ctx, m.Firewalls), "ssh_keys": strList(ctx, m.SSHKeys),
		}
	}
	// Keep the autoscaler's desired count, moved into the new range.
	var cur apiGroup
	if err := r.c.do(ctx, "GET", "/api/autoscaling/"+url.PathEscape(m.Name.ValueString()), nil, &cur); err == nil {
		b["desired"] = max(m.Min.ValueInt64(), min(cur.Desired, m.Max.ValueInt64()))
	} else if !errors.Is(err, errNotFound) {
		return err
	}
	if err := r.c.do(ctx, "PUT", "/api/autoscaling/"+url.PathEscape(m.Name.ValueString()), b, nil); err != nil {
		return err
	}
	return r.read(ctx, m.Name.ValueString(), m)
}

func (r *groupResource) read(ctx context.Context, name string, m *groupModel) error {
	var g apiGroup
	if err := r.c.do(ctx, "GET", "/api/autoscaling/"+url.PathEscape(name), nil, &g); err != nil {
		return err
	}
	m.ID, m.Name = types.StringValue(g.Name), types.StringValue(g.Name)
	m.Enabled, m.NodePool, m.Cloud = types.BoolValue(g.Enabled), types.StringValue(g.NodePool), types.StringValue(g.Cloud)
	if d := g.DigitalOcean; d != nil {
		// The Hetzner attributes stay as configured (empty but the image's
		// default).
		prior := m.DigitalOcean
		if prior == nil {
			prior = &doModel{Sizes: types.ListNull(types.StringType), Tags: types.ListNull(types.StringType), SSHKeys: types.ListNull(types.StringType)}
		}
		m.DigitalOcean = &doModel{Sizes: listOf(d.Sizes, prior.Sizes), Region: types.StringValue(d.Region), Image: types.StringValue(d.Image),
			VPC: types.StringValue(d.VPC), Tags: listOf(d.Tags, prior.Tags), SSHKeys: listOf(d.SSHKeys, prior.SSHKeys)}
		if m.Image.IsNull() || m.Image.IsUnknown() {
			m.Image = types.StringValue("ubuntu-24.04")
		}
		m.ServerTypes, m.Firewalls, m.SSHKeys = listOf(nil, m.ServerTypes), listOf(nil, m.Firewalls), listOf(nil, m.SSHKeys)
		m.Location, m.Network = optString("", m.Location), optString("", m.Network)
	} else {
		m.DigitalOcean = nil
		m.ServerTypes = listOf(g.Hetzner.ServerTypes, m.ServerTypes)
		m.Location, m.Image, m.Network = types.StringValue(g.Hetzner.Location), types.StringValue(g.Hetzner.Image), types.StringValue(g.Hetzner.Network)
		m.Firewalls, m.SSHKeys = listOf(g.Hetzner.Firewalls, m.Firewalls), listOf(g.Hetzner.SSHKeys, m.SSHKeys)
	}
	m.Min, m.Max = types.Int64Value(g.Min), types.Int64Value(g.Max)
	m.ScaleUpCPU, m.ScaleUpMemory = types.Int64Value(g.ScaleUpCPU), types.Int64Value(g.ScaleUpMemory)
	m.ScaleDownCPU, m.ScaleDownMemory = types.Int64Value(g.ScaleDownCPU), types.Int64Value(g.ScaleDownMemory)
	m.Cooldown, m.DrainDeadline = types.Int64Value(g.Cooldown), types.Int64Value(g.DrainDeadline)
	m.AllowVolumes = types.BoolValue(g.AllowVolumes)
	m.BootstrapArgs = optString(g.BootstrapArgs, m.BootstrapArgs)
	return nil
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("create autoscaling group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.read(ctx, m.ID.ValueString(), &m)
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read autoscaling group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("update autoscaling group", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete fails while the group still has servers (set min and max to 0
// first and apply, then remove the resource once they are gone).
func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/autoscaling/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete autoscaling group", err.Error())
	}
}

func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

var _ resource.ResourceWithValidateConfig = (*groupResource)(nil)

// ValidateConfig: a Hetzner group (no digitalocean block) still needs
// server_types, location and network, as when they were required; a
// DigitalOcean group sets none of the Hetzner attributes.
func (r *groupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var do types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("digitalocean"), &do)...)
	if resp.Diagnostics.HasError() || do.IsUnknown() {
		return
	}
	for _, a := range []string{"server_types", "location", "network", "firewalls", "ssh_keys"} {
		var v attr.Value
		var d diag.Diagnostics
		if a == "location" || a == "network" {
			var s types.String
			d = req.Config.GetAttribute(ctx, path.Root(a), &s)
			v = s
		} else {
			var l types.List
			d = req.Config.GetAttribute(ctx, path.Root(a), &l)
			v = l
		}
		if resp.Diagnostics.Append(d...); d.HasError() {
			return
		}
		if v.IsUnknown() {
			continue
		}
		switch {
		case !do.IsNull() && !v.IsNull():
			resp.Diagnostics.AddAttributeError(path.Root(a), "Hetzner attribute in a DigitalOcean group",
				a+" is for Hetzner Cloud groups; a group with the digitalocean block describes its droplets there.")
		case do.IsNull() && v.IsNull() && (a == "server_types" || a == "location" || a == "network"):
			resp.Diagnostics.AddAttributeError(path.Root(a), "Missing required argument",
				a+" is required for a Hetzner Cloud group (or set the digitalocean block for DigitalOcean droplets).")
		}
	}
}
