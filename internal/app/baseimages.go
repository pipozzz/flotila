package app

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Base image updates (source.base_updates): a build records the images its
// Dockerfile starts from (every stage's FROM and COPY --from of an
// external image) with their digests; a loop looks for newer digests of
// the same tags and notifies or rebuilds (server/baseupdates.go).

// Policies of source.base_updates.
const (
	BaseUpdatesOff     = "off"
	BaseUpdatesNotify  = "notify"
	BaseUpdatesRebuild = "rebuild"
)

// BaseUpdatesPolicies are the values of source.base_updates ("" = off).
var BaseUpdatesPolicies = []string{BaseUpdatesOff, BaseUpdatesNotify, BaseUpdatesRebuild}

// BasePolicy is the source's base_updates policy: off, notify or rebuild.
func (g *GitSource) BasePolicy() string {
	if g == nil || g.BaseUpdates == "" || g.FromApp != "" {
		return BaseUpdatesOff
	}
	return g.BaseUpdates
}

func (g *GitSource) validateBaseUpdates() []error {
	if g.BaseUpdates != "" && !slices.Contains(BaseUpdatesPolicies, g.BaseUpdates) {
		return []error{fmt.Errorf("source.base_updates: %s", strings.Join(BaseUpdatesPolicies, ", "))}
	}
	if g.Upload && g.BaseUpdates == BaseUpdatesRebuild {
		return []error{fmt.Errorf("source.base_updates: an app built from uploads cannot be rebuilt by flotila (notify or off)")}
	}
	return nil
}

// MaxBaseImages bounds the base images recorded per build.
const MaxBaseImages = 20

// BaseImage is an image a Dockerfile builds from.
type BaseImage struct {
	// Image as the Dockerfile names it, ARGs substituted and ":latest"
	// added when it has no tag (golang:1.23-alpine, ghcr.io/x/y:1).
	Image string `json:"image"`
	// Stages that use it: their names (FROM ... AS name), else "stage <n>"
	// (counted from 0), "copy" for a COPY --from.
	Stages []string `json:"stages,omitempty"`
	// Pinned: the Dockerfile names a digest (image@sha256:...); it never
	// changes, so it is not checked.
	Pinned bool `json:"pinned,omitempty"`
}

var (
	dfArgRe   = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-+])([^}]*))?\}|([A-Za-z_][A-Za-z0-9_]*))`)
	dfImageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
)

// DockerfileBases lists the external images a Dockerfile builds from:
// every stage's FROM that is not an earlier stage or scratch, and COPY
// --from of an image. Global ARGs (before the first FROM) and their
// defaults are substituted, args (the build arguments) overriding them;
// an image that still has a variable is left out with a note. The list
// keeps the Dockerfile's order, one entry per image.
func DockerfileBases(df []byte, args map[string]string) (bases []BaseImage, notes []string) {
	escape := byte('\\')
	vars := map[string]string{}
	var stages []string // stage names, lowercased ("" when unnamed)
	byImage := map[string]int{}
	add := func(image, stage string) {
		if len(bases) >= MaxBaseImages {
			return
		}
		if i, ok := byImage[image]; ok {
			if !slices.Contains(bases[i].Stages, stage) {
				bases[i].Stages = append(bases[i].Stages, stage)
			}
			return
		}
		byImage[image] = len(bases)
		bases = append(bases, BaseImage{Image: image, Stages: []string{stage}, Pinned: strings.Contains(image, "@")})
	}
	subst := func(s string) (string, bool) {
		ok := true
		out := dfArgRe.ReplaceAllStringFunc(s, func(m string) string {
			p := dfArgRe.FindStringSubmatch(m)
			name := p[1] + p[4]
			v, set := vars[name]
			switch p[2] {
			case ":-":
				if v == "" {
					return p[3]
				}
			case "-":
				if !set {
					return p[3]
				}
			case ":+":
				if v != "" {
					return p[3]
				}
				return ""
			case "+":
				if set {
					return p[3]
				}
				return ""
			}
			if !set {
				ok = false
				return m
			}
			return v
		})
		return out, ok && !strings.Contains(out, "$")
	}
	// external resolves an image reference: "" for scratch and stages.
	external := func(ref, where string) string {
		img, ok := subst(ref)
		if !ok {
			notes = append(notes, fmt.Sprintf("%s: %s has a variable without a value; not checked", where, ref))
			return ""
		}
		low := strings.ToLower(img)
		if low == "scratch" || slices.Contains(stages, low) {
			return ""
		}
		if _, err := strconv.Atoi(img); err == nil { // COPY --from=<stage index>
			return ""
		}
		if !dfImageRe.MatchString(img) {
			notes = append(notes, fmt.Sprintf("%s: %q is not an image reference; not checked", where, img))
			return ""
		}
		return NormalizeImage(img)
	}

	seenFrom := false
	for _, line := range dockerfileLines(df, &escape) {
		inst, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		switch strings.ToUpper(inst) {
		case "ARG":
			if seenFrom {
				continue // a stage's ARG: not visible to FROM
			}
			for _, a := range strings.Fields(rest) {
				name, def, hasDef := strings.Cut(a, "=")
				if v, ok := args[name]; ok {
					vars[name] = v
				} else if hasDef {
					vars[name] = strings.Trim(def, `"'`)
				}
			}
		case "FROM":
			seenFrom = true
			f := strings.Fields(rest)
			for len(f) > 0 && strings.HasPrefix(f[0], "--") {
				f = f[1:]
			}
			if len(f) == 0 {
				continue
			}
			name := ""
			if len(f) >= 3 && strings.EqualFold(f[1], "as") {
				name = strings.ToLower(f[2])
			}
			stage := name
			if stage == "" {
				stage = "stage " + strconv.Itoa(len(stages))
			}
			if img := external(f[0], "FROM "+f[0]); img != "" {
				add(img, stage)
			}
			stages = append(stages, name)
		case "COPY":
			for _, a := range strings.Fields(rest) {
				if !strings.HasPrefix(a, "--") {
					break
				}
				if ref, ok := strings.CutPrefix(a, "--from="); ok {
					if img := external(ref, "COPY --from="+ref); img != "" {
						add(img, "copy")
					}
				}
			}
		}
	}
	return bases, notes
}

// dockerfileLines are a Dockerfile's instructions, one per line: comments
// and empty lines dropped, continued lines joined. A "# escape=`" parser
// directive sets *escape.
func dockerfileLines(df []byte, escape *byte) []string {
	var out []string
	var cur strings.Builder
	directives := true
	sc := bufio.NewScanner(bytes.NewReader(df))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") {
			if directives {
				k, v, ok := strings.Cut(strings.TrimSpace(line[1:]), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "escape") && strings.TrimSpace(v) == "`" {
					*escape = '`'
				}
			}
			continue
		}
		directives = false
		if line == "" {
			continue
		}
		if line[len(line)-1] == *escape {
			cur.WriteString(line[:len(line)-1])
			cur.WriteByte(' ')
			continue
		}
		cur.WriteString(line)
		out = append(out, strings.Join(strings.Fields(cur.String()), " "))
		cur.Reset()
	}
	if cur.Len() > 0 {
		out = append(out, strings.Join(strings.Fields(cur.String()), " "))
	}
	return out
}

// NormalizeImage adds ":latest" to an image without a tag or digest.
func NormalizeImage(img string) string {
	if strings.Contains(img, "@") {
		return img
	}
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		return img
	}
	return img + ":latest"
}

// ImageKey is an image's identity for comparing references written in
// different ways: docker.io/library/golang:1.23 and golang:1.23 are one.
func ImageKey(img string) string {
	img, _, _ = strings.Cut(img, "@")
	img = NormalizeImage(img)
	name, tag := img, ""
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		name, tag = img[:i], img[i+1:]
	}
	first, rest, ok := strings.Cut(name, "/")
	host := "docker.io"
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, name = first, rest
	}
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		host = "docker.io"
	}
	if host == "docker.io" && !strings.Contains(name, "/") {
		name = "library/" + name
	}
	return host + "/" + name + ":" + tag
}
