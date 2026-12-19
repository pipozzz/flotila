package store

import (
	"fmt"
	"testing"
)

func TestEnvDiff(t *testing.T) {
	a, c, r := envDiff(map[string]string{"A": "1", "B": "2", "C": "3"}, map[string]string{"A": "1", "B": "x", "D": "4"})
	if fmt.Sprint(a, c, r) != "[D] [B] [C]" {
		t.Fatal(a, c, r)
	}
	if a, c, r := envDiff(nil, map[string]string{"A": "1"}); fmt.Sprint(a, c, r) != "[A] [] []" {
		t.Fatal(a, c, r)
	}
}
