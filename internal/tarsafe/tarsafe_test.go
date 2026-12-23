package tarsafe

import "testing"

func TestGuard(t *testing.T) {
	var g Guard
	if _, _, err := g.Check("a/Link", true, false, "/etc"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, link string
		hard       bool
	}{
		{name: "a/Link/x"},
		{name: "a/link/x"}, // the same directory on a case-insensitive file system
		{name: "A/LINK"},
		{name: "a/h", link: "a/LINK", hard: true},
		{name: "../x"},
		{name: "/x"},
		{name: "a/../../x"},
		{name: "a/h", link: "../x", hard: true},
	} {
		if _, _, err := g.Check(c.name, false, c.hard, c.link); err == nil {
			t.Errorf("%s -> %s: accepted", c.name, c.link)
		}
	}
	if n, l, err := g.Check("a/./b", false, true, "a/./d"); err != nil || n != "a/b" || l != "a/d" {
		t.Errorf("clean: %q %q %v", n, l, err)
	}
	if l := g.Under("a/linked"); l != "" {
		t.Errorf("a/linked under %q", l)
	}
}
