package app

import "testing"

func TestCheckUpgrade(t *testing.T) {
	ok := [][3]string{{"postgres", "16-alpine", "17-alpine"}, {"postgres", "13", "18.1"}, {"mysql", "8.0", "8.4"}, {"mariadb", "10.11", "11.4"}, {"mysql", "8.4", "9.1"}}
	for _, c := range ok {
		if err := CheckUpgrade(&Database{Kind: c[0], Version: c[1]}, c[2]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][3]string{{"postgres", "17-alpine", "17.2"}, {"postgres", "17", "16"}, {"mysql", "8.4", "8.0"}, {"mongodb", "7", "8.2"}, {"postgres", "latest", "17"}, {"mariadb", "11.4", "11.4.5"}}
	for _, c := range bad {
		if err := CheckUpgrade(&Database{Kind: c[0], Version: c[1]}, c[2]); err == nil {
			t.Errorf("%v: allowed", c)
		}
	}
	d := &Database{Upgrade: &DBUpgrade{Status: "copying"}}
	if !d.Upgrading() {
		t.Fatal("copying is upgrading")
	}
	d.Upgrade.Status = "ready"
	if d.Upgrading() {
		t.Fatal("ready is not")
	}
}
