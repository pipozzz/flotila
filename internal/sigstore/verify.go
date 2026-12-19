package sigstore

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TrustedRoot is Sigstore's trusted_root.json: the Fulcio certificate
// authorities and the Rekor log keys, each valid for a period.
type TrustedRoot struct {
	CAs   []ca
	Tlogs []tlog
}

type validity struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"` // zero: still valid
}

func (v validity) contains(t time.Time) bool {
	return !t.Before(v.Start) && (v.End.IsZero() || !t.After(v.End))
}

type ca struct {
	certs []*x509.Certificate // leaf-most first, root last
	valid validity
}

type tlog struct {
	url   string
	logID []byte // sha256 of the key's DER
	key   crypto.PublicKey
	valid validity
}

// ParseTrustedRoot reads a trusted_root.json.
func ParseTrustedRoot(raw []byte) (*TrustedRoot, error) {
	var j struct {
		MediaType string `json:"mediaType"`
		CAs       []struct {
			CertChain struct {
				Certificates []struct {
					RawBytes []byte `json:"rawBytes"`
				} `json:"certificates"`
			} `json:"certChain"`
			ValidFor validity `json:"validFor"`
		} `json:"certificateAuthorities"`
		Tlogs []struct {
			BaseURL   string `json:"baseUrl"`
			PublicKey struct {
				RawBytes []byte   `json:"rawBytes"`
				ValidFor validity `json:"validFor"`
			} `json:"publicKey"`
			LogID struct {
				KeyID []byte `json:"keyId"`
			} `json:"logId"`
		} `json:"tlogs"`
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("trusted root: %w", err)
	}
	if !strings.HasPrefix(j.MediaType, "application/vnd.dev.sigstore.trustedroot") {
		return nil, fmt.Errorf("trusted root: media type %q", j.MediaType)
	}
	tr := &TrustedRoot{}
	for _, c := range j.CAs {
		x := ca{valid: c.ValidFor}
		for _, cert := range c.CertChain.Certificates {
			crt, err := x509.ParseCertificate(cert.RawBytes)
			if err != nil {
				return nil, fmt.Errorf("trusted root: CA certificate: %w", err)
			}
			x.certs = append(x.certs, crt)
		}
		if len(x.certs) > 0 {
			tr.CAs = append(tr.CAs, x)
		}
	}
	for _, l := range j.Tlogs {
		key, err := x509.ParsePKIXPublicKey(l.PublicKey.RawBytes)
		if err != nil {
			continue // a key type this build does not know
		}
		tr.Tlogs = append(tr.Tlogs, tlog{url: l.BaseURL, logID: l.LogID.KeyID, key: key, valid: l.PublicKey.ValidFor})
	}
	if len(tr.CAs) == 0 || len(tr.Tlogs) == 0 {
		return nil, errors.New("trusted root: no certificate authority or log")
	}
	return tr, nil
}

// Identity is a signer a policy trusts: the OIDC issuer that vouched for
// it (exact) and its subject (the certificate's email or URI, a regular
// expression that must match all of it).
type Identity struct {
	Issuer  string
	Subject string
}

// Matches reports whether a certificate's issuer and subject are this
// identity.
func (id Identity) Matches(issuer, subject string) bool {
	if id.Issuer != issuer {
		return false
	}
	re, err := regexp.Compile(`^(?:` + id.Subject + `)$`)
	return err == nil && re.MatchString(subject)
}

// Key is a trusted public key (for bundles signed with a key pair).
type Key struct {
	Name string
	Pub  crypto.PublicKey
}

// Result is a verified signature: who signed (a certificate's issuer and
// subject, or a key's name) and when the log recorded it.
type Result struct {
	Issuer   string    `json:"issuer,omitempty"`
	Subject  string    `json:"subject,omitempty"`
	Key      string    `json:"key,omitempty"`
	Time     time.Time `json:"time,omitzero"`
	LogIndex int64     `json:"log_index,omitempty"`
}

// Fulcio's certificate extensions: the OIDC issuer (v2 is a DER string,
// v1 the raw bytes).
var (
	oidIssuerV1 = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}
	oidIssuerV2 = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}
)

// CertIdentity is a Fulcio certificate's issuer and subject.
func CertIdentity(c *x509.Certificate) (issuer, subject string) {
	for _, e := range c.Extensions {
		switch {
		case e.Id.Equal(oidIssuerV2):
			var s string
			if _, err := asn1.Unmarshal(e.Value, &s); err == nil {
				issuer = s
			}
		case e.Id.Equal(oidIssuerV1) && issuer == "":
			issuer = string(e.Value)
		}
	}
	switch {
	case len(c.EmailAddresses) > 0:
		subject = c.EmailAddresses[0]
	case len(c.URIs) > 0:
		subject = c.URIs[0].String()
	}
	return issuer, subject
}

// verifyCert checks that leaf chains to a Fulcio CA valid at t (the time
// the log recorded the signature: Fulcio certificates live minutes), for
// code signing, and that its identity is one of ids.
func (tr *TrustedRoot) verifyCert(leaf *x509.Certificate, t time.Time, ids []Identity) (issuer, subject string, err error) {
	var lastErr error
	for _, c := range tr.CAs {
		if !c.valid.contains(t) {
			continue
		}
		roots, inter := x509.NewCertPool(), x509.NewCertPool()
		roots.AddCert(c.certs[len(c.certs)-1])
		for _, x := range c.certs[:len(c.certs)-1] {
			inter.AddCert(x)
		}
		if _, lastErr = leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: t,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return "", "", fmt.Errorf("certificate: %w", lastErr)
	}
	if !tr.hasCAAt(t) {
		return "", "", errors.New("certificate: no Fulcio CA valid when it was signed")
	}
	issuer, subject = CertIdentity(leaf)
	for _, id := range ids {
		if id.Matches(issuer, subject) {
			return issuer, subject, nil
		}
	}
	return issuer, subject, fmt.Errorf("signed by %s (issuer %s), not a trusted identity", subject, issuer)
}

func (tr *TrustedRoot) hasCAAt(t time.Time) bool {
	for _, c := range tr.CAs {
		if c.valid.contains(t) {
			return true
		}
	}
	return false
}

// verifySET checks a Rekor entry's signed entry timestamp: the log's
// promise to include body (base64) at integratedTime.
func (tr *TrustedRoot) verifySET(set []byte, body string, integratedTime, logIndex int64, logID []byte) error {
	var l *tlog
	for i := range tr.Tlogs {
		if bytes.Equal(tr.Tlogs[i].logID, logID) {
			l = &tr.Tlogs[i]
		}
	}
	if l == nil {
		return fmt.Errorf("log entry from an unknown log %x", logID)
	}
	t := time.Unix(integratedTime, 0)
	if !l.valid.contains(t) {
		return errors.New("log entry signed outside the log key's validity")
	}
	payload, _ := json.Marshal(map[string]any{"body": body, "integratedTime": integratedTime,
		"logID": hex.EncodeToString(logID), "logIndex": logIndex})
	canon, err := canonicalJSON(payload)
	if err != nil {
		return err
	}
	if !verifyBytes(l.key, canon, set) {
		return errors.New("log entry: the signed entry timestamp does not verify")
	}
	return nil
}

// rekorBody is the part of a Rekor entry (hashedrekord, rekord, dsse)
// that binds it to the signature.
type rekorBody struct {
	Kind string `json:"kind"`
	Spec struct {
		Signature struct { // hashedrekord, rekord
			Content   string `json:"content"`
			PublicKey struct {
				Content string `json:"content"`
			} `json:"publicKey"`
		} `json:"signature"`
		Data struct {
			Hash struct {
				Algorithm string `json:"algorithm"`
				Value     string `json:"value"`
			} `json:"hash"`
		} `json:"data"`
		PayloadHash struct { // dsse
			Algorithm string `json:"algorithm"`
			Value     string `json:"value"`
		} `json:"payloadHash"`
		Signatures []struct {
			Signature string `json:"signature"`
			Verifier  string `json:"verifier"`
		} `json:"signatures"`
	} `json:"spec"`
}

// sameKeyMaterial reports whether b64 (a base64 PEM certificate or
// public key, as Rekor stores it) is the signer.
func sameKeyMaterial(b64 string, leaf *x509.Certificate, pub crypto.PublicKey) bool {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return false
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return false
	}
	if leaf != nil {
		return blk.Type == "CERTIFICATE" && bytes.Equal(blk.Bytes, leaf.Raw)
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return false
	}
	type equaler interface{ Equal(crypto.PublicKey) bool }
	e, ok := k.(equaler)
	return ok && e.Equal(pub)
}

func sameB64(a, b string) bool {
	x, err1 := base64.StdEncoding.DecodeString(a)
	y, err2 := base64.StdEncoding.DecodeString(b)
	return err1 == nil && err2 == nil && len(x) > 0 && bytes.Equal(x, y)
}

// checkHashedBody binds a hashedrekord or rekord entry to the signature
// sig over the content with sha256 digestHex, by leaf.
func checkHashedBody(body []byte, sig []byte, digestHex string, leaf *x509.Certificate, pub crypto.PublicKey) error {
	var b rekorBody
	if err := json.Unmarshal(body, &b); err != nil {
		return fmt.Errorf("log entry body: %w", err)
	}
	if b.Kind != "hashedrekord" && b.Kind != "rekord" {
		return fmt.Errorf("log entry of kind %q", b.Kind)
	}
	if !strings.EqualFold(b.Spec.Data.Hash.Value, digestHex) {
		return errors.New("log entry is for other content")
	}
	if !sameB64(b.Spec.Signature.Content, base64.StdEncoding.EncodeToString(sig)) {
		return errors.New("log entry is for another signature")
	}
	if !sameKeyMaterial(b.Spec.Signature.PublicKey.Content, leaf, pub) {
		return errors.New("log entry is for another signer")
	}
	return nil
}

// VerifyClassic verifies a cosign keyless signature stored the classic
// way (a layer of the sha256-<hex>.sig manifest): payload signed (sigB64)
// by the Fulcio certificate certPEM, recorded in Rekor (bundle: the
// cosign bundle annotation with the signed entry timestamp).
func (tr *TrustedRoot) VerifyClassic(payload []byte, sigB64, certPEM, bundle string, ids []Identity) (*Result, error) {
	leaf, err := parseCertPEM(certPEM)
	if err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, errors.New("signature: not base64")
	}
	var b struct {
		SET     []byte `json:"SignedEntryTimestamp"`
		Payload struct {
			Body           string `json:"body"`
			IntegratedTime int64  `json:"integratedTime"`
			LogIndex       int64  `json:"logIndex"`
			LogID          string `json:"logID"`
		} `json:"Payload"`
	}
	if bundle == "" {
		return nil, errors.New("no transparency log entry (the signature's Rekor bundle)")
	}
	if err := json.Unmarshal([]byte(bundle), &b); err != nil {
		return nil, fmt.Errorf("Rekor bundle: %w", err)
	}
	logID, err := hex.DecodeString(b.Payload.LogID)
	if err != nil {
		return nil, errors.New("Rekor bundle: bad log ID")
	}
	if err := tr.verifySET(b.SET, b.Payload.Body, b.Payload.IntegratedTime, b.Payload.LogIndex, logID); err != nil {
		return nil, err
	}
	body, err := base64.StdEncoding.DecodeString(b.Payload.Body)
	if err != nil {
		return nil, errors.New("log entry body: not base64")
	}
	sum := sha256.Sum256(payload)
	if err := checkHashedBody(body, sig, hex.EncodeToString(sum[:]), leaf, nil); err != nil {
		return nil, err
	}
	t := time.Unix(b.Payload.IntegratedTime, 0)
	issuer, subject, err := tr.verifyCert(leaf, t, ids)
	if err != nil {
		return nil, err
	}
	if !verifyBytes(leaf.PublicKey, payload, sig) {
		return nil, errors.New("the signature does not verify with its certificate")
	}
	return &Result{Issuer: issuer, Subject: subject, Time: t.UTC(), LogIndex: b.Payload.LogIndex}, nil
}

func parseCertPEM(s string) (*x509.Certificate, error) {
	blk, _ := pem.Decode([]byte(strings.TrimSpace(s)))
	if blk == nil || blk.Type != "CERTIFICATE" {
		return nil, errors.New("certificate: not PEM")
	}
	return x509.ParseCertificate(blk.Bytes)
}

// ---------- Sigstore bundles (cosign 3, OCI referrers) ----------

// BundleMediaType is the artifact type of a bundle attached as an OCI
// referrer (the version suffix varies).
const BundleMediaType = "application/vnd.dev.sigstore.bundle"

type bundleJSON struct {
	MediaType            string `json:"mediaType"`
	VerificationMaterial struct {
		Certificate *struct {
			RawBytes []byte `json:"rawBytes"`
		} `json:"certificate"`
		X509CertificateChain *struct {
			Certificates []struct {
				RawBytes []byte `json:"rawBytes"`
			} `json:"certificates"`
		} `json:"x509CertificateChain"`
		PublicKey *struct {
			Hint string `json:"hint"`
		} `json:"publicKey"`
		TlogEntries []struct {
			LogIndex json.Number `json:"logIndex"`
			LogID    struct {
				KeyID []byte `json:"keyId"`
			} `json:"logId"`
			KindVersion struct {
				Kind    string `json:"kind"`
				Version string `json:"version"`
			} `json:"kindVersion"`
			IntegratedTime   json.Number `json:"integratedTime"`
			InclusionPromise *struct {
				SignedEntryTimestamp []byte `json:"signedEntryTimestamp"`
			} `json:"inclusionPromise"`
			CanonicalizedBody []byte `json:"canonicalizedBody"`
		} `json:"tlogEntries"`
	} `json:"verificationMaterial"`
	MessageSignature *struct {
		MessageDigest struct {
			Algorithm string `json:"algorithm"`
			Digest    []byte `json:"digest"`
		} `json:"messageDigest"`
		Signature []byte `json:"signature"`
	} `json:"messageSignature"`
	DSSEEnvelope *struct {
		Payload     []byte `json:"payload"`
		PayloadType string `json:"payloadType"`
		Signatures  []struct {
			Sig []byte `json:"sig"`
		} `json:"signatures"`
	} `json:"dsseEnvelope"`
}

// VerifyBundle verifies a Sigstore bundle signing the artifact with the
// sha256 digestHex (an image's manifest digest): a DSSE envelope with an
// in-toto statement naming it (cosign 3) or a message signature of it.
// Keyless: the certificate must be one of ids, and the bundle must carry a
// Rekor entry with its signed entry timestamp. With a key (publicKey),
// one of keys must have signed; a Rekor entry is then checked when there
// is one.
func (tr *TrustedRoot) VerifyBundle(raw []byte, digestHex string, ids []Identity, keys []Key) (*Result, error) {
	var b bundleJSON
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("bundle: %w", err)
	}
	if !strings.HasPrefix(b.MediaType, BundleMediaType) {
		return nil, fmt.Errorf("bundle: media type %q", b.MediaType)
	}
	vm := b.VerificationMaterial
	var leaf *x509.Certificate
	switch {
	case vm.Certificate != nil:
		leaf, _ = x509.ParseCertificate(vm.Certificate.RawBytes)
	case vm.X509CertificateChain != nil && len(vm.X509CertificateChain.Certificates) > 0:
		leaf, _ = x509.ParseCertificate(vm.X509CertificateChain.Certificates[0].RawBytes)
	}
	if leaf == nil && vm.PublicKey == nil {
		return nil, errors.New("bundle: no certificate or key")
	}

	// What was signed, and the signature.
	var msg, sig []byte
	var dsse bool
	switch {
	case b.DSSEEnvelope != nil && len(b.DSSEEnvelope.Signatures) == 1:
		e := b.DSSEEnvelope
		if e.PayloadType != "application/vnd.in-toto+json" {
			return nil, fmt.Errorf("bundle: payload type %q", e.PayloadType)
		}
		var st struct {
			Subject []struct {
				Digest map[string]string `json:"digest"`
			} `json:"subject"`
		}
		if err := json.Unmarshal(e.Payload, &st); err != nil {
			return nil, fmt.Errorf("bundle: statement: %w", err)
		}
		found := false
		for _, s := range st.Subject {
			found = found || strings.EqualFold(s.Digest["sha256"], digestHex)
		}
		if !found {
			return nil, errors.New("bundle: the statement does not name this image")
		}
		msg, sig, dsse = pae(e.PayloadType, e.Payload), e.Signatures[0].Sig, true
	case b.MessageSignature != nil:
		m := b.MessageSignature
		if m.MessageDigest.Algorithm != "SHA2_256" || hex.EncodeToString(m.MessageDigest.Digest) != strings.ToLower(digestHex) {
			return nil, errors.New("bundle: the message digest is not this image's")
		}
		msg, sig = nil, m.Signature
	default:
		return nil, errors.New("bundle: no DSSE envelope with one signature or message signature")
	}
	verify := func(pub crypto.PublicKey) bool {
		if msg != nil {
			return verifyBytes(pub, msg, sig)
		}
		d, _ := hex.DecodeString(digestHex) // a signature of the digest itself
		k, ok := pub.(*ecdsa.PublicKey)
		return ok && ecdsa.VerifyASN1(k, d, sig)
	}

	res := &Result{}
	var signerKey crypto.PublicKey
	if leaf != nil {
		signerKey = leaf.PublicKey
		if !verify(leaf.PublicKey) {
			return nil, errors.New("bundle: the signature does not verify with its certificate")
		}
	} else {
		for _, k := range keys {
			if verify(k.Pub) {
				res.Key, signerKey = k.Name, k.Pub
				break
			}
		}
		if res.Key == "" {
			return nil, errors.New("bundle: not signed by a trusted key")
		}
	}

	// The transparency log entry.
	if len(vm.TlogEntries) == 0 {
		if leaf != nil {
			return nil, errors.New("bundle: no transparency log entry")
		}
		return res, nil
	}
	e := vm.TlogEntries[0]
	if e.InclusionPromise == nil {
		if leaf != nil {
			return nil, errors.New("bundle: the log entry has no signed entry timestamp (Rekor v2 entries are not supported yet)")
		}
		return res, nil
	}
	it, err1 := e.IntegratedTime.Int64()
	idx, err2 := e.LogIndex.Int64()
	if err1 != nil || err2 != nil {
		return nil, errors.New("bundle: bad log entry")
	}
	if err := tr.verifySET(e.InclusionPromise.SignedEntryTimestamp, base64.StdEncoding.EncodeToString(e.CanonicalizedBody), it, idx, e.LogID.KeyID); err != nil {
		return nil, err
	}
	if dsse {
		if err := checkDSSEBody(e.CanonicalizedBody, b.DSSEEnvelope.Payload, sig, leaf, signerKey); err != nil {
			return nil, err
		}
	} else if err := checkHashedBody(e.CanonicalizedBody, sig, digestHex, leaf, signerKey); err != nil {
		return nil, err
	}
	res.Time, res.LogIndex = time.Unix(it, 0).UTC(), idx
	if leaf != nil {
		var err error
		if res.Issuer, res.Subject, err = tr.verifyCert(leaf, time.Unix(it, 0), ids); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// checkDSSEBody binds a dsse log entry to the envelope's payload and
// signature.
func checkDSSEBody(body, payload, sig []byte, leaf *x509.Certificate, pub crypto.PublicKey) error {
	var b rekorBody
	if err := json.Unmarshal(body, &b); err != nil {
		return fmt.Errorf("log entry body: %w", err)
	}
	if b.Kind != "dsse" {
		return fmt.Errorf("log entry of kind %q", b.Kind)
	}
	sum := sha256.Sum256(payload)
	if !strings.EqualFold(b.Spec.PayloadHash.Value, hex.EncodeToString(sum[:])) {
		return errors.New("log entry is for another payload")
	}
	for _, s := range b.Spec.Signatures {
		if sameB64(s.Signature, base64.StdEncoding.EncodeToString(sig)) && sameKeyMaterial(s.Verifier, leaf, pub) {
			return nil
		}
	}
	return errors.New("log entry is for another signature or signer")
}

// pae is DSSE's pre-authentication encoding, what its signatures sign.
func pae(typ string, payload []byte) []byte {
	return []byte("DSSEv1 " + strconv.Itoa(len(typ)) + " " + typ + " " + strconv.Itoa(len(payload)) + " " + string(payload))
}

func parseDER(der []byte) (*x509.Certificate, error) { return x509.ParseCertificate(der) }

// Describe lists the certificate authorities (subject and validity) and
// the logs (URL) the trust root has.
func (tr *TrustedRoot) Describe() (cas, logs []string) {
	span := func(v validity) string {
		s := v.Start.Format(time.DateOnly) + " to "
		if v.End.IsZero() {
			return s + "now"
		}
		return s + v.End.Format(time.DateOnly)
	}
	for _, c := range tr.CAs {
		root := c.certs[len(c.certs)-1]
		cas = append(cas, fmt.Sprintf("%s (%s)", root.Subject.CommonName+", "+strings.Join(root.Subject.Organization, " "), span(c.valid)))
	}
	for _, l := range tr.Tlogs {
		logs = append(logs, fmt.Sprintf("%s (%s)", l.url, span(l.valid)))
	}
	return cas, logs
}
