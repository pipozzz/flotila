// Package edgedns keeps DNS A records pointing at the healthy edge nodes:
// DNS provider clients (Cloudflare, AWS Route 53, Hetzner, DigitalOcean)
// and the decision which addresses the records should have.
package edgedns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CloudflareEndpoint is the Cloudflare API; tests point it at a fake.
var CloudflareEndpoint = "https://api.cloudflare.com/client/v4"

// Cloudflare is a client for the DNS parts of the Cloudflare API. The token
// needs Zone:Read and DNS:Edit on the zones of the names.
type Cloudflare struct {
	Token string
	Note  string // the comment of new records ("": Comment)
	HTTP  *http.Client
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
		return fmt.Errorf("Cloudflare: %w", err)
	}
	defer resp.Body.Close()
	var env envelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return &APIError{Provider: "Cloudflare", Status: resp.StatusCode, Message: "unreadable answer: " + err.Error()}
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
		return &APIError{Provider: "Cloudflare", Status: status, Message: strings.Join(msgs, "; ")}
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Zone finds the zone a name is in (the longest zone name that is a suffix
// of it).
func (c *Cloudflare) Zone(ctx context.Context, name string) (Zone, error) {
	for _, cand := range zoneCandidates(name) {
		var zs []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.do(ctx, "GET", "/zones?"+url.Values{"name": {cand}}.Encode(), nil, &zs); err != nil {
			return Zone{}, err
		}
		for _, z := range zs {
			if z.Name == cand {
				return Zone{ID: z.ID, Name: z.Name}, nil
			}
		}
	}
	return Zone{}, &NoZoneError{Provider: "Cloudflare", Name: name}
}

// Records lists the A records of name.
func (c *Cloudflare) Records(ctx context.Context, z Zone, name string) ([]Record, error) {
	var rs []Record
	q := url.Values{"type": {"A"}, "name": {name}, "per_page": {"100"}}
	if err := c.do(ctx, "GET", "/zones/"+url.PathEscape(z.ID)+"/dns_records?"+q.Encode(), nil, &rs); err != nil {
		return nil, err
	}
	return rs, nil
}

// Create adds an A record (not proxied: the edge terminates TLS itself).
func (c *Cloudflare) Create(ctx context.Context, z Zone, name, ip string, ttl int) error {
	return c.do(ctx, "POST", "/zones/"+url.PathEscape(z.ID)+"/dns_records", map[string]any{
		"type": "A", "name": name, "content": ip, "ttl": ttl, "proxied": false, "comment": note(c.Note),
	}, nil)
}

// Adjust gives a record the TTL and turns the proxy off.
func (c *Cloudflare) Adjust(ctx context.Context, z Zone, name string, r Record, ttl int) error {
	return c.do(ctx, "PATCH", "/zones/"+url.PathEscape(z.ID)+"/dns_records/"+url.PathEscape(r.ID), map[string]any{"ttl": ttl, "proxied": false}, nil)
}

// Delete removes a record.
func (c *Cloudflare) Delete(ctx context.Context, z Zone, name string, r Record) error {
	return c.do(ctx, "DELETE", "/zones/"+url.PathEscape(z.ID)+"/dns_records/"+url.PathEscape(r.ID), nil, nil)
}
