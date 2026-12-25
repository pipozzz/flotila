package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func reason(err error) string {
	var w *WeakPassword
	if errors.As(err, &w) {
		return w.Reason
	}
	if err != nil {
		return "other"
	}
	return ""
}

func TestCheckNewPassword(t *testing.T) {
	cases := []struct {
		pw, want string
		personal []string
	}{
		{"short", WeakLength, nil},
		{"Password1234", WeakCommon, nil},
		{"Dragon2024!", WeakBase, nil},
		{"qwertyuiop", WeakCommon, nil},
		{"letmein2024", WeakBase, nil},
		{"P@ssw0rd2024!", WeakBase, nil},
		{"1234567890", WeakCommon, nil},
		{"aaaaaaaaaaaa", WeakCommon, nil},
		{"zzzzzzzzzzzzzzzzz", WeakPattern, nil},
		{"abababababab", WeakPattern, nil},
		{"9876543210987", WeakPattern, nil},
		{"abcdefghijklmnop", WeakCommon, nil},
		{"lmnopqrstuvw", WeakPattern, nil},
		{"mnbvcxzlkjhg", WeakPattern, nil},
		{"jane.doe-2024x", WeakPersonal, []string{"jane.doe"}},
		{"Kc7#flotila!", WeakPersonal, nil},
		{"rq9-peterpan-4", WeakPersonal, []string{"peterpan@example.com"}},
		{"flotila-K8#vQz!29xLm", "", nil},
		{"correct horse battery staple", "", nil},
		{"tR4v!9qLzW2m", "", nil},
		{"Žltá-ruža-pod-mostom", "", nil},
	}
	for _, c := range cases {
		got := reason(CheckNewPassword(c.pw, MinPassword, c.personal...))
		if got != c.want {
			t.Errorf("%q: reason %q, want %q", c.pw, got, c.want)
		}
	}
	if reason(CheckNewPassword("tR4v!9qLzW2m", 16)) != WeakLength {
		t.Error("policy minimum length not applied")
	}
	if err := CheckNewPassword(strings.Repeat("x7Q!", 70), 10); err == nil || reason(err) != "other" {
		t.Errorf("too long: %v", err)
	}
	// The message never repeats the password.
	for _, pw := range []string{"Password1234", "qwertyuiop", "jane.doe-2024x"} {
		if err := CheckNewPassword(pw, 10, "jane.doe"); err == nil || strings.Contains(strings.ToLower(err.Error()), strings.ToLower(pw)) {
			t.Errorf("%q: %v", pw, err)
		}
	}
}

// Long random passwords pass (the 32-bit list has rare false positives).
func TestRandomPasswordsPass(t *testing.T) {
	const alpha = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789-_!#%"
	seed := uint64(1)
	refused := 0
	for range 2000 {
		b := make([]byte, 14)
		for i := range b {
			seed = seed*6364136223846793005 + 1442695040888963407
			b[i] = alpha[(seed>>33)%uint64(len(alpha))]
		}
		if CheckNewPassword(string(b), MinPassword) != nil {
			refused++
		}
	}
	if refused > 2 {
		t.Errorf("%d of 2000 random passwords refused", refused)
	}
}

func TestHashSetRoundTrip(t *testing.T) {
	hs := []uint32{0, 1, 2, 1000, 1 << 20, 1<<32 - 1}
	got, err := decodeHashSet(encodeHashSet("hdr", hs))
	if err != nil || !slices.Equal(got, hs) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := decodeHashSet([]byte("x\x00\x00\x00\x00\x09\x03")); err == nil {
		t.Error("truncated data accepted")
	}
	if n := len(commonPW()); n < 70000 {
		t.Errorf("only %d hashes", n)
	}
}

func TestBreachChecker(t *testing.T) {
	// SHA-1("Password1234") = 5B96672AE7709EAB297550CAE362D5BEE468C57D
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		if r.Header.Get("Add-Padding") != "true" {
			t.Error("no padding asked")
		}
		fmt.Fprint(w, "0018A45C4D1DEF81644B54AB7F969B88D65:0\r\n72AE7709EAB297550CAE362D5BEE468C57D:5124\r\n")
	}))
	defer srv.Close()
	c := &BreachChecker{Client: srv.Client(), BaseURL: srv.URL}
	n, err := c.Count(context.Background(), "Password1234")
	if err != nil || n != 5124 {
		t.Fatalf("count %d, %v", n, err)
	}
	if asked != "/range/5B966" {
		t.Errorf("asked %q: only the 5-character prefix may leave", asked)
	}
	if n, err := c.Count(context.Background(), "tR4v!9qLzW2m"); err != nil || n != 0 {
		t.Errorf("unbreached: %d %v", n, err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if _, err := (&BreachChecker{Client: bad.Client(), BaseURL: bad.URL}).Count(context.Background(), "x"); err == nil {
		t.Error("503 not an error")
	}
}

func FuzzParseRange(f *testing.F) {
	f.Add("285B07C26C0DCD2191447F391170D06035E8:5124\r\n", "285B07C26C0DCD2191447F391170D06035E8")
	f.Add("ABC:x\n:\n\n", "ABC")
	f.Fuzz(func(t *testing.T, body, suffix string) {
		n, err := ParseRange(strings.NewReader(body), suffix)
		if n < 0 || (err != nil && n != 0) {
			t.Fatalf("%d %v", n, err)
		}
	})
}

func FuzzCheckNewPassword(f *testing.F) {
	for _, s := range []string{"Password1234", "flotila", "ab", "Žltá-ruža-pod-mostom", "\xff\xfe"} {
		f.Add(s, "jane")
	}
	f.Fuzz(func(t *testing.T, pw, user string) {
		err := CheckNewPassword(pw, MinPassword, user)
		if err != nil && len(pw) >= 3 && strings.Contains(err.Error(), pw) {
			t.Fatalf("message repeats the password: %v", err)
		}
	})
}
