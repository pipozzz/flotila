// Package rdap looks up domain registrations over RDAP (RFC 9082/9083):
// which server answers for a TLD comes from IANA's bootstrap file
// (RFC 9224), cached; a lookup records the registrar, the expiry, the
// status codes and the name servers. Standard library only.
package rdap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// BootstrapURL is IANA's DNS bootstrap file.
const BootstrapURL = "https://data.iana.org/rdap/dns.json"

const (
	bootstrapMax = 1 << 20 // the file is about 40 KB
	answerMax    = 1 << 20
	bootstrapTTL = 24 * time.Hour
)

var (
	// ErrNoRDAP: the TLD has no RDAP server in the bootstrap file.
	ErrNoRDAP = errors.New("no RDAP server for this TLD")
	// ErrNotFound: the registry does not know the name.
	ErrNotFound = errors.New("domain not found at its registry")
)

// Domain is what a registry says about a registered name.
type Domain struct {
	Name        string    `json:"domain"`
	Registrar   string    `json:"registrar,omitempty"`
	Registered  time.Time `json:"registered,omitzero"`
	Expires     time.Time `json:"expires,omitzero"`
	Status      []string  `json:"status,omitempty"`      // EPP form: clientHold, redemptionPeriod, ...
	Nameservers []string  `json:"nameservers,omitempty"` // lowercase
	Server      string    `json:"server,omitempty"`      // the RDAP base URL that answered
}

// Client looks names up. HTTP must refuse private addresses (netguard);
// Bootstrap defaults to BootstrapURL.
type Client struct {
	HTTP      *http.Client
	Bootstrap string
	// AllowHTTP accepts http:// RDAP servers (tests only).
	AllowHTTP bool

	mu      sync.Mutex
	tlds    map[string]string // TLD → base URL
	fetched time.Time
}

// Lookup asks the registry of name's TLD about name (a registrable
// domain: see Registrable).
func (c *Client) Lookup(ctx context.Context, name string) (*Domain, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if !validName(name) {
		return nil, fmt.Errorf("not a domain name: %q", name)
	}
	base, err := c.server(ctx, name)
	if err != nil {
		return nil, err
	}
	u := base + "domain/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("RDAP server answered %s", resp.Status)
	}
	b, err := readMax(resp, answerMax)
	if err != nil {
		return nil, err
	}
	d, err := Parse(b)
	if err != nil {
		return nil, err
	}
	if d.Name == "" {
		d.Name = name
	}
	d.Server = base
	return d, nil
}

// server is the RDAP base URL (ending in /) for name's TLD.
func (c *Client) server(ctx context.Context, name string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tlds == nil || time.Since(c.fetched) > bootstrapTTL {
		tlds, err := c.fetchBootstrap(ctx)
		if err != nil {
			if c.tlds == nil {
				return "", fmt.Errorf("RDAP bootstrap: %w", err)
			}
			// keep the old file; try again in an hour
			c.fetched = time.Now().Add(time.Hour - bootstrapTTL)
		} else {
			c.tlds, c.fetched = tlds, time.Now()
		}
	}
	labels := strings.Split(name, ".")
	for i := 1; i < len(labels); i++ { // the longest entry first
		if base, ok := c.tlds[strings.Join(labels[i:], ".")]; ok {
			return base, nil
		}
	}
	return "", ErrNoRDAP
}

func (c *Client) fetchBootstrap(ctx context.Context) (map[string]string, error) {
	u := c.Bootstrap
	if u == "" {
		u = BootstrapURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", u, resp.Status)
	}
	b, err := readMax(resp, bootstrapMax)
	if err != nil {
		return nil, err
	}
	return ParseBootstrap(b, c.AllowHTTP)
}

// ParseBootstrap reads a DNS bootstrap file into TLD → base URL (an https
// one; http only with allowHTTP), the base ending in "/".
func ParseBootstrap(b []byte, allowHTTP bool) (map[string]string, error) {
	var f struct {
		Services [][][]string `json:"services"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("bootstrap file: %w", err)
	}
	out := map[string]string{}
	for _, s := range f.Services {
		if len(s) < 2 {
			continue
		}
		base, plain := "", ""
		for _, u := range s[1] {
			pu, err := url.Parse(u)
			if err != nil || pu.Host == "" || pu.User != nil {
				continue
			}
			if pu.Scheme == "https" && base == "" {
				base = u
			} else if pu.Scheme == "http" && allowHTTP && plain == "" {
				plain = u
			}
		}
		if base == "" {
			base = plain
		}
		if base == "" {
			continue
		}
		if !strings.HasSuffix(base, "/") {
			base += "/"
		}
		for _, tld := range s[0] {
			out[strings.ToLower(strings.Trim(tld, "."))] = base
		}
	}
	if len(out) == 0 {
		return nil, errors.New("bootstrap file lists no servers")
	}
	return out, nil
}

// Parse reads an RDAP domain object.
func Parse(b []byte) (*Domain, error) {
	var o struct {
		ObjectClass string   `json:"objectClassName"`
		LDHName     string   `json:"ldhName"`
		Status      []string `json:"status"`
		Events      []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
		Entities    []entity `json:"entities"`
		Nameservers []struct {
			LDHName string `json:"ldhName"`
		} `json:"nameservers"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, fmt.Errorf("RDAP answer: %w", err)
	}
	if o.ObjectClass != "" && o.ObjectClass != "domain" {
		return nil, fmt.Errorf("RDAP answer is a %q, not a domain", o.ObjectClass)
	}
	d := &Domain{Name: strings.TrimSuffix(strings.ToLower(o.LDHName), ".")}
	if !validName(d.Name) {
		d.Name = ""
	}
	for _, e := range o.Events {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(e.Date))
		if err != nil {
			continue
		}
		switch strings.ToLower(e.Action) {
		case "expiration":
			d.Expires = t.UTC()
		case "registration":
			d.Registered = t.UTC()
		}
	}
	for _, s := range o.Status {
		if st := EPPStatus(s); st != "" && len(d.Status) < maxList && !slices.Contains(d.Status, st) {
			d.Status = append(d.Status, st)
		}
	}
	for _, n := range o.Nameservers {
		if h := strings.TrimSuffix(strings.ToLower(n.LDHName), "."); validName(h) && len(d.Nameservers) < maxList && !slices.Contains(d.Nameservers, h) {
			d.Nameservers = append(d.Nameservers, h)
		}
	}
	slices.Sort(d.Nameservers)
	d.Registrar = registrar(o.Entities)
	return d, nil
}

type entity struct {
	Roles    []string          `json:"roles"`
	VCard    []json.RawMessage `json:"vcardArray"`
	Entities []entity          `json:"entities"`
}

// registrar is the fn of the entity with the role registrar.
func registrar(es []entity) string {
	for _, e := range es {
		if slices.Contains(e.Roles, "registrar") {
			if fn := vcardFN(e.VCard); fn != "" {
				return fn
			}
		}
	}
	return ""
}

// vcardFN reads the "fn" property of a jCard ["vcard", [[name, params,
// type, value], ...]].
func vcardFN(v []json.RawMessage) string {
	if len(v) < 2 {
		return ""
	}
	var props [][]json.RawMessage
	if json.Unmarshal(v[1], &props) != nil {
		return ""
	}
	for _, p := range props {
		if len(p) < 4 {
			continue
		}
		var name, val string
		if json.Unmarshal(p[0], &name) != nil || name != "fn" || json.Unmarshal(p[3], &val) != nil {
			continue
		}
		return clip(strings.TrimSpace(val), 200)
	}
	return ""
}

// EPPStatus turns an RDAP status ("client hold", "redemption period") into
// its EPP form (clientHold, redemptionPeriod); "" for an empty one.
func EPPStatus(s string) string {
	words := strings.Fields(strings.ToLower(s))
	if len(words) == 0 {
		return ""
	}
	if len(words) == 1 && strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") { // already camelCase
		return clip(strings.TrimSpace(s), 64)
	}
	out := words[0]
	for _, w := range words[1:] {
		out += strings.ToUpper(w[:1]) + w[1:]
	}
	return clip(out, 64)
}

// maxList caps the statuses and name servers kept from an answer.
const maxList = 20

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// HoldStatuses: the statuses that take a name out of DNS or are the last
// steps before it is deleted.
var HoldStatuses = []string{"clientHold", "serverHold", "redemptionPeriod", "pendingDelete", "pendingRestore"}

func readMax(resp *http.Response, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("RDAP answer over %d bytes", max)
	}
	return b, nil
}
