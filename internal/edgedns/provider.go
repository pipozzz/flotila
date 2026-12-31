package edgedns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Comment marks the records flotila manages (shown in the providers'
// dashboards where records have comments).
const Comment = "managed by flotila (edge DNS)"

// Record is an A record (one address). Providers that keep a name's
// addresses as one record set use the address as the ID.
type Record struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"` // the IPv4 address
	// TTL and Proxied are read only from providers that can change them on
	// a record (Adjuster).
	TTL     int  `json:"ttl,omitempty"`
	Proxied bool `json:"proxied,omitempty"`
}

// Zone is a DNS zone a provider hosts.
type Zone struct {
	ID   string
	Name string // example.com, no trailing dot
}

// Provider is a DNS provider's API: enough to keep a name's A records.
type Provider interface {
	// Zone finds the zone a name is in (the longest zone name that is a
	// suffix of it); a *NoZoneError when the credentials see none.
	Zone(ctx context.Context, name string) (Zone, error)
	// Records lists the A records of name.
	Records(ctx context.Context, z Zone, name string) ([]Record, error)
	// Create adds an address to name.
	Create(ctx context.Context, z Zone, name, ip string, ttl int) error
	// Delete removes a record of name.
	Delete(ctx context.Context, z Zone, name string, r Record) error
}

// Adjuster is a provider that can change a record in place.
type Adjuster interface {
	// Adjust gives a record the TTL and makes it DNS only.
	Adjust(ctx context.Context, z Zone, name string, r Record, ttl int) error
}

// Adopt gives the records of name that stay, but were made by hand or with
// another TTL, the TTL and makes them DNS only: with a long TTL resolvers
// keep sending people to a dead node. It reports whether any changed.
func Adopt(ctx context.Context, p Provider, z Zone, name string, recs []Record, ttl int) (bool, error) {
	a, ok := p.(Adjuster)
	if !ok {
		return false, nil
	}
	changed := false
	for _, r := range recs {
		if r.TTL == ttl && !r.Proxied {
			continue
		}
		if err := a.Adjust(ctx, z, name, r, ttl); err != nil {
			return changed, fmt.Errorf("%s: TTL: %w", r.Content, err)
		}
		changed = true
	}
	return changed, nil
}

// Providers are the supported providers, by key.
var Providers = map[string]string{
	"cloudflare":   "Cloudflare",
	"route53":      "AWS Route 53",
	"hetzner":      "Hetzner DNS",
	"digitalocean": "DigitalOcean",
}

// Credentials of a provider: Token is the API token (Route 53: the secret
// access key), KeyID only Route 53's access key ID.
type Credentials struct {
	KeyID string
	Token string
	// Note is the comment new records get where the provider keeps one
	// (Cloudflare, Hetzner; Route 53: the change's comment); "": Comment.
	Note string
}

// note is the comment of new records.
func note(n string) string {
	if n == "" {
		return Comment
	}
	return n
}

// New is the client of a provider (a key of Providers).
func New(provider string, c Credentials) (Provider, error) {
	switch provider {
	case "cloudflare":
		return &Cloudflare{Token: c.Token, Note: c.Note}, nil
	case "route53":
		return &Route53{AccessKey: c.KeyID, SecretKey: c.Token, Note: c.Note}, nil
	case "hetzner":
		return &Hetzner{Token: c.Token, Note: c.Note}, nil
	case "digitalocean":
		return &DigitalOcean{Token: c.Token}, nil
	}
	return nil, fmt.Errorf("unknown DNS provider %q", provider)
}

// APIError is an error answer of a provider's API.
type APIError struct {
	Provider string
	Status   int
	Message  string
}

func (e *APIError) Error() string { return fmt.Sprintf("%s: %s (%d)", e.Provider, e.Message, e.Status) }

// Unauthorized reports whether err means the credentials were refused.
func Unauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403)
}

// RateLimited reports whether err means the provider limits the requests
// (429): the caller should back off.
func RateLimited(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 429
}

// NoZoneError: the credentials see no zone for a name.
type NoZoneError struct {
	Provider string
	Name     string
}

func (e *NoZoneError) Error() string {
	return fmt.Sprintf("no %s zone for %s that these credentials can read", e.Provider, e.Name)
}

// zoneCandidates are the names a zone of name could have, longest first
// (edge.example.com: edge.example.com, example.com).
func zoneCandidates(name string) []string {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	var out []string
	for i := 0; i+1 < len(labels); i++ {
		out = append(out, strings.Join(labels[i:], "."))
	}
	return out
}

// relName is name relative to its zone: "@" for the apex.
func relName(z Zone, name string) string {
	if name == z.Name {
		return "@"
	}
	return strings.TrimSuffix(name, "."+z.Name)
}

func httpClient(hc *http.Client) *http.Client {
	if hc != nil {
		return hc
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func readBody(r io.Reader) []byte {
	b, _ := io.ReadAll(io.LimitReader(r, 4<<20))
	return b
}
