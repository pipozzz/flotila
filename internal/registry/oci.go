package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Manifests and blobs (OCI distribution API), for image signatures: the
// digest a tag points to, reading a signature manifest and its blobs, and
// pushing them.

// Manifest media types the registry is asked for.
var manifestTypes = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}

// ErrNotFound: the registry has no such manifest or blob.
var ErrNotFound = errors.New("not found in the registry")

// session talks to one repository, keeping the Authorization header the
// registry asked for (a new challenge, e.g. for push, gets a new one).
type session struct {
	c     *Client
	hc    *http.Client
	ref   Ref
	base  string
	user  string
	pass  string
	authz string
}

func (c *Client) session(image string) *session {
	r := Parse(image)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	scheme := "https"
	if h, _, _ := strings.Cut(r.Host, ":"); h == "localhost" || h == "127.0.0.1" || slices.Contains(c.Insecure, r.Host) {
		scheme = "http"
	}
	s := &session{c: c, hc: hc, ref: r, base: fmt.Sprintf("%s://%s/v2/%s", scheme, r.Host, r.Repo)}
	if c.Auth != nil {
		s.user, s.pass = c.Auth(r.Host)
	}
	return s
}

// do sends a request (body may be nil), answering one auth challenge.
func (s *session) do(ctx context.Context, method, u string, body []byte, hdr map[string]string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		if s.authz != "" {
			req.Header.Set("Authorization", s.authz)
		}
		resp, err := s.hc.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized || attempt > 0 {
			return resp, nil
		}
		ch := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		if s.authz, err = authorize(ctx, s.hc, ch, s.user, s.pass); err != nil {
			return nil, fmt.Errorf("%s: %w", s.ref.Name, err)
		}
	}
}

func httpError(what string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return fmt.Errorf("%s: HTTP %d %s", what, resp.StatusCode, strings.TrimSpace(string(b)))
}

// reference is the tag or digest of an image ("latest" if none).
func reference(image string) string {
	if _, d, ok := strings.Cut(image, "@"); ok {
		return d
	}
	if t := Parse(image).Tag; t != "" {
		return t
	}
	return "latest"
}

// Digest is the manifest digest the image's tag points to now.
func (c *Client) Digest(ctx context.Context, image string) (string, error) {
	s := c.session(image)
	ref := reference(image)
	resp, err := s.do(ctx, http.MethodHead, s.base+"/manifests/"+ref, nil, map[string]string{"Accept": strings.Join(manifestTypes, ", ")})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", httpError(s.ref.Name+":"+ref, resp)
	}
	if d := resp.Header.Get("Docker-Content-Digest"); strings.HasPrefix(d, "sha256:") {
		return d, nil
	}
	// No digest header: GET the manifest and hash it.
	b, _, err := c.Manifest(ctx, image, ref)
	if err != nil {
		return "", err
	}
	return DigestOf(b), nil
}

// DigestOf is the sha256 digest of a blob or manifest.
func DigestOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// Manifest reads a manifest of the image's repository by tag or digest.
func (c *Client) Manifest(ctx context.Context, image, ref string) ([]byte, string, error) {
	s := c.session(image)
	accept := append([]string{}, manifestTypes...)
	resp, err := s.do(ctx, http.MethodGet, s.base+"/manifests/"+ref, nil, map[string]string{"Accept": strings.Join(accept, ", ")})
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", httpError(s.ref.Name+":"+ref, resp)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.Header.Get("Content-Type"), err
}

// Blob reads a (small) blob of the image's repository, checking its digest.
func (c *Client) Blob(ctx context.Context, image, digest string) ([]byte, error) {
	s := c.session(image)
	resp, err := s.do(ctx, http.MethodGet, s.base+"/blobs/"+digest, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpError(s.ref.Name+"@"+digest, resp)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if DigestOf(b) != digest {
		return nil, fmt.Errorf("blob %s: digest mismatch", digest)
	}
	return b, nil
}

// PutBlob uploads a blob (monolithic upload) and returns its digest.
func (c *Client) PutBlob(ctx context.Context, image string, data []byte) (string, error) {
	s := c.session(image)
	digest := DigestOf(data)
	if resp, err := s.do(ctx, http.MethodHead, s.base+"/blobs/"+digest, nil, nil); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return digest, nil // already there
		}
	}
	resp, err := s.do(ctx, http.MethodPost, s.base+"/blobs/uploads/", []byte{}, nil)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return "", httpError(s.ref.Name+": start upload", resp)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.Header.Get("Location") == "" {
		return "", fmt.Errorf("%s: upload: no location", s.ref.Name)
	}
	base, _ := url.Parse(s.base + "/")
	u := base.ResolveReference(loc)
	q := u.Query()
	q.Set("digest", digest)
	u.RawQuery = q.Encode()
	resp, err = s.do(ctx, http.MethodPut, u.String(), data, map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return "", httpError(s.ref.Name+": upload", resp)
	}
	return digest, nil
}

// PutManifest stores a manifest under a tag.
func (c *Client) PutManifest(ctx context.Context, image, tag, mediaType string, data []byte) error {
	s := c.session(image)
	resp, err := s.do(ctx, http.MethodPut, s.base+"/manifests/"+tag, data, map[string]string{"Content-Type": mediaType})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return httpError(s.ref.Name+":"+tag, resp)
	}
	return nil
}

// Referrer is a manifest that refers to another (OCI 1.1 subject), as a
// referrers index lists it.
type Referrer struct {
	MediaType    string            `json:"mediaType"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType"`
	Annotations  map[string]string `json:"annotations,omitempty"`
}

// Referrers lists the manifests that refer to digest in the image's
// repository: the OCI 1.1 referrers API, or the tag sha256-<hex> that
// registries without it keep the index under.
func (c *Client) Referrers(ctx context.Context, image, digest string) ([]Referrer, error) {
	s := c.session(image)
	var raw []byte
	resp, err := s.do(ctx, http.MethodGet, s.base+"/referrers/"+digest, nil, map[string]string{"Accept": "application/vnd.oci.image.index.v1+json"})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/vnd.oci.image.index.v1+json") {
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
	} else {
		resp.Body.Close()
		raw, _, err = c.Manifest(ctx, image, strings.Replace(digest, ":", "-", 1))
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	var idx struct {
		Manifests []Referrer `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("referrers of %s: %w", digest, err)
	}
	return idx.Manifests, nil
}
