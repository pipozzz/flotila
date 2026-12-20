package server

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// costSample is an estimate: web reserves 1 GHz and 1 GB, the database
// 0.5 GHz, 1 GB and a volume; used is half of each.
func costSample(p *app.Pricing, metrics bool, withDB bool) *costReport {
	price := func(cpu, mem, vol int) *app.Cost { c := p.Monthly(cpu, mem, float64(vol)*p.VolumeSizeGB); return &c }
	rep := &costReport{Pricing: p, Items: []costItem{
		{ID: "shop--prod--web", Kind: "app", Environment: "prod", Instances: 2, Reserved: app.Usage{CPU: 1000, MemoryMB: 1024}, Cost: price(1000, 1024, 0)},
	}}
	if withDB {
		rep.Items = append(rep.Items, costItem{ID: "shop--staging--db", Kind: "database", Environment: "staging", Instances: 1,
			Reserved: app.Usage{CPU: 500, MemoryMB: 1024, Volumes: 1}, Cost: price(500, 1024, 1)})
	}
	if metrics {
		for i := range rep.Items {
			it := &rep.Items[i]
			it.Running = &runningUsage{CPU: it.Reserved.CPU / 2, MemoryMB: it.Reserved.MemoryMB / 2}
			it.RunningCost = price(it.Running.CPU, it.Running.MemoryMB, it.Reserved.Volumes)
		}
	} else {
		rep.RunningErr = errors.New("no prometheus")
	}
	rep.Envs = map[string]*costEnv{}
	rep.Total = &costEnv{}
	for _, it := range rep.Items {
		e := rep.Envs[it.Environment]
		if e == nil {
			e = &costEnv{Cost: &app.Cost{}}
			rep.Envs[it.Environment] = e
		}
		*e.Cost = e.Cost.Add(*it.Cost)
	}
	var t app.Cost
	for _, e := range rep.Envs {
		t = t.Add(*e.Cost)
	}
	rep.Total.Cost = &t
	return rep
}

func TestCostReportMonth(t *testing.T) {
	p := &app.Pricing{Currency: "EUR", CPU: 10, Memory: 5, Volume: 0.1, VolumeSizeGB: 10, UpdatedBy: "root"}
	budget := &app.Budget{Monthly: 20, Environments: map[string]float64{"prod": 10}}
	rec := &store.CostRecord{Project: "shop", Month: "2026-11"}
	start := time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC)
	// 30 days, two samples: the database only in the first; the metrics
	// only in the second.
	mergeCostSample(rec, costSample(p, false, true), budget, start)
	mergeCostSample(rec, costSample(p, true, false), budget, start.Add(time.Hour))
	if rec.Samples != 2 || rec.Used != 1 || len(rec.Items) != 2 || rec.Pricing.UpdatedBy != "" || rec.PricingChanged {
		t.Fatalf("record: %+v", rec)
	}
	// web: 10 + 5 = 15 a month; db: 5 + 5 + 1 = 11 a month.
	if rec.StartReserved != 26 || rec.StartUsed != nil || *rec.StartEnvs["prod"][0] != 15 {
		t.Fatalf("start: %v %v %v", rec.StartReserved, rec.StartUsed, rec.StartEnvs)
	}

	r := costMonthOf(rec)
	if r.Status != "partial" || !r.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || r.Hours != 1.5 || r.MonthHours != 720 {
		t.Fatalf("span: %+v", r)
	}
	rec.Final = true
	r = costMonthOf(rec)
	if r.Status != "final" || r.Hours != 720 || r.Items[0].ID != "shop--prod--web" {
		t.Fatalf("final: %+v", r)
	}
	web, db := r.Items[0], r.Items[1]
	// web in both samples: 15; the database in one of two: 5.5.
	if web.Reserved.Total != 15 || web.Instances != 2 || db.Reserved.Total != 5.5 || db.Volumes != 0.5 || r.Total.Reserved.Total != 20.5 || r.Total.Monthly.Total != 20.5 {
		t.Fatalf("costs: %+v %+v %+v", web, db, r.Total)
	}
	// Used from the one sample with metrics: web 5 + 2.5; db absent there.
	if web.Used == nil || web.Used.Total != 7.5 || *web.UsedCPU != 500 || db.Used.Total != 0 || r.Total.Used.Total != 7.5 {
		t.Fatalf("used: %+v %+v", web.Used, r.Total.Used)
	}
	if *r.Total.Budget != 20 || *r.Total.Actual != 20.5 || *r.Total.Percent != 102.5 || *r.Total.Forecast != 26 || r.BudgetBasis != "reserved" ||
		*r.Environments["prod"].Percent != 150 {
		t.Fatalf("budget: %+v %+v", r.Total, r.Environments["prod"])
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "1 of 2 samples") {
		t.Fatalf("notes: %v", r.Notes)
	}

	csv := string(r.csv())
	for _, want := range []string{
		"month,status,from,to,project,environment,kind,id,instances,cpu_mhz,memory_mb,volumes,reserved_cpu,reserved_memory,reserved_volumes,reserved_total,used_total,budget,currency\n",
		"2026-11,final,2026-11-01T00:00:00Z,2026-12-01T00:00:00Z,shop,prod,app,shop--prod--web,2,1000,1024,0,10.00,5.00,0.00,15.00,7.50,,EUR\n",
		"shop,staging,database,shop--staging--db,0.5,250,512,0.5,2.50,2.50,0.50,5.50,0.00,,EUR\n",
		",shop,prod,environment,,,,,,10.00,5.00,0.00,15.00,7.50,10.00,EUR\n",
		",shop,,project,,,,,,12.50,7.50,0.50,20.50,7.50,20.00,EUR\n",
	} {
		if !strings.Contains(csv, want) {
			t.Errorf("csv lacks %q:\n%s", want, csv)
		}
	}
	txt := strings.Join(r.lines(), "\n")
	for _, want := range []string{"Reserved: 20.50 EUR, used: 7.50 EUR", "Budget: 20.00 EUR, 102.5% spent (reserved); forecast at the month's start 26.00 EUR",
		"Environment prod: 15.00 EUR reserved, 7.50 EUR used (150% of 10.00)", "Top: shop/prod/web 15.00, shop/staging/db 5.50"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q:\n%s", want, txt)
		}
	}
	if r.title() != "Cost report: shop, November 2026" {
		t.Fatalf("title: %s", r.title())
	}

	// Prices change: noted.
	p2 := *p
	p2.CPU = 20
	mergeCostSample(rec, costSample(&p2, true, false), budget, start.Add(2*time.Hour))
	if !rec.PricingChanged || rec.Pricing.CPU != 20 {
		t.Fatalf("pricing: %+v", rec.Pricing)
	}
	// A project sampled from the middle of the month.
	late := &store.CostRecord{Project: "shop", Month: "2026-11"}
	mergeCostSample(late, costSample(p, true, false), nil, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	late.Final = true
	if r := costMonthOf(late); r.Hours != 360 || r.Total.Reserved.Total != 7.5 || !strings.Contains(strings.Join(r.Notes, " "), "Sampled from Nov 16") {
		t.Fatalf("late: %+v", r)
	}
}

func TestMailAttachment(t *testing.T) {
	data := []byte(strings.Repeat("a,b,c\n", 40))
	m := string(mailMessage(&store.Channel{From: "f@x", To: []string{"t@x"}},
		event{Event: "digest", Name: "Cost report: shop, November 2026", Detail: "Reserved: 1 EUR", Time: time.Now(), html: "<p>x</p>",
			files: []mailFile{{Name: "cost-shop-2026-11.csv", Type: "text/csv", Data: data}}}))
	for _, want := range []string{"Content-Type: multipart/mixed; boundary=", "Content-Type: multipart/alternative; boundary=", "Content-Type: text/html; charset=utf-8",
		`Content-Disposition: attachment; filename="cost-shop-2026-11.csv"`, "Content-Transfer-Encoding: base64"} {
		if !strings.Contains(m, want) {
			t.Fatalf("mail lacks %q:\n%s", want, m)
		}
	}
	_, after, _ := strings.Cut(m, "filename=\"cost-shop-2026-11.csv\"\r\n\r\n")
	enc, _, _ := strings.Cut(after, "\r\n--")
	for _, l := range strings.Split(enc, "\r\n") {
		if len(l) > 76 {
			t.Fatalf("base64 line of %d", len(l))
		}
	}
	got, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(enc, "\r\n", ""))
	if err != nil || string(got) != string(data) {
		t.Fatalf("attachment: %v %q", err, got)
	}
}
