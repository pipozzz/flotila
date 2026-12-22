package app

import "testing"

func TestTrashDays(t *testing.T) {
	n := func(v int) *int { return &v }
	if d := (&Project{}).KeepsTrash(); d != DefaultTrashDays {
		t.Fatalf("default: %d", d)
	}
	if d := (&Project{TrashDays: n(0)}).KeepsTrash(); d != 0 {
		t.Fatalf("off: %d", d)
	}
	if d := (*Project)(nil).KeepsTrash(); d != DefaultTrashDays {
		t.Fatalf("nil: %d", d)
	}
	for _, c := range []struct {
		v  *int
		ok bool
	}{{nil, true}, {n(0), true}, {n(30), true}, {n(MaxTrashDays), true}, {n(-1), false}, {n(MaxTrashDays + 1), false}} {
		if err := validTrashDays(c.v); (err == nil) != c.ok {
			t.Errorf("%v: %v", c.v, err)
		}
	}
}
