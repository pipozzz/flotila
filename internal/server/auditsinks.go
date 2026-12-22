package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/s3client"
	"github.com/pipozzz/flotila/internal/store"
)

// The sinks of audit log streaming (auditstream.go): checking a sink and
// sending a batch of events to it. Every sink gets the events as the log
// keeps them, JSON with seq, prev and hash, so a receiver can check the
// chain and see a gap.

const (
	auditSyslog = "syslog"
	auditS3     = "s3"
	auditHTTP   = "http"

	auditSendTimeout = 20 * time.Second // one batch, dial included
	auditRespMax     = 4 << 10          // of an HTTP sink's answer we read
	auditPEMMax      = 16 << 10
	auditHeadersMax  = 10
)

var (
	auditKinds      = []string{auditSyslog, auditS3, auditHTTP}
	auditFacilities = map[string]int{"user": 1, "daemon": 3, "auth": 4, "authpriv": 10,
		"local0": 16, "local1": 17, "local2": 18, "local3": 19, "local4": 20, "local5": 21, "local6": 22, "local7": 23}
	auditHostRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$`)
	s3BucketRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3RegionRe    = regexp.MustCompile(`^[a-z0-9-]{0,32}$`)
	s3PrefixRe    = regexp.MustCompile(`^[A-Za-z0-9!_.*'()/-]{0,200}$`)
	httpHeaderRe  = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$`)
	auditNoHeader = []string{"host", "content-type", "content-length", "transfer-encoding", "connection", "keep-alive",
		"upgrade", "te", "trailer", "proxy-authorization", "proxy-connection", "user-agent", "expect", "cookie"}
)

// auditURL: an https URL, or http to a private host (an address of a
// private network or an internal name); no user info, query or fragment.
func auditURL(raw string, path bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(raw) > 2000 {
		return errors.New("an https URL with a host, without user info")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && privateHost(u.Hostname()):
	case u.Scheme == "http":
		return errors.New("https (plain http only to a private address or an internal name)")
	default:
		return errors.New("an https URL")
	}
	if !path && (strings.Trim(u.Path, "/") != "" || u.RawQuery != "") {
		return errors.New("the endpoint only (scheme, host and port), no path")
	}
	return nil
}

// auditSyslogAddr checks host:port.
func auditSyslogAddr(addr string) (host string, err error) {
	h, p, err := net.SplitHostPort(addr)
	n, perr := strconv.Atoi(p)
	if err != nil || perr != nil || n < 1 || n > 65535 {
		return "", errors.New("address: host:port")
	}
	if _, aerr := netip.ParseAddr(h); aerr != nil && !auditHostRe.MatchString(h) {
		return "", errors.New("address: a host name or an IP address and a port")
	}
	return h, nil
}

// checkAuditSink validates a sink with its credentials, fills defaults
// and clears what another kind uses.
func checkAuditSink(k *store.AuditSink, sec *store.AuditSinkSecrets) error {
	if !chanNameRe.MatchString(k.Name) || strings.Contains(k.Name, "--") {
		return errors.New("name: lowercase letters, digits and single dashes, up to 31, starting with a letter")
	}
	if !slices.Contains(auditKinds, k.Kind) {
		return errors.New("kind: syslog, s3 or http")
	}
	var types []string
	for _, t := range k.Types {
		if !slices.Contains(eventTypes, t) {
			return fmt.Errorf("types: unknown event type %q", t)
		}
		if !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	k.Types = types
	keep := *k
	*k = store.AuditSink{Name: keep.Name, Kind: keep.Kind, Types: keep.Types, Paused: keep.Paused,
		By: keep.By, Created: keep.Created, UpdatedBy: keep.UpdatedBy, Updated: keep.Updated}
	out := store.AuditSinkSecrets{}
	switch k.Kind {
	case auditSyslog:
		k.Address, k.Transport, k.Facility = strings.TrimSpace(keep.Address), keep.Transport, keep.Facility
		k.CACert, k.ClientCert = strings.TrimSpace(keep.CACert), strings.TrimSpace(keep.ClientCert)
		if _, err := auditSyslogAddr(k.Address); err != nil {
			return err
		}
		if k.Transport == "" {
			k.Transport = "tls"
		}
		if k.Transport != "tls" && k.Transport != "tcp" {
			return errors.New("transport: tls or tcp")
		}
		if k.Facility == "" {
			k.Facility = "local0"
		}
		if _, ok := auditFacilities[k.Facility]; !ok {
			return errors.New("facility: user, daemon, auth, authpriv or local0-local7")
		}
		if k.Transport == "tcp" && (k.CACert != "" || k.ClientCert != "" || sec.ClientKey != "") {
			return errors.New("ca_cert, client_cert and client_key need transport tls")
		}
		if len(k.CACert) > auditPEMMax || len(k.ClientCert) > auditPEMMax || len(sec.ClientKey) > auditPEMMax {
			return errors.New("certificates and keys: at most 16 KiB each")
		}
		if k.CACert != "" {
			if !x509.NewCertPool().AppendCertsFromPEM([]byte(k.CACert)) {
				return errors.New("ca_cert: PEM certificates")
			}
		}
		out.ClientKey = strings.TrimSpace(sec.ClientKey)
		if (k.ClientCert == "") != (out.ClientKey == "") {
			return errors.New("client_cert and client_key: both or neither")
		}
		if k.ClientCert != "" {
			if _, err := tls.X509KeyPair([]byte(k.ClientCert), []byte(out.ClientKey)); err != nil {
				return errors.New("client_cert/client_key: a PEM certificate and its private key")
			}
		}
	case auditS3:
		k.Endpoint, k.Region, k.Bucket = strings.TrimRight(strings.TrimSpace(keep.Endpoint), "/"), strings.TrimSpace(keep.Region), strings.TrimSpace(keep.Bucket)
		k.Prefix, k.Interval = strings.TrimLeft(strings.TrimSpace(keep.Prefix), "/"), keep.Interval
		if err := auditURL(k.Endpoint, false); err != nil {
			return errors.New("endpoint: " + err.Error())
		}
		if !s3BucketRe.MatchString(k.Bucket) || strings.Contains(k.Bucket, "..") {
			return errors.New("bucket: 3-63 lowercase letters, digits, dots and dashes")
		}
		if !s3RegionRe.MatchString(k.Region) {
			return errors.New("region: lowercase letters, digits and dashes (empty: us-east-1)")
		}
		if !s3PrefixRe.MatchString(k.Prefix) || strings.Contains(k.Prefix, "..") || strings.Contains(k.Prefix, "//") {
			return errors.New("prefix: up to 200 letters, digits and !_.*'()/- without .. or //")
		}
		if k.Prefix != "" && !strings.HasSuffix(k.Prefix, "/") {
			k.Prefix += "/"
		}
		if k.Interval == 0 {
			k.Interval = 300
		}
		if k.Interval < 60 || k.Interval > 3600 {
			return errors.New("interval_s: 60-3600 seconds")
		}
		out.AccessKey, out.SecretKey = strings.TrimSpace(sec.AccessKey), strings.TrimSpace(sec.SecretKey)
		if out.AccessKey == "" || out.SecretKey == "" || len(out.AccessKey) > 256 || len(out.SecretKey) > 256 {
			return errors.New("access_key and secret_key: required, at most 256 characters")
		}
	case auditHTTP:
		k.URL, k.BatchSize = strings.TrimSpace(keep.URL), keep.BatchSize
		if err := auditURL(k.URL, true); err != nil {
			return errors.New("url: " + err.Error())
		}
		if k.BatchSize == 0 {
			k.BatchSize = 100
		}
		if k.BatchSize < 1 || k.BatchSize > 500 {
			return errors.New("batch_size: 1-500 events")
		}
		if len(sec.Headers) > auditHeadersMax {
			return fmt.Errorf("headers: at most %d", auditHeadersMax)
		}
		for name, v := range sec.Headers {
			if !httpHeaderRe.MatchString(name) || slices.Contains(auditNoHeader, strings.ToLower(name)) || strings.HasPrefix(strings.ToLower(name), "x-flotila-") {
				return fmt.Errorf("headers: %q is not a header flotila may set", name)
			}
			if v == "" || len(v) > 2048 || strings.ContainsAny(v, "\r\n\x00") {
				return fmt.Errorf("headers: the value of %s: 1-2048 characters, one line", name)
			}
			if out.Headers == nil {
				out.Headers = map[string]string{}
			}
			if _, dup := out.Headers[http.CanonicalHeaderKey(name)]; dup {
				return fmt.Errorf("headers: %s twice", http.CanonicalHeaderKey(name))
			}
			out.Headers[http.CanonicalHeaderKey(name)] = v
		}
	}
	*sec = out
	return nil
}

// metadataAddrs are cloud metadata services outside link-local: AWS over
// IPv6, Alibaba Cloud, Azure's wire server.
var metadataAddrs = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200"), netip.MustParseAddr("168.63.129.16")}

// auditDialGuard refuses connections to loopback, link-local (cloud
// metadata), metadataAddrs, multicast and unspecified addresses, also when a name
// resolves to one. Tests turn it off to reach their local fakes.
var auditDialGuard = true

func auditDialer() *net.Dialer {
	return &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if !auditDialGuard {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("refused address %s", address)
		}
		if a := ap.Addr().Unmap(); a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
			a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() || slices.Contains(metadataAddrs, a) {
			return fmt.Errorf("refused address %s (loopback, link-local or multicast)", a)
		}
		return nil
	}}
}

// auditHTTPClient: no redirects (an answer, not a place to send events
// to), no keep-alives, the dial guard.
func auditHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       auditSendTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: auditDialer().DialContext, DisableKeepAlives: true,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: auditSendTimeout,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
	}
}

// auditLines is the batch as JSON lines.
func auditLines(evs []store.Event) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, e := range evs {
		enc.Encode(e)
	}
	return b.Bytes()
}

// cleanErr keeps URLs (they may carry a token) out of an error.
func cleanErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// sendAudit sends one batch to a sink (oldest first). Success means the
// sink accepted all of it.
func sendAudit(ctx context.Context, k *store.AuditSink, sec *store.AuditSinkSecrets, evs []store.Event) error {
	if len(evs) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, auditSendTimeout)
	defer cancel()
	switch k.Kind {
	case auditSyslog:
		return sendAuditSyslog(ctx, k, sec, evs)
	case auditS3:
		return sendAuditS3(ctx, k, sec, evs, auditObjectKey(k.Prefix, evs[0]))
	case auditHTTP:
		return sendAuditHTTP(ctx, k, sec, evs)
	}
	return fmt.Errorf("kind %q", k.Kind)
}

func sendAuditHTTP(ctx context.Context, k *store.AuditSink, sec *store.AuditSinkSecrets, evs []store.Event) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.URL, bytes.NewReader(auditLines(evs)))
	if err != nil {
		return errors.New("bad URL")
	}
	for name, v := range sec.Headers {
		req.Header.Set(name, v)
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("User-Agent", "flotila-audit-stream")
	req.Header.Set("X-Flotila-Sink", k.Name)
	req.Header.Set("X-Flotila-First-Seq", strconv.FormatUint(evs[0].Seq, 10))
	req.Header.Set("X-Flotila-Last-Seq", strconv.FormatUint(evs[len(evs)-1].Seq, 10))
	resp, err := auditHTTPClient().Do(req)
	if err != nil {
		return cleanErr(err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, auditRespMax))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, clipStr(strings.TrimSpace(string(msg)), 200))
	}
	return nil
}

func clipStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// auditObjectKey is the object of a batch: <prefix>YYYY/MM/DD/HH/<first
// seq, 20 digits>.jsonl, by its first event. A batch never spans an hour
// (auditBatch), and a retry of a batch starts at the same event, so it
// overwrites the object instead of adding a second one.
func auditObjectKey(prefix string, first store.Event) string {
	return fmt.Sprintf("%s%s/%020d.jsonl", prefix, first.Time.UTC().Format("2006/01/02/15"), first.Seq)
}

func sendAuditS3(ctx context.Context, k *store.AuditSink, sec *store.AuditSinkSecrets, evs []store.Event, key string) error {
	c := &s3client.Client{Endpoint: k.Endpoint, Region: k.Region, AccessKey: sec.AccessKey, SecretKey: sec.SecretKey, HTTP: auditHTTPClient()}
	body := auditLines(evs)
	if err := c.Put(ctx, k.Bucket, key, bytes.NewReader(body), int64(len(body)), "application/x-ndjson"); err != nil {
		return cleanErr(err)
	}
	return nil
}

// auditSeverity: warning for failures, refusals and firing alerts, notice
// otherwise.
func auditSeverity(e store.Event) int {
	switch {
	case e.Type == "audit" && e.Status >= 400,
		strings.HasSuffix(e.Type, "_failed"),
		slices.Contains(alertEvents, e.Type) && !e.Resolved:
		return 4
	}
	return 5
}

// syslogMessage is one RFC 5424 message, framed by octet counting (RFC
// 5425/6587): "<len> <PRI>1 TIMESTAMP flotila flotila - MSGID - JSON".
// MSGID is the event type; the message is the event's JSON (seq, prev,
// hash included) on one line.
func syslogMessage(facility string, e store.Event) []byte {
	pri := auditFacilities[facility]*8 + auditSeverity(e)
	msgid := e.Type
	if msgid == "" {
		msgid = "-"
	}
	if len(msgid) > 32 {
		msgid = msgid[:32]
	}
	body, _ := json.Marshal(e)
	msg := fmt.Sprintf("<%d>1 %s flotila flotila - %s - %s", pri, e.Time.UTC().Format("2006-01-02T15:04:05.000000Z"), msgid, body)
	return []byte(strconv.Itoa(len(msg)) + " " + msg)
}

// auditTLSConfig verifies the server against the CA (when given) or the
// system's roots, with the client certificate when set.
func auditTLSConfig(k *store.AuditSink, sec *store.AuditSinkSecrets, host string) (*tls.Config, error) {
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if k.CACert != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(k.CACert)) {
			return nil, errors.New("ca_cert: no certificate")
		}
		cfg.RootCAs = pool
	}
	if k.ClientCert != "" {
		cert, err := tls.X509KeyPair([]byte(k.ClientCert), []byte(sec.ClientKey))
		if err != nil {
			return nil, errors.New("client certificate: does not load")
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

func sendAuditSyslog(ctx context.Context, k *store.AuditSink, sec *store.AuditSinkSecrets, evs []store.Event) error {
	host, err := auditSyslogAddr(k.Address)
	if err != nil {
		return err
	}
	var c net.Conn
	if k.Transport == "tcp" {
		c, err = auditDialer().DialContext(ctx, "tcp", k.Address)
	} else {
		cfg, cerr := auditTLSConfig(k, sec, host)
		if cerr != nil {
			return cerr
		}
		c, err = (&tls.Dialer{NetDialer: auditDialer(), Config: cfg}).DialContext(ctx, "tcp", k.Address)
	}
	if err != nil {
		return err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	var b bytes.Buffer
	for _, e := range evs {
		b.Write(syslogMessage(k.Facility, e))
	}
	if _, err := c.Write(b.Bytes()); err != nil {
		return err
	}
	// TCP gives no receipt: a write that went out is delivered as far as
	// flotila can tell (at-least-once holds for failures it can see).
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
