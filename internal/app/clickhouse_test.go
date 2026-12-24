package app

import (
	"strings"
	"testing"
)

func TestClickHouseNativeParts(t *testing.T) {
	ok := DBLink{DB: "d", Kind: "clickhouse", EnvParts: map[string]string{"native_hostport": "CH_NATIVE", "host": "CH_HOST"}}
	if err := ok.ValidateParts(); err != nil {
		t.Fatal(err)
	}
	bad := DBLink{DB: "d", Kind: "postgres", EnvParts: map[string]string{"native_url": "X"}}
	if err := bad.ValidateParts(); err == nil || !strings.Contains(err.Error(), `no part "native_url"`) {
		t.Fatalf("postgres native part: %v", err)
	}
	if PartService("p--e--olap", "native_url") != "p--e--olap--native" || PartService("p--e--olap", "host") != "" {
		t.Fatal("PartService")
	}
	for _, c := range []struct {
		kind, key, part string
		ok              bool
	}{
		{"clickhouse", "NATIVE_URL", "native_url", true},
		{"clickhouse", "NATIVE_HOSTPORT", "native_hostport", true},
		{"clickhouse", "CLICKHOUSE_URL", "", true},
		{"clickhouse", "HOST", "host", true},
		{"postgres", "NATIVE_URL", "", false},
		{"postgres", "DATABASE_URL", "", true},
	} {
		if p, ok := DBRefPart(c.kind, c.key); p != c.part || ok != c.ok {
			t.Errorf("DBRefPart(%s, %s) = %q %v", c.kind, c.key, p, ok)
		}
	}
	if k := strings.Join(DBRefKeys("clickhouse"), " "); k != "DATABASE HOST HOSTPORT NATIVE_HOSTPORT NATIVE_URL PASSWORD PORT URL USER CLICKHOUSE_URL" {
		t.Fatalf("keys %s", k)
	}
	if k := strings.Join(DBRefKeys("postgres"), " "); strings.Contains(k, "NATIVE") {
		t.Fatalf("postgres keys %s", k)
	}
}
