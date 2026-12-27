package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// ErrNoConfig: the image was read, but names no config (so no entrypoint).
var ErrNoConfig = errors.New("the manifest has no image config (schema 1 manifests are not supported)")

// ImageConfig is what an image's config says about running it: the facts
// the app form fills in (port, volumes, user, health check). Env values
// are never kept: only their names.
type ImageConfig struct {
	Image        string            `json:"image"`
	Digest       string            `json:"digest"`             // the manifest read (a platform's when the tag is an index)
	Platform     string            `json:"platform,omitempty"` // os/arch[/variant] of the config read
	Platforms    []string          `json:"platforms,omitempty"`
	Size         int64             `json:"size"` // config + layers (compressed) of that platform
	Created      string            `json:"created,omitempty"`
	User         string            `json:"user,omitempty"`
	WorkingDir   string            `json:"working_dir,omitempty"`
	ExposedPorts []string          `json:"exposed_ports,omitempty"` // "8080/tcp", sorted by number
	Volumes      []string          `json:"volumes,omitempty"`
	Entrypoint   []string          `json:"entrypoint,omitempty"`
	Cmd          []string          `json:"cmd,omitempty"`
	EnvKeys      []string          `json:"env_keys,omitempty"`
	Healthcheck  *Healthcheck      `json:"healthcheck,omitempty"`
	StopSignal   string            `json:"stop_signal,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"` // org.opencontainers.image.* only
}

// Healthcheck is the image's HEALTHCHECK (durations in seconds).
type Healthcheck struct {
	Test        []string `json:"test"`
	Interval    float64  `json:"interval,omitempty"`
	Timeout     float64  `json:"timeout,omitempty"`
	StartPeriod float64  `json:"start_period,omitempty"`
	Retries     int      `json:"retries,omitempty"`
}

type inspectManifest struct {
	Config struct {
		Digest string `json:"digest"`
		Size   int64  `json:"size"`
	} `json:"config"`
	Layers []struct {
		Size int64 `json:"size"`
	} `json:"layers"`
	Manifests []indexEntry `json:"manifests"`
}

type imageConfigBlob struct {
	Created      string `json:"created"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
	Config       struct {
		User         string              `json:"User"`
		WorkingDir   string              `json:"WorkingDir"`
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
		Volumes      map[string]struct{} `json:"Volumes"`
		Entrypoint   []string            `json:"Entrypoint"`
		Cmd          []string            `json:"Cmd"`
		Env          []string            `json:"Env"`
		Labels       map[string]string   `json:"Labels"`
		StopSignal   string              `json:"StopSignal"`
		Healthcheck  *struct {
			Test        []string `json:"Test"`
			Interval    int64    `json:"Interval"`
			Timeout     int64    `json:"Timeout"`
			StartPeriod int64    `json:"StartPeriod"`
			Retries     int      `json:"Retries"`
		} `json:"Healthcheck"`
	} `json:"config"`
}

// Inspect reads the config of the image (tag or digest). For an image
// index it picks the platform: the first of prefer that the index has,
// else linux/amd64, else the first image of the index.
func (c *Client) Inspect(ctx context.Context, image string, prefer ...string) (*ImageConfig, error) {
	ref := reference(image)
	b, _, err := c.Manifest(ctx, image, ref)
	if err != nil {
		return nil, err
	}
	var m inspectManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest of %s: %w", image, err)
	}
	out := &ImageConfig{Image: image, Digest: DigestOf(b)}
	if len(m.Manifests) > 0 {
		var plats []PlatformManifest
		for i, e := range m.Manifests {
			if i >= maxIndexChildren {
				break
			}
			if !e.attestation() && strings.HasPrefix(e.Digest, "sha256:") {
				plats = append(plats, PlatformManifest{Platform: e.platform(), Digest: e.Digest})
			}
		}
		if len(plats) == 0 {
			return nil, fmt.Errorf("%s: the image index has no images", image)
		}
		pick := plats[0]
	choose:
		for _, want := range append(slices.Clone(prefer), "linux/amd64") {
			for _, p := range plats {
				if p.Platform == want {
					pick = p
					break choose
				}
			}
		}
		for _, p := range plats {
			if p.Platform != "" {
				out.Platforms = append(out.Platforms, p.Platform)
			}
		}
		if b, _, err = c.Manifest(ctx, image, pick.Digest); err != nil {
			return nil, err
		}
		m = inspectManifest{}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("manifest %s: %w", pick.Digest, err)
		}
		out.Digest, out.Platform = pick.Digest, pick.Platform
	}
	if !strings.HasPrefix(m.Config.Digest, "sha256:") {
		return nil, fmt.Errorf("%s: %w", image, ErrNoConfig)
	}
	raw, err := c.Blob(ctx, image, m.Config.Digest)
	if err != nil {
		return nil, err
	}
	var cfg imageConfigBlob
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("config of %s: %w", image, err)
	}
	out.Size = m.Config.Size
	for _, l := range m.Layers {
		out.Size += l.Size
	}
	if out.Platform == "" && cfg.OS != "" {
		out.Platform = cfg.OS + "/" + cfg.Architecture
		if cfg.Variant != "" {
			out.Platform += "/" + cfg.Variant
		}
	}
	if len(out.Platforms) == 0 && out.Platform != "" {
		out.Platforms = []string{out.Platform}
	}
	out.Created = cfg.Created
	k := cfg.Config
	out.User, out.WorkingDir, out.StopSignal = k.User, k.WorkingDir, k.StopSignal
	out.Entrypoint, out.Cmd = k.Entrypoint, k.Cmd
	for p := range k.ExposedPorts {
		out.ExposedPorts = append(out.ExposedPorts, p)
	}
	sort.Slice(out.ExposedPorts, func(i, j int) bool {
		a, b := out.ExposedPorts[i], out.ExposedPorts[j]
		if na, nb := portNum(a), portNum(b); na != nb {
			return na < nb
		}
		return a < b
	})
	for v := range k.Volumes {
		out.Volumes = append(out.Volumes, v)
	}
	sort.Strings(out.Volumes)
	for _, e := range k.Env {
		name, _, _ := strings.Cut(e, "=")
		if name != "" && !slices.Contains(out.EnvKeys, name) {
			out.EnvKeys = append(out.EnvKeys, name)
		}
	}
	for l, v := range k.Labels {
		if strings.HasPrefix(l, "org.opencontainers.image.") {
			if out.Labels == nil {
				out.Labels = map[string]string{}
			}
			out.Labels[l] = v
		}
	}
	if h := k.Healthcheck; h != nil && len(h.Test) > 0 && h.Test[0] != "NONE" {
		sec := func(ns int64) float64 { return time.Duration(ns).Seconds() }
		out.Healthcheck = &Healthcheck{Test: h.Test, Interval: sec(h.Interval), Timeout: sec(h.Timeout), StartPeriod: sec(h.StartPeriod), Retries: h.Retries}
	}
	return out, nil
}

// portNum is the number of "8080/tcp" (0 when not a number).
func portNum(p string) int {
	n, _, _ := strings.Cut(p, "/")
	v := 0
	for _, r := range n {
		if r < '0' || r > '9' {
			return 0
		}
		v = v*10 + int(r-'0')
		if v > 65535 {
			return 0
		}
	}
	return v
}
