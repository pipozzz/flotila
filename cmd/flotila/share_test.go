package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestPrintShares(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	printShares(&b, nil, now)
	if !strings.Contains(b.String(), "no share links") {
		t.Fatal(b.String())
	}
	b.Reset()
	printShares(&b, []shareItem{
		{ID: "5a1e0c9d3b7f", Kind: "logs", Project: "shop", Title: "Logs of shop/prod/web (1h)", MembersOnly: true, Expires: now.Add(3 * time.Hour), By: "ann", Views: 2},
		{ID: "7c2d4e6f8a0b", Kind: "error", Project: "shop", Title: "Error", Public: true, Expired: true, By: "bob"},
		{ID: "9e8d7c6b5a4f", Kind: "trace", Project: "shop", Title: "Trace", MembersOnly: false, Expires: now.Add(time.Hour)},
	}, now)
	out := b.String()
	for _, want := range []string{"5a1e0c9d3b7f", "members", "in 3h0m0s", "public", "expired", "members (public off)"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing in\n%s", want, out)
		}
	}
}
