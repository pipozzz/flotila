package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestETagMatches(t *testing.T) {
	const tag = `"abc123"`
	for _, c := range []struct {
		h    string
		want bool
	}{
		{`"abc123"`, true},
		{`W/"abc123"`, true}, // weakened by a compressing proxy
		{`abc123`, true},     // unquoted by a careless client
		{`"zzz", "abc123"`, true},
		{`*`, true},
		{`"abc124"`, false},
		{`""`, false},
	} {
		if got := etagMatches(c.h, tag); got != c.want {
			t.Errorf("etagMatches(%q) = %v", c.h, got)
		}
	}
}

func TestPreconditionFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	preconditionFailed(rec, "app", "p--e--web", `"new"`)
	if rec.Code != 412 || rec.Header().Get("ETag") != `"new"` {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	var b map[string]string
	json.Unmarshal(rec.Body.Bytes(), &b)
	if b["code"] != "etag_mismatch" || b["etag"] != `"new"` || !strings.Contains(b["error"], "changed since you read it") {
		t.Fatalf("%v", b)
	}
	rec = httptest.NewRecorder()
	preconditionFailed(rec, "db", "p--e--pg", "")
	if rec.Code != 412 || rec.Header().Get("ETag") != "" || !strings.Contains(rec.Body.String(), "does not exist") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestIdempotencyNamesAndSeal(t *testing.T) {
	n1, k1 := idemNames("token:ann/x1", "key-1")
	n2, _ := idemNames("token:bob/x2", "key-1")
	n3, _ := idemNames("token:ann/x1", "key-2")
	if n1 == n2 || n1 == n3 || len(n1) != 64 {
		t.Fatalf("names: %s %s %s", n1, n2, n3)
	}
	if strings.Contains(n1, "key-1") || len("flotila/idempotency/"+n1) > 128 {
		t.Fatal(n1)
	}
	sealed, err := sealIdem(k1, []byte(`{"token":"secret"}`))
	if err != nil || bytes.Contains(sealed, []byte("secret")) {
		t.Fatalf("%v %q", err, sealed)
	}
	plain, err := openIdem(k1, sealed)
	if err != nil || string(plain) != `{"token":"secret"}` {
		t.Fatalf("%v %s", err, plain)
	}
	_, k3 := idemNames("token:ann/x1", "key-2")
	if _, err := openIdem(k3, sealed); err == nil {
		t.Fatal("opened with another key")
	}
}

func TestIdempotencyRequestHash(t *testing.T) {
	r1 := httptest.NewRequest("POST", "/api/addons/a/backups", nil)
	r2 := httptest.NewRequest("POST", "/api/addons/a/backups?x=1", nil)
	r3 := httptest.NewRequest("POST", "/api/addons/b/backups", nil)
	h := idemRequestHash(r1, []byte(`{}`))
	if h != idemRequestHash(r1, []byte(`{}`)) || h == idemRequestHash(r1, []byte(`{"pin":true}`)) ||
		h == idemRequestHash(r2, []byte(`{}`)) || h == idemRequestHash(r3, []byte(`{}`)) {
		t.Fatal("request hash")
	}
	if !printableASCII("8e1c-4f0b_ok:1") || printableASCII("a\nb") || printableASCII("é") {
		t.Fatal("printable")
	}
}

func TestIdempotencyReplay(t *testing.T) {
	_, k := idemNames("session:s1", "k")
	sealed, _ := sealIdem(k, []byte(`{"id":"b1"}`))
	rec := httptest.NewRecorder()
	replayIdem(rec, &store.IdemRecord{Status: 201, ContentType: "application/json", Body: sealed}, k)
	if rec.Code != 201 || rec.Body.String() != `{"id":"b1"}` || rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, rec.Header())
	}
}

func TestIdempotencyWriterCap(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &idemWriter{ResponseWriter: rec}
	w.Write([]byte("small"))
	if w.over || w.buf.String() != "small" || w.code != 200 {
		t.Fatalf("%v %q", w.over, w.buf.String())
	}
	w.Write(make([]byte, idemMaxReply))
	if !w.over || w.buf.Len() != 0 || rec.Body.Len() != idemMaxReply+5 {
		t.Fatalf("over %v buf %d body %d", w.over, w.buf.Len(), rec.Body.Len())
	}
}

func TestOpenAPIConcurrencyHeaders(t *testing.T) {
	b, _ := json.Marshal(buildOpenAPI(parseRoutes(serverSource), "test"))
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []map[string]any `json:"parameters"`
			Responses  map[string]any   `json:"responses"`
		} `json:"paths"`
	}
	json.Unmarshal(b, &doc)
	has := func(path, method, param, code string) bool {
		op := doc.Paths[path][method]
		found := false
		for _, p := range op.Parameters {
			found = found || p["name"] == param
		}
		return found && op.Responses[code] != nil
	}
	if !has("/api/apps/{name}", "put", "If-Match", "412") || !has("/api/projects/{project}", "delete", "If-Match", "412") {
		t.Fatal("If-Match not described")
	}
	if !has("/api/addons/{name}/backups", "post", "Idempotency-Key", "422") || !has("/api/me/tokens", "post", "Idempotency-Key", "409") {
		t.Fatal("Idempotency-Key not described")
	}
	if has("/api/apps/{name}", "get", "If-Match", "412") {
		t.Fatal("GET takes no If-Match")
	}
	for p := range etagRoutes {
		if !strings.Contains(serverSource, `"`+p+`"`) {
			t.Errorf("etagRoutes: no route %s", p)
		}
	}
}
