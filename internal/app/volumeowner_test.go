package app

import "testing"

func TestVolumeOwner(t *testing.T) {
	a := &App{ID: "p--prod--files"}
	d := &Database{ID: "p--prod--pg"}
	for _, c := range []struct {
		name, owner, svc, vol string
		member                int
		isApp, ok             bool
	}{
		{a.VolumeName("web", "data"), a.ID, "web", "data", 0, true, true},
		{a.VolumeName("worker", "cache"), a.ID, "worker", "cache", 0, true, true},
		{d.MemberVolume(0), d.ID, "", "", 0, false, true},
		{d.MemberVolume(2), d.ID, "", "", 2, false, true},
		{"legacy-data", "legacy", "", "", 0, false, true},
		{"random", "", "", "", 0, false, false},
		{"x.y", "", "", "", 0, false, false},
		{"x-data-zz", "", "", "", 0, false, false},
	} {
		owner, svc, vol, member, isApp, ok := VolumeOwner(c.name)
		if owner != c.owner || svc != c.svc || vol != c.vol || member != c.member || isApp != c.isApp || ok != c.ok {
			t.Errorf("%s: %q %q %q %d %v %v", c.name, owner, svc, vol, member, isApp, ok)
		}
	}
}
