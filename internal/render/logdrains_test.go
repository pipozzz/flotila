package render

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func testDrains() []*app.LogDrain {
	return []*app.LogDrain{
		{Project: "shop", Name: "hook", Kind: app.DrainHTTP, URL: "http://127.0.0.1:9/in", Token: "t$ok", Apps: []string{"web"}, MinLevel: "warn"},
		{Project: "shop", Name: "loki", Kind: app.DrainLoki, URL: "https://logs.example.com/", User: "123", Password: "p\"w", Tenant: "t1", Environments: []string{"production"}},
		{Project: "shop", Name: "dd", Kind: app.DrainDatadog, Token: "key", Site: "datadoghq.eu", MinLevel: "error"},
		{Project: "blog", Name: "bs", Kind: app.DrainBetterStack, Token: "src", MinLevel: "info"},
		{Project: "blog", Name: "sys", Kind: app.DrainSyslog, URL: "tls://logs.example.com:6514"},
		{Project: "blog", Name: "udp", Kind: app.DrainSyslog, URL: "udp://10.0.0.1:514"},
		{Project: "blog", Name: "off", Kind: app.DrainSyslog, URL: "udp://10.0.0.1:514", Disabled: true},
	}
}

func TestLogDrains(t *testing.T) {
	out := LogDrains(testDrains())
	if p := os.Getenv("FLOTILA_DUMP_DRAINS"); p != "" {
		os.WriteFile(p, []byte(out), 0o644)
	}
	var cfg struct {
		Transforms map[string]map[string]any
		Sinks      map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sinks) != 6 || cfg.Sinks["drain__blog__off"] != nil {
		t.Fatalf("sinks %v", cfg.Sinks)
	}
	if !strings.Contains(out, `"t$ok"`) {
		t.Fatalf("token: %s", out)
	}
	hook := cfg.Sinks["drain__shop__hook"]
	if hook["uri"] != "http://127.0.0.1:9/in" || hook["auth"].(map[string]any)["strategy"] != "bearer" || hook["buffer"].(map[string]any)["when_full"] != "drop_newest" {
		t.Fatalf("hook %v", hook)
	}
	src := cfg.Transforms["drain__shop__hook__in"]["source"].(string)
	if !strings.Contains(src, `.project != "shop"`) || !strings.Contains(src, `includes(["web"], .app)`) || !strings.Contains(src, `["warn", "error"]`) {
		t.Fatalf("filter %s", src)
	}
	if l := cfg.Sinks["drain__shop__loki"]; l["endpoint"] != "https://logs.example.com" || l["tenant_id"] != "t1" || l["auth"].(map[string]any)["strategy"] != "basic" {
		t.Fatalf("loki %v", l)
	}
	if s := cfg.Sinks["drain__blog__sys"]; s["mode"] != "tcp" || s["address"] != "logs.example.com:6514" || s["tls"] == nil {
		t.Fatalf("syslog %v", s)
	}
	if s := cfg.Sinks["drain__blog__udp"]; s["mode"] != "udp" || s["framing"] != nil {
		t.Fatalf("udp %v", s)
	}
	if s := cfg.Sinks["drain__blog__bs"]; s["uri"] != app.BetterStackURL {
		t.Fatalf("betterstack %v", s)
	}
	if LogDrains(nil) != "{\n  \"sinks\": {},\n  \"transforms\": {}\n}" {
		t.Fatalf("empty: %q", LogDrains(nil))
	}
}
