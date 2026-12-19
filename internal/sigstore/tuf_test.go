package sigstore

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// testdata/tuf: Sigstore's TUF repository as it was (roots 15 and 16).
func TestTUFUpdate(t *testing.T) {
	srv := httptest.NewServer(http.FileServer(http.Dir("testdata/tuf")))
	defer srv.Close()
	root15, _ := os.ReadFile("testdata/tuf/15.root.json")
	root16, _ := os.ReadFile("testdata/tuf/16.root.json")
	want, _ := os.ReadFile("testdata/tuf/targets/6494e21ea73fa7ee769f85f57d5a3e6a08725eae1e38c755fc3517c9e6bc0b66.trusted_root.json")
	at := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	tuf := &TUF{URL: srv.URL, Now: func() time.Time { return at }}
	root, tr, err := tuf.Update(context.Background(), root15)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(root, root16) || !bytes.Equal(tr, want) {
		t.Fatalf("root %d bytes, trusted root %d bytes", len(root), len(tr))
	}
	// The timestamp metadata expires within days: refused after that.
	tuf.Now = func() time.Time { return at.AddDate(0, 1, 0) }
	if _, _, err := tuf.Update(context.Background(), root16); err == nil {
		t.Fatal("expired timestamp accepted")
	}
	// A next root changed after signing is refused.
	tampered := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/16.root.json" {
			w.Write(bytes.Replace(root16, []byte(`"expires": "2027`), []byte(`"expires": "2029`), 1))
			return
		}
		http.FileServer(http.Dir("testdata/tuf")).ServeHTTP(w, r)
	}))
	defer tampered.Close()
	if _, _, err := (&TUF{URL: tampered.URL, Now: func() time.Time { return at }}).Update(context.Background(), root15); err == nil {
		t.Fatal("tampered root accepted")
	}
}

func TestCanonicalJSON(t *testing.T) {
	got, err := canonicalJSON([]byte(`{"b": [1, true, null], "a": "x\"y\\z\n", "c": {"z": 1, "y": "é"}}`))
	if err != nil || string(got) != "{\"a\":\"x\\\"y\\\\z\n\",\"b\":[1,true,null],\"c\":{\"y\":\"é\",\"z\":1}}" {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := canonicalJSON([]byte(`{"a": 1.5}`)); err == nil {
		t.Fatal("float accepted")
	}
}
