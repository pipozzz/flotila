package webauthn_test

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/webauthn"
	"github.com/pipozzz/flotila/internal/webauthn/softauth"
)

func dec(t *testing.T, m map[string]any, k string) []byte {
	t.Helper()
	b, err := webauthn.UnB64(m[k].(string))
	if err != nil {
		t.Fatal(k, err)
	}
	return b
}

func register(t *testing.T, rp webauthn.RP, a *softauth.Authenticator) (*webauthn.Credential, error) {
	ch := webauthn.Challenge()
	r := a.Create(ch, []byte("handle"))
	return rp.Register(ch, webauthn.Registration{
		ID: dec(t, r, "id"), ClientDataJSON: dec(t, r, "client_data_json"), AuthData: dec(t, r, "authenticator_data"),
		PublicKey: dec(t, r, "public_key"), Alg: r["public_key_algorithm"].(int),
	}, false)
}

func assertion(t *testing.T, a *softauth.Authenticator, ch []byte) webauthn.Assertion {
	g := a.Get(ch)
	return webauthn.Assertion{ID: dec(t, g, "id"), ClientDataJSON: dec(t, g, "client_data_json"), AuthData: dec(t, g, "authenticator_data"),
		Signature: dec(t, g, "signature"), UserHandle: dec(t, g, "user_handle")}
}

func TestRoundTrip(t *testing.T) {
	rp := webauthn.RP{ID: "flotila.example", Origin: "https://flotila.example"}
	a := softauth.New(rp.ID, rp.Origin)
	cred, err := register(t, rp, a)
	if err != nil {
		t.Fatal(err)
	}
	if !cred.BackupEligible || !cred.BackedUp || !cred.UV {
		t.Errorf("flags: %+v", cred)
	}
	ch := webauthn.Challenge()
	n, uv, err := rp.Verify(ch, cred, assertion(t, a, ch), true)
	if err != nil || n != 0 || !uv {
		t.Fatalf("verify: %v %d %v", err, n, uv)
	}

	// Another challenge, a tampered signature, another origin or RP.
	as := assertion(t, a, ch)
	if _, _, err := rp.Verify(webauthn.Challenge(), cred, as, false); err == nil || !strings.Contains(err.Error(), "challenge") {
		t.Errorf("challenge: %v", err)
	}
	bad := as
	bad.Signature = append([]byte{}, as.Signature...)
	bad.Signature[len(bad.Signature)-1] ^= 1
	if _, _, err := rp.Verify(ch, cred, bad, false); err == nil {
		t.Error("tampered signature accepted")
	}
	if _, _, err := (webauthn.RP{ID: rp.ID, Origin: "https://evil.example"}).Verify(ch, cred, as, false); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Errorf("origin: %v", err)
	}
	if _, _, err := (webauthn.RP{ID: "evil.example", Origin: rp.Origin}).Verify(ch, cred, as, false); err == nil || !strings.Contains(err.Error(), "RP ID") {
		t.Errorf("rp id: %v", err)
	}

	// User verification required but not done.
	a.NoUV = true
	if _, _, err := rp.Verify(ch, cred, assertion(t, a, ch), true); err == nil || !strings.Contains(err.Error(), "verified") {
		t.Errorf("uv: %v", err)
	}
	if _, uv, err := rp.Verify(ch, cred, assertion(t, a, ch), false); err != nil || uv {
		t.Errorf("uv optional: %v %v", err, uv)
	}
}

func TestCounter(t *testing.T) {
	rp := webauthn.RP{ID: "localhost", Origin: "http://localhost:8080"}
	a := softauth.New(rp.ID, rp.Origin)
	a.Count = 5
	cred, err := register(t, rp, a)
	if err != nil || cred.SignCount != 5 {
		t.Fatal(err, cred)
	}
	ch := webauthn.Challenge()
	as := assertion(t, a, ch)
	n, _, err := rp.Verify(ch, cred, as, false)
	if err != nil || n != 6 {
		t.Fatal(err, n)
	}
	cred.SignCount = n
	// The same assertion again: the counter did not grow.
	if _, _, err := rp.Verify(ch, cred, as, false); err == nil || !strings.Contains(err.Error(), "counter") {
		t.Errorf("replay: %v", err)
	}
}

func TestRegisterChecks(t *testing.T) {
	rp := webauthn.RP{ID: "localhost", Origin: "http://localhost"}
	a := softauth.New(rp.ID, rp.Origin)
	ch := webauthn.Challenge()
	r := a.Create(ch, nil)
	reg := webauthn.Registration{ID: dec(t, r, "id"), ClientDataJSON: dec(t, r, "client_data_json"), AuthData: dec(t, r, "authenticator_data"),
		PublicKey: dec(t, r, "public_key"), Alg: webauthn.ES256}
	other := reg
	other.ID = []byte("someone-else")
	if _, err := rp.Register(ch, other, false); err == nil {
		t.Error("credential ID mismatch accepted")
	}
	wrongAlg := reg
	wrongAlg.Alg = webauthn.RS256
	if _, err := rp.Register(ch, wrongAlg, false); err == nil {
		t.Error("algorithm mismatch accepted")
	}
	get := reg
	get.ClientDataJSON = []byte(strings.Replace(string(reg.ClientDataJSON), "webauthn.create", "webauthn.get", 1))
	if _, err := rp.Register(ch, get, false); err == nil {
		t.Error("wrong client data type accepted")
	}
	if _, err := rp.Register(ch, reg, false); err != nil {
		t.Fatal(err)
	}
}
