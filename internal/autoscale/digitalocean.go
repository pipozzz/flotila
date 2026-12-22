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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DigitalOceanEndpoint is the DigitalOcean API. Only tests (and the
// bootstrap test's fake, through FLOTILA_TEST_DIGITALOCEAN_ENDPOINT) point
// it elsewhere: the token goes wherever it points.
var DigitalOceanEndpoint = "https://api.digitalocean.com/v2"

// DOTag marks every droplet flotila's autoscaling made; DOGroupTag(group)
// the group's. A droplet is listed, and deleted, only with both and a name
// starting with "<group>-".
const DOTag = "flotila-autoscaling"

// DOGroupTag is the tag of a group's droplets (tags allow letters, digits,
// ':', '-' and '_'; group names are lowercase letters, digits and dashes).
func DOGroupTag(group string) string { return "flotila-group:" + group }

// DOTemplate is how a group's droplets are made.
type DOTemplate struct {
	Sizes   []string `json:"sizes"`              // size slugs, tried in order (one may be unavailable)
	Region  string   `json:"region"`             // e.g. fra1
	Image   string   `json:"image"`              // a distribution slug or a snapshot ID
	VPC     string   `json:"vpc"`                // VPC UUID (the cluster's private network)
	Tags    []string `json:"tags,omitempty"`     // more tags, e.g. one a cloud firewall applies to
	SSHKeys []string `json:"ssh_keys,omitempty"` // IDs or fingerprints (else DigitalOcean mails a root password)
}

var (
	doRegionRe = regexp.MustCompile(`^[a-z]{2,8}[0-9]{0,4}$`)
	doSlugRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	doUUIDRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	doTagRe    = regexp.MustCompile(`^[A-Za-z0-9_:-]{1,64}$`)
	doFPRe     = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){15}$`)
	doIDRe     = regexp.MustCompile(`^[0-9]{1,12}$`)
)

// Validate checks the template's strings (not whether the account has
// them: Options.Problems does that). Field names are those of the API.
func (t *DOTemplate) Validate() error {
	var errs []error
	bad := func(cond bool, format string, args ...any) {
		if cond {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	bad(len(t.Sizes) == 0 || len(t.Sizes) > 5, "digitalocean.sizes: 1 to 5 size slugs (e.g. s-4vcpu-8gb)")
	for _, s := range t.Sizes {
		bad(!doSlugRe.MatchString(s), "digitalocean.sizes: %q is not a size slug", s)
	}
	bad(!doRegionRe.MatchString(t.Region), "digitalocean.region: a region slug, e.g. fra1, ams3, nyc3")
	bad(!doSlugRe.MatchString(t.Image), "digitalocean.image: a distribution slug (e.g. ubuntu-24-04-x64) or a snapshot ID")
	bad(!doUUIDRe.MatchString(t.VPC), "digitalocean.vpc: the UUID of the cluster's VPC")
	bad(len(t.Tags) > 10, "digitalocean.tags: at most 10")
	for _, tag := range t.Tags {
		bad(!doTagRe.MatchString(tag), "digitalocean.tags: %q: letters, digits, ':', '-' and '_', at most 64", tag)
		bad(strings.HasPrefix(strings.ToLower(tag), "flotila"), "digitalocean.tags: %q: tags starting with flotila are flotila's own", tag)
	}
	bad(len(t.SSHKeys) > 10, "digitalocean.ssh_keys: at most 10")
	for _, k := range t.SSHKeys {
		bad(!doIDRe.MatchString(k) && !doFPRe.MatchString(k), "digitalocean.ssh_keys: IDs or MD5 fingerprints, got %q", k)
	}
	return errors.Join(errs...)
}

// DigitalOcean is a client of the DigitalOcean API for one team's token.
type DigitalOcean struct {
	Token string
	HTTP  *http.Client
}

type doDroplet struct {
	ID       int64                 `json:"id"`
	Name     string                `json:"name"`
	Status   string                `json:"status"`
	Created  time.Time             `json:"created_at"`
	SizeSlug string                `json:"size_slug"`
	Tags     []string              `json:"tags"`
	VPC      string                `json:"vpc_uuid"`
	Region   struct{ Slug string } `json:"region"`
}

func (d doDroplet) server() Server {
	return Server{ID: strconv.FormatInt(d.ID, 10), Name: d.Name, Status: d.Status, Type: d.SizeSlug, Created: d.Created}
}

// ours: the droplet carries flotila's tags of the group and its name
// prefix. Anything else in the account is never listed or deleted.
func (d doDroplet) ours(group string) bool {
	return slices.Contains(d.Tags, DOTag) && slices.Contains(d.Tags, DOGroupTag(group)) && strings.HasPrefix(d.Name, group+"-")
}

func (c *DigitalOcean) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, DigitalOceanEndpoint+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		// No redirects: the token is only ever sent to the API's host.
		hc = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is fixed; the error says enough without it
		}
		return fmt.Errorf("digitalocean: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = http.StatusText(resp.StatusCode)
		}
		if len(e.Message) > 300 {
			e.Message = e.Message[:300] + "…"
		}
		return &APIError{Provider: "digitalocean", Status: resp.StatusCode, Code: e.ID, Message: e.Message}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// all reads every page of a list endpoint; key is the list's field. The
// next page is asked for by number, never by following a URL from the
// answer.
func (c *DigitalOcean) all(ctx context.Context, path string, q url.Values, key string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", "200")
	for page := 1; page <= 50; page++ {
		q.Set("page", strconv.Itoa(page))
		var r map[string]json.RawMessage
		if err := c.do(ctx, "GET", path+"?"+q.Encode(), nil, &r); err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(r[key], &items); err != nil && len(r[key]) > 0 {
			return nil, err
		}
		out = append(out, items...)
		var links struct {
			Pages struct {
				Next string `json:"next"`
			} `json:"pages"`
		}
		json.Unmarshal(r["links"], &links)
		if links.Pages.Next == "" || len(items) == 0 {
			return out, nil
		}
	}
	return out, nil
}

// Check makes one cheap read: is the token accepted?
func (c *DigitalOcean) Check(ctx context.Context) error {
	return c.do(ctx, "GET", "/account", nil, nil)
}

// List returns the group's droplets (by its tag, and only those that are
// flotila's by tags and name).
func (c *DigitalOcean) List(ctx context.Context, group string) ([]Server, error) {
	items, err := c.all(ctx, "/droplets", url.Values{"tag_name": {DOGroupTag(group)}}, "droplets")
	if err != nil {
		return nil, err
	}
	out := []Server{}
	for _, it := range items {
		var d doDroplet
		if json.Unmarshal(it, &d) == nil && d.ours(group) {
			out = append(out, d.server())
		}
	}
	return out, nil
}

// Create makes a droplet; the first of t.Sizes that is available wins.
func (c *DigitalOcean) Create(ctx context.Context, group, name, userData string, t DOTemplate) (*Server, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(name, group+"-") {
		return nil, fmt.Errorf("droplet name %q must start with %q", name, group+"-")
	}
	tags := append([]string{DOTag, DOGroupTag(group)}, t.Tags...)
	body := map[string]any{
		"name":       name,
		"region":     t.Region,
		"user_data":  userData,
		"tags":       tags,
		"vpc_uuid":   t.VPC,
		"backups":    false,
		"ipv6":       false,
		"monitoring": false,
	}
	if id, err := strconv.ParseInt(t.Image, 10, 64); err == nil {
		body["image"] = id
	} else {
		body["image"] = t.Image
	}
	if len(t.SSHKeys) > 0 {
		keys := make([]any, 0, len(t.SSHKeys))
		for _, k := range t.SSHKeys {
			if id, err := strconv.ParseInt(k, 10, 64); err == nil {
				keys = append(keys, id)
			} else {
				keys = append(keys, k)
			}
		}
		body["ssh_keys"] = keys
	}
	var errs []error
	for _, size := range t.Sizes {
		body["size"] = size
		var r struct {
			Droplet doDroplet `json:"droplet"`
		}
		err := c.do(ctx, "POST", "/droplets", body, &r)
		if err == nil {
			s := r.Droplet.server()
			if s.Name == "" {
				s.Name = name
			}
			if s.Type == "" {
				s.Type = size
			}
			return &s, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", size, err))
		var ae *APIError
		// Not offered in the region or out of capacity (422): try the next
		// size. Anything else (token, limits, rate) fails for every size.
		if !errors.As(err, &ae) || ae.Status != http.StatusUnprocessableEntity {
			break
		}
	}
	return nil, errors.Join(errs...)
}

// Delete removes one of the group's droplets. It reads the droplet first
// and refuses one without flotila's tags of the group or its name prefix;
// one already gone is not an error.
func (c *DigitalOcean) Delete(ctx context.Context, group, id string) error {
	if !doIDRe.MatchString(id) {
		return fmt.Errorf("droplet ID %q", id)
	}
	var r struct {
		Droplet doDroplet `json:"droplet"`
	}
	err := c.do(ctx, "GET", "/droplets/"+id, nil, &r)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	} else if err != nil {
		return err
	}
	if !r.Droplet.ours(group) {
		return fmt.Errorf("droplet %s (%s) is not one of group %s (no %s and %s tags, or another name): not deleted", id, r.Droplet.Name, group, DOTag, DOGroupTag(group))
	}
	err = c.do(ctx, "DELETE", "/droplets/"+id, nil, nil)
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}
