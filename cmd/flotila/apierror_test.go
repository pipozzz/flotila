package main

import (
	"strings"
	"testing"
)

func TestAPIErrorReauth(t *testing.T) {
	if got := apiError([]byte(`{"error":"boom"}`)); got != "boom" {
		t.Fatalf("plain: %q", got)
	}
	got := apiError([]byte(`{"error":"reauth_required","code":"reauth_required","minutes":10}`))
	if !strings.Contains(got, "browser session") || !strings.Contains(got, "API token") {
		t.Fatalf("reauth: %q", got)
	}
}
