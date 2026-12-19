package app

import (
	"strings"
	"testing"
)

func TestLogDrainValidate(t *testing.T) {
	ok := []LogDrain{
		{Project: "shop", Name: "hook", Kind: DrainHTTP, URL: "https://logs.example.com/in", Token: "x"},
		{Project: "shop", Name: "loki", Kind: DrainLoki, URL: "https://logs.example.com", User: "1", Password: "p", Apps: []string{"web"}, Environments: []string{"production"}},
		{Project: "shop", Name: "dd", Kind: DrainDatadog, Token: "k", Site: "datadoghq.eu", MinLevel: "warn"},
		{Project: "shop", Name: "bs", Kind: DrainBetterStack, Token: "k"},
		{Project: "shop", Name: "sys", Kind: DrainSyslog, URL: "tls://logs.example.com:6514"},
	}
	for _, d := range ok {
		if err := d.Validate(); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
	bad := map[string]LogDrain{
		"kind":      {Project: "shop", Name: "x", Kind: "splunk", URL: "https://x.example.com"},
		"url":       {Project: "shop", Name: "x", Kind: DrainHTTP, URL: "ftp://x"},
		"API key":   {Project: "shop", Name: "x", Kind: DrainDatadog},
		"port":      {Project: "shop", Name: "x", Kind: DrainSyslog, URL: "tcp://logs.example.com"},
		"both":      {Project: "shop", Name: "x", Kind: DrainHTTP, URL: "https://x.example.com", User: "u"},
		"min_level": {Project: "shop", Name: "x", Kind: DrainHTTP, URL: "https://x.example.com", MinLevel: "debug"},
		"apps":      {Project: "shop", Name: "x", Kind: DrainHTTP, URL: "https://x.example.com", Apps: []string{"Web App"}},
		"tenant":    {Project: "shop", Name: "x", Kind: DrainHTTP, URL: "https://x.example.com", Tenant: "t"},
		"name":      {Project: "shop", Name: "X", Kind: DrainHTTP, URL: "https://x.example.com"},
	}
	for want, d := range bad {
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	d := LogDrain{Project: "shop", Name: "x", Environments: []string{"production"}, Apps: []string{"web"}}
	if !d.Matches("shop", "production", "web") || d.Matches("shop", "staging", "web") || d.Matches("blog", "production", "web") || d.Matches("shop", "production", "api") {
		t.Fatal("Matches")
	}
	if d.ID() != "drain__shop__x" {
		t.Fatal(d.ID())
	}
}
