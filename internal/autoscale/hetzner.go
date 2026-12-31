package autoscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// HetznerEndpoint is the Hetzner Cloud API; tests point it at a fake.
var HetznerEndpoint = "https://api.hetzner.cloud/v1"

// GroupLabel marks the servers a group created: it lists, and deletes, only
// those.
const GroupLabel = "flotila-group"

// Server is a cloud machine of a group.
type Server struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Type    string    `json:"type"`
	Created time.Time `json:"created"`
}

// Template is how a group's servers are made.
type Template struct {
	ServerTypes []string `json:"server_types"` // tried in order (one may be sold out)
	Location    string   `json:"location"`
	Image       string   `json:"image"`
	Network     string   `json:"network"`             // private network ID (the cluster's)
	Firewalls   []string `json:"firewalls,omitempty"` // Hetzner firewall IDs
	SSHKeys     []string `json:"ssh_keys,omitempty"`  // names or IDs (no root password mail)

	// PlacementGroup: a spread group's ID (SpreadGroup), 0 for none.
	PlacementGroup int64 `json:"-"`
}

type Hetzner struct {
	Token string
	HTTP  *http.Client
}

type hcloudServer struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Created    time.Time `json:"created"`
	ServerType struct {
		Name string `json:"name"`
	} `json:"server_type"`
}

func (s hcloudServer) server() Server {
	return Server{ID: strconv.FormatInt(s.ID, 10), Name: s.Name, Status: s.Status, Type: s.ServerType.Name, Created: s.Created}
}

// APIError is an error answer of a cloud's API (Hetzner unless Provider
// says otherwise).
type APIError struct {
	Provider string
	Status   int
	Code     string
	Message  string
}

func (e *APIError) Error() string {
	p := e.Provider
	if p == "" {
		p = "hetzner"
	}
	return fmt.Sprintf("%s: %s (%d %s)", p, e.Message, e.Status, e.Code)
}

func (h *Hetzner) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, HetznerEndpoint+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Content-Type", "application/json")
	c := h.HTTP
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("hetzner: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		json.Unmarshal(b, &e)
		if e.Error.Message == "" {
			e.Error.Message = strings.TrimSpace(string(b))
		}
		return &APIError{Status: resp.StatusCode, Code: e.Error.Code, Message: e.Error.Message}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// List returns the servers with the group's label.
func (h *Hetzner) List(ctx context.Context, group string) ([]Server, error) {
	var out []Server
	for page := 1; ; page++ {
		var r struct {
			Servers []hcloudServer `json:"servers"`
			Meta    struct {
				Pagination struct {
					NextPage *int `json:"next_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		q := url.Values{"label_selector": {GroupLabel + "=" + group}, "per_page": {"50"}, "page": {strconv.Itoa(page)}}
		if err := h.do(ctx, "GET", "/servers?"+q.Encode(), nil, &r); err != nil {
			return nil, err
		}
		for _, s := range r.Servers {
			out = append(out, s.server())
		}
		if r.Meta.Pagination.NextPage == nil {
			return out, nil
		}
	}
}

// Create makes a server; the first of t.ServerTypes that is available wins.
func (h *Hetzner) Create(ctx context.Context, group, name, userData string, t Template) (*Server, error) {
	net, err := strconv.ParseInt(t.Network, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("network: a Hetzner network ID, got %q", t.Network)
	}
	body := map[string]any{
		"name":               name,
		"image":              t.Image,
		"location":           t.Location,
		"start_after_create": true,
		"user_data":          userData,
		"labels":             map[string]string{GroupLabel: group},
		"networks":           []int64{net},
		"public_net":         map[string]bool{"enable_ipv4": true, "enable_ipv6": false},
	}
	if len(t.SSHKeys) > 0 {
		body["ssh_keys"] = t.SSHKeys
	}
	if t.PlacementGroup > 0 {
		body["placement_group"] = t.PlacementGroup
	}
	if len(t.Firewalls) > 0 {
		var fw []map[string]int64
		for _, f := range t.Firewalls {
			id, err := strconv.ParseInt(f, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("firewalls: Hetzner firewall IDs, got %q", f)
			}
			fw = append(fw, map[string]int64{"firewall": id})
		}
		body["firewalls"] = fw
	}
	var errs []error
	for _, st := range t.ServerTypes {
		body["server_type"] = st
		var r struct {
			Server hcloudServer `json:"server"`
		}
		err := h.do(ctx, "POST", "/servers", body, &r)
		if err == nil {
			s := r.Server.server()
			return &s, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", st, err))
		var ae *APIError
		// Sold out or not offered here: try the next type. Anything else
		// (token, quota, bad image) fails the same way for every type.
		if !errors.As(err, &ae) || (ae.Code != "resource_unavailable" && ae.Code != "invalid_input" && ae.Code != "server_type_unavailable") {
			break
		}
	}
	return nil, errors.Join(errs...)
}

// Delete removes a server; one already gone is not an error.
func (h *Hetzner) Delete(ctx context.Context, id string) error {
	err := h.do(ctx, "DELETE", "/servers/"+url.PathEscape(id), nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}
