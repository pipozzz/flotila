package provider

import (
	"context"
	"path"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// containerModel: Docker options of a service's app task or a sidecar
// (docs: Concepts, Container options).
type containerModel struct {
	User       types.String `tfsdk:"user"`
	WorkingDir types.String `tfsdk:"working_dir"`
	Init       types.Bool   `tfsdk:"init"`
	Hostname   types.String `tfsdk:"hostname"`
	ShmSizeMB  types.Int64  `tfsdk:"shm_size_mb"`
	Tmpfs      []tmpfsModel `tfsdk:"tmpfs"`
	Ulimits    types.Map    `tfsdk:"ulimits"`
	ExtraHosts types.List   `tfsdk:"extra_hosts"`
}

type tmpfsModel struct {
	Path   types.String `tfsdk:"path"`
	SizeMB types.Int64  `tfsdk:"size_mb"`
}

type apiContainer struct {
	User       string            `json:"user,omitempty"`
	WorkingDir string            `json:"working_dir,omitempty"`
	Init       bool              `json:"init,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	ShmSizeMB  int64             `json:"shm_size_mb,omitempty"`
	Tmpfs      []apiTmpfs        `json:"tmpfs,omitempty"`
	Ulimits    map[string]string `json:"ulimits,omitempty"`
	ExtraHosts []string          `json:"extra_hosts,omitempty"`
}

type apiTmpfs struct {
	Path   string `json:"path"`
	SizeMB int64  `json:"size_mb,omitempty"`
}

const tmpfsDefaultMB = 64 // app.DefaultTmpfsMB

func containerSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "Docker options of the task (docs: Concepts, Container options). Privileged mode, capabilities, devices, sysctls and security options are not available.",
		Attributes: map[string]schema.Attribute{
			"user":        schema.StringAttribute{Optional: true, Description: "Run as uid[:gid] or a user[:group] of the image, e.g. 1000:1000; never root."},
			"working_dir": schema.StringAttribute{Optional: true, Description: "Replaces the image's WORKDIR (an absolute path)."},
			"init":        schema.BoolAttribute{Optional: true, Description: "Run Docker's init (tini) as PID 1: reaps zombies and forwards signals."},
			"hostname":    schema.StringAttribute{Optional: true, Description: "The container's hostname (lowercase letters, digits, dashes and dots, at most 63 characters)."},
			"shm_size_mb": schema.Int64Attribute{Optional: true, Description: "Size of /dev/shm in MB, 1-4096 (Docker's default 64). Used shared memory counts against the memory limit."},
			"tmpfs": schema.ListNestedAttribute{Optional: true,
				Description: "In-memory directories (at most 4); their contents count against the memory limit.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"path":    schema.StringAttribute{Required: true, Description: "An absolute path, not a system directory or a volume's path."},
					"size_mb": schema.Int64Attribute{Optional: true, Description: "Size in MB, 1-4096 (default 64)."},
				}}},
			"ulimits": schema.MapAttribute{Optional: true, ElementType: types.StringType,
				Description: "Resource limits by name (nofile, nproc, memlock, core) as \"soft:hard\" or one number for both; memlock and core take -1 or unlimited."},
			"extra_hosts": schema.ListAttribute{Optional: true, ElementType: types.StringType,
				Description: "/etc/hosts entries \"name:ip\" (at most 20; IP addresses only, not loopback, link-local or cloud metadata)."},
		}}
}

func containerBody(ctx context.Context, c *containerModel) map[string]any {
	m := map[string]any{}
	for k, v := range map[string]types.String{"user": c.User, "working_dir": c.WorkingDir, "hostname": c.Hostname} {
		if s := strings.TrimSpace(v.ValueString()); s != "" {
			m[k] = s
		}
	}
	if c.Init.ValueBool() {
		m["init"] = true
	}
	if p := intPtr(c.ShmSizeMB); p != nil {
		m["shm_size_mb"] = *p
	}
	var tmpfs []map[string]any
	for _, t := range c.Tmpfs {
		tm := map[string]any{"path": t.Path.ValueString()}
		if p := intPtr(t.SizeMB); p != nil {
			tm["size_mb"] = *p
		}
		tmpfs = append(tmpfs, tm)
	}
	if len(tmpfs) > 0 {
		m["tmpfs"] = tmpfs
	}
	if u := strMap(ctx, c.Ulimits); len(u) > 0 {
		m["ulimits"] = u
	}
	if h := strList(ctx, c.ExtraHosts); len(h) > 0 {
		m["extra_hosts"] = h
	}
	return m
}

// ulimitNorm writes a limit like the API: "n" as "n:n", unlimited as -1.
func ulimitNorm(v string) string {
	s, h, both := strings.Cut(strings.TrimSpace(v), ":")
	if !both {
		h = s
	}
	f := func(x string) string {
		if x = strings.TrimSpace(x); x == "unlimited" {
			return "-1"
		}
		return x
	}
	return f(s) + ":" + f(h)
}

// hostNorm writes an extra host like the API: name:ip, name lowercase.
func hostNorm(h string) string {
	h = strings.TrimSpace(h)
	name, ip, ok := strings.Cut(h, "=")
	if !ok {
		name, ip, _ = strings.Cut(h, ":")
	}
	return strings.ToLower(strings.TrimSpace(name)) + ":" + strings.TrimSpace(ip)
}

// containerState keeps the configured spelling of what the API normalizes
// (ulimits "1024" -> "1024:1024", "a=ip" -> "a:ip", tmpfs default sizes).
func containerState(a *apiContainer, prior *containerModel) *containerModel {
	if a == nil {
		if prior != nil && len(containerBody(context.Background(), prior)) == 0 {
			return prior // an empty block: the API keeps none
		}
		return nil
	}
	if prior == nil {
		prior = &containerModel{User: types.StringNull(), WorkingDir: types.StringNull(), Init: types.BoolNull(), Hostname: types.StringNull(),
			ShmSizeMB: types.Int64Null(), Ulimits: types.MapNull(types.StringType), ExtraHosts: types.ListNull(types.StringType)}
	}
	m := &containerModel{User: optString(a.User, prior.User), WorkingDir: optString(a.WorkingDir, prior.WorkingDir),
		Init: optBool(a.Init, prior.Init), Hostname: optString(a.Hostname, prior.Hostname), ShmSizeMB: optInt(a.ShmSizeMB, prior.ShmSizeMB)}
	if p := prior.WorkingDir.ValueString(); p != "" && path.Clean(strings.TrimSpace(p)) == a.WorkingDir {
		m.WorkingDir = prior.WorkingDir
	}
	if p := prior.Hostname.ValueString(); p != "" && strings.ToLower(strings.TrimSpace(p)) == a.Hostname {
		m.Hostname = prior.Hostname
	}
	for i, t := range a.Tmpfs {
		pt := tmpfsModel{SizeMB: types.Int64Null()}
		if i < len(prior.Tmpfs) {
			pt = prior.Tmpfs[i]
		}
		tm := tmpfsModel{Path: types.StringValue(t.Path), SizeMB: optDefault(t.SizeMB, tmpfsDefaultMB, pt.SizeMB)}
		if p := pt.Path.ValueString(); p != "" && path.Clean(strings.TrimSpace(p)) == t.Path {
			tm.Path = pt.Path
		}
		m.Tmpfs = append(m.Tmpfs, tm)
	}
	if len(m.Tmpfs) == 0 && prior.Tmpfs != nil {
		m.Tmpfs = []tmpfsModel{}
	}
	// Ulimits and extra hosts: the prior values when they mean the same.
	m.Ulimits = mapOf(a.Ulimits, prior.Ulimits)
	if !prior.Ulimits.IsNull() && !prior.Ulimits.IsUnknown() && len(prior.Ulimits.Elements()) == len(a.Ulimits) {
		same := true
		for k, v := range prior.Ulimits.Elements() {
			s, _ := v.(types.String)
			if a.Ulimits[strings.ToLower(k)] != ulimitNorm(s.ValueString()) {
				same = false
			}
		}
		if same {
			m.Ulimits = prior.Ulimits
		}
	}
	m.ExtraHosts = listOf(a.ExtraHosts, prior.ExtraHosts)
	if !prior.ExtraHosts.IsNull() && !prior.ExtraHosts.IsUnknown() && len(prior.ExtraHosts.Elements()) == len(a.ExtraHosts) {
		same := true
		for i, v := range prior.ExtraHosts.Elements() {
			s, _ := v.(types.String)
			if hostNorm(s.ValueString()) != a.ExtraHosts[i] {
				same = false
			}
		}
		if same {
			m.ExtraHosts = prior.ExtraHosts
		}
	}
	return m
}
