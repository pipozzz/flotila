package app

import (
	"testing"
	"time"
)

func TestRotation(t *testing.T) {
	for in, want := range map[string]time.Duration{"30d": 30 * 24 * time.Hour, "720h": 720 * time.Hour, "1d": 24 * time.Hour} {
		if got, err := ParseEvery(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0d", "-1d", "xd", "soon", "-5h"} {
		if _, err := ParseEvery(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	ok := []*Database{
		{Kind: "postgres", Rotate: &Rotation{}},
		{Kind: "redis", Rotate: &Rotation{Every: "30d"}},
		{Kind: "mysql", Version: "8.4", Rotate: &Rotation{Every: "90d"}},
		{Kind: "mariadb", Rotate: &Rotation{Every: "24h"}},
		{Kind: "mongodb"},
	}
	for _, d := range ok {
		if errs := d.validateRotation(); len(errs) > 0 {
			t.Errorf("%s %+v: %v", d.Kind, d.Rotate, errs)
		}
	}
	bad := []*Database{
		{Kind: "mongodb", Rotate: &Rotation{}},
		{Kind: "postgres", Replicas: 1, Rotate: &Rotation{}},
		{Kind: "mysql", Version: "5.7", Rotate: &Rotation{}},
		{Kind: "postgres", Rotate: &Rotation{Every: "1h"}},
		{Kind: "postgres", Rotate: &Rotation{Every: "400d"}},
		{Kind: "postgres", Rotate: &Rotation{Every: "monthly"}},
	}
	for _, d := range bad {
		if errs := d.validateRotation(); len(errs) == 0 {
			t.Errorf("%s %+v: accepted", d.Kind, d.Rotate)
		}
	}
	var r *Rotation
	if r.Interval() != 0 || (&Rotation{}).Interval() != 0 || (&Rotation{Every: "2d"}).Interval() != 48*time.Hour {
		t.Fatal("interval")
	}
}
