package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// A proxy tunnel is one TCP connection carried over a websocket: binary
// frames are the bytes either way, a text frame {"error": …} ends it. The
// control plane dials the instance's host port (the address Nomad
// allocated, the same one Consul publishes), so nothing is exposed beyond
// what the cluster network already reaches. `flotila proxy` listens on a
// local port and opens a websocket per accepted connection.

// ProxyIdle closes a tunnel without traffic either way (a variable for
// tests).
var ProxyIdle = 30 * time.Minute

// proxyTarget resolves the instance a tunnel goes to: a database's primary
// (?member=N for another member, ?pool=true for its connection pooler,
// ?management=true for RabbitMQ's management API and UI, ?grpc=true for
// Qdrant's gRPC API, ?native=true for ClickHouse's native protocol; a redpanda broker: its proxy listener) or
// an app's service (?service=, default the first with a port).
func (s *Server) proxyTarget(w http.ResponseWriter, r *http.Request) (job, group, label string, ok bool) {
	name := r.PathValue("name")
	q := r.URL.Query()
	if strings.HasPrefix(r.URL.Path, "/api/addons/") {
		d, okDB := s.loadDB(w, name)
		if !okDB {
			return "", "", "", false
		}
		group, label = app.MemberGroup(d.Primary), "db"
		if m := q.Get("member"); m != "" {
			i, err := strconv.Atoi(m)
			if err != nil || i < 0 || i >= d.Members() {
				httpErr(w, 422, fmt.Errorf("member: 0-%d", d.Members()-1))
				return "", "", "", false
			}
			group = app.MemberGroup(i)
		}
		if q.Get("pool") == "true" {
			if d.Pooler == nil {
				httpErr(w, 422, errors.New("this database has no connection pooler"))
				return "", "", "", false
			}
			group, label = "pool", "pool"
		}
		if q.Get("management") == "true" {
			if d.Kind != "rabbitmq" {
				httpErr(w, 422, errors.New("management: only for rabbitmq"))
				return "", "", "", false
			}
			label = "management"
		}
		if q.Get("grpc") == "true" {
			if d.Kind != "qdrant" {
				httpErr(w, 422, errors.New("grpc: only for qdrant"))
				return "", "", "", false
			}
			label = "grpc"
		}
		if q.Get("native") == "true" {
			if d.Kind != "clickhouse" {
				httpErr(w, 422, errors.New("native: only for clickhouse"))
				return "", "", "", false
			}
			label = "native"
		}
		if d.Kind == "redpanda" && label == "db" {
			// The listener that advertises 127.0.0.1:9092, the tunnel's
			// local end: Kafka clients connect to the address the broker
			// advertises, not the one they bootstrapped from.
			label = "proxy"
		}
		return name, group, label, true
	}
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return "", "", "", false
	} else if err != nil {
		httpErr(w, 500, err)
		return "", "", "", false
	}
	want := q.Get("service")
	i := slices.IndexFunc(a.Services, func(sv app.Service) bool { return sv.Port > 0 && (want == "" || sv.Name == want) })
	if i < 0 {
		if want != "" && slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Name == want }) {
			httpErr(w, 422, fmt.Errorf("service %s has no port", want))
		} else if want != "" {
			httpErr(w, 404, fmt.Errorf("no service %s", want))
		} else {
			httpErr(w, 422, errors.New("no service of this app listens on a port"))
		}
		return "", "", "", false
	}
	return name, a.Services[i].Name, "http", true
}

// allocAddr is the host address of a running allocation's port label in
// group (alloc: an ID prefix to pick one instance).
func (s *Server) allocAddr(job, group, label, alloc string) (string, string, error) {
	stubs, _, err := s.nomad.Jobs().Allocations(job, false, store.Stale)
	if err != nil {
		return "", "", err
	}
	for _, st := range stubs {
		if st.TaskGroup != group || st.ClientStatus != "running" || (alloc != "" && !strings.HasPrefix(st.ID, alloc)) {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(st.ID, store.Stale)
		if err != nil {
			return "", "", err
		}
		if addr := portAddr(al, label); addr != "" {
			return addr, al.ID, nil
		}
	}
	if alloc != "" {
		return "", "", fmt.Errorf("instance %s of %s is not running", alloc, group)
	}
	return "", "", fmt.Errorf("no running instance of %s", group)
}

func portAddr(al *api.Allocation, label string) string {
	if al.AllocatedResources == nil {
		return ""
	}
	for _, p := range al.AllocatedResources.Shared.Ports {
		if p.Label == label && p.Value > 0 {
			return net.JoinHostPort(p.HostIP, strconv.Itoa(p.Value))
		}
	}
	return ""
}

func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	job, group, label, ok := s.proxyTarget(w, r)
	if !ok {
		return
	}
	if !isWebsocket(r) {
		httpErr(w, 400, errors.New("a proxy is a websocket: use `flotila proxy`"))
		return
	}
	r, ok = s.gateSession(w, r, "a proxy tunnel")
	if !ok {
		return
	}
	addr, allocID, err := s.allocAddr(job, group, label, r.URL.Query().Get("alloc"))
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	tcp, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("connect to %s: %w", group, err))
		return
	}
	defer tcp.Close()
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	id := who(r)
	start := time.Now()
	slog.Info("audit", "user", id.Name, "via", id.Via, "method", "PROXY", "path", r.URL.Path, "alloc", allocID[:8], "group", group)
	s.audit(id.Name, "PROXY", r, http.StatusSwitchingProtocols, fmt.Sprintf("tunnel to %s in allocation %s", group, allocID[:8])+sessionNote(r))

	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var wmu sync.Mutex
	send := func(typ int, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		return conn.WriteMessage(typ, b)
	}
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }
	var up, down atomic.Int64

	// websocket → TCP
	conn.SetReadLimit(1 << 20)
	go func() {
		defer stop()
		for {
			typ, b, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if typ != websocket.BinaryMessage {
				continue
			}
			last.Store(time.Now().UnixNano())
			if _, err := tcp.Write(b); err != nil {
				return
			}
			up.Add(int64(len(b)))
		}
	}()
	// TCP → websocket
	go func() {
		defer stop()
		buf := make([]byte, 32<<10)
		for {
			n, err := tcp.Read(buf)
			if n > 0 {
				last.Store(time.Now().UnixNano())
				if send(websocket.BinaryMessage, buf[:n]) != nil {
					return
				}
				down.Add(int64(n))
			}
			if err != nil {
				return
			}
		}
	}()
	tick := time.NewTicker(30 * time.Second)
	if ProxyIdle < time.Minute {
		tick.Reset(ProxyIdle / 4)
	}
	defer tick.Stop()
	reason := "closed"
loop:
	for {
		select {
		case <-done:
			break loop
		case <-r.Context().Done():
			break loop
		case <-tick.C:
			if time.Since(time.Unix(0, last.Load())) > ProxyIdle {
				reason = "idle"
				b := fmt.Appendf(nil, `{"error":"closed after %s without traffic"}`, ProxyIdle)
				send(websocket.TextMessage, b)
				break loop
			}
			wmu.Lock()
			conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
			wmu.Unlock()
		}
	}
	slog.Info("proxy closed", "user", id.Name, "path", r.URL.Path, "group", group, "why", reason,
		"took", time.Since(start).Round(time.Second), "bytes_up", up.Load(), "bytes_down", down.Load())
}
