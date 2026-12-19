// Package webauthn verifies passkey registrations and sign-ins (WebAuthn
// Level 2) with the standard library only.
//
// flotila asks for no attestation ("none"), so a registration is trusted
// as far as the signed-in user who makes it: the browser hands over the
// credential's public key in SPKI form (AuthenticatorAttestationResponse
// .getPublicKey()) together with the authenticator data, and no CBOR has to
// be decoded. What is checked: the client data (type, challenge, origin),
// the RP ID hash, the user-present flag (user-verified when required), that
// the attested credential ID is the one presented, and on sign-in the
// signature over authenticatorData || SHA-256(clientDataJSON) and the
// signature counter.
package webauthn

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// COSE algorithm identifiers flotila accepts, in order of preference.
const (
	ES256 = -7
	EdDSA = -8
	RS256 = -257
)

// Algorithms is pubKeyCredParams for creation options.
var Algorithms = []int{ES256, EdDSA, RS256}

// Authenticator data flags.
const (
	flagUP = 1 << 0 // user present
	flagUV = 1 << 2 // user verified
	flagBE = 1 << 3 // backup eligible
	flagBS = 1 << 4 // backed up
	flagAT = 1 << 6 // attested credential data included
)

// RP is the relying party: the host name passkeys are bound to and the
// exact origin the browser reports (scheme://host[:port]).
type RP struct {
	ID     string
	Origin string
}

// Credential is a registered passkey's public part.
type Credential struct {
	ID        []byte
	PublicKey []byte // SPKI DER
	Alg       int
	SignCount uint32
	// BackupEligible: a synced passkey (iCloud Keychain, Google Password
	// Manager, a password manager); BackedUp: it is synced now.
	BackupEligible bool
	BackedUp       bool
	UV             bool
}

// Challenge returns 32 random bytes.
func Challenge() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

var b64 = base64.RawURLEncoding

// B64 encodes like WebAuthn's JSON: base64url without padding.
func B64(b []byte) string { return b64.EncodeToString(b) }

// UnB64 accepts base64url with or without padding (and standard base64,
// which some clients send).
func UnB64(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("not base64")
}

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

func (rp RP) checkClientData(raw []byte, typ string, challenge []byte) error {
	var cd clientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return fmt.Errorf("client data: %w", err)
	}
	if cd.Type != typ {
		return fmt.Errorf("client data type %q, want %q", cd.Type, typ)
	}
	got, err := UnB64(cd.Challenge)
	if err != nil || !bytes.Equal(got, challenge) {
		return errors.New("challenge does not match")
	}
	if cd.Origin != rp.Origin {
		return fmt.Errorf("origin %q, want %q", cd.Origin, rp.Origin)
	}
	if cd.CrossOrigin {
		return errors.New("cross-origin request refused")
	}
	return nil
}

type authData struct {
	flags     byte
	signCount uint32
	credID    []byte // with AT
}

func (rp RP) parseAuthData(b []byte, requireUV bool) (authData, error) {
	var ad authData
	if len(b) < 37 {
		return ad, errors.New("authenticator data too short")
	}
	want := sha256.Sum256([]byte(rp.ID))
	if !bytes.Equal(b[:32], want[:]) {
		return ad, errors.New("RP ID does not match")
	}
	ad.flags = b[32]
	ad.signCount = binary.BigEndian.Uint32(b[33:37])
	if ad.flags&flagUP == 0 {
		return ad, errors.New("user not present")
	}
	if requireUV && ad.flags&flagUV == 0 {
		return ad, errors.New("user not verified")
	}
	if ad.flags&flagBS != 0 && ad.flags&flagBE == 0 {
		return ad, errors.New("backed up but not backup eligible")
	}
	if ad.flags&flagAT != 0 {
		rest := b[37:]
		if len(rest) < 18 {
			return ad, errors.New("attested credential data too short")
		}
		n := int(binary.BigEndian.Uint16(rest[16:18]))
		if n == 0 || n > 1023 || len(rest) < 18+n {
			return ad, errors.New("bad credential ID length")
		}
		ad.credID = rest[18 : 18+n]
	}
	return ad, nil
}

// Registration is what the browser returns from navigator.credentials
// .create(), decoded from base64url.
type Registration struct {
	ID             []byte
	ClientDataJSON []byte
	AuthData       []byte // response.getAuthenticatorData()
	PublicKey      []byte // response.getPublicKey(), SPKI DER
	Alg            int    // response.getPublicKeyAlgorithm()
}

// Register verifies a new credential against the challenge it was created
// for.
func (rp RP) Register(challenge []byte, reg Registration, requireUV bool) (*Credential, error) {
	if err := rp.checkClientData(reg.ClientDataJSON, "webauthn.create", challenge); err != nil {
		return nil, err
	}
	ad, err := rp.parseAuthData(reg.AuthData, requireUV)
	if err != nil {
		return nil, err
	}
	if ad.credID == nil {
		return nil, errors.New("no attested credential data")
	}
	if !bytes.Equal(ad.credID, reg.ID) {
		return nil, errors.New("credential ID does not match the authenticator data")
	}
	if _, err := publicKey(reg.PublicKey, reg.Alg); err != nil {
		return nil, err
	}
	return &Credential{
		ID: reg.ID, PublicKey: reg.PublicKey, Alg: reg.Alg, SignCount: ad.signCount,
		BackupEligible: ad.flags&flagBE != 0, BackedUp: ad.flags&flagBS != 0, UV: ad.flags&flagUV != 0,
	}, nil
}

func publicKey(spki []byte, alg int) (crypto.PublicKey, error) {
	if len(spki) == 0 {
		return nil, errors.New("no public key (the browser could not export it)")
	}
	k, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, fmt.Errorf("public key: %w", err)
	}
	ok := false
	switch alg {
	case ES256:
		ek, is := k.(*ecdsa.PublicKey)
		ok = is && ek.Curve.Params().BitSize == 256
	case EdDSA:
		_, ok = k.(ed25519.PublicKey)
	case RS256:
		rk, is := k.(*rsa.PublicKey)
		ok = is && rk.N.BitLen() >= 2048
	default:
		return nil, fmt.Errorf("algorithm %d not supported", alg)
	}
	if !ok {
		return nil, fmt.Errorf("public key does not fit algorithm %d", alg)
	}
	return k, nil
}

// Assertion is what the browser returns from navigator.credentials.get().
type Assertion struct {
	ID             []byte
	ClientDataJSON []byte
	AuthData       []byte
	Signature      []byte
	UserHandle     []byte
}

// Verify checks a sign-in with cred and returns the credential's new
// signature counter and whether the user was verified.
func (rp RP) Verify(challenge []byte, cred *Credential, as Assertion, requireUV bool) (count uint32, uv bool, err error) {
	if !bytes.Equal(as.ID, cred.ID) {
		return 0, false, errors.New("wrong credential")
	}
	if err := rp.checkClientData(as.ClientDataJSON, "webauthn.get", challenge); err != nil {
		return 0, false, err
	}
	ad, err := rp.parseAuthData(as.AuthData, requireUV)
	if err != nil {
		return 0, false, err
	}
	k, err := publicKey(cred.PublicKey, cred.Alg)
	if err != nil {
		return 0, false, err
	}
	cdh := sha256.Sum256(as.ClientDataJSON)
	msg := append(append([]byte{}, as.AuthData...), cdh[:]...)
	digest := sha256.Sum256(msg)
	switch key := k.(type) {
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(key, digest[:], as.Signature) {
			return 0, false, errors.New("bad signature")
		}
	case ed25519.PublicKey:
		if !ed25519.Verify(key, msg, as.Signature) {
			return 0, false, errors.New("bad signature")
		}
	case *rsa.PublicKey:
		if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], as.Signature) != nil {
			return 0, false, errors.New("bad signature")
		}
	}
	// A counter that does not grow (when either side is non-zero) means a
	// cloned authenticator. Synced passkeys always report 0.
	if (ad.signCount != 0 || cred.SignCount != 0) && ad.signCount <= cred.SignCount {
		return 0, false, errors.New("signature counter did not increase: possibly a cloned authenticator")
	}
	return ad.signCount, ad.flags&flagUV != 0, nil
}
