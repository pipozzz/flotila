package sharedfs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

type ca struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newCA() ca {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: random()}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	c, _ = x509.ParseCertificate(der)
	return ca{c, k}
}
func (c ca) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw})
}
func (c ca) server(ip string) *tls.Config {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP(ip)}}, c.cert, &k.PublicKey, c.key)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: k}}}
}

func TestPrimary(t *testing.T) {
	good, evil := newCA(), newCA()
	var primary atomic.Bool
	primary.Store(true)
	members := atomic.Value{}
	members.Store(`{"members":[{"host":"127.0.0.1"}]}`)
	api := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cluster" {
			io.WriteString(w, members.Load().(string))
		} else if !primary.Load() {
			w.WriteHeader(503)
		}
	}))
	api.TLS = good.server("127.0.0.1")
	api.StartTLS()
	defer api.Close()
	pg, _ := net.Listen("tcp", "127.0.0.1:0")
	defer pg.Close()
	var plain, wrong atomic.Bool
	go func() { // the start of the Postgres protocol, then an echo
		for {
			c, err := pg.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.ReadFull(c, make([]byte, 8))
				if plain.Load() {
					c.Write([]byte("N"))
					return
				}
				c.Write([]byte("S"))
				cf := good.server("127.0.0.1")
				if wrong.Load() {
					cf = evil.server("127.0.0.1")
				}
				s := tls.Server(c, cf)
				io.Copy(s, s)
			}()
		}
	}()
	trust := atomic.Value{}
	trust.Store(good.pem())
	p := NewPrimary([]string{"127.0.0.1", "127.0.0.1"}, func() []byte { return trust.Load().([]byte) })
	_, p.PGPort, _ = net.SplitHostPort(pg.Addr().String())
	_, p.APIPort, _ = net.SplitHostPort(api.Listener.Addr().String())
	var told []string
	p.Changed = func(l []string) { told = l }

	ctx := t.Context()
	if _, err := p.Dial(ctx); err == nil {
		t.Fatal("connected without a primary")
	}
	p.look(ctx)
	if p.Address() != "127.0.0.1" || told != nil {
		t.Fatal(p.Address(), told)
	}
	c, err := p.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("hi"))
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hi" {
		t.Fatal(string(b), err)
	}
	for name, f := range map[string]*atomic.Bool{"no TLS": &plain, "another CA": &wrong} {
		f.Store(true)
		if _, err := p.Dial(ctx); err == nil {
			t.Error("connected to a server with", name)
		}
		f.Store(false)
	}

	// One slow answer changes nothing; three do, and end the connections.
	primary.Store(false)
	p.look(ctx)
	p.look(ctx)
	if p.Address() == "" {
		t.Fatal("given up too early")
	}
	p.look(ctx)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(b); p.Address() != "" || err == nil {
		t.Fatal("still connected to the old primary")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the connection was left open")
	}

	primary.Store(true)
	members.Store(`{"members":[{"host":"127.0.0.9"},{"host":"127.0.0.1"}]}`)
	p.look(ctx)
	if !slices.Equal(told, []string{"127.0.0.1", "127.0.0.9"}) {
		t.Fatal("a replaced server was not learnt:", told)
	}
	trust.Store(evil.pem())
	if p.get(context.Background(), "127.0.0.1", "/primary", nil) {
		t.Error("the API of a server with another CA was believed")
	}
}
