// Package s3client is the small part of the S3 API the storage browser
// needs: list buckets, list objects by prefix, get, put and delete one
// object. Path-style URLs signed with AWS Signature Version 4, uploads
// streamed with an unsigned payload. No SDK.
package s3client

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/sigv4"
)

// Client reaches one S3 endpoint with one key.
type Client struct {
	Endpoint  string // http://10.0.0.5:23456
	Region    string
	AccessKey string
	SecretKey string
	HTTP      *http.Client // nil: http.DefaultClient (requests carry their own context)
}

// Error is an S3 error response.
type Error struct {
	Status  int
	Code    string // NoSuchKey, AccessDenied, ...
	Message string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("s3: %d %s", e.Status, http.StatusText(e.Status))
	}
	if e.Message == "" {
		return "s3: " + e.Code
	}
	return "s3: " + e.Code + ": " + e.Message
}

// Bucket is one bucket the key can see.
type Bucket struct {
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// Object is one object in a listing.
type Object struct {
	Key      string    `json:"key"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	ETag     string    `json:"etag,omitempty"`
}

// Listing is one page of ListObjectsV2.
type Listing struct {
	Prefixes  []string // common prefixes ("folders") with a delimiter
	Objects   []Object
	NextToken string // "" on the last page
}

func (c *Client) do(ctx context.Context, method, bucket, key string, q url.Values, body io.Reader, size int64, hdr http.Header) (*http.Response, error) {
	u, err := url.Parse(strings.TrimSuffix(c.Endpoint, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("s3: endpoint %q is not a URL", c.Endpoint)
	}
	p := "/"
	if bucket != "" {
		p += bucket
		if key != "" {
			p += "/" + key
		}
	}
	u.Path = p
	u.RawPath = sigv4.EscapePath(p)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if body != nil {
		req.ContentLength = size
		req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	}
	region := c.Region
	if region == "" {
		region = "us-east-1"
	}
	sigv4.Sign(req, nil, c.AccessKey, c.SecretKey, region, "s3", time.Now())
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
		e := &Error{Status: res.StatusCode}
		var x struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		if xml.Unmarshal(b, &x) == nil {
			e.Code, e.Message = x.Code, x.Message
		}
		return nil, e
	}
	return res, nil
}

func (c *Client) xml(ctx context.Context, bucket string, q url.Values, v any) error {
	res, err := c.do(ctx, http.MethodGet, bucket, "", q, nil, 0, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return xml.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(v)
}

// Buckets lists the buckets the key can see.
func (c *Client) Buckets(ctx context.Context) ([]Bucket, error) {
	var r struct {
		Buckets []struct {
			Name         string    `xml:"Name"`
			CreationDate time.Time `xml:"CreationDate"`
		} `xml:"Buckets>Bucket"`
	}
	if err := c.xml(ctx, "", nil, &r); err != nil {
		return nil, err
	}
	out := make([]Bucket, 0, len(r.Buckets))
	for _, b := range r.Buckets {
		out = append(out, Bucket{Name: b.Name, Created: b.CreationDate})
	}
	return out, nil
}

// List is one page of the objects under prefix: with delimiter "/" the
// deeper keys come as Prefixes. max <= 0 is the server's default (1000).
func (c *Client) List(ctx context.Context, bucket, prefix, delimiter, token string, max int) (*Listing, error) {
	q := url.Values{"list-type": {"2"}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if delimiter != "" {
		q.Set("delimiter", delimiter)
	}
	if token != "" {
		q.Set("continuation-token", token)
	}
	if max > 0 {
		q.Set("max-keys", strconv.Itoa(max))
	}
	var r struct {
		Contents []struct {
			Key          string    `xml:"Key"`
			Size         int64     `xml:"Size"`
			LastModified time.Time `xml:"LastModified"`
			ETag         string    `xml:"ETag"`
		} `xml:"Contents"`
		CommonPrefixes []struct {
			Prefix string `xml:"Prefix"`
		} `xml:"CommonPrefixes"`
		IsTruncated           bool   `xml:"IsTruncated"`
		NextContinuationToken string `xml:"NextContinuationToken"`
	}
	if err := c.xml(ctx, bucket, q, &r); err != nil {
		return nil, err
	}
	l := &Listing{Prefixes: []string{}, Objects: []Object{}}
	for _, p := range r.CommonPrefixes {
		l.Prefixes = append(l.Prefixes, p.Prefix)
	}
	for _, o := range r.Contents {
		l.Objects = append(l.Objects, Object{Key: o.Key, Size: o.Size, Modified: o.LastModified, ETag: strings.Trim(o.ETag, `"`)})
	}
	if r.IsTruncated {
		l.NextToken = r.NextContinuationToken
	}
	return l, nil
}

// Get opens an object; the caller closes the body.
func (c *Client) Get(ctx context.Context, bucket, key string) (*http.Response, error) {
	if key == "" {
		return nil, fmt.Errorf("s3: a key is required")
	}
	return c.do(ctx, http.MethodGet, bucket, key, nil, nil, 0, nil)
}

// Put streams size bytes of body into an object.
func (c *Client) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	if key == "" {
		return fmt.Errorf("s3: a key is required")
	}
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if body == nil {
		body = strings.NewReader("")
	}
	res, err := c.do(ctx, http.MethodPut, bucket, key, nil, body, size, h)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// Delete removes an object (no error when it does not exist).
func (c *Client) Delete(ctx context.Context, bucket, key string) error {
	if key == "" {
		return fmt.Errorf("s3: a key is required")
	}
	res, err := c.do(ctx, http.MethodDelete, bucket, key, nil, nil, 0, nil)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}
