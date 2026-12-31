package autoscale

import "testing"

func TestDecide(t *testing.T) {
	base := Limits{Min: 1, Max: 3, Desired: 1, UpCPU: 80, UpMemory: 75, DownCPU: 25, DownMemory: 25, CooldownOK: true, Enabled: true}
	with := func(f func(*Limits)) Limits { l := base; f(&l); return l }
	cases := []struct {
		name    string
		l       Limits
		o       Observed
		desired int
		act     Action
	}{
		{"idle at min", base, Observed{Ready: 1, Made: 1, CPU: 10, Memory: 10}, 1, None},
		{"cpu pressure", base, Observed{Ready: 1, Made: 1, CPU: 85, Memory: 10}, 2, Up},
		{"memory pressure", base, Observed{Ready: 1, Made: 1, CPU: 10, Memory: 75}, 2, Up},
		{"blocked eval", base, Observed{Ready: 1, Made: 1, CPU: 10, Memory: 10, Blocked: 1}, 2, Up},
		{"at max", with(func(l *Limits) { l.Desired = 3 }), Observed{Ready: 3, Made: 3, CPU: 95, Memory: 10}, 3, None},
		{"cooldown", with(func(l *Limits) { l.CooldownOK = false }), Observed{Ready: 1, Made: 1, CPU: 95}, 1, None},
		{"below min ignores cooldown", with(func(l *Limits) { l.Min, l.CooldownOK = 2, false }), Observed{Ready: 1, Made: 1}, 2, Up},
		{"joining waits", base, Observed{Ready: 1, Made: 1, Joining: 1, CPU: 95}, 1, None},
		{"idle scales down", with(func(l *Limits) { l.Desired = 3 }), Observed{Ready: 3, Made: 3, Removable: 2, CPU: 10, Memory: 10}, 2, Down},
		{"down would refill", with(func(l *Limits) { l.Desired, l.DownCPU = 2, 50 }), Observed{Ready: 2, Made: 2, Removable: 1, CPU: 45, Memory: 10}, 2, None},
		{"never below min", base, Observed{Ready: 1, Made: 1, CPU: 0, Memory: 0}, 1, None},
		{"desired lowered by hand", with(func(l *Limits) { l.Desired = 1 }), Observed{Ready: 3, Made: 3, Removable: 2, CPU: 50, Memory: 50}, 1, Down},
		{"extras hold data", with(func(l *Limits) { l.Desired = 1 }), Observed{Ready: 2, Made: 2, CPU: 50, Memory: 50}, 1, None},
		{"own nodes do not count: idle", with(func(l *Limits) { l.Min, l.Desired = 0, 0 }), Observed{Ready: 4, CPU: 29, Memory: 38}, 0, None},
		{"own nodes do not count: full", with(func(l *Limits) { l.Min, l.Desired = 0, 0 }), Observed{Ready: 4, CPU: 29, Memory: 80}, 1, Up},
		{"own nodes do not count: blocked", with(func(l *Limits) { l.Min, l.Desired = 0, 0 }), Observed{Ready: 4, Blocked: 1}, 1, Up},
		{"own nodes do not count: back to zero", with(func(l *Limits) { l.Min, l.Desired = 0, 1 }), Observed{Ready: 5, Made: 1, Removable: 1, CPU: 10, Memory: 10}, 0, Down},
		{"desired raised by hand", with(func(l *Limits) { l.Desired = 3 }), Observed{Ready: 1, Made: 1, CPU: 10, Memory: 10}, 3, Up},
		{"desired clamped", with(func(l *Limits) { l.Desired = 9 }), Observed{Ready: 3, Made: 3, CPU: 50, Memory: 50}, 3, None},
		{"disabled", with(func(l *Limits) { l.Enabled = false }), Observed{Ready: 1, Made: 1, CPU: 99}, 1, None},
	}
	for _, c := range cases {
		d, a, why := Decide(c.l, c.o)
		if d != c.desired || a != c.act {
			t.Errorf("%s: got desired %d %s (%s), want %d %s", c.name, d, a, why, c.desired, c.act)
		}
	}
}
