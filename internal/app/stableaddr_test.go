package app

import (
	"strings"
	"testing"
)

func TestServiceNamesFit(t *testing.T) {
	d := Database{ID: strings.Repeat("a", 62), Kind: "postgres"}
	if err := d.ServiceNamesFit(); err != nil {
		t.Fatal(err)
	}
	d.Replicas = 1 // --ro
	if d.ServiceNamesFit() == nil {
		t.Fatal("66 characters accepted")
	}
	d.ID = strings.Repeat("a", 59)
	if err := d.ServiceNamesFit(); err != nil {
		t.Fatal(err)
	}
	d.Pooler = &DBPooler{} // --pool
	if d.ServiceNamesFit() == nil {
		t.Fatal("65 characters accepted")
	}
}

func TestStable(t *testing.T) {
	for _, c := range []struct {
		d    Database
		want bool
	}{
		{Database{Kind: "postgres", Replicas: 1, MemberPort: 11010}, true},
		{Database{Kind: "postgres", Replicas: 1}, false},
		{Database{Kind: "postgres", MemberPort: 11010}, true}, // one server
		{Database{Kind: "redis", MemberPort: 11010}, true},
		{Database{Kind: "nats", MemberPort: 11010}, false},
		{Database{Kind: "mongodb", Replicas: 2, MemberPort: 11010}, false}, // names its members
	} {
		if c.d.Stable() != c.want {
			t.Errorf("%+v", c.d)
		}
	}
}
