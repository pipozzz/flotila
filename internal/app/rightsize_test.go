package app

import "testing"

func TestRightsize(t *testing.T) {
	week := 24 * 7.0
	for _, tc := range []struct {
		name         string
		cpu, mem     int
		u            SizeUsage
		cv, mv       string
		cSugg, mSugg int
		overall      string
	}{
		{"idle and oversized", 1000, 1024, SizeUsage{CPUP95: 40, CPUMax: 300, MemP95: 120, MemPeak: 150, Hours: week},
			SizeOver, SizeOver, 60, 192, SizeOver},
		{"right", 500, 512, SizeUsage{CPUP95: 300, CPUMax: 600, MemP95: 300, MemPeak: 380, Hours: week},
			SizeOK, SizeOK, 500, 512, SizeOK},
		{"small saving is not worth it", 100, 128, SizeUsage{CPUP95: 50, MemPeak: 80, Hours: week},
			SizeOK, SizeOK, 100, 128, SizeOK},
		{"oom", 500, 256, SizeUsage{CPUP95: 100, MemPeak: 250, OOMKills: 3, Hours: week},
			SizeOver, SizeUnder, 130, 384, SizeUnder},
		{"memory near the limit", 500, 512, SizeUsage{CPUP95: 300, MemPeak: 500, Hours: week},
			SizeOK, SizeUnder, 500, 640, SizeUnder},
		{"cpu above the share", 200, 512, SizeUsage{CPUP95: 450, CPUMax: 900, MemPeak: 300, Hours: week},
			SizeUnder, SizeOK, 590, 512, SizeUnder},
		{"throttled", 500, 512, SizeUsage{CPUP95: 400, MemPeak: 300, Throttled: 0.05, Hours: week},
			SizeUnder, SizeOK, 630, 512, SizeUnder},
		{"too little data", 1000, 1024, SizeUsage{CPUP95: 10, MemPeak: 20, Hours: 5},
			SizeUnknown, SizeUnknown, 1000, 1024, SizeUnknown},
	} {
		c, m := Rightsize(tc.cpu, tc.mem, tc.u)
		if c.Verdict != tc.cv || m.Verdict != tc.mv || c.Suggested != tc.cSugg || m.Suggested != tc.mSugg || Verdict(c, m) != tc.overall {
			t.Errorf("%s: cpu %+v, memory %+v, overall %s", tc.name, c, m, Verdict(c, m))
		}
		if c.Verdict != SizeOK && c.Verdict != SizeUnknown && c.Reason == "" || m.Verdict != SizeOK && m.Verdict != SizeUnknown && m.Reason == "" {
			t.Errorf("%s: no reason", tc.name)
		}
	}
}
