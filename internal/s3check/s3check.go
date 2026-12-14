// Package s3check proves S3-compatible storage settings work before a
// component uses them: it writes a small object and deletes it, signed
// with AWS Signature Version 4 (path-style URLs, as R2, B2 and MinIO
// accept). Just enough of S3 for that; no SDK.
package s3check

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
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
		hc = &http.Client{Timeout: 20 * time.Second}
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
	Sign(req, body, c.AccessKey, c.SecretKey, region(c), time.Now())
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
	if xml.Unmarshal(b, &e) == nil && e.Code != "" {
		return fmt.Errorf("%s: %s %s", res.Status, e.Code, e.Message)
	}
	return fmt.Errorf("%s", res.Status)
}

// Sign adds AWS Signature Version 4 headers for service s3 to req. Every
// header already set on req is signed, with host, x-amz-date and
// x-amz-content-sha256.
func Sign(req *http.Request, body []byte, accessKey, secretKey, region string, now time.Time) {
	t := now.UTC()
	amzDate := t.Format("20060102T150405Z")
	day := t.Format("20060102")
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	if req.Header.Get("X-Amz-Content-Sha256") == "" {
		req.Header.Set("X-Amz-Content-Sha256", payload)
	} else {
		payload = req.Header.Get("X-Amz-Content-Sha256")
	}
	req.Header.Set("X-Amz-Date", amzDate)

	headers := map[string]string{"host": req.URL.Host}
	for k, v := range req.Header {
		headers[strings.ToLower(k)] = strings.TrimSpace(strings.Join(v, ","))
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{req.Method, escapePath(req.URL.Path), canonicalQuery(req.URL.Query()),
		canonHeaders.String(), signed, payload}, "\n")
	scope := day + "/" + region + "/s3/aws4_request"
	h := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	k := hmacSHA256([]byte("AWS4"+secretKey), day)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, scope, signed, sig))
}

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// escapePath URI-encodes each path segment as SigV4 wants (S3: once).
func escapePath(p string) string {
	if p == "" {
		return "/"
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = uriEncode(s)
	}
	return strings.Join(segs, "/")
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, uriEncode(k)+"="+uriEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

func uriEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
