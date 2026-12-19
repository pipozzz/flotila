package server

import (
	"os"
	"testing"
)

// testdata/waf.log: the log of the edge image's Caddy (coraza-caddy with
// the CRS) for three requests with a script tag: blocked, detected
// without the edge's transaction ID header, detected with it.
func TestParseWAFLog(t *testing.T) {
	b, err := os.ReadFile("testdata/waf.log")
	if err != nil {
		t.Fatal(err)
	}
	reqs := parseWAFLog(string(b), "edge-1")
	if len(reqs) != 3 {
		t.Fatalf("%d requests: %+v", len(reqs), reqs)
	}
	byID := map[string]*wafRequest{}
	for _, r := range reqs {
		byID[r.ID] = r
	}
	bl := byID["HZbOazztvWXvhAeY"]
	if bl == nil || bl.Outcome != "blocked" || bl.Domain != "shop.example.com" || bl.Score != 20 || len(bl.Rules) != 4 ||
		bl.Rules[0].ID != 941100 || bl.Client != "203.0.113.7" || bl.Node != "edge-1" || bl.URI == "" {
		t.Fatalf("blocked: %+v", bl)
	}
	if d := byID["uPPlPUBUMECFZDwA"]; d == nil || d.Outcome != "would_block" || d.Domain != "" {
		t.Fatalf("detected: %+v", d)
	}
	d := byID["shop.example.com_0b87a886-e29e-4a5a-9d91-cd090613a7ea"]
	if d == nil || d.Outcome != "would_block" || d.Domain != "shop.example.com" || d.Rules[0].Msg != "XSS Attack Detected via libinjection" {
		t.Fatalf("detected with the domain: %+v", d)
	}
	sum := wafSummary(reqs)
	if len(sum) != 2 || sum[0].Domain != "shop.example.com" || sum[0].Blocked != 1 || sum[0].WouldBlock != 1 ||
		sum[0].TopRules[0].ID != 941100 || sum[0].TopRules[0].Count != 2 {
		t.Fatalf("summary: %+v", sum)
	}
}
