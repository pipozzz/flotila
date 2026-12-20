package s3client

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeS3 is one path-style bucket in memory.
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string]string
	raw  []string // request paths as sent
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.raw = append(f.raw, r.URL.EscapedPath())
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") {
		w.WriteHeader(403)
		return
	}
	if r.URL.Path == "/" {
		io.WriteString(w, `<ListAllMyBucketsResult><Buckets><Bucket><Name>files</Name><CreationDate>2026-12-01T10:00:00Z</CreationDate></Bucket></Buckets></ListAllMyBucketsResult>`)
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != "files" {
		w.WriteHeader(404)
		io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>no bucket</Message></Error>`)
		return
	}
	switch {
	case r.Method == "GET" && key == "":
		prefix, delim := r.URL.Query().Get("prefix"), r.URL.Query().Get("delimiter")
		type obj struct {
			Key  string `xml:"Key"`
			Size int    `xml:"Size"`
		}
		var res struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []obj    `xml:"Contents"`
			Prefixes []struct {
				Prefix string `xml:"Prefix"`
			} `xml:"CommonPrefixes"`
		}
		keys := []string{}
		for k := range f.objs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		seen := map[string]bool{}
		for _, k := range keys {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			rest := k[len(prefix):]
			if i := strings.Index(rest, delim); delim != "" && i >= 0 {
				p := prefix + rest[:i+1]
				if !seen[p] {
					seen[p] = true
					res.Prefixes = append(res.Prefixes, struct {
						Prefix string `xml:"Prefix"`
					}{p})
				}
				continue
			}
			res.Contents = append(res.Contents, obj{k, len(f.objs[k])})
		}
		xml.NewEncoder(w).Encode(res)
	case r.Method == "GET":
		v, ok := f.objs[key]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		io.WriteString(w, v)
	case r.Method == "PUT":
		if r.Header.Get("X-Amz-Content-Sha256") != "UNSIGNED-PAYLOAD" {
			w.WriteHeader(400)
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.objs[key] = string(b)
	case r.Method == "DELETE":
		delete(f.objs, key)
		w.WriteHeader(204)
	}
}

func TestClient(t *testing.T) {
	f := &fakeS3{objs: map[string]string{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, Region: "garage", AccessKey: "AK", SecretKey: "SK"}
	ctx := context.Background()

	bs, err := c.Buckets(ctx)
	if err != nil || len(bs) != 1 || bs[0].Name != "files" || bs[0].Created.Year() != 2026 {
		t.Fatalf("buckets: %v %v", bs, err)
	}
	for k, v := range map[string]string{"a.txt": "hello", "img/x y+z.png": "png", "img/deep/1": "1"} {
		if err := c.Put(ctx, "files", k, strings.NewReader(v), int64(len(v)), "text/plain"); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.raw[len(f.raw)-1]; strings.Contains(got, " ") {
		t.Fatalf("path not escaped: %s", got)
	}
	l, err := c.List(ctx, "files", "", "/", "", 0)
	if err != nil || len(l.Objects) != 1 || l.Objects[0].Key != "a.txt" || l.Objects[0].Size != 5 || len(l.Prefixes) != 1 || l.Prefixes[0] != "img/" {
		t.Fatalf("list: %+v %v", l, err)
	}
	l, _ = c.List(ctx, "files", "img/", "/", "", 0)
	if len(l.Objects) != 1 || l.Objects[0].Key != "img/x y+z.png" || len(l.Prefixes) != 1 {
		t.Fatalf("list img/: %+v", l)
	}
	res, err := c.Get(ctx, "files", "img/x y+z.png")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "png" {
		t.Fatalf("get: %q", b)
	}
	if err := c.Delete(ctx, "files", "a.txt"); err != nil {
		t.Fatal(err)
	}
	var se *Error
	if _, err := c.Get(ctx, "files", "a.txt"); !errors.As(err, &se) || se.Status != 404 || se.Code != "NoSuchKey" {
		t.Fatalf("get deleted: %v", err)
	}
	if _, err := c.List(ctx, "nope", "", "", "", 0); !errors.As(err, &se) || se.Code != "NoSuchBucket" || !strings.Contains(err.Error(), "no bucket") {
		t.Fatalf("missing bucket: %v", err)
	}
	if err := c.Put(ctx, "files", "", nil, 0, ""); err == nil {
		t.Fatal("empty key accepted")
	}
}
