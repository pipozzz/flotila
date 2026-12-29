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

func TestGTIDCount(t *testing.T) {
	my := `           Retrieved_Gtid_Set: cad07394-0351-11f2-a27c-1a5deb841f5d:5-640
            Executed_Gtid_Set: aaaaaaaa-0351-11f2-a27c-1a5deb841f5d:1-10:12,
cad07394-0351-11f2-a27c-1a5deb841f5d:1-632
                  Source_UUID: cad07394-0351-11f2-a27c-1a5deb841f5d`
	if n := gtidCount("mysql", my); n != 652 {
		t.Errorf("mysql: %d", n)
	}
	maria := "                 Gtid_IO_Pos: 0-1-632,2-1-5\n     Replicate_Do_Domain_Ids: \n        Seconds_Behind_Master: 0"
	if n := gtidCount("mariadb", maria); n != 637 {
		t.Errorf("mariadb: %d", n)
	}
	if gtidCount("mysql", "") != 0 || gtidCount("mariadb", "Gtid_IO_Pos: \nx 1-2-3") != 0 {
		t.Error("counted nothing as something")
	}
}
