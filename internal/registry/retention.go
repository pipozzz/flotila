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
type Described struct {
	Digest string
	Size   int64
}

type ociManifest struct {
	MediaType string `json:"mediaType"`
	Config    struct {
		Size int64 `json:"size"`
	} `json:"config"`
	Layers []struct {
		Size int64 `json:"size"`
	} `json:"layers"`
	Manifests []struct {
		Digest      string            `json:"digest"`
		Annotations map[string]string `json:"annotations"`
	} `json:"manifests"`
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
		if i >= 8 {
			break
		}
		if child.Annotations["vnd.docker.reference.type"] != "" {
			continue // a BuildKit attestation manifest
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
