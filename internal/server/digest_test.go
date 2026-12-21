package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestDigestRender(t *testing.T) {
	r := &digestReport{Project: "shop", Period: "week", From: time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)}
	r.Deploys.Count, r.Deploys.Failed, r.Deploys.FailureRate = 12, 1, 1.0/12
	r.Alerts.Fired, r.Alerts.Resolved, r.Alerts.ResolveMean = 3, 2, 600
	r.Alerts.Top = []digestCount{{"service_down shop/production/web", 2}}
	up := 99.95
	r.Uptime = []digestUptime{{Check: "home", Uptime: &up}}
	b := 100.0
	r.Cost = &digestCost{Currency: "EUR", Forecast: 82.5, Budget: &b, Percent: 82.5}
	r.Expiring = []digestExpiry{{Kind: "environment", Name: "qa-1", At: r.To.Add(time.Hour)}}
	r.Approvals = 2
	r.Partial = []digestPartial{{ID: "ap-1", Environment: "production", Summary: "change app shop/production/web", ApprovedBy: []string{"alice"}, Required: 2}}
	used := 30.0
	r.LastMonth = &digestMonth{Month: "2026-11", Status: "final", Currency: "EUR", Reserved: 75.5, Used: &used}
	if r.title() != "Weekly digest: shop (Dec 14 – Dec 21)" {
		t.Fatalf("title: %s", r.title())
	}
	txt := r.text()
	for _, want := range []string{"Deploys: 12, 1 failed (change failure rate 8.33%)", "Alerts: 3 fired, 2 resolved in 10 min on average (service_down shop/production/web ×2)",
		"Uptime: home 99.95%", "Cost: 82.50 EUR a month (82.5% of the 100.00 budget)", "Expires: environment qa-1", "Approvals waiting: 2", "Partly approved: change app shop/production/web in production, 1 of 2 (alice)", "Last month's cost (November 2026): 75.50 EUR reserved, 30.00 EUR used"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q:\n%s", want, txt)
		}
	}
	h := r.html()
	if !strings.Contains(h, "<td style") || !strings.Contains(h, "service_down shop/production/web ×2") || strings.Contains(h, "<script") {
		t.Fatalf("html:\n%s", h)
	}
	m := string(mailMessage(&store.Channel{From: "f@x", To: []string{"t@x"}}, event{Event: "digest", Name: r.title(), Detail: txt, Time: r.To, html: h}))
	if !strings.Contains(m, "multipart/alternative") || !strings.Contains(m, "Content-Type: text/html; charset=utf-8") || !strings.Contains(m, "📊 flotila: Weekly digest") {
		t.Fatalf("mail:\n%s", m)
	}
	if m := string(mailMessage(&store.Channel{From: "f@x", To: []string{"t@x"}}, event{Event: "test", Time: r.To})); strings.Contains(m, "multipart") {
		t.Fatalf("plain mail is multipart:\n%s", m)
	}
}
