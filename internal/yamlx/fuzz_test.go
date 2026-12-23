package yamlx

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// maxFuzzInput keeps each fuzz input small: the parsers' limits are tested
// elsewhere, the fuzzers look for panics and broken invariants.
const maxFuzzInput = 64 << 10

// FuzzToJSON: any input either fails or gives valid JSON, and that JSON
// (which is YAML 1.2) reads back to the same value.
func FuzzToJSON(f *testing.F) {
	for _, s := range []string{
		"env:\n  Y: \"1\"\n  on: off\n  n: 2\n1: x\n",
		`{"a": [1, 2.5, "x", null, true]}`,
		"services:\n  web:\n    image: nginx:1.27\n    ports: [\"8080:80\"]\n",
		"a: &x [1, 2]\nb: *x\nc: !!str 3\n",
		"? [a, b]\n: c\n",
		"- .nan\n- .inf\n- -.inf\n",
		"big: 123456789012345678901234567890\nneg: -9223372036854775809\n",
		"s: |\n  line1\n  line2\nt: >-\n  folded\n",
		"x: \"\\u2028\\x00\\U0001F600\"\n",
		"---\na: 1\n---\nb: 2\n",
		"",
		"~",
		"a: b: c",
		"{{{",
		"a: [1, 2\n",
		"0x1F: 0o17\nkey: 1_000\n",
		"a: !!binary aGVsbG8=\n",
		"&a [*a]",
		"a: &a\n  b: *a\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > maxFuzzInput {
			t.Skip()
		}
		out, err := ToJSON(b)
		if err != nil {
			return
		}
		if !json.Valid(out) {
			t.Fatalf("not JSON: %q", out)
		}
		// JSON is YAML only with YAML's printable characters: json.Marshal
		// writes C1 controls and U+FFFE/U+FFFF raw, which a YAML reader
		// refuses, and yaml.v3 folds a raw NEL (U+0085, a line break in
		// YAML 1.1) inside a quoted scalar.
		if strings.ContainsFunc(string(out), func(r rune) bool { return !yamlPrintable(r) || r == 0x85 }) {
			return
		}
		var v1, v2 any
		if err := json.Unmarshal(out, &v1); err != nil {
			t.Fatal(err)
		}
		// FromJSON writes YAML that reads back as the same value, whatever
		// the strings hold.
		y, err := FromJSON(out)
		if err != nil {
			t.Fatalf("FromJSON(%q): %v", out, err)
		}
		if back, err := ToJSON(y); err != nil {
			t.Fatalf("FromJSON's YAML does not read back: %v\n%s", err, y)
		} else {
			var v3 any
			if err := json.Unmarshal(back, &v3); err != nil || !reflect.DeepEqual(v1, v3) {
				t.Fatalf("FromJSON round trip:\n%s\n%s\n%s", out, y, back)
			}
		}
		// YAML limits an implicit key (one in a flow mapping) to 1024
		// characters.
		if longKey(v1) {
			return
		}
		again, err := ToJSON(out)
		if err != nil {
			t.Fatalf("own output %q does not read back: %v", out, err)
		}
		if err := json.Unmarshal(again, &v2); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(v1, v2) {
			t.Fatalf("round trip changed the value:\n%s\n%s", out, again)
		}
	})
}

// yamlPrintable is YAML 1.2's c-printable (5.1).
func yamlPrintable(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD || (r >= 0x20 && r <= 0x7E) || r == 0x85 ||
		(r >= 0xA0 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF)
}

func longKey(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if b, _ := json.Marshal(k); len(b) > 1000 || longKey(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if longKey(e) {
				return true
			}
		}
	}
	return false
}

// FuzzFromJSON: any string, as a value and as a key, survives FromJSON
// and ToJSON.
func FuzzFromJSON(f *testing.F) {
	for _, s := range []string{"", "\n0", "on", "y", "1.0", "a\nb", " a\n", "\n", "x\u007fy", "z\u0085", "- x", "#", "a: b", "|", "\t\n\t", "a \nb", "\ufeffa", "\r\n", "null", "~", "0x10", "1_000", "<<"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4<<10 {
			t.Skip()
		}
		js, _ := json.Marshal(map[string]any{"k": s, s: []any{s, map[string]any{s: s}}})
		var want any
		json.Unmarshal(js, &want)
		y, err := FromJSON(js)
		if err != nil {
			t.Fatalf("FromJSON(%q): %v", js, err)
		}
		back, err := ToJSON(y)
		if err != nil {
			t.Fatalf("does not read back: %v\n%s", err, y)
		}
		var got any
		if err := json.Unmarshal(back, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip:\n%s\n%s\n%s", js, y, back)
		}
	})
}
