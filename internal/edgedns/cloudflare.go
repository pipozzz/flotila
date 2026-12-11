// Package edgedns keeps DNS A records pointing at the healthy edge nodes:
// a DNS provider client (Cloudflare) and the decision which addresses the
// records should have.
package edgedns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CloudflareEndpoint is the Cloudflare API; tests point it at a fake.
var CloudflareEndpoint = "https://api.cloudflare.com/client/v4"

// Comment marks the records flotila manages (shown in the Cloudflare
// dashboard).
const Comment = "managed by flotila (edge DNS)"

// Record is an A record.
type Record struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"` // the IPv4 address
}

// Cloudflare is a client for the DNS parts of the Cloudflare API. The token
// needs Zone:Read and DNS:Edit on the zones of the names.
type Cloudflare struct {
	Token string
	HTTP  *http.Client
}

// APIError is an error answer of the Cloudflare API.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("cloudflare: %s (%d)", e.Message, e.Status) }

// Unauthorized reports whether err means the token was refused.
func Unauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403)
}

type envelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func (c *Cloudflare) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, CloudflareEndpoint+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare: %w", err)
	}
	defer resp.Body.Close()
	var env envelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return &APIError{Status: resp.StatusCode, Message: "unreadable answer: " + err.Error()}
	}
	if resp.StatusCode >= 300 || !env.Success {
		msgs := []string{}
		for _, e := range env.Errors {
			msgs = append(msgs, e.Message)
		}
		if len(msgs) == 0 {
			msgs = append(msgs, http.StatusText(resp.StatusCode))
		}
		status := resp.StatusCode
		if status < 300 {
			status = 400
		}
		return &APIError{Status: status, Message: strings.Join(msgs, "; ")}
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Zone finds the zone a name is in (the longest zone name that is a suffix
// of it): its ID and name.
func (c *Cloudflare) Zone(ctx context.Context, name string) (id, zone string, err error) {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	for i := 0; i+1 < len(labels); i++ {
		cand := strings.Join(labels[i:], ".")
		var zs []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.do(ctx, "GET", "/zones?"+url.Values{"name": {cand}}.Encode(), nil, &zs); err != nil {
			return "", "", err
		}
		for _, z := range zs {
			if z.Name == cand {
				return z.ID, z.Name, nil
			}
		}
	}
	return "", "", fmt.Errorf("no Cloudflare zone for %s that this token can read", name)
}

// Records lists the A records of name.
func (c *Cloudflare) Records(ctx context.Context, zoneID, name string) ([]Record, error) {
	var rs []Record
	q := url.Values{"type": {"A"}, "name": {name}, "per_page": {"100"}}
	if err := c.do(ctx, "GET", "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), nil, &rs); err != nil {
		return nil, err
	}
	return rs, nil
}

// Create adds an A record (not proxied: the edge terminates TLS itself).
func (c *Cloudflare) Create(ctx context.Context, zoneID, name, ip string, ttl int) error {
	return c.do(ctx, "POST", "/zones/"+url.PathEscape(zoneID)+"/dns_records", map[string]any{
		"type": "A", "name": name, "content": ip, "ttl": ttl, "proxied": false, "comment": Comment,
	}, nil)
}

// Delete removes a record.
func (c *Cloudflare) Delete(ctx context.Context, zoneID, id string) error {
	return c.do(ctx, "DELETE", "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, nil)
}
