// Package crowdsec talks to a CrowdSec Local API (LAPI) as a machine
// (watcher): the decisions in force, adding a ban, removing one, recent
// alerts. The control plane uses it for the CrowdSec page; the edge's
// bouncer talks to the LAPI by itself.
package crowdsec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Machine is the machine (watcher) the agents and the control plane log in
// as; the LAPI job registers it (AGENT_USERNAME).
const Machine = "flotila"

// Client is a LAPI client with a cached login token.
type Client struct {
	URL      string // e.g. http://10.0.0.5:23456
	Password string
	HTTP     *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// Decision is a remediation in force (a blocked address or range).
type Decision struct {
	ID       int64     `json:"id"`
	Type     string    `json:"type"`  // ban, captcha
	Scope    string    `json:"scope"` // Ip, Range
	Value    string    `json:"value"`
	Origin   string    `json:"origin"` // crowdsec (an agent), cscli, flotila, lists:…
	Scenario string    `json:"scenario"`
	Until    time.Time `json:"until"`
	Created  time.Time `json:"created,omitzero"`
	Country  string    `json:"country,omitempty"`
	AS       string    `json:"as,omitempty"`
	Events   int       `json:"events,omitempty"`
}

// Alert is what a scenario reported, with or without a decision.
type Alert struct {
	ID       int64     `json:"id"`
	Scenario string    `json:"scenario"`
	Source   string    `json:"source"`
	Created  time.Time `json:"created"`
	Events   int       `json:"events"`
	Machine  string    `json:"machine"`
}

// APIError is an error answer of the LAPI.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("crowdsec: %s (%d)", e.Message, e.Status) }

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Client) raw(ctx context.Context, method, path, token string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The LAPI refuses a login whose User-Agent is not name/version.
	req.Header.Set("User-Agent", "flotila/1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(b))
		}
		return &APIError{Status: resp.StatusCode, Message: e.Message}
	}
	if out != nil && len(b) > 0 && string(b) != "null" {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (c *Client) login(ctx context.Context, fresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && c.token != "" && time.Now().Before(c.expires) {
		return c.token, nil
	}
	var r struct {
		Token  string    `json:"token"`
		Expire time.Time `json:"expire"`
	}
	if err := c.raw(ctx, "POST", "/v1/watchers/login", "", map[string]any{"machine_id": Machine, "password": c.Password}, &r); err != nil {
		return "", err
	}
	c.token, c.expires = r.Token, r.Expire.Add(-time.Minute)
	return c.token, nil
}

// do calls as the machine, logging in again once when the token expired.
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	tok, err := c.login(ctx, false)
	if err != nil {
		return err
	}
	err = c.raw(ctx, method, path, tok, in, out)
	if ae, ok := err.(*APIError); ok && ae.Status == 401 {
		if tok, err = c.login(ctx, true); err != nil {
			return err
		}
		err = c.raw(ctx, method, path, tok, in, out)
	}
	return err
}

// Health checks that the LAPI answers.
func (c *Client) Health(ctx context.Context) error {
	return c.raw(ctx, "GET", "/health", "", nil, nil)
}

type lapiAlert struct {
	ID          int64  `json:"id"`
	Scenario    string `json:"scenario"`
	EventsCount int    `json:"events_count"`
	MachineID   string `json:"machine_id"`
	CreatedAt   string `json:"created_at"`
	Source      struct {
		Value  string `json:"value"`
		Scope  string `json:"scope"`
		CN     string `json:"cn"`
		ASName string `json:"as_name"`
	} `json:"source"`
	Decisions []struct {
		ID       int64  `json:"id"`
		Type     string `json:"type"`
		Scope    string `json:"scope"`
		Value    string `json:"value"`
		Origin   string `json:"origin"`
		Scenario string `json:"scenario"`
		Duration string `json:"duration"`
	} `json:"decisions"`
}

// Decisions lists the decisions in force from this cluster's agents and
// admins (not the community blocklist), newest first.
func (c *Client) Decisions(ctx context.Context) ([]Decision, error) {
	var alerts []lapiAlert
	q := url.Values{"has_active_decision": {"true"}, "include_capi": {"false"}, "limit": {"1000"}}
	if err := c.do(ctx, "GET", "/v1/alerts?"+q.Encode(), nil, &alerts); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := []Decision{}
	for _, a := range alerts {
		created, _ := time.Parse(time.RFC3339, a.CreatedAt)
		for _, d := range a.Decisions {
			dur, err := time.ParseDuration(d.Duration)
			if err != nil || dur <= 0 {
				continue // expired
			}
			out = append(out, Decision{ID: d.ID, Type: d.Type, Scope: d.Scope, Value: d.Value, Origin: d.Origin, Scenario: d.Scenario,
				Until: now.Add(dur).Truncate(time.Second), Created: created, Country: a.Source.CN, AS: a.Source.ASName, Events: a.EventsCount})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Alerts lists the alerts since then (newest first, at most limit).
func (c *Client) Alerts(ctx context.Context, since time.Duration, limit int) ([]Alert, error) {
	var alerts []lapiAlert
	q := url.Values{"since": {since.String()}, "include_capi": {"false"}, "limit": {strconv.Itoa(limit)}}
	if err := c.do(ctx, "GET", "/v1/alerts?"+q.Encode(), nil, &alerts); err != nil {
		return nil, err
	}
	out := []Alert{}
	for _, a := range alerts {
		created, _ := time.Parse(time.RFC3339, a.CreatedAt)
		out = append(out, Alert{ID: a.ID, Scenario: a.Scenario, Source: a.Source.Value, Created: created, Events: a.EventsCount, Machine: a.MachineID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Ban blocks an address or range (scope Ip or Range) for a while.
func (c *Client) Ban(ctx context.Context, scope, value string, d time.Duration, reason string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	alert := map[string]any{
		"capacity": 0, "events": []any{}, "events_count": 1, "leakspeed": "0", "message": reason, "scenario": reason,
		"scenario_hash": "", "scenario_version": "", "simulated": false, "remediation": true, "start_at": now, "stop_at": now,
		"source":    map[string]any{"scope": scope, "value": value},
		"decisions": []any{map[string]any{"duration": d.String(), "origin": "flotila", "scenario": reason, "scope": scope, "type": "ban", "value": value}},
	}
	if scope == "Ip" {
		alert["source"].(map[string]any)["ip"] = value
	} else {
		alert["source"].(map[string]any)["range"] = value
	}
	return c.do(ctx, "POST", "/v1/alerts", []any{alert}, nil)
}

// Delete removes a decision (unblocks); false if there was none.
func (c *Client) Delete(ctx context.Context, id int64) (bool, error) {
	var r struct {
		Deleted string `json:"nbDeleted"`
	}
	if err := c.do(ctx, "DELETE", "/v1/decisions/"+strconv.FormatInt(id, 10), nil, &r); err != nil {
		return false, err
	}
	return r.Deleted != "" && r.Deleted != "0", nil
}
