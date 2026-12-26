package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/cptrace"
)

// NomadClient is the HTTP client for the Nomad API client: Nomad's own
// defaults (a unix socket address dialed as http://127.0.0.1, HTTP/1,
// TLS from cfg), with spans for its requests. Nomad's client needs an
// *http.Transport (websockets take its dialer), so the spans come from a
// registered protocol handler on that transport that sends the request
// through a clone of it. It sets cfg.HttpClient.
func NomadClient(cfg *api.Config) error {
	u, err := url.Parse(cfg.Address)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", cfg.Address, err)
	}
	var base *http.Transport
	if u.Scheme == "unix" {
		sock := u.EscapedPath()
		base = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}
		cfg.Address = "http://127.0.0.1"
	} else {
		base = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
			MaxIdleConnsPerHost:   runtime.GOMAXPROCS(0) + 1,
		}
	}
	base.TLSHandshakeTimeout = 10 * time.Second
	base.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	base.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{} // HTTP/1, as Nomad's client
	hc := &http.Client{Transport: base}
	if u.Scheme != "unix" {
		if err := api.ConfigureTLS(hc, cfg.TLSConfig); err != nil {
			return err
		}
	}
	rt := &cptrace.Transport{Base: base.Clone(), Tracer: cptrace.Default, Name: func(r *http.Request) (string, []cptrace.Attr) {
		route := cptrace.NomadRoute(r.URL.Path)
		return r.Method + " " + route, []cptrace.Attr{{Key: "http.request.method", Value: r.Method}, {Key: "url.template", Value: route}, {Key: "peer.service", Value: "nomad"}}
	}}
	base.RegisterProtocol("http", rt)
	base.RegisterProtocol("https", rt)
	cfg.HttpClient = hc
	return nil
}
