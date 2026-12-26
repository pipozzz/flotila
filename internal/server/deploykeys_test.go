package server

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// sshHost presents a host key and refuses everyone.
func sshHost(t *testing.T) (port int, fp func() string, swap func()) {
	t.Helper()
	newSigner := func() ssh.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		s, _ := ssh.NewSignerFromKey(k)
		return s
	}
	var mu sync.Mutex // the accept loop reads cur while the test rotates it
	cur := newSigner()
	signer := func() ssh.Signer { mu.Lock(); defer mu.Unlock(); return cur }
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, net.ErrClosed }}
			cfg.AddHostKey(signer())
			go func() { ssh.NewServerConn(c, cfg); c.Close() }()
		}
	}()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	port, _ = strconv.Atoi(p)
	return port, func() string { return ssh.FingerprintSHA256(signer().PublicKey()) }, func() { k := newSigner(); mu.Lock(); cur = k; mu.Unlock() }
}

func TestDeployKeys(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	old := gitSSHDial
	gitSSHDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	defer func() { gitSSHDial = old }()
	port, fp, swap := sshHost(t)

	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web",
		Source:   &app.GitSource{Repo: "ssh://git@127.0.0.1:" + strconv.Itoa(port) + "/acme/web.git"},
		Services: []app.Service{{Name: "web", Port: 3000}}}
	a.Defaults()
	path := render.BuildSecretsPath(a.ID)

	// A save makes the key once; a build secret sync keeps it.
	if err := s.syncDeployKey(a); err != nil {
		t.Fatal(err)
	}
	v1, err := s.deployKeyOf(a)
	if err != nil || !strings.HasPrefix(v1.PublicKey, "ssh-ed25519 ") || v1.Pinned != "" || v1.Host != "[127.0.0.1]:"+strconv.Itoa(port) {
		t.Fatalf("%+v %v", v1, err)
	}
	s.syncDeployKey(a)
	if err := s.syncBuildSecrets(a); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.deployKeyOf(a); v.PublicKey != v1.PublicKey {
		t.Fatal("key changed on a save")
	}
	// The answer never carries the private key.
	b, _ := json.Marshal(v1)
	if strings.Contains(string(b), "PRIVATE") {
		t.Fatal("private key in the answer")
	}
	cur, _ := s.store.GetVar(render.SystemNamespace, path)
	if !strings.Contains(cur[render.SSHKeyItem], "OPENSSH PRIVATE KEY") {
		t.Fatal("no private key in the build group's variable")
	}

	// The first fetch pins the host key; later ones keep it.
	if _, err := s.pinHostKey(context.Background(), a, false); err != nil {
		t.Fatal(err)
	}
	v, _ := s.deployKeyOf(a)
	if v.Pinned != pinnedFirstFetch || len(v.HostKeys) != 1 || v.HostKeys[0].Fingerprint != fp() {
		t.Fatalf("%+v", v)
	}
	first := fp()
	swap()
	s.pinHostKey(context.Background(), a, false)
	if v, _ := s.deployKeyOf(a); v.HostKeys[0].Fingerprint != first {
		t.Fatal("pinned key replaced without force")
	}
	// Pin again on purpose: the new key.
	if _, err := s.pinHostKey(context.Background(), a, true); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.deployKeyOf(a); v.HostKeys[0].Fingerprint != fp() {
		t.Fatal("not pinned again")
	}

	// Given known_hosts win and cannot be re-pinned; taken away, they go.
	a.Source.KnownHosts = "[127.0.0.1]:" + strconv.Itoa(port) + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"
	s.syncDeployKey(a)
	if v, _ := s.deployKeyOf(a); v.Pinned != pinnedGiven {
		t.Fatalf("%+v", v)
	}
	if _, err := s.pinHostKey(context.Background(), a, true); err == nil {
		t.Fatal("re-pinned over source.known_hosts")
	}
	a.Source.KnownHosts = ""
	s.syncDeployKey(a)
	if v, _ := s.deployKeyOf(a); v.Pinned != "" || v.PublicKey != v1.PublicKey {
		t.Fatalf("%+v", v)
	}

	// Rotate through the API (the record from the store).
	if err := s.store.Put(a); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"action":"rotate"}`))
	r.SetPathValue("name", a.ID)
	w := httptest.NewRecorder()
	s.postDeployKey(w, r)
	var got deployKeyView
	json.NewDecoder(w.Body).Decode(&got)
	if w.Code != http.StatusOK || got.PublicKey == "" || got.PublicKey == v1.PublicKey {
		t.Fatalf("%d %+v", w.Code, got)
	}
	r = httptest.NewRequest("POST", "/x", strings.NewReader(`{"action":"x"}`))
	r.SetPathValue("name", a.ID)
	w = httptest.NewRecorder()
	s.postDeployKey(w, r)
	if w.Code != 422 {
		t.Fatal(w.Code)
	}

	// Another source drops every SSH item; build secrets stay.
	a.Source.Repo, a.Source.BuildSecrets, a.Env = "https://github.com/acme/web", []string{"NPM_TOKEN"}, map[string]string{"NPM_TOKEN": "x"}
	s.syncBuildSecrets(a)
	s.syncDeployKey(a)
	cur, _ = s.store.GetVar(render.SystemNamespace, path)
	if len(cur) != 1 || cur["NPM_TOKEN"] != "x" {
		t.Fatalf("%v", cur)
	}
}

func TestBitbucketPush(t *testing.T) {
	ref, after, del := parseBitbucketPush([]byte(`{"push":{"changes":[{"new":{"type":"branch","name":"main","target":{"hash":"0123456789abcdef0123456789abcdef01234567"}},"old":{"type":"branch","name":"main"}}]}}`))
	if ref != "refs/heads/main" || after != "0123456789abcdef0123456789abcdef01234567" || del {
		t.Fatal(ref, after, del)
	}
	ref, _, del = parseBitbucketPush([]byte(`{"push":{"changes":[{"new":null,"old":{"type":"branch","name":"feat/x"}}]}}`))
	if ref != "refs/heads/feat/x" || !del {
		t.Fatal(ref, del)
	}
	if ref, _, _ := parseBitbucketPush([]byte(`{"ref":"refs/heads/main"}`)); ref != "" {
		t.Fatal(ref)
	}
	r := httptest.NewRequest("POST", "/hooks/x", nil)
	body := []byte(`{"push":{}}`)
	r.Header.Set("X-Hub-Signature", "sha256="+hmacHex("s3cret", body))
	if !verifyHook(r, body, "s3cret") || verifyHook(r, body, "other") {
		t.Fatal("bitbucket signature")
	}
}

func hmacHex(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}
