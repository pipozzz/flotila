package app

import (
	"strings"
	"testing"
)

func TestStableName(t *testing.T) {
	if n := StableHost("shop--production--main"); n != "shop--production--main.service.consul" {
		t.Fatal(n)
	}
	long := strings.Repeat("a", 40) + "--" + strings.Repeat("b", 40)
	n, ro := StableName(long), StableName(ReplicaService(long))
	if len(n) > 63 || len(ro) > 63 || n == ro || strings.HasSuffix(n, "-") {
		t.Fatalf("%q %q", n, ro)
	}
	if n != StableName(long) {
		t.Fatal("not stable")
	}
}

func TestStable(t *testing.T) {
	for _, c := range []struct {
		d    Database
		want bool
	}{
		{Database{Kind: "postgres", Replicas: 1, MemberPort: 11010}, true},
		{Database{Kind: "postgres", Replicas: 1}, false},
		{Database{Kind: "postgres", MemberPort: 11010}, false},
		{Database{Kind: "mongodb", Replicas: 2, MemberPort: 11010}, false}, // names its members
	} {
		if c.d.Stable() != c.want {
			t.Errorf("%+v", c.d)
		}
	}
}
