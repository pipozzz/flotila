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

// HetznerEndpoint is the Hetzner Cloud API (DNS zones live there since
// November 2025); tests point it at a fake.
var HetznerEndpoint = "https://api.hetzner.cloud/v1"

// Hetzner is a client for the DNS parts of the Hetzner Cloud API. The
// token is a project's API token with read and write access; the zones
// must be in that project. A name's addresses are one record set.
type Hetzner struct {
	Token string
	Note  string // the comment of new records ("": Comment)
	HTTP  *http.Client
}

func (h *Hetzner) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, HetznerEndpoint+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient(h.HTTP).Do(req)
	if err != nil {
		return 0, fmt.Errorf("Hetzner: %w", err)
	}
	defer resp.Body.Close()
	b := readBody(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := http.StatusText(resp.StatusCode)
		if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		return resp.StatusCode, &APIError{Provider: "Hetzner", Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, &APIError{Provider: "Hetzner", Status: resp.StatusCode, Message: "unreadable answer: " + err.Error()}
		}
	}
	return resp.StatusCode, nil
}

func (h *Hetzner) Zone(ctx context.Context, name string) (Zone, error) {
	for _, cand := range zoneCandidates(name) {
		var out struct {
			Zones []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"zones"`
		}
		if _, err := h.do(ctx, "GET", "/zones?"+url.Values{"name": {cand}}.Encode(), nil, &out); err != nil {
			return Zone{}, err
		}
		for _, z := range out.Zones {
			if z.Name == cand {
				return Zone{ID: strconv.FormatInt(z.ID, 10), Name: z.Name}, nil
			}
		}
	}
	return Zone{}, &NoZoneError{Provider: "Hetzner", Name: name}
}

func (h *Hetzner) rrset(z Zone, name string) string {
	return "/zones/" + url.PathEscape(z.ID) + "/rrsets/" + url.PathEscape(relName(z, name)) + "/A"
}

func (h *Hetzner) Records(ctx context.Context, z Zone, name string) ([]Record, error) {
	var out struct {
		RRSet struct {
			Records []struct {
				Value string `json:"value"`
			} `json:"records"`
		} `json:"rrset"`
	}
	status, err := h.do(ctx, "GET", h.rrset(z, name), nil, &out)
	if status == 404 {
		return nil, nil // no A record set yet
	} else if err != nil {
		return nil, err
	}
	var rs []Record
	for _, r := range out.RRSet.Records {
		rs = append(rs, Record{ID: r.Value, Name: name, Content: r.Value})
	}
	return rs, nil
}

type hetznerRecord struct {
	Value   string `json:"value"`
	Comment string `json:"comment,omitempty"`
}

// Create adds the address to the record set (made when missing).
func (h *Hetzner) Create(ctx context.Context, z Zone, name, ip string, ttl int) error {
	_, err := h.do(ctx, "POST", h.rrset(z, name)+"/actions/add_records", map[string]any{
		"records": []hetznerRecord{{Value: ip, Comment: note(h.Note)}}, "ttl": ttl,
	}, nil)
	return err
}

// Delete removes the address from the record set (the last one removes
// the set).
func (h *Hetzner) Delete(ctx context.Context, z Zone, name string, r Record) error {
	_, err := h.do(ctx, "POST", h.rrset(z, name)+"/actions/remove_records", map[string]any{
		"records": []hetznerRecord{{Value: r.Content}},
	}, nil)
	return err
}
