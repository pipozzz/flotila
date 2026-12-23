package edgedns

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/sigv4"
)

// Route53Endpoint is the Route 53 API; tests point it at a fake.
var Route53Endpoint = "https://route53.amazonaws.com"

const route53NS = "https://route53.amazonaws.com/doc/2013-04-01/"

// Route53 is a client for AWS Route 53 (REST, signed with SigV4 for the
// global endpoint in us-east-1). The access key needs
// route53:ListHostedZonesByName, ListResourceRecordSets and
// ChangeResourceRecordSets on the names' public hosted zones. A name's
// addresses are one record set, so adding and removing an address
// rewrites the set.
type Route53 struct {
	AccessKey string
	SecretKey string
	Note      string // the comment of changes ("": Comment)
	HTTP      *http.Client
}

func (c *Route53) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body []byte
	if in != nil {
		b, err := xml.Marshal(in)
		if err != nil {
			return err
		}
		body = append([]byte(xml.Header), b...)
	}
	u := Route53Endpoint + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "text/xml")
	}
	sigv4.Sign(req, body, c.AccessKey, c.SecretKey, "us-east-1", "route53", time.Now())
	resp, err := httpClient(c.HTTP).Do(req)
	if err != nil {
		return fmt.Errorf("Route 53: %w", err)
	}
	defer resp.Body.Close()
	b := readBody(resp.Body)
	if resp.StatusCode >= 300 {
		// ErrorResponse/Error/{Code,Message}, or InvalidChangeBatch/Messages.
		var e struct {
			Code     string   `xml:"Error>Code"`
			Message  string   `xml:"Error>Message"`
			Messages []string `xml:"Messages>Message"`
		}
		msg := http.StatusText(resp.StatusCode)
		if xml.Unmarshal(b, &e) == nil {
			switch {
			case e.Message != "":
				msg = strings.TrimSpace(e.Code + ": " + e.Message)
			case len(e.Messages) > 0:
				msg = strings.Join(e.Messages, "; ")
			}
		}
		return &APIError{Provider: "Route 53", Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := xml.Unmarshal(b, out); err != nil {
			return &APIError{Provider: "Route 53", Status: resp.StatusCode, Message: "unreadable answer: " + err.Error()}
		}
	}
	return nil
}

// Zone finds the public hosted zone of name (zone IDs without the
// /hostedzone/ prefix).
func (c *Route53) Zone(ctx context.Context, name string) (Zone, error) {
	for _, cand := range zoneCandidates(name) {
		var out struct {
			Zones []struct {
				ID      string `xml:"Id"`
				Name    string `xml:"Name"`
				Private bool   `xml:"Config>PrivateZone"`
			} `xml:"HostedZones>HostedZone"`
		}
		q := url.Values{"dnsname": {cand}, "maxitems": {"10"}}
		if err := c.do(ctx, "GET", "/2013-04-01/hostedzonesbyname", q, nil, &out); err != nil {
			return Zone{}, err
		}
		for _, z := range out.Zones {
			if strings.TrimSuffix(z.Name, ".") == cand && !z.Private {
				return Zone{ID: strings.TrimPrefix(z.ID, "/hostedzone/"), Name: cand}, nil
			}
		}
	}
	return Zone{}, &NoZoneError{Provider: "Route 53", Name: name}
}

type r53Set struct {
	Name   string   `xml:"Name"`
	Type   string   `xml:"Type"`
	TTL    int      `xml:"TTL,omitempty"`
	Values []string `xml:"ResourceRecords>ResourceRecord>Value"`
	// Read only (never sent): an alias (AliasTarget, no values) or a set
	// with a routing policy (SetIdentifier) is not a plain record set
	// flotila could have made; rewriting it would replace someone's
	// records.
	Alias string `xml:"AliasTarget>DNSName,omitempty"`
	SetID string `xml:"SetIdentifier,omitempty"`
}

// foreign: s is not a plain set flotila could manage.
func (s *r53Set) foreign() bool { return s.Alias != "" || s.SetID != "" }

func (s *r53Set) foreignError(name string) error {
	return &APIError{Provider: "Route 53", Status: 409, Message: "the A record set of " + name + " is an alias or has a routing policy: flotila does not change it"}
}

// set is name's A record set (nil when there is none). The listing starts
// at name and type, so the first set is the one only if it matches.
func (c *Route53) set(ctx context.Context, z Zone, name string) (*r53Set, error) {
	var out struct {
		Sets []r53Set `xml:"ResourceRecordSets>ResourceRecordSet"`
	}
	q := url.Values{"name": {name + "."}, "type": {"A"}, "maxitems": {"1"}}
	if err := c.do(ctx, "GET", "/2013-04-01/hostedzone/"+url.PathEscape(z.ID)+"/rrset", q, nil, &out); err != nil {
		return nil, err
	}
	// Route 53 lists a wildcard's * as \052.
	if len(out.Sets) == 0 || out.Sets[0].Type != "A" || !strings.EqualFold(strings.ReplaceAll(strings.TrimSuffix(out.Sets[0].Name, "."), `\052`, "*"), name) {
		return nil, nil
	}
	return &out.Sets[0], nil
}

func (c *Route53) Records(ctx context.Context, z Zone, name string) ([]Record, error) {
	s, err := c.set(ctx, z, name)
	if err != nil || s == nil {
		return nil, err
	}
	var rs []Record
	if s.foreign() {
		// Listed as one record nobody can own (its ID is not an address),
		// so callers see the name as taken and leave it alone.
		what := cmp.Or(s.Alias, strings.Join(s.Values, ","))
		if s.Alias != "" {
			what = "alias " + what
		}
		if s.SetID != "" {
			what += " (set " + s.SetID + ")"
		}
		return []Record{{ID: "r53-foreign:" + what, Name: name, Content: what}}, nil
	}
	for _, v := range s.Values {
		rs = append(rs, Record{ID: v, Name: name, Content: v})
	}
	return rs, nil
}

type r53Change struct {
	XMLName xml.Name `xml:"ChangeResourceRecordSetsRequest"`
	NS      string   `xml:"xmlns,attr"`
	Comment string   `xml:"ChangeBatch>Comment"`
	Changes []struct {
		Action string `xml:"Action"`
		Set    r53Set `xml:"ResourceRecordSet"`
	} `xml:"ChangeBatch>Changes>Change"`
}

func (c *Route53) change(ctx context.Context, z Zone, action string, s r53Set) error {
	body := r53Change{NS: route53NS, Comment: note(c.Note)}
	body.Changes = append(body.Changes, struct {
		Action string `xml:"Action"`
		Set    r53Set `xml:"ResourceRecordSet"`
	}{action, s})
	return c.do(ctx, "POST", "/2013-04-01/hostedzone/"+url.PathEscape(z.ID)+"/rrset/", nil, body, nil)
}

// Create adds the address to the set (UPSERT; a new set gets ttl).
func (c *Route53) Create(ctx context.Context, z Zone, name, ip string, ttl int) error {
	s, err := c.set(ctx, z, name)
	if err != nil {
		return err
	}
	if s == nil {
		s = &r53Set{Name: name + ".", Type: "A", TTL: ttl}
	}
	if s.foreign() {
		return s.foreignError(name)
	}
	if slices.Contains(s.Values, ip) {
		return nil
	}
	s.Values = append(s.Values, ip)
	return c.change(ctx, z, "UPSERT", *s)
}

// Delete removes the address from the set; the last one deletes the set
// (DELETE must repeat the set as it is).
func (c *Route53) Delete(ctx context.Context, z Zone, name string, r Record) error {
	s, err := c.set(ctx, z, name)
	if err != nil {
		return err
	}
	if s != nil && s.foreign() {
		return s.foreignError(name)
	}
	if s == nil || !slices.Contains(s.Values, r.Content) {
		return &APIError{Provider: "Route 53", Status: 404, Message: "no record " + r.Content + " for " + name}
	}
	rest := slices.DeleteFunc(slices.Clone(s.Values), func(v string) bool { return v == r.Content })
	if len(rest) == 0 {
		return c.change(ctx, z, "DELETE", *s)
	}
	s.Values = rest
	return c.change(ctx, z, "UPSERT", *s)
}
