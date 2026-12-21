package app

import (
	"strings"
	"testing"
)

func TestMemoryMaxValidate(t *testing.T) {
	for _, c := range []struct {
		mem, max int
		want     string
	}{
		{256, 0, ""},
		{256, 256, ""},
		{256, 1024, ""},
		{256, MemoryMaxLimitMB, ""},
		{256, 128, "at least memory_mb"},
		{256, -1, "up to"},
		{256, MemoryMaxLimitMB + 1, "up to"},
	} {
		a := App{ID: MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "x", Services: []Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: c.mem, MemoryMaxMB: c.max}}}
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%d/%d: %v, want %q", c.mem, c.max, err, c.want)
		}
	}
	sv := Service{MemoryMB: 256, MemoryMaxMB: 1024}
	if sv.MemoryLimit() != 1024 || !sv.Bursts() {
		t.Fatal("bursting service")
	}
	sv.MemoryMaxMB = 0
	if sv.MemoryLimit() != 256 || sv.Bursts() {
		t.Fatal("plain service")
	}
}

func TestPolicyMemoryMax(t *testing.T) {
	a := &App{Image: "x:1", Services: []Service{
		{Name: "web", Count: 1, CPU: 100, MemoryMB: 256, MemoryMaxMB: 4096},
		{Name: "worker", Count: 1, CPU: 100, MemoryMB: 3072},
		{Name: "small", Count: 1, CPU: 100, MemoryMB: 256, MemoryMaxMB: 1024},
	}}
	got := (&Policy{Name: "cap", MaxMemoryMaxMB: 2048}).CheckApp(a)
	if len(got) != 2 || !strings.Contains(got[0], "web: may use 4096 MB") || !strings.Contains(got[1], "worker: may use 3072 MB") {
		t.Fatalf("%q", got)
	}
	// max_memory_mb stays a cap on the reservation.
	if got := (&Policy{Name: "res", MaxMemoryMB: 512}).CheckApp(a); len(got) != 1 || !strings.Contains(got[0], "worker") {
		t.Fatalf("%q", got)
	}
	if err := (&Policy{Name: "neg", MaxMemoryMaxMB: -1}).Validate(nil); err == nil {
		t.Fatal("negative cap")
	}
	if err := (&Policy{Name: "only", MaxMemoryMaxMB: 1024}).Validate(nil); err != nil {
		t.Fatalf("a rule on its own: %v", err)
	}
}

func TestRightsizeMemoryMax(t *testing.T) {
	week := 24 * 7.0
	for _, tc := range []struct {
		name          string
		mem, max      int
		u             SizeUsage
		verdict       string
		res, resMax   int
		reasonContain string
	}{
		{"fits", 512, 1024, SizeUsage{MemP95: 380, MemPeak: 700, Hours: week}, SizeOK, 512, 1024, ""},
		{"reserves too much", 2048, 4096, SizeUsage{MemP95: 300, MemPeak: 2800, Hours: week}, SizeOver, 384, 4096, "usually uses 300"},
		{"limit too high", 512, 4096, SizeUsage{MemP95: 380, MemPeak: 600, Hours: week}, SizeOver, 512, 752, "of the 4096 MB limit"},
		{"oom at the limit", 512, 1024, SizeUsage{MemP95: 400, MemPeak: 1020, OOMKills: 2, Hours: week}, SizeUnder, 512, 1536, "2 out-of-memory kills"},
		{"usually above the reservation", 256, 2048, SizeUsage{MemP95: 600, MemPeak: 1500, Hours: week}, SizeUnder, 752, 2048, "above the 256 MB reserved"},
		{"too little data", 512, 1024, SizeUsage{MemP95: 10, MemPeak: 20, Hours: 3}, SizeUnknown, 512, 1024, "hours"},
	} {
		m := RightsizeMemoryMax(tc.mem, tc.max, tc.u)
		if m.Verdict != tc.verdict || m.Suggested != tc.res || m.SuggestedMax != tc.resMax || m.Reserved != tc.mem || m.ReservedMax != tc.max {
			t.Errorf("%s: %+v", tc.name, m)
		}
		if !strings.Contains(m.Reason, tc.reasonContain) {
			t.Errorf("%s: reason %q", tc.name, m.Reason)
		}
		if m.Suggested > m.SuggestedMax {
			t.Errorf("%s: reservation above the limit", tc.name)
		}
	}
}

func TestMemoryMaxNotReserved(t *testing.T) {
	a := &App{Services: []Service{{Name: "web", Count: 2, CPU: 100, MemoryMB: 256, MemoryMaxMB: 4096}}}
	if u := AppUsage(a); u.MemoryMB != 512 {
		t.Fatalf("quota usage %d MB, want the reservation 512", u.MemoryMB)
	}
}
