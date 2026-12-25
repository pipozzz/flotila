package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Build image retention: what a tag points to and how big it is, and
// deleting a manifest by digest (which removes every tag pointing to it).

// ErrDeleteUnsupported: the registry refuses deletes (registry:2 without
// REGISTRY_STORAGE_DELETE_ENABLED answers 405).
var ErrDeleteUnsupported = errors.New("the registry does not allow deleting images")

// Described is a tag's manifest digest and the image's size: config and
// layers, summed over the platforms of an index (attestations left out).
// An index (a multi-platform build) also lists its platforms' manifests.
type Described struct {
	Digest    string
	Size      int64
	Platforms []string // os/arch[/variant] of an index's images
	Children  []string // their manifest digests
}

// maxIndexChildren bounds the manifests of an index read (BuildKit pairs
// each platform's image with an attestation manifest).
const maxIndexChildren = 16

type ociManifest struct {
	MediaType string `json:"mediaType"`
	Config    struct {
		Size int64 `json:"size"`
	} `json:"config"`
	Layers []struct {
		Size int64 `json:"size"`
	} `json:"layers"`
	Manifests []indexEntry `json:"manifests"`
}

type indexEntry struct {
	Digest      string            `json:"digest"`
	Annotations map[string]string `json:"annotations"`
	Platform    *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	} `json:"platform"`
}

// attestation: a BuildKit attestation manifest (provenance, SBOM) of an
// index, not an image of a platform.
func (e indexEntry) attestation() bool {
	return e.Annotations["vnd.docker.reference.type"] != "" ||
		e.Platform != nil && e.Platform.OS == "unknown" && e.Platform.Architecture == "unknown"
}

// platform is the entry's os/arch[/variant] ("" when not given).
func (e indexEntry) platform() string {
	if e.Platform == nil || e.Platform.OS == "" {
		return ""
	}
	p := e.Platform.OS + "/" + e.Platform.Architecture
	if e.Platform.Variant != "" {
		p += "/" + e.Platform.Variant
	}
	return p
}

// PlatformManifest is one platform's image of an index.
type PlatformManifest struct {
	Platform string
	Digest   string
}

// PlatformManifests lists the platforms' images of the index at digest
// (attestations left out); nil when the manifest is a single image.
func (c *Client) PlatformManifests(ctx context.Context, image, digest string) ([]PlatformManifest, error) {
	b, _, err := c.Manifest(ctx, image, digest)
	if err != nil {
		return nil, err
	}
	var m ociManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest %s: %w", digest, err)
	}
	var out []PlatformManifest
	for i, e := range m.Manifests {
		if i >= maxIndexChildren {
			break
		}
		if !e.attestation() && strings.HasPrefix(e.Digest, "sha256:") {
			out = append(out, PlatformManifest{Platform: e.platform(), Digest: e.Digest})
		}
	}
	return out, nil
}

// BuildKitAttestations lists the digests of the attestation manifests
// BuildKit put into the index at digest (its own provenance and SBOMs);
// nil for a single image.
func (c *Client) BuildKitAttestations(ctx context.Context, image, digest string) ([]string, error) {
	b, _, err := c.Manifest(ctx, image, digest)
	if err != nil {
		return nil, err
	}
	var m ociManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest %s: %w", digest, err)
	}
	var out []string
	for i, e := range m.Manifests {
		if i >= maxIndexChildren {
			break
		}
		if e.Annotations["vnd.docker.reference.type"] == "attestation-manifest" && strings.HasPrefix(e.Digest, "sha256:") {
			out = append(out, e.Digest)
		}
	}
	return out, nil
}

// Describe reads the manifest the reference (tag or digest) points to.
func (c *Client) Describe(ctx context.Context, image, ref string) (Described, error) {
	b, _, err := c.Manifest(ctx, image, ref)
	if err != nil {
		return Described{}, err
	}
	d := Described{Digest: DigestOf(b)}
	var m ociManifest
	if json.Unmarshal(b, &m) != nil {
		return d, nil
	}
	if len(m.Manifests) == 0 {
		d.Size = manifestSize(m)
		return d, nil
	}
	for i, child := range m.Manifests {
		if i >= maxIndexChildren {
			break
		}
		if child.attestation() {
			continue
		}
		d.Children = append(d.Children, child.Digest)
		if p := child.platform(); p != "" {
			d.Platforms = append(d.Platforms, p)
		}
		cb, _, err := c.Manifest(ctx, image, child.Digest)
		if err != nil {
			continue
		}
		var cm ociManifest
		if json.Unmarshal(cb, &cm) == nil {
			d.Size += manifestSize(cm)
		}
	}
	return d, nil
}

func manifestSize(m ociManifest) int64 {
	n := m.Config.Size
	for _, l := range m.Layers {
		n += l.Size
	}
	return n
}

// DeleteManifest deletes the manifest digest (sha256:...) from the
// image's repository, and with it every tag that points to it. Already
// gone is not an error.
func (c *Client) DeleteManifest(ctx context.Context, image, digest string) error {
	if !strings.HasPrefix(digest, "sha256:") {
		return fmt.Errorf("delete: %q is not a digest", digest)
	}
	s := c.session(image)
	resp, err := s.do(ctx, http.MethodDelete, s.base+"/manifests/"+digest, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted, http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	case http.StatusMethodNotAllowed, http.StatusUnsupportedMediaType:
		return ErrDeleteUnsupported
	}
	return httpError(s.ref.Name+"@"+digest, resp)
}

// RepoTags lists the tags of the image's repository; a repository the
// registry does not know yet has none.
func (c *Client) RepoTags(ctx context.Context, image string) ([]string, error) {
	tags, err := c.Tags(ctx, image)
	if err != nil && (strings.Contains(err.Error(), "HTTP 404") || errors.Is(err, ErrNotFound)) {
		return nil, nil
	}
	return tags, err
}

// Catalog lists the registry's repositories (the catalog API, which
// zot and registry:2 serve), at most 10 000.
func (c *Client) Catalog(ctx context.Context, host string) ([]string, error) {
	s := c.session(host + "/x")
	root := strings.TrimSuffix(s.base, "/x")
	next := root + "/_catalog?n=1000"
	var out []string
	for page := 0; next != "" && page < 10; page++ {
		resp, err := s.do(ctx, http.MethodGet, next, nil, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			err := httpError(host+": catalog", resp)
			resp.Body.Close()
			return nil, err
		}
		var body struct {
			Repositories []string `json:"repositories"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: catalog: %w", host, err)
		}
		out = append(out, body.Repositories...)
		next = ""
		if m := linkRe.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
			if u, err := url.Parse(m[1]); err == nil {
				base, _ := url.Parse(root + "/")
				next = base.ResolveReference(u).String()
			}
		}
	}
	return out, nil
}
