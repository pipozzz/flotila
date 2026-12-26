package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/secretscan"
)

func TestMarkIgnored(t *testing.T) {
	g := &app.GitSource{SecretScan: &app.SecretScan{Ignore: []string{"testdata/", "0123456789abcdef"}}}
	fs := []secretscan.Finding{
		{File: "config/prod.env", Hash: "aaaaaaaaaaaaaaaa"},
		{File: "pkg/testdata/key.pem", Hash: "bbbbbbbbbbbbbbbb"},
		{File: "main.go", Hash: "0123456789abcdef"},
	}
	if n := markIgnored(g, fs); n != 1 || fs[0].Ignored || !fs[1].Ignored || !fs[2].Ignored {
		t.Fatalf("%d %+v", n, fs)
	}
	if n := markIgnored(&app.GitSource{}, fs); n != 3 || fs[1].Ignored {
		t.Fatal("no ignore list")
	}
}
