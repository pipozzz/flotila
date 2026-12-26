package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestAppsScaleSize(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/size-presets":           `{"presets":[{"name":"s","cpu":200,"memory_mb":256,"memory_max_mb":512,"monthly":2.5,"fits":3},{"name":"m","cpu":500,"memory_mb":512,"memory_max_mb":1024}],"currency":"EUR","memory_oversubscription":false}`,
		"GET /api/apps/shop--prod--web":   `{"app":{"services":[{"name":"web"},{"name":"worker"}]}}`,
		"PATCH /api/apps/shop--prod--web": `{"eval_id":"e1"}`,
	})
	out := captureStdout(t, func() {
		if err := cmdApps([]string{"scale", "shop/prod/web", "-s", "web", "-size", "M"}); err != nil {
			t.Fatal(err)
		}
	})
	var body map[string]any
	json.Unmarshal([]byte(f.body["PATCH /api/apps/shop--prod--web"]), &body)
	// Oversubscription off: memory_max_mb removed.
	if fmt.Sprint(body) != "map[services:map[web:map[cpu:500 memory_max_mb:<nil> memory_mb:512]]]" {
		t.Fatalf("body %v", body)
	}
	if !strings.Contains(out, "Deploying") {
		t.Fatalf("output %q", out)
	}
	out = captureStdout(t, func() {
		if err := cmdApps([]string{"scale", "shop/prod/web", "-list"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "2.50 EUR") || !strings.Contains(out, "512 MB") {
		t.Fatalf("list %q", out)
	}
	if err := cmdApps([]string{"scale", "shop/prod/web", "-size", "xxl"}); err == nil || !strings.Contains(err.Error(), "sizes: s, m") {
		t.Fatalf("unknown size: %v", err)
	}
	if err := cmdApps([]string{"scale", "shop/prod/web"}); err == nil {
		t.Fatal("nothing to change accepted")
	}
}
