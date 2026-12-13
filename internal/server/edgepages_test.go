package server

import (
	"strings"
	"testing"
)

func TestCheckUnknownPage(t *testing.T) {
	ok := []string{"", "<h1>No app at {http.request.host}</h1>\n<style>body { color: red }</style>"}
	for _, p := range ok {
		if err := checkUnknownPage(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	bad := map[string]string{
		"a\nFLOTILA_PAGE 200\nb":    "FLOTILA_PAGE",
		"{env.CF_API_TOKEN}":        "placeholders",
		"{$CF_API_TOKEN}":           "placeholders",
		"{file./etc/passwd}":        "placeholders",
		"a\x00b":                    "control",
		strings.Repeat("x", 33<<10): "too long",
	}
	for p, want := range bad {
		if err := checkUnknownPage(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: %v, want %q", p, err, want)
		}
	}
}
