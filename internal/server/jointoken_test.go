package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/dotest"
	"github.com/pipozzz/flotila/internal/store"
)

func joinKey(t *testing.T) (string, *ecdsa.PublicKey) {
	t.Helper()
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), &priv.PublicKey
}

// verifyES256 checks a JWS ES256 signature (r || s, 32 bytes each).
func verifyES256(pub *ecdsa.PublicKey, signed string, sig []byte) bool {
	if len(sig) != 64 {
		return false
	}
	h := sha256.Sum256([]byte(signed))
	return ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

// checkJoinJWT verifies a join JWT the way Nomad's JWT auth method does
// (signature with the public key, iss, aud, exp) and returns its claims.
func checkJoinJWT(t *testing.T, jwt string, pub *ecdsa.PublicKey, now time.Time) map[string]any {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("not a compact JWT: %q", jwt)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !verifyES256(pub, parts[0]+"."+parts[1], sig) {
		t.Fatalf("signature: %v", err)
	}
	var hdr, claims map[string]any
	h, _ := base64.RawURLEncoding.DecodeString(parts[0])
	c, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if json.Unmarshal(h, &hdr) != nil || json.Unmarshal(c, &claims) != nil {
		t.Fatalf("header/claims: %s %s", h, c)
	}
	if hdr["alg"] != "ES256" || claims["iss"] != joinIssuer || claims["aud"] != joinAudience || claims["jti"] == "" {
		t.Fatalf("header %v claims %v", hdr, claims)
	}
	exp := int64(claims["exp"].(float64))
	if nbf := int64(claims["nbf"].(float64)); nbf > now.Unix() || exp <= now.Unix() {
		t.Fatalf("not valid now: nbf %d exp %d now %d", nbf, exp, now.Unix())
	}
	return claims
}

func TestJoinCredential(t *testing.T) {
	keyPEM, pub := joinKey(t)
	now := time.Now()
	tok, exp, err := joinCredential(store.JoinSettings{Key: keyPEM, Token: "00000000-1111-2222-3333-444444444444"}, "web-abc123", 30*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tok, "00000000") {
		t.Fatal("the long-lived token is used although a key exists")
	}
	claims := checkJoinJWT(t, tok, pub, now)
	if claims["sub"] != "web-abc123" || int64(claims["exp"].(float64)) != exp.Unix() || exp.Sub(now) > 30*time.Minute || exp.Sub(now) < 29*time.Minute {
		t.Fatalf("claims %v exp %v", claims, exp)
	}
	// Each one is distinct (jti), even for the same name.
	tok2, _, _ := joinCredential(store.JoinSettings{Key: keyPEM}, "web-abc123", 30*time.Minute, now)
	if tok2 == tok {
		t.Fatal("two credentials are equal")
	}
	// Another key does not verify it.
	_, other := joinKey(t)
	if parts := strings.Split(tok, "."); func() bool {
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		return verifyES256(other, parts[0]+"."+parts[1], sig)
	}() {
		t.Fatal("verified with another key")
	}

	// A cluster not migrated yet: the stored token, no expiry.
	tok, exp, err = joinCredential(store.JoinSettings{Token: "00000000-1111-2222-3333-444444444444"}, "x", time.Hour, now)
	if err != nil || tok != "00000000-1111-2222-3333-444444444444" || !exp.IsZero() {
		t.Fatalf("legacy: %q %v %v", tok, exp, err)
	}

	// Broken keys say what to do, and never echo the key.
	_, ed, _ := ed25519.GenerateKey(rand.Reader) // Nomad's JWT auth method cannot read Ed25519 keys
	edDER, _ := x509.MarshalPKCS8PrivateKey(ed)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	p384DER, _ := x509.MarshalPKCS8PrivateKey(p384)
	for _, bad := range []string{"not pem", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("junk")})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: edDER})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p384DER}))} {
		_, _, err := joinCredential(store.JoinSettings{Key: bad}, "x", time.Hour, now)
		if err == nil || !strings.Contains(err.Error(), "run bootstrap.sh again") || strings.Contains(err.Error(), bad) {
			t.Fatalf("bad key %q: %v", bad, err)
		}
	}
}

// fakeJoinNomad answers what addNode asks Nomad: the join settings, the
// leader and introduction tokens (recording their TTLs).
func fakeJoinNomad(t *testing.T, items map[string]string, ttls *[]time.Duration) *api.Client {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/var/" + store.ClusterJoinPath:
			if items == nil {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(api.Variable{Path: store.ClusterJoinPath, Items: items})
		case "/v1/status/leader":
			json.NewEncoder(w).Encode("10.0.0.2:4647")
		case "/v1/acl/identity/client-introduction-token":
			var req api.ACLIdentityClientIntroductionTokenRequest
			json.NewDecoder(r.Body).Decode(&req)
			*ttls = append(*ttls, req.TTL)
			json.NewEncoder(w).Encode(api.ACLIdentityClientIntroductionTokenResponse{JWT: "eyJintro.for." + req.NodeName})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAddNodeJoinToken(t *testing.T) {
	keyPEM, pub := joinKey(t)
	jwtArg := regexp.MustCompile(`--join-token '([A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)'`)

	// DigitalOcean (the fake API) and Hetzner (a fake POST /servers): the
	// user data carries a JWT for the new server only, never the key.
	f := dotest.New()
	doSrv := httptest.NewServer(f)
	defer doSrv.Close()
	oldDO := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = doSrv.URL + "/v2"
	defer func() { autoscale.DigitalOceanEndpoint = oldDO }()
	var hzUserData string
	hzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		hzUserData, _ = b["user_data"].(string)
		w.Write([]byte(`{"server":{"id":42,"name":"web-abc","status":"initializing","server_type":{"name":"cpx32"},"created":"2026-12-10T10:00:00Z"}}`))
	}))
	defer hzSrv.Close()
	oldHz := autoscale.HetznerEndpoint
	autoscale.HetznerEndpoint = hzSrv.URL
	defer func() { autoscale.HetznerEndpoint = oldHz }()

	clouds := map[string]struct {
		c        cloud
		userData func() string
	}{
		"digitalocean": {doCloud{&autoscale.DigitalOcean{Token: "tok"}, autoscale.DOTemplate{Sizes: []string{"s-4vcpu-8gb"}, Region: "fra1", Image: "ubuntu-24-04-x64", VPC: dotest.VPCFra1}},
			func() string { d := f.Droplets(); return d[len(d)-1].UserData }},
		"hetzner": {hetznerCloud{&autoscale.Hetzner{Token: "tok"}, autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "7"}},
			func() string { return hzUserData }},
	}
	for provider, cl := range clouds {
		var ttls []time.Duration
		s := &Server{}
		s.nomad = fakeJoinNomad(t, map[string]string{"jwt_key": keyPEM, "pin": "sha256//x", "script": "https://example.com/bootstrap.sh"}, &ttls)
		s.store = store.New(s.nomad)
		g := &store.ScalingGroup{Name: "web", NodePool: "batch"}
		name, err := s.addNode(context.Background(), g, cl.c)
		if err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
		ud := cl.userData()
		m := jwtArg.FindStringSubmatch(ud)
		if m == nil || strings.Contains(ud, "PRIVATE KEY") || !strings.Contains(ud, "--intro-token 'eyJintro.for."+name+"'") ||
			!strings.Contains(ud, "--join 10.0.0.2") || !strings.Contains(ud, "--node-pool 'batch'") {
			t.Fatalf("%s: user data:\n%s", provider, ud)
		}
		claims := checkJoinJWT(t, m[1], pub, time.Now())
		// The JWT lives exactly as long as the introduction token: until
		// the server is deleted for not joining (+10 minutes).
		left := time.Until(time.Unix(int64(claims["exp"].(float64)), 0))
		if claims["sub"] != name || len(ttls) != 1 || ttls[0] != joinTimeout+10*time.Minute || left > ttls[0] || left < ttls[0]-time.Minute {
			t.Fatalf("%s: claims %v, intro TTLs %v, left %v", provider, claims, ttls, left)
		}
	}

	// Not migrated yet: the long-lived token, as before.
	var ttls []time.Duration
	s := &Server{}
	s.nomad = fakeJoinNomad(t, map[string]string{"join_token": "00000000-1111-2222-3333-444444444444", "pin": "sha256//x", "script": "https://example.com/bootstrap.sh"}, &ttls)
	s.store = store.New(s.nomad)
	if _, err := s.addNode(context.Background(), &store.ScalingGroup{Name: "web", NodePool: "default"}, clouds["hetzner"].c); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hzUserData, "--join-token '00000000-1111-2222-3333-444444444444'") {
		t.Fatalf("legacy user data:\n%s", hzUserData)
	}
	// No join settings: a clear error, no server.
	s.nomad = fakeJoinNomad(t, nil, &ttls)
	s.store = store.New(s.nomad)
	hzUserData = ""
	if _, err := s.addNode(context.Background(), &store.ScalingGroup{Name: "web"}, clouds["hetzner"].c); err == nil || !strings.Contains(err.Error(), "no join settings") || hzUserData != "" {
		t.Fatalf("without settings: %v", err)
	}
}
