package app

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	web := func(l *Limits) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Limits: l}
	}
	ok := web(&Limits{MaxBody: " 10 mb ", DialTimeout: "2000ms", ReadTimeout: "90s", WriteTimeout: "1h0m0s"})
	ok.normalizeEdge()
	if errs := ok.validateLimits(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	if l := *ok.Limits; l != (Limits{MaxBody: "10MB", DialTimeout: "2s", ReadTimeout: "1m30s", WriteTimeout: "1h"}) {
		t.Fatalf("normalized %+v", l)
	}
	if got := ok.Limits.Edge(); got != "10MB 2s 1m30s 1h "+LargerThan(10_000_000) {
		t.Fatalf("edge %q", got)
	}
	if n := ok.Limits.MaxBodyBytes(); n != 10_000_000 {
		t.Fatalf("bytes %d", n)
	}
	only := web(&Limits{ReadTimeout: "5m"})
	if got := only.Limits.Edge(); got != "- - 5m - -" {
		t.Fatalf("edge %q", got)
	}
	empty := web(&Limits{})
	if empty.normalizeEdge(); empty.Limits != nil || (*Limits)(nil).Edge() != "" {
		t.Fatalf("empty %+v", empty.Limits)
	}
	for name, sv := range map[string]Service{
		"no domain": {Name: "w", Port: 80, Limits: &Limits{MaxBody: "1MB"}},
		"tcp":       {Name: "w", Port: 22, TCPPort: 10022, Domains: []string{"a.example.com"}, Limits: &Limits{MaxBody: "1MB"}},
		"size":      web(&Limits{MaxBody: "10 parsecs"}),
		"inject":    web(&Limits{MaxBody: "1MB }\nrespond 200"}),
		"small":     web(&Limits{MaxBody: "100B"}),
		"large":     web(&Limits{MaxBody: "11GiB"}),
		"huge":      web(&Limits{MaxBody: "999999999999TB"}),
		"duration":  web(&Limits{ReadTimeout: "soon"}),
		"inject2":   web(&Limits{WriteTimeout: "1s\n}"}),
		"dial":      web(&Limits{DialTimeout: "2m"}),
		"dial low":  web(&Limits{DialTimeout: "10ms"}),
		"read":      web(&Limits{ReadTimeout: "25h"}),
		"write":     web(&Limits{WriteTimeout: "500ms"}),
		"negative":  web(&Limits{ReadTimeout: "-5s"}),
	} {
		sv.normalizeEdge()
		if errs := sv.validateLimits(""); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
	for _, s := range []string{"1KiB", "512kb", "10GiB", "1048576", "2 GB"} {
		if n, _, err := ParseSize(s); err != nil || n < MinMaxBody || n > MaxMaxBody {
			t.Errorf("%s: %d %v", s, n, err)
		}
	}
}

// TestLargerThan checks the Content-Length expression around its bound.
func TestLargerThan(t *testing.T) {
	for _, n := range []int64{1024, 1000, 999, 10_000_000, 10_485_760, 1_073_741_824, 10 << 30, 8_989_999} {
		re := regexp.MustCompile(LargerThan(n))
		if strings.ContainsAny(re.String(), "{} \"") {
			t.Fatalf("%d: %s", n, re)
		}
		for _, d := range []int64{-n, -1000, -11, -10, -9, -1, 0, 1, 2, 9, 10, 11, 100, 1000, n, 10 * n} {
			v := n + d
			if v < 0 {
				continue
			}
			s := strconv.FormatInt(v, 10)
			for _, in := range []string{s, "00" + s} {
				if got := re.MatchString(in); got != (v > n) {
					t.Errorf("%d: %s matched %v", n, in, got)
				}
			}
		}
		for _, in := range []string{"", "abc", "1e9", "-1", "99999999999999999999 "} {
			if re.MatchString(in) {
				t.Errorf("%d: %q matched", n, in)
			}
		}
	}
}
