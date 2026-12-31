package s3check

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestObjectURL(t *testing.T) {
	u, err := objectURL(Config{Endpoint: "https://acc.r2.cloudflarestorage.com/", Bucket: "b"}, "zot/.flotila-check")
	if err != nil || u.String() != "https://acc.r2.cloudflarestorage.com/b/zot/.flotila-check" {
		t.Fatalf("%v %v", u, err)
	}
	if u, _ := objectURL(Config{Region: "eu-west-1", Bucket: "b"}, "k"); u.Host != "s3.eu-west-1.amazonaws.com" {
		t.Fatalf("aws: %v", u)
	}
	if _, err := objectURL(Config{Endpoint: "ftp://x", Bucket: "b"}, "k"); err == nil || !strings.Contains(err.Error(), "http") {
		t.Fatal("ftp accepted")
	}
}

func TestPing(t *testing.T) {
	code, body := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code); io.WriteString(w, body) }))
	defer srv.Close()
	c := Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "a", SecretKey: "s"}
	for _, x := range []struct {
		code int
		s3   string
		ok   bool
	}{{200, "", true}, {404, "NoSuchKey", true}, {403, "AccessDenied", true}, {404, "NoSuchBucket", false}, {403, "InvalidAccessKeyId", false}, {403, "SignatureDoesNotMatch", false}, {503, "", false}} {
		code, body = x.code, "<Error><Code>"+x.s3+"</Code></Error>"
		if err := Ping(t.Context(), c, srv.Client()); (err == nil) != x.ok {
			t.Errorf("%d %s: %v", x.code, x.s3, err)
		}
	}
}
