package app

import "testing"

func TestStartTimeoutValidate(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "1m": true, "5m": true, "30m": true, "30s": false, "31m": false, "soon": false} {
		sv := Service{Name: "web", Port: 80, Count: 1, Health: "/", CPU: 100, MemoryMB: 64, StartTimeout: v}
		if got := len(sv.validate()) == 0; got != ok {
			t.Errorf("start_timeout %q: valid %v, want %v (%v)", v, got, ok, sv.validate())
		}
	}
}
