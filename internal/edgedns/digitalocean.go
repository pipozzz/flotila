package edgedns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// DigitalOceanEndpoint is the DigitalOcean API; tests point it at a fake.
var DigitalOceanEndpoint = "https://api.digitalocean.com/v2"

// DigitalOcean is a client for DigitalOcean's domains API. The token needs
// the domain read and update scopes (or full access).
type DigitalOcean struct {
	Token string
	HTTP  *http.Client
}

func (d *DigitalOcean) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, DigitalOceanEndpoint+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+d.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient(d.HTTP).Do(req)
	if err != nil {
		return 0, fmt.Errorf("DigitalOcean: %w", err)
	}
	defer resp.Body.Close()
	b := readBody(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		msg := http.StatusText(resp.StatusCode)
		if json.Unmarshal(b, &e) == nil && e.Message != "" {
			msg = e.Message
		}
		return resp.StatusCode, &APIError{Provider: "DigitalOcean", Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, &APIError{Provider: "DigitalOcean", Status: resp.StatusCode, Message: "unreadable answer: " + err.Error()}
		}
	}
	return resp.StatusCode, nil
}

// Zone: DigitalOcean's domains are the zones; a missing one is a 404.
func (d *DigitalOcean) Zone(ctx context.Context, name string) (Zone, error) {
	for _, cand := range zoneCandidates(name) {
		var out struct {
			Domain struct {
				Name string `json:"name"`
			} `json:"domain"`
		}
		status, err := d.do(ctx, "GET", "/domains/"+url.PathEscape(cand), nil, &out)
		if status == 404 {
			continue
		} else if err != nil {
			return Zone{}, err
		}
		return Zone{ID: cand, Name: cand}, nil
	}
	return Zone{}, &NoZoneError{Provider: "DigitalOcean", Name: name}
}

func (d *DigitalOcean) Records(ctx context.Context, z Zone, name string) ([]Record, error) {
	var out struct {
		Records []struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
			Data string `json:"data"`
		} `json:"domain_records"`
	}
	// The name filter wants the full name.
	q := url.Values{"type": {"A"}, "name": {name}, "per_page": {"200"}}
	if _, err := d.do(ctx, "GET", "/domains/"+url.PathEscape(z.ID)+"/records?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	var rs []Record
	for _, r := range out.Records {
		if r.Type == "A" {
			rs = append(rs, Record{ID: strconv.FormatInt(r.ID, 10), Name: name, Content: r.Data})
		}
	}
	return rs, nil
}

// Create adds an A record; its name is relative to the domain ("@": apex).
func (d *DigitalOcean) Create(ctx context.Context, z Zone, name, ip string, ttl int) error {
	_, err := d.do(ctx, "POST", "/domains/"+url.PathEscape(z.ID)+"/records", map[string]any{
		"type": "A", "name": relName(z, name), "data": ip, "ttl": ttl,
	}, nil)
	return err
}

func (d *DigitalOcean) Delete(ctx context.Context, z Zone, name string, r Record) error {
	_, err := d.do(ctx, "DELETE", "/domains/"+url.PathEscape(z.ID)+"/records/"+url.PathEscape(r.ID), nil, nil)
	return err
}
