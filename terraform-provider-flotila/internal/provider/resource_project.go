package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type projectResource struct{ c *client }

func newProjectResource() resource.Resource { return &projectResource{} }

type previewsModel struct {
	From   types.String `tfsdk:"from"`
	Domain types.String `tfsdk:"domain"`
	Max    types.Int64  `tfsdk:"max"`
	// SleepAfter: the previews' web services sleep when idle this long.
	SleepAfter types.String `tfsdk:"sleep_after"`
	// Data: what each database starts with in a preview.
	Data []previewDataModel `tfsdk:"data"`
	// Branches: glob patterns of branches previewed on push.
	Branches    types.List  `tfsdk:"branches"`
	MaxBranches types.Int64 `tfsdk:"max_branches"`
}

type previewDataModel struct {
	DB      types.String `tfsdk:"addon"`
	Mode    types.String `tfsdk:"mode"`
	MaxAge  types.String `tfsdk:"max_age"`
	App     types.String `tfsdk:"app"`
	Command types.List   `tfsdk:"command"`
	Skip    types.List   `tfsdk:"skip_services"`
}

type apiPreviewData struct {
	DB      string   `json:"addon,omitempty"`
	Mode    string   `json:"mode"`
	MaxAge  string   `json:"max_age,omitempty"`
	App     string   `json:"app,omitempty"`
	Command []string `json:"command,omitempty"`
	Skip    []string `json:"skip_services,omitempty"`
}

type protectedModel struct {
	Environment types.String `tfsdk:"environment"`
	Approvers   types.String `tfsdk:"approvers"`
	Required    types.Int64  `tfsdk:"required"`
}

type freezeModel struct {
	Environments types.List   `tfsdk:"environments"`
	Cron         types.String `tfsdk:"cron"`
	Duration     types.String `tfsdk:"duration"`
	TimeZone     types.String `tfsdk:"time_zone"`
	From         types.String `tfsdk:"from"`
	Until        types.String `tfsdk:"until"`
	Reason       types.String `tfsdk:"reason"`
}

type apiFreeze struct {
	Environments []string `json:"environments,omitempty"`
	Cron         string   `json:"cron,omitempty"`
	Duration     string   `json:"duration,omitempty"`
	TimeZone     string   `json:"time_zone,omitempty"`
	From         string   `json:"from,omitempty"`
	Until        string   `json:"until,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

type policyModel struct {
	Name         types.String          `tfsdk:"name"`
	Environments types.List            `tfsdk:"environments"`
	Mode         types.String          `tfsdk:"mode"`
	Registries   types.List            `tfsdk:"registries"`
	NoLatest     types.Bool            `tfsdk:"no_latest"`
	Digest       types.Bool            `tfsdk:"digest"`
	MinInstances types.Int64           `tfsdk:"min_instances"`
	Verify       types.Bool            `tfsdk:"verify"`
	MaxCPU       types.Int64           `tfsdk:"max_cpu"`
	MaxMemoryMB  types.Int64           `tfsdk:"max_memory_mb"`
	MaxMemMaxMB  types.Int64           `tfsdk:"max_memory_max_mb"`
	Backups      types.Bool            `tfsdk:"backups"`
	Replicas     types.Bool            `tfsdk:"replicas"`
	Capacity     types.Bool            `tfsdk:"capacity"`
	SecretScan   types.String          `tfsdk:"secret_scan"`
	Licenses     *policyLicensesModel  `tfsdk:"licenses"`
	NodePools    types.List            `tfsdk:"node_pools"`
	Container    *policyContainerModel `tfsdk:"container"`
}

type policyContainerModel struct {
	NonRoot         types.Bool `tfsdk:"non_root"`
	ReadOnly        types.Bool `tfsdk:"read_only"`
	NoNewPrivileges types.Bool `tfsdk:"no_new_privileges"`
	CapDropAll      types.Bool `tfsdk:"cap_drop_all"`
}

type apiPolicyContainer struct {
	NonRoot         bool `json:"non_root,omitempty"`
	ReadOnly        bool `json:"read_only,omitempty"`
	NoNewPrivileges bool `json:"no_new_privileges,omitempty"`
	CapDropAll      bool `json:"cap_drop_all,omitempty"`
}

type policyLicensesModel struct {
	Allow   types.List   `tfsdk:"allow"`
	Deny    types.List   `tfsdk:"deny"`
	Missing types.String `tfsdk:"missing"`
}

type apiPolicyLicenses struct {
	Allow   []string `json:"allow,omitempty"`
	Deny    []string `json:"deny,omitempty"`
	Missing string   `json:"missing,omitempty"`
}

type apiPolicy struct {
	Name         string              `json:"name"`
	Environments []string            `json:"environments,omitempty"`
	Mode         string              `json:"mode,omitempty"`
	Registries   []string            `json:"registries,omitempty"`
	NoLatest     bool                `json:"no_latest,omitempty"`
	Digest       bool                `json:"digest,omitempty"`
	MinInstances int64               `json:"min_instances,omitempty"`
	Verify       bool                `json:"verify,omitempty"`
	MaxCPU       int64               `json:"max_cpu,omitempty"`
	MaxMemoryMB  int64               `json:"max_memory_mb,omitempty"`
	MaxMemMaxMB  int64               `json:"max_memory_max_mb,omitempty"`
	Backups      bool                `json:"backups,omitempty"`
	Replicas     bool                `json:"replicas,omitempty"`
	Capacity     bool                `json:"capacity,omitempty"`
	SecretScan   string              `json:"secret_scan,omitempty"`
	Licenses     *apiPolicyLicenses  `json:"licenses,omitempty"`
	NodePools    []string            `json:"node_pools,omitempty"`
	Container    *apiPolicyContainer `json:"container,omitempty"`
}

// optBool: false from the API is null unless the prior value was set.
func optBool(v bool, prior types.Bool) types.Bool {
	if !v && (prior.IsNull() || prior.IsUnknown()) {
		return types.BoolNull()
	}
	return types.BoolValue(v)
}

type signaturesModel struct {
	Require      types.Bool      `tfsdk:"require"`
	Environments types.List      `tfsdk:"environments"`
	SignBuilds   types.Bool      `tfsdk:"sign_builds"`
	Provenance   types.Bool      `tfsdk:"require_provenance"`
	Keys         []keyModel      `tfsdk:"keys"`
	Identities   []identityModel `tfsdk:"identities"`
}

type identityModel struct {
	Issuer  types.String `tfsdk:"issuer"`
	Subject types.String `tfsdk:"subject"`
}

type accessModel struct {
	MaxHours    types.Int64  `tfsdk:"max_hours"`
	Approvers   types.String `tfsdk:"approvers"`
	BreakGlass  types.Bool   `tfsdk:"break_glass"`
	Credentials types.Bool   `tfsdk:"credentials"`
}

type apiAccess struct {
	MaxHours    int64  `json:"max_hours"`
	Approvers   string `json:"approvers,omitempty"`
	BreakGlass  bool   `json:"break_glass,omitempty"`
	Credentials bool   `json:"credentials,omitempty"`
}

type budgetModel struct {
	Monthly      types.Float64 `tfsdk:"monthly"`
	Environments types.Map     `tfsdk:"environments"`
	Basis        types.String  `tfsdk:"basis"`
	Thresholds   types.List    `tfsdk:"thresholds"`
}

type apiBudget struct {
	Monthly      float64            `json:"monthly,omitempty"`
	Environments map[string]float64 `json:"environments,omitempty"`
	Basis        string             `json:"basis,omitempty"`
	Thresholds   []int64            `json:"thresholds,omitempty"`
}

type quotaModel struct {
	CPU       types.Int64 `tfsdk:"cpu"`
	MemoryMB  types.Int64 `tfsdk:"memory_mb"`
	Apps      types.Int64 `tfsdk:"apps"`
	Databases types.Int64 `tfsdk:"addons"`
	Volumes   types.Int64 `tfsdk:"volumes"`
	VolumeGB  types.Int64 `tfsdk:"volume_gb"`
	GPUs      types.Int64 `tfsdk:"gpus"`
}

type apiQuota struct {
	CPU       int64 `json:"cpu,omitempty"`
	MemoryMB  int64 `json:"memory_mb,omitempty"`
	Apps      int64 `json:"apps,omitempty"`
	Databases int64 `json:"addons,omitempty"`
	Volumes   int64 `json:"volumes,omitempty"`
	VolumeGB  int64 `json:"volume_gb,omitempty"`
	GPUs      int64 `json:"gpus,omitempty"`
}

type secretsModel struct {
	MaxAgeDays types.Int64       `tfsdk:"max_age_days"`
	Patterns   types.List        `tfsdk:"patterns"`
	AutoRotate []autoRotateModel `tfsdk:"auto_rotate"`
}

type autoRotateModel struct {
	Patterns     types.List   `tfsdk:"patterns"`
	EveryDays    types.Int64  `tfsdk:"every_days"`
	Environments types.List   `tfsdk:"environments"`
	Format       types.String `tfsdk:"format"`
}

type pipelineModel struct {
	Stages []pipelineStageModel `tfsdk:"stages"`
	Apps   types.List           `tfsdk:"apps"`
	Paused types.Bool           `tfsdk:"paused"`
}

type pipelineStageModel struct {
	Environment types.String  `tfsdk:"environment"`
	Soak        types.String  `tfsdk:"soak"`
	AllowAlerts types.Bool    `tfsdk:"allow_alerts"`
	MaxBurnRate types.Float64 `tfsdk:"max_burn_rate"`
}

type apiPipeline struct {
	Stages []struct {
		Environment string  `json:"environment"`
		Soak        string  `json:"soak,omitempty"`
		AllowAlerts bool    `json:"allow_alerts,omitempty"`
		MaxBurnRate float64 `json:"max_burn_rate,omitempty"`
	} `json:"stages"`
	Apps   []string `json:"apps,omitempty"`
	Paused bool     `json:"paused,omitempty"`
}
type logExclusionModel struct {
	Environment types.String `tfsdk:"environment"`
	App         types.String `tfsdk:"app"`
	Service     types.String `tfsdk:"service"`
	Stream      types.String `tfsdk:"stream"`
	Contains    types.String `tfsdk:"contains"`
	Regex       types.String `tfsdk:"regex"`
	Sample      types.Int64  `tfsdk:"sample"`
	Note        types.String `tfsdk:"note"`
}

type apiLogExclusion struct {
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Service     string `json:"service,omitempty"`
	Stream      string `json:"stream,omitempty"`
	Contains    string `json:"contains,omitempty"`
	Regex       string `json:"regex,omitempty"`
	Sample      int64  `json:"sample,omitempty"`
	Note        string `json:"note,omitempty"`
}

// backupAnomalyModel: the project's backups.anomaly (thresholds of the
// backup_anomaly alert).
type backupAnomalyModel struct {
	ShrinkPercent types.Int64 `tfsdk:"shrink_percent"`
	SlowFactor    types.Int64 `tfsdk:"slow_factor"`
	Failures      types.Int64 `tfsdk:"failures"`
	Off           types.Bool  `tfsdk:"off"`
}

type terminalModel struct {
	RequireRecording types.Bool  `tfsdk:"require_recording"`
	RequireReason    types.Bool  `tfsdk:"require_reason"`
	RequireApproval  types.Bool  `tfsdk:"require_approval"`
	MaxMinutes       types.Int64 `tfsdk:"max_minutes"`
}

type keyModel struct {
	Name      types.String `tfsdk:"name"`
	PublicKey types.String `tfsdk:"public_key"`
}

type apiSignatures struct {
	Require      bool     `json:"require"`
	Environments []string `json:"environments,omitempty"`
	SignBuilds   bool     `json:"sign_builds,omitempty"`
	Provenance   bool     `json:"require_provenance,omitempty"`
	Keys         []struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	} `json:"keys,omitempty"`
	Identities []struct {
		Issuer  string `json:"issuer"`
		Subject string `json:"subject"`
	} `json:"identities,omitempty"`
}

type projectModel struct {
	ID            types.String        `tfsdk:"id"`
	Name          types.String        `tfsdk:"name"`
	Description   types.String        `tfsdk:"description"`
	Environments  types.List          `tfsdk:"environments"`
	Previews      *previewsModel      `tfsdk:"previews"`
	Protected     []protectedModel    `tfsdk:"protected"`
	Freezes       []freezeModel       `tfsdk:"freezes"`
	Signatures    *signaturesModel    `tfsdk:"signatures"`
	Policies      []policyModel       `tfsdk:"policies"`
	Access        *accessModel        `tfsdk:"access"`
	Budget        *budgetModel        `tfsdk:"budget"`
	Terminal      *terminalModel      `tfsdk:"terminal"`
	Quota         *quotaModel         `tfsdk:"quota"`
	Secrets       *secretsModel       `tfsdk:"secrets"`
	TrashDays     types.Int64         `tfsdk:"trash_days"`
	BackupAnomaly *backupAnomalyModel `tfsdk:"backup_anomaly"`
	Pipeline      *pipelineModel      `tfsdk:"pipeline"`
	LogExclusions []logExclusionModel `tfsdk:"log_exclusions"`
	IdleDays      types.Int64         `tfsdk:"idle_days"`
	Costs         *costsModel         `tfsdk:"costs"`
	BuildPool     types.String        `tfsdk:"build_pool"`
	Digest        *digestModel        `tfsdk:"digest"`
	Archived      types.Bool          `tfsdk:"archived"`
}

type apiProject struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Environments []string `json:"environments"`
	Previews     *struct {
		From        string           `json:"from"`
		Domain      string           `json:"domain"`
		Max         int64            `json:"max,omitempty"`
		SleepAfter  string           `json:"sleep_after,omitempty"`
		Data        []apiPreviewData `json:"data,omitempty"`
		Branches    []string         `json:"branches,omitempty"`
		MaxBranches int64            `json:"max_branches,omitempty"`
	} `json:"previews,omitempty"`
	Protected []struct {
		Environment string `json:"environment"`
		Approvers   string `json:"approvers,omitempty"`
		Required    int64  `json:"required,omitempty"`
	} `json:"protected,omitempty"`
	Freezes    []apiFreeze    `json:"freezes,omitempty"`
	Signatures *apiSignatures `json:"signatures,omitempty"`
	Policies   []apiPolicy    `json:"policies,omitempty"`
	Access     *apiAccess     `json:"access,omitempty"`
	Budget     *apiBudget     `json:"budget,omitempty"`
	Quota      *apiQuota      `json:"quota,omitempty"`
	Terminal   *struct {
		RequireRecording bool  `json:"require_recording,omitempty"`
		RequireReason    bool  `json:"require_reason,omitempty"`
		RequireApproval  bool  `json:"require_approval,omitempty"`
		MaxMinutes       int64 `json:"max_minutes,omitempty"`
	} `json:"terminal,omitempty"`
	Secrets *struct {
		MaxAgeDays int64    `json:"max_age_days"`
		Patterns   []string `json:"patterns,omitempty"`
		AutoRotate []struct {
			Patterns     []string `json:"patterns,omitempty"`
			EveryDays    int64    `json:"every_days"`
			Environments []string `json:"environments,omitempty"`
			Format       string   `json:"format,omitempty"`
		} `json:"auto_rotate,omitempty"`
	} `json:"secrets,omitempty"`
	TrashDays *int64 `json:"trash_days,omitempty"`
	Backups   *struct {
		MaxPinned int64 `json:"max_pinned,omitempty"`
		Anomaly   *struct {
			Off           bool  `json:"off,omitempty"`
			ShrinkPercent int64 `json:"shrink_percent,omitempty"`
			SlowFactor    int64 `json:"slow_factor,omitempty"`
			Failures      int64 `json:"failures,omitempty"`
		} `json:"anomaly,omitempty"`
	} `json:"backups,omitempty"`
	Pipeline *apiPipeline `json:"pipeline,omitempty"`
	Logs     *struct {
		Exclude []apiLogExclusion `json:"exclude,omitempty"`
	} `json:"logs,omitempty"`
	IdleDays *int64    `json:"idle_days,omitempty"`
	Costs    *apiCosts `json:"costs,omitempty"`
	Builds   *struct {
		Pool string `json:"pool,omitempty"`
	} `json:"builds,omitempty"`
	Digest *apiDigest `json:"digest,omitempty"`
	// Archived: set while the project is archived (only read).
	Archived *struct {
		At string `json:"at"`
	} `json:"archived,omitempty"`
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A project with its environments. Deleting it needs it to be empty; an environment can be removed from the list only when it is empty.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, Description: "Lowercase letters, digits and -.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"description":  schema.StringAttribute{Optional: true},
			"environments": schema.ListAttribute{Required: true, ElementType: types.StringType, Description: "e.g. [\"production\", \"staging\"]"},
			"previews": schema.SingleNestedAttribute{Optional: true, Description: "PR previews: copy an environment per pull request.",
				Attributes: map[string]schema.Attribute{
					"from":         schema.StringAttribute{Required: true, Description: "Environment to copy, e.g. staging."},
					"domain":       schema.StringAttribute{Optional: true, Description: "Services get pr-<n>-<app>[-<service>].<domain>. Without it, automatic names under the cluster's apps domain."},
					"max":          schema.Int64Attribute{Optional: true, Computed: true, Description: "Open previews at most (default 5)."},
					"sleep_after":  schema.StringAttribute{Optional: true, Description: "The previews' web services sleep after this long without requests (e.g. 30m), unless they set their own sleep_after."},
					"branches":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Branch previews: glob patterns of branches (e.g. feature/*; ** spans segments, ! excludes) whose pushes get a preview environment br-<slug>; deleting the branch removes it."},
					"max_branches": schema.Int64Attribute{Optional: true, Computed: true, Description: "Branch previews at most (default 5 when branches is set)."},
					"data": schema.ListNestedAttribute{Optional: true, Description: "What a preview's databases (and apps' volumes) start with; without an entry they start empty.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"addon":         schema.StringAttribute{Optional: true, Description: "The add-on's name in the source environment (not for mode volumes)."},
							"mode":          schema.StringAttribute{Required: true, Description: "empty, backup (the source's newest backup restored), seed (command run by app) or volumes (app's newest volume backups restored into its copy's volumes before its services start)."},
							"max_age":       schema.StringAttribute{Optional: true, Description: "backup, volumes: the newest backup is at most this old, e.g. 36h or 7d (default 7d)."},
							"app":           schema.StringAttribute{Optional: true, Description: "seed: the app (name) whose preview copy runs the command; volumes: the app whose volumes are copied."},
							"command":       schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "seed: the command, e.g. [\"npm\", \"run\", \"seed\"]."},
							"skip_services": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "volumes: services whose volumes start empty."},
						}}},
				}},
			"protected": schema.ListNestedAttribute{Optional: true,
				Description: "Protected environments: what a deployer changes there waits for an approval by a project admin or a member of approvers. Omitted keeps what the project has; an empty list removes them. Setting it needs the admin role in the project.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"environment": schema.StringAttribute{Required: true},
					"approvers":   schema.StringAttribute{Optional: true, Description: "A team whose members approve too (project admins always do)."},
					"required":    schema.Int64Attribute{Optional: true, Description: "Approvals a change needs from different people (1-3, default 1; 2 is the two-person rule). The last approval applies the change."},
				}}},
			"freezes": schema.ListNestedAttribute{Optional: true,
				Description: "Deploy freeze windows: a deployer's changes in their environments are refused (or wait for an approval in a protected one) while a window lasts; admins override. Recurring (cron + duration) or once (from + until). Omitted keeps what the project has; an empty list removes them. Setting it needs the admin role in the project.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"environments": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Environments it applies to; omitted: all."},
					"cron":         schema.StringAttribute{Optional: true, Description: "When a recurring window starts, five cron fields, e.g. \"0 16 * * 5\"."},
					"duration":     schema.StringAttribute{Optional: true, Description: "How long a recurring window lasts, e.g. \"64h\" (at most 744h)."},
					"time_zone":    schema.StringAttribute{Optional: true, Description: "IANA time zone of cron (default UTC)."},
					"from":         schema.StringAttribute{Optional: true, Description: "Start of a one-off window (RFC 3339)."},
					"until":        schema.StringAttribute{Optional: true, Description: "End of a one-off window (RFC 3339)."},
					"reason":       schema.StringAttribute{Optional: true, Description: "Shown to whoever runs into the freeze."},
				}}},
			"policies": schema.ListNestedAttribute{Optional: true,
				Description: "Guardrail policies: every app and database save in their environments must pass them (on top of the global ones). A deny policy refuses a save that breaks it, a warn policy lets it through with a warning. Omitted keeps what the project has; an empty list removes them. Setting it needs the admin role in the project.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"name":              schema.StringAttribute{Required: true, Description: "Lowercase letters, digits and dashes; shown in every message."},
					"environments":      schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Environments it applies to; omitted: all."},
					"mode":              schema.StringAttribute{Optional: true, Description: "deny (default) or warn."},
					"registries":        schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "An app's image starts with one of these prefixes, e.g. ghcr.io/acme/ (built images are not checked)."},
					"no_latest":         schema.BoolAttribute{Optional: true, Description: "Images name a tag other than latest."},
					"digest":            schema.BoolAttribute{Optional: true, Description: "Images are pinned by digest."},
					"min_instances":     schema.Int64Attribute{Optional: true, Description: "Services with a port run at least this many instances (autoscaled: the minimum)."},
					"verify":            schema.BoolAttribute{Optional: true, Description: "Services with domains verify their deploys."},
					"max_cpu":           schema.Int64Attribute{Optional: true, Description: "CPU (MHz) per instance at most, apps and databases."},
					"max_memory_mb":     schema.Int64Attribute{Optional: true, Description: "Memory (MB) per instance at most, apps and databases."},
					"max_memory_max_mb": schema.Int64Attribute{Optional: true, Description: "Memory (MB) an app's instance may use at most: its memory_max_mb, or memory_mb without one."},
					"backups":           schema.BoolAttribute{Optional: true, Description: "Databases and services with volumes have a backup schedule."},
					"replicas":          schema.BoolAttribute{Optional: true, Description: "PostgreSQL, MySQL, MariaDB and MongoDB add-ons have replicas."},
					"secret_scan":       schema.StringAttribute{Optional: true, Description: "Git apps scan their builds for committed secrets at least in this mode: warn or block (an app's source.secret_scan)."},
					"capacity":          schema.BoolAttribute{Optional: true, Description: "A save whose instances do not fit the free resources of their node pools is refused (mode deny) or warned about; without it such a save only warns. A pool an autoscaling group can grow passes."},
					"node_pools":        schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Node pools the project's services, one-off jobs and databases may run in: names or globs with * and ?, {project} for the project's name. default is the pool of everything without a placement; list it to allow that."},
					"licenses": schema.SingleNestedAttribute{Optional: true,
						Description: "License rules for the packages in an app's image, from its SBOM (image scanning); checked when the image is new to the app.",
						Attributes: map[string]schema.Attribute{
							"allow":   schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Only these SPDX identifiers pass (unknown: packages without a license); omitted: anything not denied."},
							"deny":    schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "These SPDX identifiers never pass (unknown too when listed)."},
							"missing": schema.StringAttribute{Optional: true, Description: "An image without an SBOM yet: warn (default), deny (images flotila builds only warn) or allow."},
						}},
					"container": schema.SingleNestedAttribute{Optional: true,
						Description: "Container hardening every service and sidecar must have.",
						Attributes: map[string]schema.Attribute{
							"non_root":          schema.BoolAttribute{Optional: true, Description: "Not as root: container.user is set, or the image's user (read from its registry) is not root. An image that cannot be read only warns."},
							"read_only":         schema.BoolAttribute{Optional: true, Description: "container.read_only is set."},
							"no_new_privileges": schema.BoolAttribute{Optional: true, Description: "container.no_new_privileges is set."},
							"cap_drop_all":      schema.BoolAttribute{Optional: true, Description: "container.cap_drop is [\"ALL\"]."},
						}},
				}}},
			"signatures": schema.SingleNestedAttribute{Optional: true,
				Description: "Image signature policy: deploys in its environments need an image signed with cosign by a trusted key, and run pinned to the verified digest. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"require":            schema.BoolAttribute{Required: true, Description: "Refuse deploys of unsigned or untrusted images."},
					"environments":       schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Environments the requirement covers; omitted: all."},
					"sign_builds":        schema.BoolAttribute{Optional: true, Description: "flotila signs the images it builds with the project's own key (trusted too)."},
					"require_provenance": schema.BoolAttribute{Optional: true, Description: "Where signatures are required, images also need SLSA build provenance signed by a trusted key."},
					"keys": schema.ListNestedAttribute{Optional: true, Description: "Trusted public keys (cosign.pub).",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"name":       schema.StringAttribute{Required: true},
							"public_key": schema.StringAttribute{Required: true, Description: "PEM."},
						}}},
					"identities": schema.ListNestedAttribute{Optional: true, Description: "Trusted keyless signers (Sigstore): the OIDC issuer and a regular expression the certificate's identity must match in full.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"issuer":  schema.StringAttribute{Required: true, Description: "OIDC issuer URL, e.g. https://token.actions.githubusercontent.com."},
							"subject": schema.StringAttribute{Required: true, Description: "Regular expression for the signer's identity (workflow URL, e-mail)."},
						}}},
				}},
			"access": schema.SingleNestedAttribute{Optional: true,
				Description: "Just-in-time access: users who see the project ask for deployer or admin here for up to max_hours with a reason; an admin of the project (or the approvers team) approves and the role ends by itself. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"max_hours":   schema.Int64Attribute{Required: true, Description: "The longest request, 1-168 hours."},
					"approvers":   schema.StringAttribute{Optional: true, Description: "A team whose members approve, next to the project's admins."},
					"break_glass": schema.BoolAttribute{Optional: true, Description: "A request may approve itself (notified as access_break_glass)."},
					"credentials": schema.BoolAttribute{Optional: true, Description: "Temporary database credentials in the project need an elevation in force and end with it."},
				}},
			"trash_days": schema.Int64Attribute{Optional: true,
				Description: "Days a deleted app or database stays in the project's trash, restorable (0-90, default 7; 0: deletes are final). Omitted keeps what the project has. Setting it needs the admin role in the project."},
			"backup_anomaly": schema.SingleNestedAttribute{Optional: true,
				Description: "Thresholds of the backup_anomaly alert for the project's databases and apps (a database's backup.anomaly_* win): a backup much smaller or slower than the median of the 7 before it, or failing several times in a row. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"shrink_percent": schema.Int64Attribute{Optional: true, Description: "Percent smaller than the median (1-99, default 50)."},
					"slow_factor":    schema.Int64Attribute{Optional: true, Description: "Times the median duration (2-100, default 3)."},
					"failures":       schema.Int64Attribute{Optional: true, Description: "Failed backups in a row (1-100, default 3)."},
					"off":            schema.BoolAttribute{Optional: true, Description: "Turn the alert off for the project."},
				}},
			"archived": schema.BoolAttribute{Optional: true,
				Description: "Archive the project: every app is paused (cron suspended), databases stop after a final backup (volumes and backups stay) and the project turns read-only until it is unarchived; false unarchives it (databases first, then the apps the archive paused). While it stays archived the other attributes are not written (the project is read-only). Omitted leaves it as it is. Needs the admin role in the project."},
			"costs": costsSchema(),
			"build_pool": schema.StringAttribute{Optional: true,
				Description: "Node pool the project's builds run in, instead of the cluster's (docs: Placement, A pool for builds); \"\" removes it. A node or an autoscaling group must serve the pool. Omitted keeps what the project has. Setting it needs the admin role in the project."},
			"digest": digestSchema(),
			"idle_days": schema.Int64Attribute{Optional: true,
				Description: "Window of the idle app report: apps without requests, deploys and CPU use for this many days are idle, sent as app_idle and listed in the digest (0-90, default 14; 0: no app_idle events or digest section). Omitted keeps what the project has. Setting it needs the admin role in the project."},
			"budget": schema.SingleNestedAttribute{Optional: true,
				Description: "Monthly cost budget in the cluster's pricing currency, compared with the cost estimate's monthly forecast; each threshold reached is a budget alert. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"monthly":      schema.Float64Attribute{Optional: true, Description: "Budget for the whole project."},
					"environments": schema.MapAttribute{Optional: true, ElementType: types.Float64Type, Description: "Budget per environment, e.g. { production = 300 }."},
					"basis":        schema.StringAttribute{Optional: true, Description: "reserved (default: what the running instances and databases reserve) or running (what they use, from the metrics)."},
					"thresholds":   schema.ListAttribute{Optional: true, ElementType: types.Int64Type, Description: "Percent of a budget that alert, default [80, 100]."},
				}},
			"quota": schema.SingleNestedAttribute{Optional: true,
				Description: "Limits on what the project's apps and databases reserve; a save that grows a resource past its limit is refused. 0 or omitted: no limit. Omitted keeps what the project has; all limits 0 removes it. Setting it needs a global admin.",
				Attributes: map[string]schema.Attribute{
					"cpu":       schema.Int64Attribute{Optional: true, Description: "CPU in MHz: every instance of every service (an autoscaled one at its max) plus every database."},
					"memory_mb": schema.Int64Attribute{Optional: true, Description: "Memory in MB, counted like cpu."},
					"apps":      schema.Int64Attribute{Optional: true, Description: "Apps in all environments, previews included."},
					"addons":    schema.Int64Attribute{Optional: true, Description: "Add-ons in all environments, previews included."},
					"volumes":   schema.Int64Attribute{Optional: true, Description: "Service volumes and one per database, counted."},
					"volume_gb": schema.Int64Attribute{Optional: true, Description: "The sum of the project's volume sizes in GB, as measured every hour (a volume not measured yet counts 0); at the limit new volumes are refused and the quota_exceeded alert fires, existing ones keep running."},
					"gpus":      schema.Int64Attribute{Optional: true, Description: "GPUs the services ask for: each instance's gpu.count, counted like cpu."},
				}},
			"pipeline": schema.SingleNestedAttribute{Optional: true,
				Description: "The release pipeline: an app's image moves from each stage to the next once its deploy there stayed healthy for the stage's soak time and the conditions hold, promoted as pipeline:<project> (protected environments ask for an approval, freezes wait). Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"stages": schema.ListNestedAttribute{Required: true, Description: "2-6 environments of the project, in the order an image moves.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"environment":   schema.StringAttribute{Required: true},
							"soak":          schema.StringAttribute{Optional: true, Description: "How long the deploy here stays healthy before the next stage gets its image: 1m to 30d (\"2h\", \"1d\"). Every stage but the last."},
							"allow_alerts":  schema.BoolAttribute{Optional: true, Description: "A firing alert of the app does not hold its promotion."},
							"max_burn_rate": schema.Float64Attribute{Optional: true, Description: "Hold while an SLO objective of the app burns its error budget faster than this (1h burn rate); 0: not checked."},
						}}},
					"apps":   schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "The apps (names) it moves; omitted: every app."},
					"paused": schema.BoolAttribute{Optional: true, Description: "Promote nothing for now."},
				}},
			"secrets": schema.SingleNestedAttribute{Optional: true,
				Description: "Stale secret reminders and scheduled rotation: env keys of the project's apps and env groups that match the patterns and have not changed for max_age_days are listed, shown with their age, alerted (secret_stale) and in the digest; auto_rotate gives keys of its apps new generated values on a schedule. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"max_age_days": schema.Int64Attribute{Optional: true, Description: "Days a secret may go unchanged (1-3650); may be left out when auto_rotate is set."},
					"auto_rotate": schema.ListNestedAttribute{Optional: true,
						Description: "Scheduled rotation (up to 10 rules): env keys of the project's apps a rule covers get a new generated value of the same shape once they have not changed for every_days, through the same approvals, freezes and policies as a rotation by hand. The first rule that covers a key applies.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"patterns":     schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Globs of env key names; default: the secrets patterns."},
							"every_days":   schema.Int64Attribute{Required: true, Description: "Days a key keeps a value (1-365)."},
							"environments": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Only apps in these environments; default: all."},
							"format":       schema.StringAttribute{Optional: true, Description: "The new values' format, <alphabet>[:<length>] (hex, HEX, digits, alnum, base64, base64url, uuid); default: each current value's shape."},
						}}},
					"patterns": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Globs of env key names (* and ?, case ignored); default [\"*_KEY\", \"*_SECRET\", \"*_TOKEN\", \"*PASSWORD*\"]."},
				}},
			"log_exclusions": schema.ListNestedAttribute{Optional: true,
				Description: "Log exclusion filters (up to 20): lines of the project's apps the log collector drops, or samples, before central logs and log drains. A rule matches a line when all of its fields do. Omitted keeps what the project has; an empty list removes them. Setting it needs the admin role in the project.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"environment": schema.StringAttribute{Optional: true, Description: "Only this environment (empty: any)."},
					"app":         schema.StringAttribute{Optional: true, Description: "Only this app (empty: any)."},
					"service":     schema.StringAttribute{Optional: true, Description: "Only this service (empty: any)."},
					"stream":      schema.StringAttribute{Optional: true, Description: "stdout or stderr (empty: both)."},
					"contains":    schema.StringAttribute{Optional: true, Description: "Text the line has (case-sensitive); this or regex."},
					"regex":       schema.StringAttribute{Optional: true, Description: "A regular expression (RE2) searched in the line; this or contains."},
					"sample":      schema.Int64Attribute{Optional: true, Description: "Keep one in this many matching lines (2-100000) instead of dropping them all."},
					"note":        schema.StringAttribute{Optional: true, Description: "Why the rule is there."},
				}}},
			"terminal": schema.SingleNestedAttribute{Optional: true,
				Description: "Sessions inside the project's apps and databases (terminals, interactive runs, file copies, proxies, SQL console writes). Terminals are recorded whenever the central logs run. Omitted keeps what the project has. Setting it needs the admin role in the project.",
				Attributes: map[string]schema.Attribute{
					"require_recording": schema.BoolAttribute{Required: true, Description: "Refuse a terminal that cannot be recorded, and end one whose recording fails."},
					"require_reason":    schema.BoolAttribute{Optional: true, Description: "Every session says why (`flotila exec -reason`); kept in the recording, the session's event and the audit log."},
					"require_approval":  schema.BoolAttribute{Optional: true, Description: "In protected environments a session needs an approved grant (an access request of kind session) for that user and that app or database."},
					"max_minutes":       schema.Int64Attribute{Optional: true, Description: "The longest grant, 15-240 minutes (default 240)."},
				}},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *projectResource) body(ctx context.Context, m *projectModel) map[string]any {
	b := map[string]any{"description": m.Description.ValueString(), "environments": strList(ctx, m.Environments)}
	if m.Previews != nil {
		p := map[string]any{"from": m.Previews.From.ValueString()}
		if v := strPtr(m.Previews.Domain); v != nil && *v != "" {
			p["domain"] = *v
		}
		if v := intPtr(m.Previews.Max); v != nil {
			p["max"] = *v
		}
		if v := strPtr(m.Previews.SleepAfter); v != nil && *v != "" {
			p["sleep_after"] = *v
		}
		if bs := strList(ctx, m.Previews.Branches); len(bs) > 0 {
			p["branches"] = bs
		}
		if v := intPtr(m.Previews.MaxBranches); v != nil {
			p["max_branches"] = *v
		}
		if m.Previews.Data != nil {
			data := []apiPreviewData{}
			for _, d := range m.Previews.Data {
				data = append(data, apiPreviewData{DB: d.DB.ValueString(), Mode: d.Mode.ValueString(), MaxAge: d.MaxAge.ValueString(),
					App: d.App.ValueString(), Command: strList(ctx, d.Command), Skip: strList(ctx, d.Skip)})
			}
			p["data"] = data
		}
		b["previews"] = p
	}
	if m.Protected != nil {
		prot := []map[string]any{}
		for _, pe := range m.Protected {
			e := map[string]any{"environment": pe.Environment.ValueString()}
			if v := strPtr(pe.Approvers); v != nil && *v != "" {
				e["approvers"] = *v
			}
			if v := intPtr(pe.Required); v != nil && *v > 0 {
				e["required"] = *v
			}
			prot = append(prot, e)
		}
		b["protected"] = prot
	}
	if m.Freezes != nil {
		fz := []apiFreeze{}
		for _, f := range m.Freezes {
			fz = append(fz, apiFreeze{Environments: strList(ctx, f.Environments), Cron: f.Cron.ValueString(), Duration: f.Duration.ValueString(),
				TimeZone: f.TimeZone.ValueString(), From: f.From.ValueString(), Until: f.Until.ValueString(), Reason: f.Reason.ValueString()})
		}
		b["freezes"] = fz
	}
	if m.Policies != nil {
		ps := []apiPolicy{}
		for _, p := range m.Policies {
			ps = append(ps, apiPolicy{Name: p.Name.ValueString(), Environments: strList(ctx, p.Environments), Mode: p.Mode.ValueString(),
				Registries: strList(ctx, p.Registries), NoLatest: p.NoLatest.ValueBool(), Digest: p.Digest.ValueBool(),
				MinInstances: p.MinInstances.ValueInt64(), Verify: p.Verify.ValueBool(), MaxCPU: p.MaxCPU.ValueInt64(),
				MaxMemoryMB: p.MaxMemoryMB.ValueInt64(), MaxMemMaxMB: p.MaxMemMaxMB.ValueInt64(), Backups: p.Backups.ValueBool(), Replicas: p.Replicas.ValueBool(),
				Capacity: p.Capacity.ValueBool(), SecretScan: p.SecretScan.ValueString(), NodePools: strList(ctx, p.NodePools)})
			if l := p.Licenses; l != nil {
				ps[len(ps)-1].Licenses = &apiPolicyLicenses{Allow: strList(ctx, l.Allow), Deny: strList(ctx, l.Deny), Missing: l.Missing.ValueString()}
			}
			if c := p.Container; c != nil {
				ps[len(ps)-1].Container = &apiPolicyContainer{NonRoot: c.NonRoot.ValueBool(), ReadOnly: c.ReadOnly.ValueBool(),
					NoNewPrivileges: c.NoNewPrivileges.ValueBool(), CapDropAll: c.CapDropAll.ValueBool()}
			}
		}
		b["policies"] = ps
	}
	if sg := m.Signatures; sg != nil {
		sp := map[string]any{"require": sg.Require.ValueBool(), "sign_builds": sg.SignBuilds.ValueBool(), "require_provenance": sg.Provenance.ValueBool()}
		if envs := strList(ctx, sg.Environments); len(envs) > 0 {
			sp["environments"] = envs
		}
		keys := []map[string]string{}
		for _, k := range sg.Keys {
			keys = append(keys, map[string]string{"name": k.Name.ValueString(), "public_key": k.PublicKey.ValueString()})
		}
		sp["keys"] = keys
		ids := []map[string]string{}
		for _, id := range sg.Identities {
			ids = append(ids, map[string]string{"issuer": id.Issuer.ValueString(), "subject": id.Subject.ValueString()})
		}
		sp["identities"] = ids
		b["signatures"] = sp
	}
	if ac := m.Access; ac != nil {
		a := map[string]any{"max_hours": ac.MaxHours.ValueInt64()}
		if v := ac.Approvers.ValueString(); v != "" {
			a["approvers"] = v
		}
		if ac.BreakGlass.ValueBool() {
			a["break_glass"] = true
		}
		if ac.Credentials.ValueBool() {
			a["credentials"] = true
		}
		b["access"] = a
	}
	if bg := m.Budget; bg != nil {
		bb := map[string]any{"monthly": bg.Monthly.ValueFloat64()}
		if !bg.Environments.IsNull() && !bg.Environments.IsUnknown() {
			envs := map[string]float64{}
			bg.Environments.ElementsAs(ctx, &envs, false)
			bb["environments"] = envs
		}
		if v := bg.Basis.ValueString(); v != "" {
			bb["basis"] = v
		}
		if !bg.Thresholds.IsNull() && !bg.Thresholds.IsUnknown() {
			var th []int64
			bg.Thresholds.ElementsAs(ctx, &th, false)
			bb["thresholds"] = th
		}
		b["budget"] = bb
	}
	if q := m.Quota; q != nil {
		b["quota"] = map[string]int64{"cpu": q.CPU.ValueInt64(), "memory_mb": q.MemoryMB.ValueInt64(), "apps": q.Apps.ValueInt64(),
			"addons": q.Databases.ValueInt64(), "volumes": q.Volumes.ValueInt64(), "volume_gb": q.VolumeGB.ValueInt64(), "gpus": q.GPUs.ValueInt64()} // all 0: removes it
	}
	if !m.TrashDays.IsNull() && !m.TrashDays.IsUnknown() {
		b["trash_days"] = m.TrashDays.ValueInt64()
	}
	if !m.IdleDays.IsNull() && !m.IdleDays.IsUnknown() {
		b["idle_days"] = m.IdleDays.ValueInt64()
	}
	if !m.BuildPool.IsNull() && !m.BuildPool.IsUnknown() { // omitted keeps it
		builds := map[string]any{}
		if v := m.BuildPool.ValueString(); v != "" {
			builds["pool"] = v
		}
		b["builds"] = builds
	}
	if m.Costs != nil { // omitted keeps them
		b["costs"] = costsBody(m.Costs)
	}
	if m.Digest != nil { // omitted keeps it
		b["digest"] = digestBody(m.Digest, strList(ctx, m.Digest.Channels))
	}
	if sc := m.Secrets; sc != nil {
		sb := map[string]any{"max_age_days": sc.MaxAgeDays.ValueInt64()}
		if !sc.Patterns.IsNull() && !sc.Patterns.IsUnknown() {
			var ps []string
			sc.Patterns.ElementsAs(ctx, &ps, false)
			sb["patterns"] = ps
		}
		if sc.AutoRotate != nil {
			rules := []map[string]any{}
			for _, r := range sc.AutoRotate {
				rm := map[string]any{"every_days": r.EveryDays.ValueInt64()}
				if ps := strList(ctx, r.Patterns); len(ps) > 0 {
					rm["patterns"] = ps
				}
				if es := strList(ctx, r.Environments); len(es) > 0 {
					rm["environments"] = es
				}
				if f := r.Format.ValueString(); f != "" {
					rm["format"] = f
				}
				rules = append(rules, rm)
			}
			sb["auto_rotate"] = rules
		}
		b["secrets"] = sb
	}
	if pl := m.Pipeline; pl != nil {
		stages := []map[string]any{}
		for _, st := range pl.Stages {
			sm := map[string]any{"environment": st.Environment.ValueString()}
			if v := st.Soak.ValueString(); v != "" {
				sm["soak"] = v
			}
			if st.AllowAlerts.ValueBool() {
				sm["allow_alerts"] = true
			}
			if v := st.MaxBurnRate.ValueFloat64(); v != 0 {
				sm["max_burn_rate"] = v
			}
			stages = append(stages, sm)
		}
		pb := map[string]any{"stages": stages, "paused": pl.Paused.ValueBool()}
		if !pl.Apps.IsNull() && !pl.Apps.IsUnknown() {
			var apps []string
			pl.Apps.ElementsAs(ctx, &apps, false)
			pb["apps"] = apps
		}
		b["pipeline"] = pb
	}
	if m.LogExclusions != nil {
		ex := []apiLogExclusion{}
		for _, e := range m.LogExclusions {
			ex = append(ex, apiLogExclusion{Environment: e.Environment.ValueString(), App: e.App.ValueString(), Service: e.Service.ValueString(),
				Stream: e.Stream.ValueString(), Contains: e.Contains.ValueString(), Regex: e.Regex.ValueString(), Sample: e.Sample.ValueInt64(), Note: e.Note.ValueString()})
		}
		if len(ex) == 0 {
			b["logs"] = map[string]any{} // removes them
		} else {
			b["logs"] = map[string]any{"exclude": ex}
		}
	}
	if tm := m.Terminal; tm != nil {
		t := map[string]any{}
		for k, v := range map[string]types.Bool{"require_recording": tm.RequireRecording, "require_reason": tm.RequireReason, "require_approval": tm.RequireApproval} {
			if v.ValueBool() {
				t[k] = true
			}
		}
		if len(t) > 0 && tm.MaxMinutes.ValueInt64() > 0 {
			t["max_minutes"] = tm.MaxMinutes.ValueInt64()
		}
		b["terminal"] = t // {} removes it
	}
	return b
}

// sameTime keeps the configured spelling of a time the server stores in UTC.
func sameTime(v string, prior types.String) types.String {
	if v == "" || v == "0001-01-01T00:00:00Z" {
		return optString("", prior)
	}
	if !prior.IsNull() && !prior.IsUnknown() {
		a, err1 := time.Parse(time.RFC3339, v)
		b, err2 := time.Parse(time.RFC3339, prior.ValueString())
		if err1 == nil && err2 == nil && a.Equal(b) {
			return prior
		}
	}
	return types.StringValue(v)
}

func (r *projectResource) get(ctx context.Context, name string) (*apiProject, error) {
	var list []apiProject
	if err := r.c.do(ctx, "GET", "/api/projects", nil, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, errNotFound
}

func (r *projectResource) fill(p *apiProject, m *projectModel) {
	m.ID, m.Name = types.StringValue(p.Name), types.StringValue(p.Name)
	m.Description = optString(p.Description, m.Description)
	m.Environments = listOf(p.Environments, m.Environments)
	if p.Previews == nil {
		m.Previews = nil
	} else {
		sleep, domain, branches := types.StringNull(), types.StringNull(), types.ListNull(types.StringType)
		var priorData []previewDataModel
		if m.Previews != nil {
			sleep, domain, priorData, branches = m.Previews.SleepAfter, m.Previews.Domain, m.Previews.Data, m.Previews.Branches
		}
		var data []previewDataModel
		if priorData != nil || len(p.Previews.Data) > 0 {
			data = []previewDataModel{}
			for i, d := range p.Previews.Data {
				prior := previewDataModel{DB: types.StringNull(), MaxAge: types.StringNull(), App: types.StringNull(), Command: types.ListNull(types.StringType), Skip: types.ListNull(types.StringType)}
				if i < len(priorData) {
					prior = priorData[i]
				}
				cmd := prior.Command
				if len(d.Command) > 0 || !cmd.IsNull() {
					cmd = listOf(d.Command, prior.Command)
				}
				skip := prior.Skip
				if len(d.Skip) > 0 || !skip.IsNull() {
					skip = listOf(d.Skip, prior.Skip)
				}
				data = append(data, previewDataModel{DB: optString(d.DB, prior.DB), Mode: types.StringValue(d.Mode), MaxAge: optString(d.MaxAge, prior.MaxAge),
					App: optString(d.App, prior.App), Command: cmd, Skip: skip})
			}
		}
		m.Previews = &previewsModel{From: types.StringValue(p.Previews.From), Domain: optString(p.Previews.Domain, domain), Max: types.Int64Value(p.Previews.Max),
			SleepAfter: optString(p.Previews.SleepAfter, sleep), Data: data,
			Branches: listOf(p.Previews.Branches, branches), MaxBranches: types.Int64Value(p.Previews.MaxBranches)}
	}
	if m.Protected != nil { // only when managed here
		prot := []protectedModel{}
		for i, pe := range p.Protected {
			appr, req := types.StringNull(), types.Int64Null()
			if i < len(m.Protected) {
				appr, req = m.Protected[i].Approvers, m.Protected[i].Required
			}
			prot = append(prot, protectedModel{Environment: types.StringValue(pe.Environment), Approvers: optString(pe.Approvers, appr), Required: optInt(pe.Required, req)})
		}
		m.Protected = prot
	}
	if m.Freezes != nil {
		fz := []freezeModel{}
		for i, f := range p.Freezes {
			prior := freezeModel{Environments: types.ListNull(types.StringType), Cron: types.StringNull(), Duration: types.StringNull(),
				TimeZone: types.StringNull(), From: types.StringNull(), Until: types.StringNull(), Reason: types.StringNull()}
			if i < len(m.Freezes) {
				prior = m.Freezes[i]
			}
			envs := prior.Environments
			if len(f.Environments) > 0 || !envs.IsNull() {
				envs = listOf(f.Environments, prior.Environments)
			}
			fz = append(fz, freezeModel{Environments: envs, Cron: optString(f.Cron, prior.Cron), Duration: optString(f.Duration, prior.Duration),
				TimeZone: optString(f.TimeZone, prior.TimeZone), From: sameTime(f.From, prior.From), Until: sameTime(f.Until, prior.Until),
				Reason: optString(f.Reason, prior.Reason)})
		}
		m.Freezes = fz
	}
	if m.Policies != nil { // only when managed here
		ps := []policyModel{}
		for i, po := range p.Policies {
			prior := policyModel{Environments: types.ListNull(types.StringType), Mode: types.StringNull(), Registries: types.ListNull(types.StringType),
				NoLatest: types.BoolNull(), Digest: types.BoolNull(), MinInstances: types.Int64Null(), Verify: types.BoolNull(),
				MaxCPU: types.Int64Null(), MaxMemoryMB: types.Int64Null(), MaxMemMaxMB: types.Int64Null(), Backups: types.BoolNull(),
				Capacity: types.BoolNull(), SecretScan: types.StringNull(), NodePools: types.ListNull(types.StringType)}
			if i < len(m.Policies) {
				prior = m.Policies[i]
			}
			envs, regs := prior.Environments, prior.Registries
			if len(po.Environments) > 0 || !envs.IsNull() {
				envs = listOf(po.Environments, prior.Environments)
			}
			if len(po.Registries) > 0 || !regs.IsNull() {
				regs = listOf(po.Registries, prior.Registries)
			}
			pools := prior.NodePools
			if len(po.NodePools) > 0 || !pools.IsNull() {
				pools = listOf(po.NodePools, prior.NodePools)
			}
			ps = append(ps, policyModel{Name: types.StringValue(po.Name), Environments: envs, Mode: optString(po.Mode, prior.Mode), Registries: regs,
				NoLatest: optBool(po.NoLatest, prior.NoLatest), Digest: optBool(po.Digest, prior.Digest), MinInstances: optInt(po.MinInstances, prior.MinInstances),
				Verify: optBool(po.Verify, prior.Verify), MaxCPU: optInt(po.MaxCPU, prior.MaxCPU), MaxMemoryMB: optInt(po.MaxMemoryMB, prior.MaxMemoryMB),
				MaxMemMaxMB: optInt(po.MaxMemMaxMB, prior.MaxMemMaxMB), Backups: optBool(po.Backups, prior.Backups), Replicas: optBool(po.Replicas, prior.Replicas),
				Capacity: optBool(po.Capacity, prior.Capacity), SecretScan: optString(po.SecretScan, prior.SecretScan), NodePools: pools})
			if l := po.Licenses; l != nil {
				pl := policyLicensesModel{Allow: types.ListNull(types.StringType), Deny: types.ListNull(types.StringType), Missing: types.StringNull()}
				if prior.Licenses != nil {
					pl = *prior.Licenses
				}
				lm := &policyLicensesModel{Allow: pl.Allow, Deny: pl.Deny, Missing: optString(l.Missing, pl.Missing)}
				if len(l.Allow) > 0 || !pl.Allow.IsNull() {
					lm.Allow = listOf(l.Allow, pl.Allow)
				}
				if len(l.Deny) > 0 || !pl.Deny.IsNull() {
					lm.Deny = listOf(l.Deny, pl.Deny)
				}
				ps[len(ps)-1].Licenses = lm
			}
			if c := po.Container; c != nil {
				pc := policyContainerModel{NonRoot: types.BoolNull(), ReadOnly: types.BoolNull(), NoNewPrivileges: types.BoolNull(), CapDropAll: types.BoolNull()}
				if prior.Container != nil {
					pc = *prior.Container
				}
				ps[len(ps)-1].Container = &policyContainerModel{NonRoot: optBool(c.NonRoot, pc.NonRoot), ReadOnly: optBool(c.ReadOnly, pc.ReadOnly),
					NoNewPrivileges: optBool(c.NoNewPrivileges, pc.NoNewPrivileges), CapDropAll: optBool(c.CapDropAll, pc.CapDropAll)}
			}
		}
		m.Policies = ps
	}
	if m.Signatures != nil { // only when managed here
		if p.Signatures == nil {
			m.Signatures = nil
		} else {
			prior := *m.Signatures
			sg := &signaturesModel{Require: types.BoolValue(p.Signatures.Require), Environments: prior.Environments, SignBuilds: prior.SignBuilds, Provenance: prior.Provenance}
			if len(p.Signatures.Environments) > 0 || !prior.Environments.IsNull() {
				sg.Environments = listOf(p.Signatures.Environments, prior.Environments)
			}
			if p.Signatures.SignBuilds || !prior.SignBuilds.IsNull() {
				sg.SignBuilds = types.BoolValue(p.Signatures.SignBuilds)
			}
			if p.Signatures.Provenance || !prior.Provenance.IsNull() {
				sg.Provenance = types.BoolValue(p.Signatures.Provenance)
			}
			for i, k := range p.Signatures.Keys {
				km := keyModel{Name: types.StringValue(k.Name), PublicKey: types.StringValue(k.PublicKey)}
				if i < len(prior.Keys) && strings.TrimSpace(prior.Keys[i].PublicKey.ValueString()) == strings.TrimSpace(k.PublicKey) {
					km.PublicKey = prior.Keys[i].PublicKey // as written (whitespace)
				}
				sg.Keys = append(sg.Keys, km)
			}
			if sg.Keys == nil && prior.Keys != nil {
				sg.Keys = []keyModel{}
			}
			for _, id := range p.Signatures.Identities {
				sg.Identities = append(sg.Identities, identityModel{Issuer: types.StringValue(id.Issuer), Subject: types.StringValue(id.Subject)})
			}
			if sg.Identities == nil && prior.Identities != nil {
				sg.Identities = []identityModel{}
			}
			m.Signatures = sg
		}
	}
	if m.Access != nil { // only when managed here
		if p.Access == nil {
			m.Access = nil
		} else {
			prior := *m.Access
			m.Access = &accessModel{MaxHours: types.Int64Value(p.Access.MaxHours), Approvers: optString(p.Access.Approvers, prior.Approvers), BreakGlass: prior.BreakGlass}
			if p.Access.BreakGlass || !prior.BreakGlass.IsNull() {
				m.Access.BreakGlass = types.BoolValue(p.Access.BreakGlass)
			}
			m.Access.Credentials = prior.Credentials
			if p.Access.Credentials || !prior.Credentials.IsNull() {
				m.Access.Credentials = types.BoolValue(p.Access.Credentials)
			}
		}
	}
	fillBudget(p.Budget, m)
	fillQuota(p.Quota, m)
	if m.BackupAnomaly != nil { // only when managed here
		prior := *m.BackupAnomaly
		ba := &backupAnomalyModel{ShrinkPercent: prior.ShrinkPercent, SlowFactor: prior.SlowFactor, Failures: prior.Failures, Off: prior.Off}
		if p.Backups != nil && p.Backups.Anomaly != nil {
			a := p.Backups.Anomaly
			ba.ShrinkPercent, ba.SlowFactor, ba.Failures = optInt(a.ShrinkPercent, prior.ShrinkPercent), optInt(a.SlowFactor, prior.SlowFactor), optInt(a.Failures, prior.Failures)
			ba.Off = optBool(a.Off, prior.Off)
		} else {
			ba.ShrinkPercent, ba.SlowFactor, ba.Failures, ba.Off = optInt(0, prior.ShrinkPercent), optInt(0, prior.SlowFactor), optInt(0, prior.Failures), optBool(false, prior.Off)
		}
		m.BackupAnomaly = ba
	}
	if !m.TrashDays.IsNull() { // only when managed here
		days := int64(7) // stored as nothing: the default
		if p.TrashDays != nil {
			days = *p.TrashDays
		}
		m.TrashDays = types.Int64Value(days)
	}
	if m.LogExclusions != nil { // only when managed here
		ex := []logExclusionModel{}
		var rules []apiLogExclusion
		if p.Logs != nil {
			rules = p.Logs.Exclude
		}
		for i, e := range rules {
			prior := logExclusionModel{Environment: types.StringNull(), App: types.StringNull(), Service: types.StringNull(), Stream: types.StringNull(),
				Contains: types.StringNull(), Regex: types.StringNull(), Sample: types.Int64Null(), Note: types.StringNull()}
			if i < len(m.LogExclusions) {
				prior = m.LogExclusions[i]
			}
			ex = append(ex, logExclusionModel{Environment: optString(e.Environment, prior.Environment), App: optString(e.App, prior.App),
				Service: optString(e.Service, prior.Service), Stream: optString(e.Stream, prior.Stream), Contains: optString(e.Contains, prior.Contains),
				Regex: optString(e.Regex, prior.Regex), Sample: optInt(e.Sample, prior.Sample), Note: optString(e.Note, prior.Note)})
		}
		m.LogExclusions = ex
	}
	if !m.Archived.IsNull() { // only when managed here
		m.Archived = types.BoolValue(p.Archived != nil)
	}
	if !m.BuildPool.IsNull() { // only when managed here
		pool := ""
		if p.Builds != nil {
			pool = p.Builds.Pool
		}
		m.BuildPool = types.StringValue(pool)
	}
	m.Costs = costsState(p.Costs, m.Costs)     // only when managed here
	m.Digest = digestState(p.Digest, m.Digest) // likewise
	if !m.IdleDays.IsNull() {                  // only when managed here
		days := int64(14) // stored as nothing: the default
		if p.IdleDays != nil {
			days = *p.IdleDays
		}
		m.IdleDays = types.Int64Value(days)
	}
	if m.Terminal != nil { // only when managed here
		t := p.Terminal
		if t == nil {
			t = &struct {
				RequireRecording bool  `json:"require_recording,omitempty"`
				RequireReason    bool  `json:"require_reason,omitempty"`
				RequireApproval  bool  `json:"require_approval,omitempty"`
				MaxMinutes       int64 `json:"max_minutes,omitempty"`
			}{}
		}
		m.Terminal = &terminalModel{RequireRecording: types.BoolValue(t.RequireRecording),
			RequireReason: optBool(t.RequireReason, m.Terminal.RequireReason), RequireApproval: optBool(t.RequireApproval, m.Terminal.RequireApproval),
			MaxMinutes: optInt(t.MaxMinutes, m.Terminal.MaxMinutes)}
	}
	fillPipeline(p.Pipeline, m)
	if m.Secrets != nil { // only when managed here
		if p.Secrets == nil {
			m.Secrets = nil
		} else {
			prior := *m.Secrets
			sc := &secretsModel{MaxAgeDays: optInt(p.Secrets.MaxAgeDays, prior.MaxAgeDays), Patterns: prior.Patterns}
			if len(p.Secrets.AutoRotate) > 0 || prior.AutoRotate != nil {
				sc.AutoRotate = []autoRotateModel{}
				for i, r := range p.Secrets.AutoRotate {
					var pr autoRotateModel
					if i < len(prior.AutoRotate) {
						pr = prior.AutoRotate[i]
					}
					sc.AutoRotate = append(sc.AutoRotate, autoRotateModel{Patterns: listOf(r.Patterns, pr.Patterns), EveryDays: types.Int64Value(r.EveryDays),
						Environments: listOf(r.Environments, pr.Environments), Format: optString(r.Format, pr.Format)})
				}
			}
			if len(p.Secrets.Patterns) > 0 || !prior.Patterns.IsNull() {
				vals := []attr.Value{}
				for _, v := range p.Secrets.Patterns {
					vals = append(vals, types.StringValue(v))
				}
				sc.Patterns = types.ListValueMust(types.StringType, vals)
			}
			m.Secrets = sc
		}
	}
}

// fillPipeline sets the managed pipeline from the stored one; optional
// settings left out of the configuration stay null while unset.
func fillPipeline(p *apiPipeline, m *projectModel) {
	if m.Pipeline == nil { // only when managed here
		return
	}
	if p == nil {
		m.Pipeline = nil
		return
	}
	prior := *m.Pipeline
	pm := &pipelineModel{Apps: prior.Apps, Paused: optBool(p.Paused, prior.Paused)}
	if len(p.Apps) > 0 || !prior.Apps.IsNull() {
		pm.Apps = listOf(p.Apps, prior.Apps)
	}
	for i, st := range p.Stages {
		ps := pipelineStageModel{Soak: types.StringNull(), AllowAlerts: types.BoolNull(), MaxBurnRate: types.Float64Null()}
		if i < len(prior.Stages) {
			ps = prior.Stages[i]
		}
		burn := ps.MaxBurnRate
		if st.MaxBurnRate != 0 || !burn.IsNull() {
			burn = types.Float64Value(st.MaxBurnRate)
		}
		pm.Stages = append(pm.Stages, pipelineStageModel{Environment: types.StringValue(st.Environment), Soak: optString(st.Soak, ps.Soak),
			AllowAlerts: optBool(st.AllowAlerts, ps.AllowAlerts), MaxBurnRate: burn})
	}
	m.Pipeline = pm
}

// fillQuota sets the managed quota's limits from the stored one; a limit
// left out of the configuration stays null while it is 0.
func fillQuota(p *apiQuota, m *projectModel) {
	if m.Quota == nil { // only when managed here
		return
	}
	if p == nil {
		p = &apiQuota{}
	}
	set := func(v int64, prior types.Int64) types.Int64 {
		if v != 0 || !prior.IsNull() {
			return types.Int64Value(v)
		}
		return prior
	}
	q := *m.Quota
	m.Quota = &quotaModel{CPU: set(p.CPU, q.CPU), MemoryMB: set(p.MemoryMB, q.MemoryMB), Apps: set(p.Apps, q.Apps),
		Databases: set(p.Databases, q.Databases), Volumes: set(p.Volumes, q.Volumes), VolumeGB: set(p.VolumeGB, q.VolumeGB), GPUs: set(p.GPUs, q.GPUs)}
}

// fillBudget keeps the configured budget when the stored one means the
// same (defaults the server filled in).
func fillBudget(p *apiBudget, m *projectModel) {
	if m.Budget == nil { // only when managed here
		return
	}
	if p == nil {
		m.Budget = nil
		return
	}
	prior := *m.Budget
	bg := &budgetModel{Monthly: prior.Monthly, Environments: prior.Environments, Basis: prior.Basis, Thresholds: prior.Thresholds}
	if p.Monthly != 0 || !prior.Monthly.IsNull() {
		bg.Monthly = types.Float64Value(p.Monthly)
	}
	if len(p.Environments) > 0 || !prior.Environments.IsNull() {
		vals := map[string]attr.Value{}
		for k, v := range p.Environments {
			vals[k] = types.Float64Value(v)
		}
		bg.Environments = types.MapValueMust(types.Float64Type, vals)
	}
	if p.Basis != "reserved" || !prior.Basis.IsNull() {
		bg.Basis = types.StringValue(p.Basis)
	}
	if !slices.Equal(p.Thresholds, []int64{80, 100}) || !prior.Thresholds.IsNull() {
		vals := []attr.Value{}
		for _, t := range p.Thresholds {
			vals = append(vals, types.Int64Value(t))
		}
		bg.Thresholds = types.ListValueMust(types.Int64Type, vals)
	}
	m.Budget = bg
}

func (r *projectResource) write(ctx context.Context, m, prior *projectModel) error {
	name := m.Name.ValueString()
	base := "/api/projects/" + url.PathEscape(name)
	// An archived project is read-only: unarchive before the PUT, archive
	// after it (archived = true/false; omitted leaves it as it is).
	was := false
	maxPinned := int64(0) // kept when backup_anomaly writes the project's backups
	if cur, err := r.get(ctx, name); err == nil {
		was = cur.Archived != nil
		if cur.Backups != nil {
			maxPinned = cur.Backups.MaxPinned
		}
	} else if !errors.Is(err, errNotFound) {
		return err
	}
	managed := !m.Archived.IsNull() && !m.Archived.IsUnknown()
	want := was
	if managed {
		want = m.Archived.ValueBool()
	}
	if was && !want {
		if err := r.c.do(ctx, "POST", base+"/unarchive", map[string]any{}, nil); err != nil {
			return fmt.Errorf("unarchive: %w", err)
		}
	}
	if was && want && prior != nil {
		// Read-only while archived: a change would be lost.
		a, _ := json.Marshal(r.body(ctx, m))
		b, _ := json.Marshal(r.body(ctx, prior))
		if !bytes.Equal(a, b) {
			return errors.New("project is archived: set archived = false to change other attributes")
		}
	}
	if !(was && want) {
		// The answer is the stored project (a list right after may not have it).
		var p apiProject
		body := r.body(ctx, m)
		if ba := m.BackupAnomaly; ba != nil {
			an := map[string]any{}
			if ba.Off.ValueBool() {
				an["off"] = true
			}
			for k, v := range map[string]types.Int64{"shrink_percent": ba.ShrinkPercent, "slow_factor": ba.SlowFactor, "failures": ba.Failures} {
				if !v.IsNull() && !v.IsUnknown() && v.ValueInt64() > 0 {
					an[k] = v.ValueInt64()
				}
			}
			bk := map[string]any{}
			if maxPinned > 0 {
				bk["max_pinned"] = maxPinned
			}
			if len(an) > 0 {
				bk["anomaly"] = an
			}
			body["backups"] = bk // {}: removes them
		}
		if err := r.c.do(ctx, "PUT", base, body, &p); err != nil {
			return err
		}
		if !want {
			r.fill(&p, m)
			return nil
		}
		if !was {
			if err := r.c.do(ctx, "POST", base+"/archive", map[string]any{"reason": "terraform"}, nil); err != nil {
				return fmt.Errorf("archive: %w", err)
			}
		}
	}
	p, err := r.get(ctx, name)
	if err != nil {
		return err
	}
	r.fill(p, m)
	return nil
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m, nil); err != nil {
		resp.Diagnostics.AddError("create project", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.get(ctx, m.ID.ValueString())
	if errors.Is(err, errNotFound) {
		resp.State.RemoveResource(ctx)
		return
	} else if err != nil {
		resp.Diagnostics.AddError("read project", err.Error())
		return
	}
	r.fill(p, &m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var prior projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m, &prior); err != nil {
		resp.Diagnostics.AddError("update project", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.c.do(ctx, "DELETE", "/api/projects/"+url.PathEscape(m.ID.ValueString()), nil, nil); err != nil && !errors.Is(err, errNotFound) {
		resp.Diagnostics.AddError("delete project", err.Error())
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}
