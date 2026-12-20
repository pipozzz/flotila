package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSignInHistory(t *testing.T) {
	h := &SignInHistory{}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ok := SignIn{Method: "password", Result: "ok", IP: "198.51.100.7", Agent: "Firefox on Linux"}
	if h.Add(ok, "Firefox on Linux|198.51.100.0/24", now) {
		t.Fatal("the first sign-in is not from a new device")
	}
	if h.Add(ok, "Firefox on Linux|198.51.100.0/24", now.Add(time.Hour)) {
		t.Fatal("a known device is not new")
	}
	if !h.Add(ok, "Safari on iOS|203.0.113.0/24", now.Add(2*time.Hour)) || !h.Entries[0].NewDevice {
		t.Fatalf("a new device: %+v", h.Entries[0])
	}
	// Failures: counted after the last success, within the window.
	bad := SignIn{Method: "password", Result: "failed", Reason: "wrong password"}
	for i := range 3 {
		h.Add(bad, "x", now.Add(3*time.Hour+time.Duration(i)*time.Minute))
	}
	if n := h.FailuresSince(now.Add(3 * time.Hour)); n != 2 {
		t.Fatalf("failures after the window start: %d", n)
	}
	if n := h.FailuresSince(time.Time{}); n != 3 {
		t.Fatalf("failures: %d", n)
	}
	// Failures do not record devices.
	if len(h.Devices) != 2 {
		t.Fatalf("devices %+v", h.Devices)
	}
	// A flood of failures keeps the successes.
	for i := range 500 {
		h.Add(bad, "", now.Add(4*time.Hour+time.Duration(i)*time.Second))
	}
	oks := 0
	for _, e := range h.Entries {
		if e.Result == "ok" {
			oks++
		}
	}
	if oks != 3 || len(h.Entries) != 3+MaxSignInFailures {
		t.Fatalf("%d ok of %d", oks, len(h.Entries))
	}
	// After 90 days old entries and devices are gone; the old device is new again.
	later := now.Add(SignInKeep + 5*time.Hour)
	if !h.Add(ok, "Firefox on Linux|198.51.100.0/24", later) {
		t.Fatal("a device not seen in 90 days is new")
	}
	if len(h.Entries) != 1 || len(h.Devices) != 1 {
		t.Fatalf("pruned: %d entries, %d devices", len(h.Entries), len(h.Devices))
	}
}

func TestSignInHistorySize(t *testing.T) {
	h := &SignInHistory{}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ip := "2001:db8:aaaa:bbbb:cccc:dddd:eeee:ffff"
	for i := range 1000 {
		res, reason := "ok", ""
		if i%2 == 1 {
			res, reason = "failed", "passkey not accepted: "+strings.Repeat("x", 60)
		}
		h.Add(SignIn{IP: ip, Agent: "Chrome on Windows", Method: "sso:a-long-provider-name", Result: res, Reason: reason},
			strings.Repeat("d", 40)+ip+string(rune('a'+i%26))+time.Duration(i).String(), now.Add(time.Duration(i)*time.Minute))
	}
	b, _ := json.Marshal(h)
	if len(h.Entries) != MaxSignIns || len(h.Devices) != MaxSignInDevices || len(b) > 32<<10 {
		t.Fatalf("%d entries, %d devices, %d bytes", len(h.Entries), len(h.Devices), len(b))
	}
}
