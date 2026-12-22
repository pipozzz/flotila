package store

import "testing"

func TestETagOf(t *testing.T) {
	a := etagOf("app", `{"image":"x"}`, "5", "0")
	if a != etagOf("app", `{"image":"x"}`, "5", "0") || len(a) != 26 || a[0] != '"' {
		t.Fatalf("not stable or not quoted: %s", a)
	}
	for _, o := range []string{
		etagOf("app", `{"image":"y"}`, "5", "0"),
		etagOf("app", `{"image":"x"}`, "6", "0"), // env changed
		etagOf("app", `{"image":"x"}`, "5", "1"), // service env changed
		etagOf("db", `{"image":"x"}`, "5", "0"),
		etagOf("app", `{"image":"x"}5`, "0"), // parts are separated
	} {
		if o == a {
			t.Fatalf("collision: %s", o)
		}
	}
}
