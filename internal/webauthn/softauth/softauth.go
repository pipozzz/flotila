// Package softauth is a software passkey authenticator (ES256, no
// attestation) for tests: it produces what a browser hands to flotila from
// navigator.credentials.create() and .get().
package softauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"

	"github.com/pipozzz/flotila/internal/webauthn"
)

// Authenticator holds one credential.
type Authenticator struct {
	RPID, Origin string
	ID           []byte
	UserHandle   []byte
	Key          *ecdsa.PrivateKey
	Count        uint32 // 0 keeps the counter at 0, like a synced passkey
	NoUV         bool   // clear the user-verified flag
}

// New makes an authenticator for rpID and origin.
func New(rpID, origin string) *Authenticator {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &Authenticator{RPID: rpID, Origin: origin, ID: id, Key: k}
}

func (a *Authenticator) clientData(typ string, challenge []byte) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": webauthn.B64(challenge), "origin": a.Origin, "crossOrigin": false})
	return b
}

func (a *Authenticator) authData(attested bool) []byte {
	h := sha256.Sum256([]byte(a.RPID))
	flags := byte(0x01 | 0x08 | 0x10) // UP, BE, BS
	if !a.NoUV {
		flags |= 0x04
	}
	if attested {
		flags |= 0x40
	}
	out := append(h[:], flags)
	out = binary.BigEndian.AppendUint32(out, a.Count)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.ID)))
		out = append(out, a.ID...)
		out = append(out, 0xa0) // a COSE key flotila never reads (empty CBOR map)
	}
	return out
}

// Create answers creation options: the JSON body flotila's UI posts.
func (a *Authenticator) Create(challenge, userHandle []byte) map[string]any {
	a.UserHandle = userHandle
	spki, _ := x509.MarshalPKIXPublicKey(&a.Key.PublicKey)
	return map[string]any{
		"id":                   webauthn.B64(a.ID),
		"client_data_json":     webauthn.B64(a.clientData("webauthn.create", challenge)),
		"authenticator_data":   webauthn.B64(a.authData(true)),
		"public_key":           webauthn.B64(spki),
		"public_key_algorithm": webauthn.ES256,
	}
}

// Get signs a challenge; the counter goes up first when it is in use.
func (a *Authenticator) Get(challenge []byte) map[string]any {
	if a.Count > 0 {
		a.Count++
	}
	cd := a.clientData("webauthn.get", challenge)
	ad := a.authData(false)
	cdh := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.Key, digest[:])
	if err != nil {
		panic(err)
	}
	return map[string]any{
		"id":                 webauthn.B64(a.ID),
		"client_data_json":   webauthn.B64(cd),
		"authenticator_data": webauthn.B64(ad),
		"signature":          webauthn.B64(sig),
		"user_handle":        webauthn.B64(a.UserHandle),
	}
}
