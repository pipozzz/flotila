package app

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Container holds Docker options of a service's app task or a sidecar
// (Service.Container, Sidecar.Container, JSON "container") that images
// often expect: the user, the working directory, an init process, the
// hostname, /dev/shm's size, tmpfs mounts, resource limits (ulimits) and
// extra /etc/hosts entries, and hardening: a read-only root filesystem,
// dropped capabilities and no-new-privileges. None of them reaches the
// host: privileged mode, added capabilities, devices, sysctls and other
// security options stay refused (render/hostaccess_test.go). Rendered by
// render/container.go.
type Container struct {
	// User runs the task's process as uid[:gid] or a user[:group] of the
	// image ("1000:1000", "node"); never root (uid 0): an image that runs
	// as root does so without this setting.
	User string `json:"user,omitempty"`
	// WorkingDir replaces the image's WORKDIR (an absolute path).
	WorkingDir string `json:"working_dir,omitempty"`
	// Init runs Docker's init (tini) as PID 1: it reaps zombies and
	// forwards signals to the app.
	Init bool `json:"init,omitempty"`
	// Hostname of the container (default: Docker's, the container ID).
	Hostname string `json:"hostname,omitempty"`
	// ShmSizeMB: the size of /dev/shm (1-4096; Docker's default is 64 MB).
	// Shared memory counts against the task's memory limit when used.
	ShmSizeMB int `json:"shm_size_mb,omitempty"`
	// Tmpfs: in-memory directories (at most 4), counted against the
	// task's memory limit when filled.
	Tmpfs []Tmpfs `json:"tmpfs,omitempty"`
	// Ulimits: resource limits by name (UlimitNames) as "soft:hard" (a
	// single number sets both; -1 or "unlimited" for memlock and core).
	Ulimits map[string]string `json:"ulimits,omitempty"`
	// ExtraHosts: /etc/hosts entries "name:ip" (at most 20; IP addresses
	// only, never loopback, link-local or cloud metadata addresses).
	ExtraHosts []string `json:"extra_hosts,omitempty"`
	// ReadOnly mounts the root filesystem read-only (Docker's
	// readonly_rootfs). Volumes, config files, tmpfs mounts and /alloc,
	// /local, /secrets stay writable; /tmp gets a tmpfs of DefaultTmpfsMB
	// unless the container has one there or a volume or config file is
	// at or under /tmp (TmpForReadOnly).
	ReadOnly bool `json:"read_only,omitempty"`
	// CapDrop: Linux capabilities taken from the process (Docker's
	// cap_drop), names from CapNames without CAP_ or ALL alone. Adding
	// capabilities is not possible.
	CapDrop []string `json:"cap_drop,omitempty"`
	// NoNewPrivileges stops the process from gaining privileges through
	// setuid binaries or file capabilities (Docker's security_opt
	// "no-new-privileges"). nil means false: records stored before it
	// existed keep running as they did. putApp sets it to true for a
	// service's app task when the service is new and the request leaves
	// it out, and keeps the stored value of an existing service when the
	// request leaves it out (server/hardening defaults).
	NoNewPrivileges *bool `json:"no_new_privileges,omitempty"`
}

// Tmpfs is an in-memory directory in the container.
type Tmpfs struct {
	Path   string `json:"path"`
	SizeMB int    `json:"size_mb,omitempty"` // 1-4096; default 64
}

// Bounds of container options.
const (
	MaxShmSizeMB      = 4096
	MaxTmpfs          = 4
	MaxTmpfsSizeMB    = 4096
	DefaultTmpfsMB    = 64
	MaxExtraHosts     = 20
	maxUlimitCount    = 1 << 20 // nofile, nproc
	maxUlimitBytes    = 64 << 30
	maxContainerField = 255
)

// CapNames are the capabilities cap_drop may name: Docker's default set
// (dropping one outside it changes nothing), or ALL.
var CapNames = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD",
	"NET_BIND_SERVICE", "NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// UlimitNames are the resource limits a container may set.
var UlimitNames = []string{"nofile", "nproc", "memlock", "core"}

var (
	containerUserRe = regexp.MustCompile(`^([0-9]{1,10}|[a-z_][a-z0-9_.-]{0,31})(:([0-9]{1,10}|[a-z_][a-z0-9_.-]{0,31}))?$`)
	hostnameRe      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	// tmpfsReserved: directories a tmpfs may not replace.
	tmpfsReserved = []string{"/", "/proc", "/sys", "/dev", "/dev/shm", "/etc", "/alloc", "/local", "/secrets", "/usr", "/bin", "/sbin", "/lib"}
	// metadataIPs are cloud metadata addresses outside link-local
	// (as internal/netguard refuses them).
	metadataIPs = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200"), netip.MustParseAddr("168.63.129.16")}
)

// Empty reports whether no option is set.
func (c *Container) Empty() bool {
	return c == nil || c.User == "" && c.WorkingDir == "" && !c.Init && c.Hostname == "" && c.ShmSizeMB == 0 &&
		len(c.Tmpfs) == 0 && len(c.Ulimits) == 0 && len(c.ExtraHosts) == 0 && !c.ReadOnly && len(c.CapDrop) == 0 &&
		c.NoNewPrivileges == nil
}

// NNP reports whether no-new-privileges is on (nil = off).
func (c *Container) NNP() bool { return c != nil && c.NoNewPrivileges != nil && *c.NoNewPrivileges }

// Hardened reports whether every hardening option is on: a read-only
// root filesystem, all capabilities dropped and no-new-privileges.
func (c *Container) Hardened() bool {
	return c != nil && c.ReadOnly && slices.Equal(c.CapDrop, []string{"ALL"}) && c.NNP()
}

// TmpForReadOnly reports whether a read-only container gets the
// automatic tmpfs at /tmp: not when it has a tmpfs there itself, nor when
// one of paths (volumes, config files) is /tmp or below it.
func (c *Container) TmpForReadOnly(paths ...string) bool {
	if c == nil || !c.ReadOnly || slices.ContainsFunc(c.Tmpfs, func(t Tmpfs) bool { return t.Path == "/tmp" }) {
		return false
	}
	return !slices.ContainsFunc(paths, func(p string) bool { return p == "/tmp" || strings.HasPrefix(p, "/tmp/") })
}

// TmpForReadOnly is the container's TmpForReadOnly with the service's
// volumes and config files.
func (sv *Service) TmpForReadOnly() bool {
	var paths []string
	for _, v := range sv.Volumes {
		paths = append(paths, v.Path)
	}
	for _, f := range sv.Files {
		paths = append(paths, f.Path)
	}
	return sv.Container.TmpForReadOnly(paths...)
}

// normalize trims the fields, cleans paths, writes ulimits as soft:hard
// and extra hosts as name:ip ("name=ip" too), and fills tmpfs sizes.
// An empty container becomes nil.
func normalizeContainer(cp **Container) {
	c := *cp
	if c == nil {
		return
	}
	c.User, c.Hostname = strings.TrimSpace(c.User), strings.ToLower(strings.TrimSpace(c.Hostname))
	if c.WorkingDir = strings.TrimSpace(c.WorkingDir); strings.HasPrefix(c.WorkingDir, "/") {
		c.WorkingDir = path.Clean(c.WorkingDir)
	}
	for i := range c.Tmpfs {
		t := &c.Tmpfs[i]
		if t.Path = strings.TrimSpace(t.Path); strings.HasPrefix(t.Path, "/") {
			t.Path = path.Clean(t.Path)
		}
		if t.SizeMB == 0 {
			t.SizeMB = DefaultTmpfsMB
		}
	}
	if len(c.Ulimits) > 0 {
		u := map[string]string{}
		for k, v := range c.Ulimits {
			k = strings.ToLower(strings.TrimSpace(k))
			if soft, hard, err := parseUlimit(k, v); err == nil {
				v = strconv.FormatInt(soft, 10) + ":" + strconv.FormatInt(hard, 10)
			}
			u[k] = strings.TrimSpace(v)
		}
		c.Ulimits = u
	} else {
		c.Ulimits = nil
	}
	for i, h := range c.ExtraHosts {
		h = strings.TrimSpace(h)
		name, ip, ok := strings.Cut(h, "=")
		if !ok {
			name, ip, _ = strings.Cut(h, ":")
		}
		ip = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ip), "["), "]")
		if a, err := netip.ParseAddr(ip); err == nil {
			ip = a.String()
		}
		c.ExtraHosts[i] = strings.ToLower(strings.TrimSpace(name)) + ":" + ip
	}
	var caps []string
	for _, k := range c.CapDrop {
		k = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(k)), "CAP_")
		if k == "ALL" {
			caps = []string{"ALL"}
			break
		}
		if k != "" && !slices.Contains(caps, k) {
			caps = append(caps, k)
		}
	}
	c.CapDrop = caps
	if len(c.Tmpfs) == 0 {
		c.Tmpfs = nil
	}
	if len(c.ExtraHosts) == 0 {
		c.ExtraHosts = nil
	}
	if c.Empty() {
		*cp = nil
	}
}

// parseUlimit reads "soft:hard", "n" or "unlimited" (-1, memlock and
// core only) and checks the bounds.
func parseUlimit(name, v string) (soft, hard int64, err error) {
	if !slices.Contains(UlimitNames, name) {
		return 0, 0, fmt.Errorf("ulimits: %q: one of %s", name, strings.Join(UlimitNames, ", "))
	}
	bytes := name == "memlock" || name == "core"
	num := func(s string) (int64, error) {
		s = strings.TrimSpace(s)
		if s == "unlimited" && bytes {
			return -1, nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		switch {
		case err != nil:
			return 0, errors.New("not a number")
		case bytes && (n < -1 || n > maxUlimitBytes):
			return 0, errors.New("bytes from 0 to 64 GiB, or -1 (unlimited)")
		case !bytes && (n < 1 || n > maxUlimitCount):
			return 0, fmt.Errorf("from 1 to %d", maxUlimitCount)
		}
		return n, nil
	}
	s, h, both := strings.Cut(strings.TrimSpace(v), ":")
	if soft, err = num(s); err != nil {
		return 0, 0, fmt.Errorf("ulimits: %s: %v", name, err)
	}
	hard = soft
	if both {
		if hard, err = num(h); err != nil {
			return 0, 0, fmt.Errorf("ulimits: %s: %v", name, err)
		}
	}
	if hard != -1 && (soft == -1 || soft > hard) {
		return 0, 0, fmt.Errorf("ulimits: %s: the soft limit is above the hard one", name)
	}
	return soft, hard, nil
}

// SplitExtraHost splits a normalized "name:ip".
func SplitExtraHost(h string) (name, ip string) {
	name, ip, _ = strings.Cut(h, ":")
	return name, ip
}

// validate checks the options; pre names the service or sidecar.
func (c *Container) validate(pre string) []error {
	if c == nil {
		return nil
	}
	pre += "container: "
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(pre+f, a...)) }
	if c.User != "" {
		user, _, _ := strings.Cut(c.User, ":")
		switch {
		case !containerUserRe.MatchString(c.User):
			bad("user: uid[:gid] or a user[:group] of the image, like 1000:1000 or node")
		case user == "root" || strings.Trim(user, "0") == "" && user != "":
			bad("user: not root (an image that runs as root does so without user)")
		}
	}
	if c.WorkingDir != "" && (!HostPathRe.MatchString(c.WorkingDir) || len(c.WorkingDir) > maxContainerField) {
		bad("working_dir: an absolute path like /app")
	}
	if c.Hostname != "" && (len(c.Hostname) > 63 || !hostnameRe.MatchString(c.Hostname)) {
		bad("hostname: lowercase letters, digits, dashes and dots, at most 63 characters")
	}
	if c.ShmSizeMB < 0 || c.ShmSizeMB > MaxShmSizeMB {
		bad("shm_size_mb: 1-%d", MaxShmSizeMB)
	}
	if len(c.Tmpfs) > MaxTmpfs {
		bad("tmpfs: at most %d", MaxTmpfs)
	}
	seen := map[string]bool{}
	for _, t := range c.Tmpfs {
		switch {
		case !HostPathRe.MatchString(t.Path) || len(t.Path) > maxContainerField:
			bad("tmpfs %q: an absolute path like /tmp/cache", t.Path)
		case slices.Contains(tmpfsReserved, t.Path) || strings.HasPrefix(t.Path, "/proc/") || strings.HasPrefix(t.Path, "/sys/"):
			bad("tmpfs %s: a system directory", t.Path)
		case seen[t.Path]:
			bad("tmpfs %s twice", t.Path)
		case t.SizeMB < 1 || t.SizeMB > MaxTmpfsSizeMB:
			bad("tmpfs %s: size_mb 1-%d", t.Path, MaxTmpfsSizeMB)
		}
		seen[t.Path] = true
	}
	for _, k := range slices.Sorted(maps.Keys(c.Ulimits)) {
		if _, _, err := parseUlimit(k, c.Ulimits[k]); err != nil {
			errs = append(errs, errors.New(pre+err.Error()))
		}
	}
	if len(c.ExtraHosts) > MaxExtraHosts {
		bad("extra_hosts: at most %d", MaxExtraHosts)
	}
	names := map[string]bool{}
	for _, h := range c.ExtraHosts {
		name, ip := SplitExtraHost(h)
		a, err := netip.ParseAddr(ip)
		switch {
		case len(name) > 253 || !hostnameRe.MatchString(name):
			bad("extra_hosts %q: name:ip with a host name like db.internal", h)
		case err != nil || a.Zone() != "":
			bad("extra_hosts %q: name:ip with an IP address (names are not resolved)", h)
		case a.Unmap().IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
			a.IsMulticast() || slices.Contains(metadataIPs, a.Unmap()):
			bad("extra_hosts %s: not a loopback, link-local, multicast or cloud metadata address", h)
		case names[name]:
			bad("extra_hosts: %s twice", name)
		}
		names[name] = true
	}
	for _, k := range c.CapDrop {
		if k != "ALL" && !slices.Contains(CapNames, k) {
			bad("cap_drop %q: ALL or one of %s", k, strings.Join(CapNames, ", "))
		}
	}
	return errs
}

func (sv *Service) validateContainer(pre string) []error {
	errs := sv.Container.validate(pre)
	if c := sv.Container; c != nil {
		for _, t := range c.Tmpfs {
			if slices.ContainsFunc(sv.Volumes, func(v Volume) bool { return v.Path == t.Path }) {
				errs = append(errs, fmt.Errorf(pre+"container: tmpfs %s is a volume's path", t.Path))
			}
			for _, f := range sv.Files {
				if f.Path == t.Path || strings.HasPrefix(f.Path, t.Path+"/") {
					errs = append(errs, fmt.Errorf(pre+"container: tmpfs %s would hide the config file %s", t.Path, f.Path))
				}
			}
		}
	}
	return errs
}

// CheckContainer normalizes c like Defaults and returns it (nil when
// empty) with the first problem Validate would report (the imports check
// each option apart this way).
func CheckContainer(c *Container) (*Container, error) {
	normalizeContainer(&c)
	if errs := c.validate(""); len(errs) > 0 {
		return c, errs[0]
	}
	return c, nil
}

// DefaultNoNewPrivileges fills each service's container.no_new_privileges
// that a request left out: the stored service's value (old's service of
// the same name; nil stays nil, so apps saved before the option existed
// keep running as they did), or true for a service old does not have.
// putApp and plans call it; sidecars keep what they say (default off).
func (a *App) DefaultNoNewPrivileges(old *App) {
	for i := range a.Services {
		sv := &a.Services[i]
		if sv.Container != nil && sv.Container.NoNewPrivileges != nil {
			continue
		}
		var v *bool
		var prev *Service
		if old != nil {
			prev = old.Service(sv.Name)
		}
		switch {
		case prev == nil:
			v = new(true)
		case prev.Container != nil && prev.Container.NoNewPrivileges != nil:
			v = new(*prev.Container.NoNewPrivileges)
		default:
			continue
		}
		if sv.Container == nil {
			sv.Container = &Container{}
		}
		sv.Container.NoNewPrivileges = v
	}
}
