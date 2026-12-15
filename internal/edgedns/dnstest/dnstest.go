// Package dnstest fakes the DNS API parts edgedns uses of Hetzner Cloud,
// DigitalOcean and AWS Route 53 (zones by name; a name's A records: list,
// add, remove), for tests. Cloudflare's fake is cftest.
package dnstest

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/sigv4"
)

// zones holds the A records of each name in a set of zones.
type zones struct {
	mu    sync.Mutex
	names []string            // zone names
	recs  map[string][]string // full name -> addresses
	ttl   map[string]int
	ids   map[string]int64 // DigitalOcean record IDs: name+"|"+ip
	next  int64
	Calls int // write calls
}

func newZones(names []string) zones {
	return zones{names: names, recs: map[string][]string{}, ttl: map[string]int{}, ids: map[string]int64{}}
}

func (z *zones) zoneOf(name string) string {
	best := ""
	for _, n := range z.names {
		if (name == n || strings.HasSuffix(name, "."+n)) && len(n) > len(best) {
			best = n
		}
	}
	return best
}

func (z *zones) add(name, ip string, ttl int) {
	if !slices.Contains(z.recs[name], ip) {
		z.recs[name] = append(z.recs[name], ip)
		z.next++
		z.ids[name+"|"+ip] = z.next
	}
	if ttl > 0 {
		z.ttl[name] = ttl
	}
}

func (z *zones) remove(name, ip string) bool {
	i := slices.Index(z.recs[name], ip)
	if i < 0 {
		return false
	}
	z.recs[name] = slices.Delete(z.recs[name], i, i+1)
	delete(z.ids, name+"|"+ip)
	if len(z.recs[name]) == 0 {
		delete(z.recs, name)
		delete(z.ttl, name)
	}
	return true
}

// Add puts an address in place (as if added by hand).
func (z *zones) Add(name, ip string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.add(name, ip, 300)
}

// A lists the addresses of name, sorted.
func (z *zones) A(name string) []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	out := slices.Clone(z.recs[name])
	sort.Strings(out)
	return out
}

// TTL is the TTL of name's records.
func (z *zones) TTL(name string) int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.ttl[name]
}

func full(rel, zone string) string {
	if rel == "@" {
		return zone
	}
	return rel + "." + zone
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// ---- Hetzner Cloud ----

// Hetzner fakes the Hetzner Cloud DNS API (zones, rrsets add_records and
// remove_records) under any path prefix.
type Hetzner struct {
	zones
	Token string
}

func NewHetzner(token string, zoneNames ...string) *Hetzner {
	return &Hetzner{zones: newZones(zoneNames), Token: token}
}

func hzErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (h *Hetzner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+h.Token {
		hzErr(w, 401, "unauthorized", "unable to authenticate")
		return
	}
	p := r.URL.Path
	if i := strings.Index(p, "/zones"); i >= 0 {
		p = p[i:]
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	h.mu.Lock()
	defer h.mu.Unlock()
	zoneByID := func(id string) string {
		n, err := strconv.Atoi(id)
		if err != nil || n < 1 || n > len(h.names) {
			return ""
		}
		return h.names[n-1]
	}
	switch {
	case len(parts) == 1 && parts[0] == "zones" && r.Method == "GET":
		out := []map[string]any{}
		for i, z := range h.names {
			if q := r.URL.Query().Get("name"); q == "" || q == z {
				out = append(out, map[string]any{"id": i + 1, "name": z})
			}
		}
		writeJSON(w, 200, map[string]any{"zones": out})
	case len(parts) == 5 && parts[2] == "rrsets" && r.Method == "GET":
		zone := zoneByID(parts[1])
		name := full(parts[3], zone)
		if zone == "" || parts[4] != "A" || len(h.recs[name]) == 0 {
			hzErr(w, 404, "not_found", "rrset not found")
			return
		}
		recs := []map[string]string{}
		for _, ip := range h.recs[name] {
			recs = append(recs, map[string]string{"value": ip})
		}
		writeJSON(w, 200, map[string]any{"rrset": map[string]any{"name": parts[3], "type": "A", "ttl": h.ttl[name], "records": recs}})
	case len(parts) == 7 && parts[2] == "rrsets" && parts[5] == "actions" && r.Method == "POST":
		zone := zoneByID(parts[1])
		if zone == "" || parts[4] != "A" {
			hzErr(w, 404, "not_found", "zone not found")
			return
		}
		name := full(parts[3], zone)
		var body struct {
			Records []struct {
				Value string `json:"value"`
			} `json:"records"`
			TTL int `json:"ttl"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Records) == 0 {
			hzErr(w, 400, "invalid_input", "records required")
			return
		}
		switch parts[6] {
		case "add_records":
			for _, rec := range body.Records {
				h.add(name, rec.Value, body.TTL)
			}
		case "remove_records":
			for _, rec := range body.Records {
				if !h.remove(name, rec.Value) {
					hzErr(w, 422, "invalid_input", "record "+rec.Value+" not in rrset")
					return
				}
			}
		default:
			hzErr(w, 404, "not_found", "no such action")
			return
		}
		h.Calls++
		writeJSON(w, 201, map[string]any{"action": map[string]any{"id": h.Calls, "status": "running", "command": parts[6]}})
	default:
		hzErr(w, 404, "not_found", "not found: "+r.Method+" "+r.URL.Path)
	}
}

// ---- DigitalOcean ----

// DigitalOcean fakes DigitalOcean's domains API under any path prefix.
type DigitalOcean struct {
	zones
	Token string
}

func NewDigitalOcean(token string, zoneNames ...string) *DigitalOcean {
	return &DigitalOcean{zones: newZones(zoneNames), Token: token}
}

func doErr(w http.ResponseWriter, status int, id, msg string) {
	writeJSON(w, status, map[string]string{"id": id, "message": msg})
}

func (d *DigitalOcean) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+d.Token {
		doErr(w, 401, "unauthorized", "Unable to authenticate you.")
		return
	}
	p := r.URL.Path
	if i := strings.Index(p, "/domains"); i >= 0 {
		p = p[i:]
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(parts) < 2 || parts[0] != "domains" || !slices.Contains(d.names, parts[1]) {
		doErr(w, 404, "not_found", "The resource you requested could not be found.")
		return
	}
	zone := parts[1]
	switch {
	case len(parts) == 2 && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"domain": map[string]any{"name": zone, "ttl": 1800}})
	case len(parts) == 3 && parts[2] == "records" && r.Method == "GET":
		q := r.URL.Query()
		out := []map[string]any{}
		for name, ips := range d.recs {
			if d.zoneOf(name) != zone || (q.Get("name") != "" && q.Get("name") != name) {
				continue
			}
			rel := strings.TrimSuffix(strings.TrimSuffix(name, zone), ".")
			if rel == "" {
				rel = "@"
			}
			for _, ip := range ips {
				out = append(out, map[string]any{"id": d.ids[name+"|"+ip], "type": "A", "name": rel, "data": ip, "ttl": d.ttl[name]})
			}
		}
		writeJSON(w, 200, map[string]any{"domain_records": out, "links": map[string]any{}, "meta": map[string]int{"total": len(out)}})
	case len(parts) == 3 && parts[2] == "records" && r.Method == "POST":
		var rec struct {
			Type, Name, Data string
			TTL              int
		}
		if err := json.NewDecoder(r.Body).Decode(&rec); err != nil || rec.Type != "A" || rec.Name == "" || strings.HasSuffix(rec.Name, zone) {
			doErr(w, 422, "unprocessable_entity", "bad record (name relative to the domain)")
			return
		}
		if rec.TTL < 30 {
			doErr(w, 422, "unprocessable_entity", "TTL must be at least 30")
			return
		}
		d.Calls++
		d.add(full(rec.Name, zone), rec.Data, rec.TTL)
		writeJSON(w, 201, map[string]any{"domain_record": rec})
	case len(parts) == 4 && parts[2] == "records" && r.Method == "DELETE":
		for k, id := range d.ids {
			if strconv.FormatInt(id, 10) == parts[3] {
				name, ip, _ := strings.Cut(k, "|")
				if d.zoneOf(name) == zone {
					d.Calls++
					d.remove(name, ip)
					w.WriteHeader(204)
					return
				}
			}
		}
		doErr(w, 404, "not_found", "The resource you requested could not be found.")
	default:
		doErr(w, 404, "not_found", "not found: "+r.Method+" "+r.URL.Path)
	}
}

// ---- Route 53 ----

// Route53 fakes the Route 53 REST API parts edgedns uses, checking the
// SigV4 signature with the one accepted key.
type Route53 struct {
	zones
	AccessKey, SecretKey string
}

func NewRoute53(accessKey, secretKey string, zoneNames ...string) *Route53 {
	return &Route53{zones: newZones(zoneNames), AccessKey: accessKey, SecretKey: secretKey}
}

func r53Err(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0"?><ErrorResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>1</RequestId></ErrorResponse>`, code, msg)
}

func (f *Route53) signed(r *http.Request, body []byte) bool {
	t, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	auth := r.Header.Get("Authorization")
	_, signedList, ok := strings.Cut(auth, "SignedHeaders=")
	if !ok {
		return false
	}
	signedList, _, _ = strings.Cut(signedList, ",")
	// Only the headers the client signed (the transport adds others).
	c := r.Clone(r.Context())
	c.Header = http.Header{}
	for _, h := range strings.Split(signedList, ";") {
		if h != "host" {
			c.Header[http.CanonicalHeaderKey(h)] = r.Header.Values(h)
		}
	}
	c.URL.Host = r.Host
	sigv4.Sign(c, body, f.AccessKey, f.SecretKey, "us-east-1", "route53", t)
	return c.Header.Get("Authorization") == auth
}

func (f *Route53) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if !f.signed(r, body) {
		r53Err(w, 403, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/2013-04-01")
	parts := strings.Split(strings.Trim(p, "/"), "/")
	w.Header().Set("Content-Type", "text/xml")
	switch {
	case p == "/hostedzonesbyname" && r.Method == "GET":
		// Zones in ASCII order from dnsname on (as the API does).
		names := slices.Clone(f.names)
		sort.Strings(names)
		var b strings.Builder
		for i, z := range names {
			if z >= strings.TrimSuffix(r.URL.Query().Get("dnsname"), ".") {
				fmt.Fprintf(&b, `<HostedZone><Id>/hostedzone/Z%d</Id><Name>%s.</Name><Config><PrivateZone>false</PrivateZone></Config></HostedZone>`, i+1, z)
			}
		}
		fmt.Fprintf(w, `<?xml version="1.0"?><ListHostedZonesByNameResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><HostedZones>%s</HostedZones><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListHostedZonesByNameResponse>`, b.String())
	case len(parts) == 3 && parts[0] == "hostedzone" && parts[2] == "rrset":
		names := slices.Clone(f.names)
		sort.Strings(names)
		n, _ := strconv.Atoi(strings.TrimPrefix(parts[1], "Z"))
		if n < 1 || n > len(names) {
			r53Err(w, 404, "NoSuchHostedZone", "No hosted zone found with ID: "+parts[1])
			return
		}
		zone := names[n-1]
		if r.Method == "GET" {
			// Record sets in order from name on; the first one only.
			start := strings.TrimSuffix(r.URL.Query().Get("name"), ".")
			var sets []string
			for name := range f.recs {
				if f.zoneOf(name) == zone && name >= start {
					sets = append(sets, name)
				}
			}
			sort.Strings(sets)
			out := ""
			if len(sets) > 0 {
				var v strings.Builder
				for _, ip := range f.recs[sets[0]] {
					fmt.Fprintf(&v, "<ResourceRecord><Value>%s</Value></ResourceRecord>", ip)
				}
				out = fmt.Sprintf("<ResourceRecordSet><Name>%s.</Name><Type>A</Type><TTL>%d</TTL><ResourceRecords>%s</ResourceRecords></ResourceRecordSet>", sets[0], f.ttl[sets[0]], v.String())
			}
			fmt.Fprintf(w, `<?xml version="1.0"?><ListResourceRecordSetsResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ResourceRecordSets>%s</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>1</MaxItems></ListResourceRecordSetsResponse>`, out)
			return
		}
		var req struct {
			XMLName xml.Name `xml:"ChangeResourceRecordSetsRequest"`
			Changes []struct {
				Action string   `xml:"Action"`
				Name   string   `xml:"ResourceRecordSet>Name"`
				Type   string   `xml:"ResourceRecordSet>Type"`
				TTL    int      `xml:"ResourceRecordSet>TTL"`
				Values []string `xml:"ResourceRecordSet>ResourceRecords>ResourceRecord>Value"`
			} `xml:"ChangeBatch>Changes>Change"`
		}
		if err := xml.Unmarshal(body, &req); err != nil || len(req.Changes) == 0 {
			r53Err(w, 400, "InvalidInput", "bad change batch")
			return
		}
		for _, c := range req.Changes {
			name := strings.TrimSuffix(c.Name, ".")
			if c.Type != "A" || f.zoneOf(name) != zone || len(c.Values) == 0 || c.TTL == 0 {
				r53Err(w, 400, "InvalidInput", "bad record set")
				return
			}
			switch c.Action {
			case "UPSERT":
				delete(f.recs, name)
				for _, v := range c.Values {
					f.add(name, v, c.TTL)
				}
			case "DELETE":
				have := slices.Clone(f.recs[name])
				want := slices.Clone(c.Values)
				sort.Strings(have)
				sort.Strings(want)
				if !slices.Equal(have, want) || f.ttl[name] != c.TTL {
					w.WriteHeader(400)
					fmt.Fprint(w, `<?xml version="1.0"?><InvalidChangeBatch xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Messages><Message>Tried to delete resource record set but the values provided do not match the current values</Message></Messages></InvalidChangeBatch>`)
					return
				}
				for _, v := range have {
					f.remove(name, v)
				}
			default:
				r53Err(w, 400, "InvalidInput", "action "+c.Action)
				return
			}
		}
		f.Calls++
		fmt.Fprint(w, `<?xml version="1.0"?><ChangeResourceRecordSetsResponse xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeInfo><Id>/change/C1</Id><Status>PENDING</Status></ChangeInfo></ChangeResourceRecordSetsResponse>`)
	default:
		r53Err(w, 404, "NotFound", "not found: "+r.Method+" "+r.URL.Path)
	}
}
