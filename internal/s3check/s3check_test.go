package s3check

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The GET object example of the AWS SigV4 documentation.
func TestSignAWSExample(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	Sign(req, nil, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1",
		time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, " +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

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
