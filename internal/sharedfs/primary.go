package sharedfs

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Primary finds the primary of the two Postgres servers and connects to it
// over TLS, checked against the component's own CA. Patroni's API on each
// server says which one it is.
type Primary struct {
	// CA is read for each connection, so a new CA needs no restart.
	CA func() []byte
	// Changed is told the servers' addresses when Patroni has others than
	// Servers was given (one was replaced).
	Changed func(servers []string)

	PGPort, APIPort string // default 5432, 8008
	Every           time.Duration

	mu      sync.Mutex
	servers []string
	cur     string
	bad     int
	conns   map[net.Conn]string
}

// NewPrimary: servers are IP addresses, ca returns PEM certificates.
func NewPrimary(servers []string, ca func() []byte) *Primary {
	var l []string // each once: two that say "primary" are a change under way
	for _, h := range servers {
		if !slices.Contains(l, h) {
			l = append(l, h)
		}
	}
	return &Primary{CA: ca, PGPort: "5432", APIPort: "8008", Every: time.Second, servers: l, conns: map[net.Conn]string{}}
}

func (p *Primary) tls(host string) *tls.Config {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(p.CA())
	return &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12}
}

// Await waits until a primary is known.
func (p *Primary) Await(ctx context.Context) error {
	for p.Address() == "" {
		select {
		case <-ctx.Done():
			return errNoPrimary
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// Address of the primary ("" while there is none).
func (p *Primary) Address() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

// Servers are the addresses known now.
func (p *Primary) Servers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.servers)
}

// Member is a database server as Patroni sees it.
type Member struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Role string `json:"role"` // leader, sync_standby, replica, ...
	// State: running (the primary), streaming (a standby that follows),
	// or what is wrong.
	State string `json:"state"`
	Lag   any    `json:"lag,omitempty"` // bytes, or "unknown"
}

// Members asks the primary's Patroni for the servers.
func (p *Primary) Members(ctx context.Context) ([]Member, error) {
	host := p.Address()
	if host == "" {
		return nil, errNoPrimary
	}
	var c struct{ Members []Member }
	if !p.get(ctx, host, "/cluster", &c) {
		return nil, errors.New("Patroni on " + host + " does not answer")
	}
	return c.Members, nil
}

// ErrNotStandby: a server cannot become the primary now.
var ErrNotStandby = errors.New("not a standby that has every change")

// SwitchTo makes the named standby the primary: Patroni stops the old one
// cleanly first, so nothing committed is lost. cert is one of the component's
// CA, which Patroni asks for before it changes anything. It answers once the
// new primary is there; nothing to do when it is that already.
func (p *Primary) SwitchTo(ctx context.Context, name string, cert tls.Certificate) error {
	members, err := p.Members(ctx)
	if err != nil {
		return err
	}
	var leader, to Member
	for _, m := range members {
		if m.Role == "leader" {
			leader = m
		}
		if m.Name == name {
			to = m
		}
	}
	switch {
	case leader.Name == "":
		return errNoPrimary
	case leader.Name == name:
		return nil
	case to.Role != "sync_standby" || to.State != "streaming":
		return fmt.Errorf("%s is %w", name, ErrNotStandby)
	}
	body, _ := json.Marshal(map[string]string{"leader": leader.Name, "candidate": name})
	cf := p.tls(leader.Host)
	cf.Certificates = []tls.Certificate{cert}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+net.JoinHostPort(leader.Host, p.APIPort)+"/switchover", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Transport{DisableKeepAlives: true, TLSClientConfig: cf}).RoundTrip(req)
	if err != nil {
		return fmt.Errorf("Patroni on %s: %w", leader.Host, err)
	}
	defer res.Body.Close()
	if text, _ := io.ReadAll(io.LimitReader(res.Body, 500)); res.StatusCode != 200 {
		return fmt.Errorf("Patroni on %s: %s", leader.Host, cmp.Or(strings.TrimSpace(string(text)), res.Status))
	}
	for p.Address() != to.Host {
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s took over, but does not answer as the primary yet", name)
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil
}

var errNoPrimary = errors.New("no primary database server")

// Run follows the primary until ctx ends.
func (p *Primary) Run(ctx context.Context) {
	for {
		p.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.Every):
		}
	}
}

func (p *Primary) get(ctx context.Context, host, path string, into any) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: p.tls(host)}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+net.JoinHostPort(host, p.APIPort)+path, nil)
	if err != nil {
		return false
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	return into == nil || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into) == nil
}

func (p *Primary) look(ctx context.Context) {
	p.mu.Lock()
	servers := slices.Clone(p.servers)
	p.mu.Unlock()
	yes := make([]bool, len(servers))
	var wg sync.WaitGroup
	for i, h := range servers {
		wg.Go(func() { yes[i] = p.get(ctx, h, "/primary", nil) })
	}
	wg.Wait()
	now, n := "", 0
	for i, h := range servers {
		if yes[i] {
			now = h
			n++
		}
	}
	if n > 1 { // a change just now: ask again
		now = ""
	}
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	if now == "" {
		// Its API may be slow for a moment while its Postgres is fine.
		if p.bad++; p.bad < 3 {
			p.mu.Unlock()
			return
		}
	} else {
		p.bad = 0
	}
	if now != p.cur {
		slog.Info("shared storage: primary database server", "was", p.cur, "is", now)
		p.cur = now
		for c, h := range p.conns {
			if h != now { // JuiceFS would wait on them for minutes
				c.Close()
			}
		}
	}
	p.mu.Unlock()
	if now != "" {
		p.learn(ctx, now)
	}
}

// learn takes the servers' addresses from Patroni: a replaced server has
// another one. A primary that is alone keeps the old ones, too.
func (p *Primary) learn(ctx context.Context, primary string) {
	var c struct {
		Members []struct{ Host string }
	}
	if !p.get(ctx, primary, "/cluster", &c) || len(c.Members) < 2 {
		return
	}
	var l []string
	for _, m := range c.Members {
		if net.ParseIP(m.Host) == nil {
			return
		}
		l = append(l, m.Host)
	}
	slices.Sort(l)
	l = slices.Compact(l)
	p.mu.Lock()
	old := slices.Sorted(slices.Values(p.servers))
	same := slices.Equal(l, old)
	p.servers = l
	p.mu.Unlock()
	if !same && p.Changed != nil {
		p.Changed(l)
	}
}

type tracked struct {
	net.Conn
	p *Primary
}

func (t *tracked) Close() error {
	t.p.mu.Lock()
	delete(t.p.conns, t.Conn)
	t.p.mu.Unlock()
	return t.Conn.Close()
}

// Dial connects to the primary's Postgres. The connection is encrypted
// already: the Postgres client on it speaks without TLS. It is closed when
// the server is not the primary any more.
func (p *Primary) Dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	host := p.Address()
	if host == "" {
		return nil, errNoPrimary
	}
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, p.PGPort))
	if err != nil {
		return nil, err
	}
	end, _ := ctx.Deadline()
	c.SetDeadline(end)
	_, err = c.Write([]byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f}) // SSLRequest
	a := make([]byte, 1)
	if err == nil {
		_, err = io.ReadFull(c, a)
	}
	if err == nil && a[0] != 'S' {
		err = errors.New("the database server offers no TLS")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	t := tls.Client(c, p.tls(host))
	if err := t.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != host {
		c.Close()
		return nil, errors.New("the primary database server changed")
	}
	p.conns[t] = host
	return &tracked{t, p}, nil
}
