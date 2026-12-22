package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var errNotFound = errors.New("not found")

// apiError is an answer of the API with a status code >= 300 (but 404).
type apiError struct {
	Code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

// isDenied: the token may not do it (401, 403).
func isDenied(err error) bool {
	var e *apiError
	return errors.As(err, &e) && (e.Code == http.StatusUnauthorized || e.Code == http.StatusForbidden)
}

type client struct {
	base, token string
	http        *http.Client
}

func newClient(base, token string, insecure bool) *client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Transport: tr, Timeout: 2 * time.Minute}}
}

// do sends body as JSON and decodes the response into out (if not nil).
// 404 is errNotFound; other errors carry the API's message.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
		if err != nil {
			return err
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(req)
		if err != nil {
			return err
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		// No Nomad leader (an election): flotila says 503, retry.
		if resp.StatusCode == http.StatusServiceUnavailable && attempt < 6 && (rd == nil || method == http.MethodGet) {
			time.Sleep(10 * time.Second)
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			return errNotFound
		}
		if resp.StatusCode >= 300 {
			var e struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(b, &e) == nil && e.Error != "" {
				return &apiError{Code: resp.StatusCode, msg: fmt.Sprintf("%s %s: %s (HTTP %d)", method, path, e.Error, resp.StatusCode)}
			}
			return &apiError{Code: resp.StatusCode, msg: fmt.Sprintf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))}
		}
		// A protected environment: nothing changed; an approver applies it.
		if resp.StatusCode == http.StatusAccepted {
			var h struct {
				Message  string           `json:"message"`
				Approval *json.RawMessage `json:"approval"`
			}
			if json.Unmarshal(b, &h) == nil && h.Approval != nil {
				return fmt.Errorf("%s %s: %s; run again after it is approved", method, path, h.Message)
			}
		}
		if out != nil && len(b) > 0 {
			return json.Unmarshal(b, out)
		}
		return nil
	}
}

type deployState struct {
	Version    uint64 `json:"version"`
	Status     string `json:"status"`
	Deployment *struct {
		Version     uint64 `json:"version"`
		Status      string `json:"status"`
		Description string `json:"description"`
	} `json:"deployment"`
}

// jobVersion returns the current job version of an app or database, or
// -1 if there is no job yet.
func (c *client) jobVersion(ctx context.Context, kind, id string) int64 {
	var d deployState
	if err := c.do(ctx, "GET", "/api/"+kind+"/"+id+"/deployment", nil, &d); err != nil {
		return -1
	}
	return int64(d.Version)
}

// waitHealthy waits until the deployment of a version newer than before
// succeeds (nothing to wait for if the version did not change).
func (c *client) waitHealthy(ctx context.Context, kind, id string, before int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var d deployState
		err := c.do(ctx, "GET", "/api/"+kind+"/"+id+"/deployment", nil, &d)
		switch {
		case errors.Is(err, errNotFound):
			// git app before its first build: no job yet
		case err != nil:
			return err
		case int64(d.Version) <= before:
			return nil // the change did not produce a new version
		case d.Deployment != nil && d.Deployment.Version == d.Version:
			switch d.Deployment.Status {
			case "successful":
				return nil
			case "failed", "cancelled":
				return fmt.Errorf("deployment of version %d %s: %s", d.Version, d.Deployment.Status, d.Deployment.Description)
			}
		case d.Deployment != nil && d.Deployment.Version > d.Version:
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not become healthy within %s (it keeps deploying; see the flotila UI)", id, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}
