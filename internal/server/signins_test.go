package server

import "testing"

func TestAgentSummary(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                                  "Firefox on Linux",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1": "Safari on iOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0":                   "Edge on Windows",
		"Go-http-client/1.1": "Script",
		"":                   "",
	} {
		if got := agentSummary(ua); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
}

func TestNetworkOf(t *testing.T) {
	for ip, want := range map[string]string{
		"198.51.100.77":        "198.51.100.0/24",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1::/48",
		"::ffff:198.51.100.77": "198.51.100.0/24",
		"not-an-address":       "not-an-address",
	} {
		if got := networkOf(ip); got != want {
			t.Errorf("%s: %s, want %s", ip, got, want)
		}
	}
	if deviceKey("Firefox on Linux", "198.51.100.1") != deviceKey("Firefox on Linux", "198.51.100.200") {
		t.Error("one /24 is one device")
	}
}
