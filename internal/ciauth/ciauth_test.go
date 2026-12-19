package ciauth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/ciauth/citest"
)

func TestVerify(t *testing.T) {
	is := citest.New()
	defer is.Close()
	other := citest.New()
	defer other.Close()
	v := &Verifier{}
	ctx := context.Background()
	good := is.Sign(map[string]any{"aud": "flotila", "sub": "repo:acme/web:ref:refs/heads/main", "repository": "acme/web"})
	c, err := v.Verify(ctx, good, is.URL, "flotila")
	if err != nil || c.String("repository") != "acme/web" {
		t.Fatalf("good token: %v %v", c, err)
	}
	if iss, err := Unverified(good); err != nil || iss != is.URL {
		t.Fatalf("unverified: %q %v", iss, err)
	}
	for name, tc := range map[string]struct{ tok, want string }{
		"audience":   {is.Sign(map[string]any{"aud": "other"}), "audience"},
		"expired":    {is.Sign(map[string]any{"aud": "flotila", "exp": time.Now().Add(-time.Hour).Unix()}), "expired"},
		"long":       {is.Sign(map[string]any{"aud": "flotila", "exp": time.Now().Add(48 * time.Hour).Unix()}), "too long"},
		"issuer":     {other.Sign(map[string]any{"aud": "flotila"}), "issuer"},
		"forged":     {strings.Replace(good, ".", ".x", 1), "JWT"},
		"other key":  {resign(other, is.URL), "signature"},
		"not a jwt":  {"abc", "not a JWT"},
		"array aud ": {is.Sign(map[string]any{"aud": []string{"x", "y"}}), "audience"},
	} {
		if _, err := v.Verify(ctx, tc.tok, is.URL, "flotila"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.Verify(ctx, is.Sign(map[string]any{"aud": []string{"x", "flotila"}}), is.URL, "flotila"); err != nil {
		t.Errorf("audience list: %v", err)
	}
}

// resign: a token claiming issuer iss, signed by another issuer's key
// with the same kid.
func resign(by *citest.Issuer, iss string) string {
	return by.Sign(map[string]any{"aud": "flotila", "iss": iss})
}

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		p, s string
		ok   bool
	}{
		{"acme/web", "acme/web", true},
		{"acme/*", "acme/web", true},
		{"acme/*", "acmex/web", false},
		{"repo:acme/web:ref:refs/heads/*", "repo:acme/web:ref:refs/heads/main", true},
		{"repo:acme/*:environment:production", "repo:acme/web:environment:production", true},
		{"repo:acme/*:environment:production", "repo:acme/web:environment:staging", false},
		{"*", "", true},
		{"a*b*c", "abc", true},
		{"a*b*c", "ac", false},
	} {
		if Match(tc.p, tc.s) != tc.ok {
			t.Errorf("Match(%q, %q) != %v", tc.p, tc.s, tc.ok)
		}
	}
}
