package server

import "testing"

func TestPickFailover(t *testing.T) {
	if _, ok := pickFailover(nil); ok {
		t.Fatal("picked from none")
	}
	a, _ := parseLSN("0/3000060")
	b, _ := parseLSN("1/10")
	if b <= a {
		t.Fatalf("lsn order: %x %x", a, b)
	}
	if m, _ := pickFailover([]failoverCandidate{{1, a}, {2, b}}); m != 2 {
		t.Fatalf("picked %d, want the most WAL", m)
	}
	if m, _ := pickFailover([]failoverCandidate{{2, a}, {1, a}}); m != 1 {
		t.Fatalf("tie: picked %d", m)
	}
	if _, ok := parseLSN("nonsense"); ok {
		t.Fatal("parsed nonsense")
	}
	if memberIndex("db-2") != 2 || memberIndex("db") != 0 || memberIndex("pool") != -1 {
		t.Fatal("memberIndex")
	}
}
