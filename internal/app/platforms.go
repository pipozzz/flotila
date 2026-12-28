package app

import (
	"fmt"
	"slices"
	"strings"
)

// Multi-platform builds: a git source's platforms are built by BuildKit
// into one image index (QEMU binfmt on the build node for the platforms
// it does not run natively). The app's services, cron jobs, release and
// runs then run on nodes of those architectures only (Nomad's
// ${attr.cpu.arch}, Go's GOARCH names).

// MaxPlatforms bounds source.platforms.
const MaxPlatforms = 4

// PlatformArch maps the platforms a build may name to the node attribute
// cpu.arch of the nodes that run them.
var PlatformArch = map[string]string{
	"linux/amd64":   "amd64",
	"linux/arm64":   "arm64",
	"linux/arm/v7":  "arm",
	"linux/arm/v6":  "arm",
	"linux/386":     "386",
	"linux/ppc64le": "ppc64le",
	"linux/s390x":   "s390x",
	"linux/riscv64": "riscv64",
}

// Platforms is the allow list of source.platforms, sorted.
func Platforms() []string {
	out := make([]string, 0, len(PlatformArch))
	for p := range PlatformArch {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func (g *GitSource) validatePlatforms() []error {
	if len(g.Platforms) == 0 {
		return nil
	}
	var errs []error
	if len(g.Platforms) > MaxPlatforms {
		errs = append(errs, fmt.Errorf("source.platforms: at most %d", MaxPlatforms))
	}
	seen := map[string]bool{}
	for _, p := range g.Platforms {
		switch {
		case PlatformArch[p] == "":
			errs = append(errs, fmt.Errorf("source.platforms: unknown platform %q (%s)", p, strings.Join(Platforms(), ", ")))
		case seen[p]:
			errs = append(errs, fmt.Errorf("source.platforms: %s twice", p))
		}
		seen[p] = true
	}
	return errs
}

// BuildPlatforms are the platforms the app's builds produce (nil: the
// build node's own).
func (a *App) BuildPlatforms() []string {
	if !a.Builds() {
		return nil
	}
	return a.Source.Platforms
}

// Archs are the node architectures (cpu.arch) that run the app's image,
// sorted and unique: those of source.platforms, else what the image itself
// says (ImageArchs); nil: any.
func (a *App) Archs() []string {
	if ps := a.BuildPlatforms(); len(ps) > 0 {
		return ArchsOf(ps)
	}
	return a.ImageArchs
}

// ArchsOf are the node architectures of the platforms ("linux/arm64/v8"),
// sorted and unique; platforms of other systems and unknown ones are left
// out.
func ArchsOf(platforms []string) []string {
	var out []string
	for _, p := range platforms {
		os, rest, _ := strings.Cut(p, "/")
		ar, _, _ := strings.Cut(rest, "/")
		if os == "linux" && PlatformOf(ar) != "" && !slices.Contains(out, ar) {
			out = append(out, ar)
		}
	}
	slices.Sort(out)
	return out
}

// PlatformOf is a platform of the node architecture arch, the newest
// variant for arm ("" if none).
func PlatformOf(arch string) string {
	ps := Platforms()
	for i := len(ps) - 1; i >= 0; i-- {
		if PlatformArch[ps[i]] == arch {
			return ps[i]
		}
	}
	return ""
}
