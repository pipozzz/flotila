package server

import "testing"

func TestCLIVersionsFor(t *testing.T) {
	if v := cliVersionsFor("v0.55.3"); v == nil || v.Min != "v0.55.0" || v.Recommended != "v0.55.3" {
		t.Fatalf("v0.55.3: %+v", v)
	}
	for _, s := range []string{"dev", "", "0.55.3", "v0.56.0-rc.1", "v1.2"} {
		if v := cliVersionsFor(s); v != nil {
			t.Errorf("%q: %+v, want nil", s, v)
		}
	}
}
