package mask

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestMaskValues(t *testing.T) {
	m := New([]Secret{
		{"API_KEY", "sk_live_abcdef123456"},
		{"DB_PASSWORD", "p@ss word/with+chars"},
		{"SHORT_KEY", "abc"},       // too short
		{"FLAG_SECRET", "true"},    // boolean
		{"PORT_TOKEN", "12345678"}, // a number
	})
	if m == nil {
		t.Fatal("nil matcher")
	}
	cases := map[string]string{
		"starting with key sk_live_abcdef123456 ok": "starting with key ••••API_KEY ok",
		"no secrets here": "no secrets here",
		"url: " + url.QueryEscape("p@ss word/with+chars") + " end":                 "url: ••••DB_PASSWORD end",
		"path " + url.PathEscape("p@ss word/with+chars"):                           "path ••••DB_PASSWORD",
		"b64 " + base64.StdEncoding.EncodeToString([]byte("sk_live_abcdef123456")): "b64 ••••API_KEY",
		"abc true 12345678": "abc true 12345678",
		"twice sk_live_abcdef123456sk_live_abcdef123456": "twice ••••API_KEY••••API_KEY",
	}
	for in, want := range cases {
		got, _ := m.String(in)
		// Padding of the base64 form stays: the unpadded value matched.
		got = strings.TrimSuffix(got, "=")
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	_, keys := m.String("a sk_live_abcdef123456 and p@ss word/with+chars and sk_live_abcdef123456")
	if fmt.Sprint(keys) != "[API_KEY DB_PASSWORD]" {
		t.Errorf("keys %v", keys)
	}
	if fmt.Sprint(m.Keys()) != "[API_KEY DB_PASSWORD]" {
		t.Errorf("Keys %v", m.Keys())
	}
}

func TestNoAllocationWithoutSecret(t *testing.T) {
	m := New([]Secret{{"K_KEY", "supersecretvalue"}})
	in := []byte("an ordinary log line that says nothing secret at all")
	out, keys := m.Bytes(in)
	if keys != nil || &out[0] != &in[0] {
		t.Fatal("changed a line without secrets")
	}
	if n := testing.AllocsPerRun(100, func() { m.Bytes(in) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

func TestLongestAndOverlap(t *testing.T) {
	// One value inside another: the longer wins where both match.
	m := New([]Secret{{"A_KEY", "secretvalue"}, {"B_KEY", "secretvalue-extended"}, {"C_KEY", "valueXYZ12"}})
	for in, want := range map[string]string{
		"x secretvalue-extended y": "x ••••B_KEY y",
		"x secretvalue y":          "x ••••A_KEY y",
		"secretvalueXYZ12":         "••••A_KEYXYZ12",
		"aaasecretvalu":            "aaasecretvalu",
		"sesecretvalue":            "se••••A_KEY",
	} {
		if got, _ := m.String(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestNilAndEmpty(t *testing.T) {
	var m *Matcher
	if s, k := m.String("anything at all"); s != "anything at all" || k != nil {
		t.Fatal("nil matcher changed text")
	}
	if New(nil) != nil || New([]Secret{{"X_KEY", "short"}}) != nil {
		t.Fatal("matcher without values")
	}
}

func TestEligible(t *testing.T) {
	for v, want := range map[string]bool{
		"short": false, "12345678901": false, "3.1415926": false, "TRUE": false,
		"${{db.URL}}": false, "app.example.com": false, "a-real-secret": true,
	} {
		if got := Eligible(v, "app.example.com"); got != want {
			t.Errorf("Eligible(%q) = %v", v, got)
		}
	}
}

func TestMultiLineValue(t *testing.T) {
	pem := "-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\nBKcwggSjAgEAAoIBAQC7\n-----END KEY-----"
	m := New([]Secret{{"TLS_KEY", pem}})
	got, _ := m.String("line MIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n")
	if got != "line ••••TLS_KEY\n" {
		t.Errorf("got %q", got)
	}
}

func TestWriterSplitWrites(t *testing.T) {
	var out bytes.Buffer
	var hits []string
	m := New([]Secret{{"API_TOKEN", "tok_0123456789abcdef"}})
	w := NewWriter(&out, m, func(k []string) { hits = append(hits, k...) })
	for _, p := range []string{"first line\nthe token is tok_01234", "56789abcdef here\npartial tok_0123", "456789abcdef"} {
		w.Write([]byte(p))
	}
	if !w.Pending() {
		t.Fatal("nothing held back")
	}
	w.Flush()
	want := "first line\nthe token is ••••API_TOKEN here\npartial ••••API_TOKEN"
	if out.String() != want {
		t.Errorf("got %q", out.String())
	}
	if len(hits) != 2 {
		t.Errorf("hits %v", hits)
	}
	// A long line without an end is not held forever.
	out.Reset()
	w.Write(bytes.Repeat([]byte("x"), MaxHold+10))
	if out.Len() != MaxHold+10 {
		t.Errorf("held %d bytes", MaxHold+10-out.Len())
	}
}

func TestManySecrets(t *testing.T) {
	var ss []Secret
	for i := range 300 {
		ss = append(ss, Secret{fmt.Sprintf("K%d_KEY", i), fmt.Sprintf("value-%04d-%x", i, i*7919)})
	}
	m := New(ss)
	for i := range 300 {
		in := "pre " + ss[i].Value + " post"
		if got, _ := m.String(in); got != "pre ••••"+ss[i].Key+" post" {
			t.Fatalf("%d: %q", i, got)
		}
	}
}

func BenchmarkMask10kLines(b *testing.B) {
	var ss []Secret
	for i := range 50 {
		ss = append(ss, Secret{fmt.Sprintf("K%d_KEY", i), fmt.Sprintf("secret-%04d-%x-value", i, i*104729)})
	}
	m := New(ss)
	var lines [][]byte
	for i := range 10000 {
		l := fmt.Sprintf("2026-12-25T10:00:00Z INFO request id=%d path=/api/items/%d took=%dms user=someone@example.com", i, i*3, i%250)
		if i%1000 == 0 {
			l += " leaked " + ss[i%50].Value
		}
		lines = append(lines, []byte(l))
	}
	b.ResetTimer()
	for b.Loop() {
		for _, l := range lines {
			m.Bytes(l)
		}
	}
}

func FuzzMask(f *testing.F) {
	f.Add("secret-value-1", "a line with secret-value-1 in it")
	f.Add("p@ss%20word!!", "url p%40ss%2520word%21%21")
	f.Add("aaaaaaaa", "aaaaaaaaaaaaaaaaa")
	f.Fuzz(func(t *testing.T, secret, line string) {
		m := New([]Secret{{"X_KEY", secret}})
		out, keys := m.String(line)
		if m == nil {
			if out != line {
				t.Fatal("nil matcher changed the line")
			}
			return
		}
		v := strings.TrimSpace(secret)
		if strings.Contains(line, v) && len(keys) == 0 {
			t.Fatalf("no key reported for %q", line)
		}
		// The replacement's own characters could rebuild a value that
		// shares them: check values without any.
		if !strings.ContainsAny(v, Prefix+"X_KEY") && strings.Contains(out, v) {
			t.Fatalf("value left in %q (from %q)", out, line)
		}
	})
}
