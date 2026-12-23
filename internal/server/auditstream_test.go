package server

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

// testPKI is a CA with a server certificate for 127.0.0.1/localhost and
// a client certificate.
type testPKI struct {
	caPEM                string
	server               tls.Certificate
	clientPEM, clientKey string
	pool                 *x509.CertPool
}

func newTestPKI(t *testing.T) testPKI {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, IsCA: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ = x509.ParseCertificate(caDER)
	leaf := func(n int64, server bool) ([]byte, []byte) {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		c := &x509.Certificate{SerialNumber: big.NewInt(n), Subject: pkix.Name{CommonName: "leaf"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
		if server {
			c.DNSNames, c.IPAddresses = []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, c, ca, &k.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		kb, _ := x509.MarshalECPrivateKey(k)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	}
	sc, sk := leaf(2, true)
	cc, ck := leaf(3, false)
	srv, err := tls.X509KeyPair(sc, sk)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return testPKI{caPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})), server: srv,
		clientPEM: string(cc), clientKey: string(ck), pool: pool}
}

// noDialGuard lets loopback through again (the receivers listen on
// 127.0.0.1) after a test's strictNet.
func noDialGuard(t *testing.T) {
	prev := netguard.AllowLoopbackForTests(true)
	t.Cleanup(func() { netguard.AllowLoopbackForTests(prev) })
}

func TestCheckAuditSink(t *testing.T) {
	pki := newTestPKI(t)
	ok := []struct {
		k   store.AuditSink
		sec store.AuditSinkSecrets
	}{
		{store.AuditSink{Name: "siem", Kind: "syslog", Address: "logs.example.com:6514"}, store.AuditSinkSecrets{}},
		{store.AuditSink{Name: "siem", Kind: "syslog", Address: "10.0.0.5:6514", CACert: pki.caPEM, ClientCert: pki.clientPEM}, store.AuditSinkSecrets{ClientKey: pki.clientKey}},
		{store.AuditSink{Name: "plain", Kind: "syslog", Address: "10.0.0.5:514", Transport: "tcp", Facility: "authpriv"}, store.AuditSinkSecrets{}},
		{store.AuditSink{Name: "bucket", Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "audit-logs", Prefix: "flotila"}, store.AuditSinkSecrets{AccessKey: "AK", SecretKey: "SK"}},
		{store.AuditSink{Name: "minio", Kind: "s3", Endpoint: "http://minio.internal:9000", Bucket: "audit"}, store.AuditSinkSecrets{AccessKey: "AK", SecretKey: "SK"}},
		{store.AuditSink{Name: "hook", Kind: "http", URL: "https://siem.example.com/in?source=flotila", Types: []string{"audit", "audit"}}, store.AuditSinkSecrets{Headers: map[string]string{"authorization": "Bearer x"}}},
	}
	for _, c := range ok {
		k, sec := c.k, c.sec
		if err := checkAuditSink(&k, &sec); err != nil {
			t.Errorf("%s: %v", c.k.Name, err)
		}
		switch k.Kind {
		case "syslog":
			if k.Transport == "" || k.Facility == "" {
				t.Errorf("syslog defaults: %+v", k)
			}
		case "s3":
			if k.Interval != 300 || (k.Prefix != "" && !strings.HasSuffix(k.Prefix, "/")) {
				t.Errorf("s3 defaults: %+v", k)
			}
		case "http":
			if k.BatchSize != 100 || len(k.Types) != 1 || sec.Headers["Authorization"] != "Bearer x" {
				t.Errorf("http: %+v %+v", k, sec)
			}
		}
	}

	bad := map[string]struct {
		k   store.AuditSink
		sec store.AuditSinkSecrets
	}{
		"name":           {store.AuditSink{Name: "Bad_Name", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{}},
		"name dashes":    {store.AuditSink{Name: "a--b", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{}},
		"kind":           {store.AuditSink{Name: "a", Kind: "kafka"}, store.AuditSinkSecrets{}},
		"type":           {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com", Types: []string{"nope"}}, store.AuditSinkSecrets{}},
		"no port":        {store.AuditSink{Name: "a", Kind: "syslog", Address: "logs.example.com"}, store.AuditSinkSecrets{}},
		"bad host":       {store.AuditSink{Name: "a", Kind: "syslog", Address: "lo gs;rm:514"}, store.AuditSinkSecrets{}},
		"transport":      {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", Transport: "udp"}, store.AuditSinkSecrets{}},
		"facility":       {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", Facility: "kern"}, store.AuditSinkSecrets{}},
		"tcp with cert":  {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", Transport: "tcp", CACert: pki.caPEM}, store.AuditSinkSecrets{}},
		"bad ca":         {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", CACert: "nope"}, store.AuditSinkSecrets{}},
		"cert no key":    {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", ClientCert: pki.clientPEM}, store.AuditSinkSecrets{}},
		"key mismatch":   {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", ClientCert: pki.clientPEM}, store.AuditSinkSecrets{ClientKey: "x"}},
		"huge ca":        {store.AuditSink{Name: "a", Kind: "syslog", Address: "x.example.com:514", CACert: strings.Repeat(pki.caPEM, 40)}, store.AuditSinkSecrets{}},
		"s3 public http": {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "http://s3.example.com", Bucket: "abc"}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 path":        {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://s3.example.com/x", Bucket: "abc"}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 user":        {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://u:p@s3.example.com", Bucket: "abc"}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 bucket":      {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "A_B"}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 prefix":      {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "abc", Prefix: "x/../y"}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 interval":    {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "abc", Interval: 5}, store.AuditSinkSecrets{AccessKey: "a", SecretKey: "b"}},
		"s3 no keys":     {store.AuditSink{Name: "a", Kind: "s3", Endpoint: "https://s3.example.com", Bucket: "abc"}, store.AuditSinkSecrets{}},
		"http ftp":       {store.AuditSink{Name: "a", Kind: "http", URL: "ftp://x.example.com"}, store.AuditSinkSecrets{}},
		"http public":    {store.AuditSink{Name: "a", Kind: "http", URL: "http://siem.example.com/in"}, store.AuditSinkSecrets{}},
		"http user":      {store.AuditSink{Name: "a", Kind: "http", URL: "https://u:p@siem.example.com/in"}, store.AuditSinkSecrets{}},
		"http batch":     {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com", BatchSize: 501}, store.AuditSinkSecrets{}},
		"header host":    {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Host": "evil"}}},
		"header flotila": {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"X-Flotila-Sink": "x"}}},
		"header name":    {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Bad Name": "x"}}},
		"header crlf":    {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Authorization": "a\r\nX-Evil: 1"}}},
		"header empty":   {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Authorization": ""}}},
		"header twice":   {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Authorization": "a", "authorization": "b"}}},
		"header long":    {store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: map[string]string{"Authorization": strings.Repeat("x", 3000)}}},
	}
	many := map[string]string{}
	for i := range 11 {
		many["X-H"+strconv.Itoa(i)] = "v"
	}
	bad["headers"] = struct {
		k   store.AuditSink
		sec store.AuditSinkSecrets
	}{store.AuditSink{Name: "a", Kind: "http", URL: "https://x.example.com"}, store.AuditSinkSecrets{Headers: many}}
	for name, c := range bad {
		k, sec := c.k, c.sec
		if err := checkAuditSink(&k, &sec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// Another kind's fields and credentials are cleared.
	k := store.AuditSink{Name: "x", Kind: "http", URL: "https://x.example.com", Address: "a:1", Bucket: "zzz", CACert: "x"}
	sec := store.AuditSinkSecrets{AccessKey: "AK", SecretKey: "SK", ClientKey: "K"}
	if err := checkAuditSink(&k, &sec); err != nil || k.Address != "" || k.Bucket != "" || k.CACert != "" || !reflect.DeepEqual(sec, store.AuditSinkSecrets{}) {
		t.Fatalf("not cleared: %v %+v %+v", err, k, sec)
	}
}

func TestMergeAuditSecrets(t *testing.T) {
	old := &store.AuditSinkSecrets{AccessKey: "AK", SecretKey: "SK", Headers: map[string]string{"Authorization": "Bearer old", "X-Tenant": "t"}}
	// Omitted: kept.
	got := mergeAuditSecrets(old, true, &auditSinkBody{})
	if got.AccessKey != "AK" || got.SecretKey != "SK" || got.Headers["Authorization"] != "Bearer old" {
		t.Fatalf("kept: %+v", got)
	}
	got.Headers["X-Tenant"] = "changed" // a copy, not the stored map
	if old.Headers["X-Tenant"] != "t" {
		t.Fatal("merge changed the stored headers")
	}
	// A new kind: nothing kept.
	if got := mergeAuditSecrets(old, false, &auditSinkBody{}); !reflect.DeepEqual(*got, store.AuditSinkSecrets{}) {
		t.Fatalf("kind changed: %+v", got)
	}
	// Set, removed, headers: "" keeps one value, unlisted ones go.
	nk, empty := "NEW", ""
	hs := map[string]string{"authorization": "", "X-Extra": "e"}
	got = mergeAuditSecrets(old, true, &auditSinkBody{AccessKey: &nk, SecretKey: &empty, Headers: &hs})
	if got.AccessKey != "NEW" || got.SecretKey != "" || got.Headers["authorization"] != "Bearer old" || got.Headers["X-Extra"] != "e" || len(got.Headers) != 2 {
		t.Fatalf("changed: %+v", got)
	}
}

// A stored header (a token an admin cannot read) is not sent to another
// origin: a change of the URL's scheme, host or port needs its value again.
func TestAuditHeadersFollowURL(t *testing.T) {
	old := &store.AuditSinkSecrets{Headers: map[string]string{"Authorization": "Bearer old"}}
	if auditOrigin("https://SIEM.example.com:8443/a?x") != "https://siem.example.com:8443" || auditOrigin("https://siem.example.com/b") == auditOrigin("http://siem.example.com/b") {
		t.Fatal("origin")
	}
	v, empty := "Bearer new", ""
	for _, c := range []struct {
		in   auditSinkBody
		kept bool
	}{
		{auditSinkBody{}, true}, // omitted: kept
		{auditSinkBody{Headers: &map[string]string{"authorization": empty}}, true},
		{auditSinkBody{Headers: &map[string]string{"Authorization": v}}, false},
		{auditSinkBody{Headers: &map[string]string{}}, false},
		{auditSinkBody{Headers: &map[string]string{"X-Other": empty}}, false},
	} {
		if got := auditHeadersKept(old, &c.in); got != c.kept {
			t.Errorf("%+v: kept %v", c.in.Headers, got)
		}
	}
	if auditHeadersKept(&store.AuditSinkSecrets{}, &auditSinkBody{}) || auditHeadersKept(nil, &auditSinkBody{}) {
		t.Error("nothing stored: nothing kept")
	}
}

// The dial guard checks the address dialled (after DNS), metadata
// services outside link-local too.
func TestAuditDialGuard(t *testing.T) {
	strictNet(t)
	ctl := auditDialer().Control
	for _, a := range []string{"127.0.0.1:443", "[::1]:443", "169.254.169.254:80", "[fd00:ec2::254]:80", "100.100.100.200:80",
		"168.63.129.16:80", "0.0.0.0:80", "[::ffff:127.0.0.1]:80", "224.0.0.1:514"} {
		if err := ctl("tcp", a, nil); err == nil {
			t.Errorf("%s allowed", a)
		}
	}
	for _, a := range []string{"10.0.0.5:6514", "192.0.2.10:443", "[2001:db8::1]:443"} {
		if err := ctl("tcp", a, nil); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestAuditSinkViewHidesSecrets(t *testing.T) {
	k := &store.AuditSink{Name: "x", Kind: "http", URL: "http://10.0.0.9/in"}
	sec := &store.AuditSinkSecrets{ClientKey: "CLIENTKEY", AccessKey: "ACCESSKEY", SecretKey: "SECRETKEY", Headers: map[string]string{"Authorization": "Bearer TOPSECRET"}}
	b, _ := json.Marshal(newAuditSinkView(k, sec, &store.AuditStreamState{Cursor: 5}))
	for _, s := range []string{"CLIENTKEY", "ACCESSKEY", "SECRETKEY", "TOPSECRET"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("view shows %s: %s", s, b)
		}
	}
	var v map[string]any
	json.Unmarshal(b, &v)
	if v["has_secret_key"] != true || v["insecure"] != true || v["header_names"].([]any)[0] != "Authorization" {
		t.Fatalf("view: %s", b)
	}
	// The stored record has no field for a secret.
	rb, _ := json.Marshal(store.AuditSink{Name: "x"})
	if strings.Contains(string(rb), "key") || strings.Contains(string(rb), "header") {
		t.Fatalf("record: %s", rb)
	}
}

func TestAuditBatch(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)
	ev := func(seq uint64, t time.Time) store.Event { return store.Event{Seq: seq, Time: t, Type: "audit"} }
	s3 := &store.AuditSink{Kind: "s3", Interval: 300}
	// Fresh events of one hour wait for the interval...
	evs := []store.Event{ev(5, now.Add(-time.Minute)), ev(6, now)}
	if send, _, wait := auditBatch(s3, evs, 7, false, now); !wait || send != nil {
		t.Fatalf("not waiting: %v %v", send, wait)
	}
	// ... unless the batch is full or the oldest one waited long enough.
	if send, cur, wait := auditBatch(s3, evs, 7, true, now); wait || len(send) != 2 || cur != 7 {
		t.Fatalf("full: %v %d %v", send, cur, wait)
	}
	if send, cur, _ := auditBatch(s3, evs, 7, false, now.Add(10*time.Minute)); len(send) != 2 || cur != 7 {
		t.Fatalf("old enough: %v %d", send, cur)
	}
	// An hour boundary cuts the batch at once; the cursor stops before it.
	evs = []store.Event{ev(5, now.Add(-40*time.Minute)), ev(6, now.Add(-35*time.Minute)), ev(9, now)}
	if send, cur, wait := auditBatch(s3, evs, 9, false, now); wait || len(send) != 2 || cur != 6 {
		t.Fatalf("hour cut: %v %d %v", send, cur, wait)
	}
	// Other sinks send what there is.
	if send, cur, wait := auditBatch(&store.AuditSink{Kind: "http"}, evs, 12, false, now); wait || len(send) != 3 || cur != 12 {
		t.Fatalf("http: %v %d %v", send, cur, wait)
	}
	// Nothing kept, the cursor still moves past the filtered ones.
	if send, cur, wait := auditBatch(s3, nil, 12, false, now); wait || send != nil || cur != 12 {
		t.Fatalf("empty: %v %d %v", send, cur, wait)
	}
}

func TestAuditObjectKey(t *testing.T) {
	e := store.Event{Seq: 1234, Time: time.Date(2026, 12, 22, 9, 59, 59, 0, time.FixedZone("x", 3600))}
	if k := auditObjectKey("flotila/", e); k != "flotila/2026/12/22/08/00000000000000001234.jsonl" {
		t.Fatalf("key %s", k)
	}
	if auditObjectKey("", e) != auditObjectKey("", e) {
		t.Fatal("not deterministic")
	}
}

func TestAuditBackoff(t *testing.T) {
	prev := time.Duration(0)
	for n := 0; n < 20; n++ {
		b := auditBackoff(n)
		if b < prev || b > 5*time.Minute {
			t.Fatalf("backoff %d = %s", n, b)
		}
		prev = b
	}
}

func chained(n int) []store.Event {
	var out []store.Event
	prev := ""
	for i := range n {
		e := store.Event{Seq: uint64(i + 1), Time: time.Now().UTC().Round(0), Type: "audit", User: "root", Method: "PUT", Path: "/api/x", Status: 200, Detail: "über"}
		if i == 1 {
			e.Type, e.Status = "deploy_failed", 0
		}
		e.Prev = prev
		e.Hash = store.EventHash(e)
		prev = e.Hash
		out = append(out, e)
	}
	return out
}

// readFrames reads octet-counted syslog messages.
func readFrames(t *testing.T, r *bufio.Reader) []string {
	t.Helper()
	var out []string
	for {
		n, err := r.ReadString(' ')
		if err == io.EOF {
			return out
		} else if err != nil {
			t.Fatal(err)
		}
		size, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			t.Fatalf("frame length %q", n)
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(r, b); err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
}

// checkChain is what a receiver does: every hash matches its event and
// links to the one before.
func checkChain(t *testing.T, jsons []string) {
	t.Helper()
	prev := ""
	for i, j := range jsons {
		var e store.Event
		if err := json.Unmarshal([]byte(j), &e); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if store.EventHash(e) != e.Hash || (i > 0 && e.Prev != prev) {
			t.Fatalf("chain breaks at %d: %s", i, j)
		}
		prev = e.Hash
	}
}

func TestSyslogMessage(t *testing.T) {
	evs := chained(2)
	m := string(syslogMessage("local0", evs[0]))
	n, rest, _ := strings.Cut(m, " ")
	if l, _ := strconv.Atoi(n); l != len(rest) {
		t.Fatalf("length %s for %d bytes", n, len(rest))
	}
	if !strings.HasPrefix(rest, "<133>1 ") || !strings.Contains(rest, " flotila flotila - audit - {") {
		t.Fatalf("message %q", rest)
	}
	if m := string(syslogMessage("authpriv", evs[1])); !strings.Contains(m, "<84>1 ") { // 10*8 + warning
		t.Fatalf("failure severity %q", m)
	}
}

func TestSendAuditSyslogTLS(t *testing.T) {
	noDialGuard(t)
	pki := newTestPKI(t)
	cfg := &tls.Config{Certificates: []tls.Certificate{pki.server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pki.pool}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				var msgs []string
				r := bufio.NewReader(c)
				for {
					n, err := r.ReadString(' ')
					if err != nil {
						break
					}
					size, _ := strconv.Atoi(strings.TrimSpace(n))
					b := make([]byte, size)
					if _, err := io.ReadFull(r, b); err != nil {
						break
					}
					msgs = append(msgs, string(b))
				}
				got <- msgs
			}()
		}
	}()
	k := &store.AuditSink{Name: "siem", Kind: "syslog", Address: ln.Addr().String(), Transport: "tls", Facility: "local0"}
	evs := chained(3)

	// The server's certificate is not trusted by the system's roots.
	if err := sendAudit(context.Background(), k, &store.AuditSinkSecrets{}, evs); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("unverified server accepted: %v", err)
	}
	select {
	case <-got:
	case <-time.After(5 * time.Second):
	}
	// Trusting the CA, with the client certificate the server asks for.
	k.CACert, k.ClientCert = pki.caPEM, pki.clientPEM
	sec := &store.AuditSinkSecrets{ClientKey: pki.clientKey}
	if err := sendAudit(context.Background(), k, sec, evs); err != nil {
		t.Fatal(err)
	}
	msgs := <-got
	if len(msgs) != 3 {
		t.Fatalf("messages: %q", msgs)
	}
	var jsons []string
	for _, m := range msgs {
		_, j, ok := strings.Cut(m, " - {")
		if !ok {
			t.Fatalf("message %q", m)
		}
		jsons = append(jsons, "{"+j)
	}
	checkChain(t, jsons)
}

func TestSendAuditSyslogTCP(t *testing.T) {
	noDialGuard(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		got <- readFrames(t, bufio.NewReader(c))
	}()
	k := &store.AuditSink{Name: "plain", Kind: "syslog", Address: ln.Addr().String(), Transport: "tcp", Facility: "auth"}
	if err := sendAudit(context.Background(), k, &store.AuditSinkSecrets{}, chained(2)); err != nil {
		t.Fatal(err)
	}
	if msgs := <-got; len(msgs) != 2 || !strings.HasPrefix(msgs[0], "<37>1 ") {
		t.Fatalf("messages: %q", msgs)
	}
}

func TestSendAuditHTTP(t *testing.T) {
	var hdr http.Header
	var body []byte
	code := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr, body = r.Header.Clone(), nil
		body, _ = io.ReadAll(r.Body)
		if code == 302 {
			http.Redirect(w, r, "http://elsewhere.example.com/", 302)
			return
		}
		w.WriteHeader(code)
		w.Write([]byte(strings.Repeat("x", 100<<10))) // only a little of it is read
	}))
	defer srv.Close()
	k := &store.AuditSink{Name: "hook", Kind: "http", URL: srv.URL + "/in?token=SECRET", BatchSize: 100}
	sec := &store.AuditSinkSecrets{Headers: map[string]string{"Authorization": "Bearer abc"}}
	evs := chained(3)

	// The dial guard refuses loopback addresses.
	strictNet(t)
	if err := sendAudit(context.Background(), k, sec, evs); err == nil || !strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("loopback: %v", err)
	}
	noDialGuard(t)
	if err := sendAudit(context.Background(), k, sec, evs); err != nil {
		t.Fatal(err)
	}
	if hdr.Get("Authorization") != "Bearer abc" || hdr.Get("Content-Type") != "application/x-ndjson" ||
		hdr.Get("X-Flotila-First-Seq") != "1" || hdr.Get("X-Flotila-Last-Seq") != "3" || hdr.Get("X-Flotila-Sink") != "hook" {
		t.Fatalf("headers: %v", hdr)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 3 {
		t.Fatalf("body: %s", body)
	}
	checkChain(t, lines)

	code = 503
	if err := sendAudit(context.Background(), k, sec, evs); err == nil || !strings.HasPrefix(err.Error(), "HTTP 503") || len(err.Error()) > 300 {
		t.Fatalf("503: %v", err)
	}
	code = 302 // not followed: a failure
	if err := sendAudit(context.Background(), k, sec, evs); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("redirect: %v", err)
	}
	k.URL = "http://127.0.0.1:1/?token=SECRET"
	if err := sendAudit(context.Background(), k, sec, evs); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestSendAuditS3(t *testing.T) {
	noDialGuard(t)
	var path, auth string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(405)
			return
		}
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		body, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()
	k := &store.AuditSink{Name: "b", Kind: "s3", Endpoint: srv.URL, Bucket: "audit", Prefix: "flotila/", Interval: 300}
	sec := &store.AuditSinkSecrets{AccessKey: "AK", SecretKey: "SK"}
	evs := chained(2)
	if err := sendAudit(context.Background(), k, sec, evs); err != nil {
		t.Fatal(err)
	}
	if path != "/audit/"+auditObjectKey("flotila/", evs[0]) || !strings.Contains(auth, "Credential=AK/") || strings.Contains(auth, "SK") {
		t.Fatalf("put %s auth %s", path, auth)
	}
	checkChain(t, strings.Split(strings.TrimSpace(string(body)), "\n"))
}
