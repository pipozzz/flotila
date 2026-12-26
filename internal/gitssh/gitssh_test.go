package gitssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/pipozzz/flotila/internal/app"
)

func pkt(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// fakeGit serves git-upload-pack's advertisement for the deploy key only.
func fakeGit(t *testing.T, allowed ssh.PublicKey) (app.SSHRepo, ssh.Signer, *string) {
	t.Helper()
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hk)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(k.Marshal(), allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var gotCmd string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for req := range creqs {
							if req.Type == "exec" {
								gotCmd = string(req.Payload[4:])
								req.Reply(true, nil)
								ch.Write([]byte(pkt(strings.Repeat("a", 40)+" HEAD\x00multi_ack symref=HEAD:refs/heads/main\n") +
									pkt(strings.Repeat("a", 40)+" refs/heads/main\n") +
									pkt(strings.Repeat("b", 40)+" refs/heads/feat/x\n") +
									pkt(strings.Repeat("c", 40)+" refs/tags/v1\n") + "0000"))
								buf := make([]byte, 4)
								ch.Read(buf)
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(port)
	return app.SSHRepo{User: "git", Host: "127.0.0.1", Port: p, Path: "/srv/r.git"}, hostSigner, &gotCmd
}

func dialer(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func TestScanAndListRefs(t *testing.T) {
	priv, pub, err := GenerateKey("flotila deploy key")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(priv, "-----BEGIN OPENSSH PRIVATE KEY-----") || !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " flotila deploy key") {
		t.Fatalf("%q", pub)
	}
	line, fp, err := PublicOf(priv, "flotila deploy key")
	if err != nil || line != pub || !strings.HasPrefix(fp, "SHA256:") {
		t.Fatal(line, fp, err)
	}
	pk, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(pub))
	r, host, cmd := fakeGit(t, pk)
	ctx := context.Background()

	kh, err := ScanHostKey(ctx, dialer, r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(kh, r.KnownHostsName()+" ssh-ed25519 ") {
		t.Fatalf("%q", kh)
	}
	keys, err := app.ParseKnownHosts(kh)
	if err != nil || keys[0].Fingerprint != ssh.FingerprintSHA256(host.PublicKey()) {
		t.Fatal(keys, err)
	}

	refs, err := ListRefs(ctx, dialer, r, priv, kh)
	if err != nil {
		t.Fatal(err)
	}
	if b := Branches(refs); strings.Join(b, ",") != "main,feat/x" {
		t.Fatal(b)
	}
	if *cmd != "git-upload-pack '/srv/r.git'" {
		t.Fatalf("%q", *cmd)
	}

	// Another host key: refused with the key's fingerprint.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os, _ := ssh.NewSignerFromKey(other)
	wrong := r.KnownHostsName() + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(os.PublicKey())))
	_, err = ListRefs(ctx, dialer, r, priv, wrong)
	var he *HostKeyError
	if !errors.As(err, &he) || he.Fingerprint != ssh.FingerprintSHA256(host.PublicKey()) {
		t.Fatalf("%v", err)
	}
	// No pinned key for the host.
	if _, err := ListRefs(ctx, dialer, r, priv, "other ssh-ed25519 "+strings.Fields(wrong)[2]); err == nil {
		t.Fatal("no pinned key accepted")
	}
	// Another deploy key: refused by the server.
	priv2, _, _ := GenerateKey("")
	if _, err := ListRefs(ctx, dialer, r, priv2, kh); err == nil {
		t.Fatal("unknown key accepted")
	}
}
