package app

import "testing"

func TestAccessPolicy(t *testing.T) {
	for _, a := range []*AccessPolicy{nil, {MaxHours: 1}, {MaxHours: 168, Approvers: "leads", BreakGlass: true}} {
		if errs := a.validate(); len(errs) > 0 {
			t.Errorf("%+v: %v", a, errs)
		}
	}
	for _, a := range []*AccessPolicy{{}, {MaxHours: 169}, {MaxHours: 8, Approvers: "Not A Team"}} {
		if errs := a.validate(); len(errs) == 0 {
			t.Errorf("%+v accepted", a)
		}
	}
}
