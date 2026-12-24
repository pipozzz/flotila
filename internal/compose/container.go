package compose

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// container converts the Docker options a service's container block has
// (app/container.go): user, working_dir, init, hostname, shm_size,
// tmpfs (also volumes of type tmpfs), ulimits and extra_hosts, and the
// hardening options read_only, cap_drop and security_opt
// no-new-privileges[:true|false] (other security options dropped with a
// warning). An option flotila refuses (root, a loopback host, an unknown
// ulimit or capability) is dropped with a warning; sizes are clamped to
// flotila's bounds.
func (c *conv) container(n string, sv *app.Service, s map[string]any) {
	ct := &app.Container{}
	try := func(key string, set func(*app.Container)) {
		one := &app.Container{}
		set(one)
		if _, err := app.CheckContainer(one); err != nil {
			c.warn(n, "%s dropped: %s", key, strings.TrimPrefix(err.Error(), "container: "))
			return
		}
		set(ct)
	}
	if v := str(s["user"]); v != "" {
		try("user "+v, func(x *app.Container) { x.User = v })
	}
	if v := str(s["working_dir"]); v != "" {
		try("working_dir "+v, func(x *app.Container) { x.WorkingDir = v })
	}
	if b, ok := s["init"].(bool); ok && b {
		ct.Init = true
	}
	if v := str(s["hostname"]); v != "" {
		try("hostname "+v, func(x *app.Container) { x.Hostname = v })
	}
	if v := str(s["shm_size"]); v != "" {
		if b, ok := parseBytes(v); ok && b > 0 {
			mb := c.clampMB(n, "shm_size "+v, b, app.MaxShmSizeMB)
			ct.ShmSizeMB = mb
		} else {
			c.warn(n, "shm_size %q dropped: not a size", v)
		}
	}
	var tmpfs []string
	switch x := s["tmpfs"].(type) {
	case string:
		tmpfs = []string{x}
	case []any:
		tmpfs = strList(x)
	}
	for _, t := range tmpfs {
		// "/run" or "/run:size=64m,mode=1777" (Docker's --tmpfs).
		p, opts, _ := strings.Cut(t, ":")
		tf := app.Tmpfs{Path: p}
		for _, o := range strings.Split(opts, ",") {
			if k, v, _ := strings.Cut(o, "="); k == "size" {
				if b, ok := parseBytes(v); ok && b > 0 {
					tf.SizeMB = c.clampMB(n, "tmpfs "+p+" size "+v, b, app.MaxTmpfsSizeMB)
				}
			}
		}
		c.addTmpfs(n, ct, tf)
	}
	for _, raw := range asList(s["volumes"]) {
		m, ok := raw.(map[string]any)
		if !ok || str(m["type"]) != "tmpfs" {
			continue
		}
		tf := app.Tmpfs{Path: str(m["target"])}
		if o, ok := m["tmpfs"].(map[string]any); ok {
			if v := str(o["size"]); v != "" {
				if b, ok := parseBytes(v); ok && b > 0 {
					tf.SizeMB = c.clampMB(n, "tmpfs "+tf.Path+" size "+v, b, app.MaxTmpfsSizeMB)
				}
			}
		}
		c.addTmpfs(n, ct, tf)
	}
	if u, ok := s["ulimits"].(map[string]any); ok {
		for _, k := range slices.Sorted(maps.Keys(u)) {
			v := str(u[k])
			if m, ok := u[k].(map[string]any); ok {
				v = str(m["soft"]) + ":" + str(m["hard"])
			}
			try("ulimits "+k, func(x *app.Container) {
				if x.Ulimits == nil {
					x.Ulimits = map[string]string{}
				}
				x.Ulimits[k] = v
			})
		}
	}
	var hosts []string
	switch x := s["extra_hosts"].(type) {
	case []any:
		hosts = strList(x)
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			hosts = append(hosts, k+":"+str(x[k]))
		}
	}
	for _, h := range hosts {
		if strings.HasSuffix(h, "host-gateway") {
			c.warn(n, "extra_hosts %s dropped: the Docker host is not reachable from flotila apps", h)
			continue
		}
		if len(ct.ExtraHosts) >= app.MaxExtraHosts {
			c.warn(n, "extra_hosts %s dropped: at most %d", h, app.MaxExtraHosts)
			continue
		}
		try("extra_hosts "+h, func(x *app.Container) { x.ExtraHosts = append(x.ExtraHosts, h) })
	}
	if b, ok := s["read_only"].(bool); ok && b {
		ct.ReadOnly = true
	}
	var caps []string
	switch x := s["cap_drop"].(type) {
	case string:
		caps = []string{x}
	case []any:
		caps = strList(x)
	}
	for _, k := range caps {
		try("cap_drop "+k, func(x *app.Container) { x.CapDrop = append(x.CapDrop, k) })
	}
	var opts []string
	switch x := s["security_opt"].(type) {
	case string:
		opts = []string{x}
	case []any:
		opts = strList(x)
	}
	for _, o := range opts {
		k, v, _ := strings.Cut(strings.TrimSpace(o), ":")
		if k == "no-new-privileges" {
			if v == "" {
				v = "true"
			}
			if b, err := strconv.ParseBool(v); err == nil {
				ct.NoNewPrivileges = &b
				continue
			}
		}
		c.warn(n, "security_opt %s dropped: no flotila equivalent (only no-new-privileges)", o)
	}
	if ct, _ = app.CheckContainer(ct); ct != nil {
		sv.Container = ct
	}
}

func (c *conv) addTmpfs(n string, ct *app.Container, tf app.Tmpfs) {
	if len(ct.Tmpfs) >= app.MaxTmpfs {
		c.warn(n, "tmpfs %s dropped: at most %d", tf.Path, app.MaxTmpfs)
		return
	}
	if _, err := app.CheckContainer(&app.Container{Tmpfs: []app.Tmpfs{tf}}); err != nil {
		c.warn(n, "tmpfs %s dropped: %s", tf.Path, strings.TrimPrefix(err.Error(), "container: "))
		return
	}
	if slices.ContainsFunc(ct.Tmpfs, func(x app.Tmpfs) bool { return x.Path == tf.Path }) {
		return
	}
	ct.Tmpfs = append(ct.Tmpfs, tf)
}

// clampMB is bytes in MB (at least 1), at most max with a warning.
func (c *conv) clampMB(n, what string, b int64, limit int) int {
	mb := max(1, int((b+(1<<20)-1)>>20))
	if mb > limit {
		c.warn(n, "%s: flotila allows at most %d MB, %d MB is used", what, limit, limit)
		mb = limit
	}
	return mb
}
