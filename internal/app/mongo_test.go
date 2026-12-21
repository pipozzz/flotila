package app

import "testing"

func TestMongoProfile(t *testing.T) {
	d := Database{ID: "p--e--docs", Project: "p", Environment: "e", Name: "docs", Kind: "mongodb", Profile: &MongoProfile{SlowMS: 100}}
	d.Defaults()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if a := d.MongoArgs(); len(a) != 3 || a[2] != "--slowms=100" {
		t.Fatalf("args %q", a)
	}
	for _, ms := range []int{0, -1, MaxMongoSlowMS + 1} {
		d.Profile.SlowMS = ms
		if d.Validate() == nil {
			t.Errorf("slowms %d passed", ms)
		}
	}
	d.Profile.SlowMS = 100
	d.Kind, d.Version = "redis", ""
	d.Defaults()
	if d.Validate() == nil || d.MongoArgs() != nil {
		t.Error("redis with a profile passed")
	}
}
