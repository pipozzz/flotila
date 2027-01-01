package sharedfs

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSwitchTo(t *testing.T) {
	good := newCA()
	leader, standby, fail := "storage-1", "sync_standby", false
	asked := 0
	api := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cluster":
			l := []Member{{Name: "storage-1", Host: "127.0.0.1", Role: standby, State: "streaming"}, {Name: "storage-2", Host: "127.0.0.1", Role: standby, State: "streaming"}}
			for i := range l {
				if l[i].Name == leader {
					l[i].Role, l[i].State = "leader", "running"
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"members": l})
		case "/switchover":
			asked++
			var b struct{ Leader, Candidate string }
			json.NewDecoder(r.Body).Decode(&b)
			if r.Method != "POST" || len(r.TLS.VerifiedChains) == 0 || b.Leader != leader || fail {
				w.WriteHeader(503)
				io.WriteString(w, "Switchover failed")
				return
			}
			leader = b.Candidate
		}
	}))
	api.TLS = good.server("127.0.0.1")
	api.TLS.ClientAuth, api.TLS.ClientCAs = tls.VerifyClientCertIfGiven, x509.NewCertPool()
	api.TLS.ClientCAs.AddCert(good.cert)
	api.StartTLS()
	defer api.Close()
	p := NewPrimary([]string{"127.0.0.1"}, good.pem)
	_, p.APIPort, _ = net.SplitHostPort(api.Listener.Addr().String())
	p.Every = 10 * time.Millisecond
	cert := good.server("127.0.0.1").Certificates[0]
	if err := p.SwitchTo(t.Context(), "storage-2", cert); err == nil {
		t.Fatal("switched without a primary")
	}
	p.look(t.Context())
	if err := p.SwitchTo(t.Context(), "storage-1", cert); err != nil || asked != 0 {
		t.Fatal("the primary already:", err, asked)
	}
	standby = "replica"
	if err := p.SwitchTo(t.Context(), "storage-2", cert); !errors.Is(err, ErrNotStandby) || asked != 0 {
		t.Fatal("a server that may lack changes:", err, asked)
	}
	standby, fail = "sync_standby", true
	if err := p.SwitchTo(t.Context(), "storage-2", cert); err == nil || !strings.Contains(err.Error(), "Switchover failed") {
		t.Fatal(err)
	}
	fail = false
	if err := p.SwitchTo(t.Context(), "storage-2", cert); err != nil || leader != "storage-2" {
		t.Fatal(err, leader)
	}
}
