// Package s3check proves S3-compatible storage settings work before a
// component uses them: it writes a small object and deletes it, signed
// with AWS Signature Version 4 (path-style URLs, as R2, B2 and MinIO
// accept). Just enough of S3 for that; no SDK.
package s3check

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/sigv4"
)

// Config is where and how to reach the bucket.
type Config struct {
	Endpoint  string // https://<account>.r2.cloudflarestorage.com; "" = AWS (s3.<region>.amazonaws.com)
	Region    string // "auto" for R2; "" = us-east-1
	Bucket    string
	AccessKey string
	SecretKey string
}

// Check writes and deletes <prefix>.flotila-check in the bucket.
func Check(ctx context.Context, c Config, prefix string, hc *http.Client) error {
	if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return fmt.Errorf("bucket, access key and secret key are required")
	}
	if hc == nil {
		hc = netguard.Private.Client(20 * time.Second)
	}
	key := strings.TrimPrefix(prefix+".flotila-check", "/")
	body := []byte("flotila storage check " + time.Now().UTC().Format(time.RFC3339))
	if err := do(ctx, hc, c, http.MethodPut, key, body, http.StatusOK); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := do(ctx, hc, c, http.MethodDelete, key, nil, http.StatusNoContent); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

// Ping asks the bucket for an object that need not exist: nil when the
// storage answers for this bucket and these keys.
func Ping(ctx context.Context, c Config, hc *http.Client) error {
	err := do(ctx, hc, c, http.MethodGet, ".flotila-ping", nil, http.StatusOK)
	var e *statusError
	// AccessDenied: a missing object, to keys that may not list the bucket.
	if errors.As(err, &e) && (e.code == "NoSuchKey" || e.code == "AccessDenied") {
		return nil
	}
	return err
}

// statusError is an answer of the storage that is not a success.
type statusError struct{ status, code, message string }

func (e *statusError) Error() string {
	if e.code == "" {
		return e.status
	}
	return e.status + ": " + e.code + " " + e.message
}

func objectURL(c Config, key string) (*url.URL, error) {
	ep := c.Endpoint
	if ep == "" {
		ep = "https://s3." + region(c) + ".amazonaws.com"
	}
	u, err := url.Parse(strings.TrimSuffix(ep, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("endpoint %q: not an http(s) URL", c.Endpoint)
	}
	u.Path = u.Path + "/" + c.Bucket + "/" + key
	return u, nil
}

func region(c Config) string {
	if c.Region == "" {
		return "us-east-1"
	}
	return c.Region
}

func do(ctx context.Context, hc *http.Client, c Config, method, key string, body []byte, want int) error {
	u, err := objectURL(c, key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	sigv4.Sign(req, body, c.AccessKey, c.SecretKey, region(c), "s3", time.Now())
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode == want || (res.StatusCode >= 200 && res.StatusCode < 300) {
		return nil
	}
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(b, &e) != nil {
		e.Code = ""
	}
	return &statusError{res.Status, e.Code, e.Message}
}
