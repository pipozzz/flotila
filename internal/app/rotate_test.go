package app

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
)

// The tests compare shapes; a failure never prints a generated value.

func TestInferSecretFormat(t *testing.T) {
	for _, tc := range []struct {
		name, in        string
		prefix, charset string
		length          int
		bad             bool
	}{
		{name: "hex", in: strings.Repeat("a1", 32), charset: "hex", length: 64},
		{name: "upper hex", in: strings.Repeat("A1", 20), charset: "HEX", length: 40},
		{name: "digits", in: "12345678", charset: "digits", length: 8},
		{name: "alnum", in: "abcXYZ0123456789qwer", charset: "alnum", length: 20},
		{name: "base64", in: base64.StdEncoding.EncodeToString([]byte("0123456789abcdefghij")), charset: "base64", length: 28},
		{name: "base64 slash", in: "ab+/cdEF" + "GH12ab+/", charset: "base64", length: 16},
		{name: "base64url", in: "ab_-cdEFGH12ab_-c", charset: "base64url", length: 17},
		{name: "prefix", in: "sk_" + strings.Repeat("Ab1", 8), prefix: "sk_", charset: "alnum", length: 24},
		{name: "two words", in: "my-app_" + strings.Repeat("f0", 12), prefix: "my-app_", charset: "hex", length: 24},
		{name: "uuid", in: "0f8fad5b-d9cb-469f-a165-70867728950e", charset: "uuid", length: 36},
		{name: "empty", in: "", charset: "alnum", length: 32},
		{name: "short", in: "abc", bad: true},
		{name: "symbols", in: "p@ss w0rd!!long", bad: true},
		{name: "jwt-like", in: "aaaaaaaaaa.bbbbbbbbbb.cccccccc", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := InferSecretFormat(tc.in)
			if tc.bad {
				if err == nil {
					t.Fatalf("want an error, got charset %s", f.Charset)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.Prefix != tc.prefix || f.Charset != tc.charset || f.Length != tc.length {
				t.Fatalf("got prefix %q charset %s length %d", f.Prefix, f.Charset, f.Length)
			}
		})
	}
}

func TestGenerateKeepsShape(t *testing.T) {
	shapes := map[string]*regexp.Regexp{
		"hex": hexRe, "HEX": upperHexRe, "digits": digitsRe, "alnum": alnumRe,
		"base64": base64Re, "base64url": base64urlRe, "uuid": uuidRe,
	}
	for _, cur := range []string{
		strings.Repeat("a1", 32), strings.Repeat("A1", 20), "12345678", "abcXYZ0123456789qwer",
		base64.StdEncoding.EncodeToString([]byte("0123456789abcdefghij")),
		base64.StdEncoding.EncodeToString([]byte("0123456789abcdefghi")),
		"ab_-cdEFGH12ab_-c", "sk_" + strings.Repeat("Ab1", 8), "0f8fad5b-d9cb-469f-a165-70867728950e", "",
	} {
		f, err := RotateFormat(cur, "")
		if err != nil {
			t.Fatalf("%s: %v", f.Charset, err)
		}
		nv, err := f.Generate()
		if err != nil {
			t.Fatal(err)
		}
		if nv == cur {
			t.Fatalf("%s: the same value", f.Charset)
		}
		if cur != "" && len(nv) != len(cur) {
			t.Fatalf("%s: length %d, want %d", f.Charset, len(nv), len(cur))
		}
		if !strings.HasPrefix(nv, f.Prefix) || !shapes[f.Charset].MatchString(nv[len(f.Prefix):]) {
			t.Fatalf("%s: the new value has another shape", f.Charset)
		}
		if f.Charset == "base64" {
			a, _ := base64.StdEncoding.DecodeString(cur)
			b, err := base64.StdEncoding.DecodeString(nv)
			if err != nil || len(a) != len(b) {
				t.Fatalf("base64: decoded %d bytes, want %d (%v)", len(b), len(a), err)
			}
		}
	}
}

func TestRotateFormatGiven(t *testing.T) {
	f, err := RotateFormat("sk_"+strings.Repeat("Ab1", 8), "hex:40")
	if err != nil || f.Prefix != "sk_" || f.Charset != "hex" || f.Length != 40 {
		t.Fatalf("got %q %s %d %v", f.Prefix, f.Charset, f.Length, err)
	}
	// The same alphabet without a length keeps the current one.
	if f, _ := RotateFormat(strings.Repeat("ab", 10), "hex"); f.Length != 20 {
		t.Fatalf("length %d", f.Length)
	}
	// A value with no inferable shape takes the default length.
	if f, err := RotateFormat("p@ss w0rd!", "alnum"); err != nil || f.Length != 32 || f.Prefix != "" {
		t.Fatalf("got %q %d %v", f.Prefix, f.Length, err)
	}
	for _, bad := range []string{"nope", "hex:4", "hex:x", "base64:30", "uuid:20", "alnum:99999"} {
		if _, err := ParseSecretFormat(bad); err == nil {
			t.Fatalf("%s: want an error", bad)
		}
	}
}

func TestRotateRefusal(t *testing.T) {
	for _, tc := range []struct {
		v        string
		explicit bool
		want     string
	}{
		{"${{db.URL}}", false, "reference"},
		{"${{secret:vault:kv/app#key}}", true, "external secret"},
		{"sealed:v1:abcd", true, "sealed"},
		{"-----BEGIN PRIVATE KEY-----\nMII", true, "key or certificate"},
		{"ghp_" + strings.Repeat("a", 36), false, "GitHub token"},
		{"ghp_" + strings.Repeat("a", 36), true, ""},
		{strings.Repeat("ab", 16), false, ""},
	} {
		got := RotateRefusal(tc.v, tc.explicit)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Fatalf("refusal %q, want %q", got, tc.want)
		}
	}
}

func TestRotateValues(t *testing.T) {
	env := map[string]string{"A": strings.Repeat("ab", 16), "REF": "${{db.URL}}"}
	out, err := RotateValues(env, []string{"A", "A"}, "")
	if err != nil || len(out) != 1 || out["A"] == env["A"] || len(out["A"]) != 32 {
		t.Fatalf("got %d values, %v", len(out), err)
	}
	_, err = RotateValues(env, []string{"A", "REF", "MISSING"}, "")
	if err == nil || !strings.Contains(err.Error(), "REF: it holds a reference") || !strings.Contains(err.Error(), "MISSING: not set") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), env["A"]) {
		t.Fatal("an error names a value")
	}
	if _, err := RotateValues(env, nil, ""); err == nil {
		t.Fatal("no keys: want an error")
	}
}

// A base64url value whose start looks like words and dashes keeps no part
// of itself: the prefix rule needs a plain letters-and-digits rest.
func TestRotateKeepsNoRandomPrefix(t *testing.T) {
	v := "aB3dE-fG7hI_kL9mN-pQrStUvWxYz0123456789ab"
	f, err := InferSecretFormat(v)
	if err != nil || f.Prefix != "" || f.Charset != "base64url" || f.Length != len(v) {
		t.Fatalf("got prefix %q charset %s length %d %v", f.Prefix, f.Charset, f.Length, err)
	}
	if f, _ := InferSecretFormat("ABCDEF12-1234-4ABC-8DEF-0123456789AB"); f.Charset != "uuid" || f.Prefix != "" {
		t.Fatalf("upper-case uuid: %q %s", f.Prefix, f.Charset)
	}
}
