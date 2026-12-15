package s3check

import (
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
