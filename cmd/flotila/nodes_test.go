package main

import (
	"slices"
	"testing"
)

func TestParseNodeMetaArgs(t *testing.T) {
	set, unset, err := parseNodeMetaArgs([]string{"zone=a", "note=x=y", "empty=", "rack-"})
	if err != nil || set["zone"] != "a" || set["note"] != "x=y" || set["empty"] != "" || len(set) != 3 || !slices.Equal(unset, []string{"rack"}) {
		t.Fatalf("%v %v %v", set, unset, err)
	}
	for _, bad := range []string{"zone", "=a", "-"} {
		if _, _, err := parseNodeMetaArgs([]string{bad}); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
