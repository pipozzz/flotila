package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// Default local ports per database kind (the usual ones, so clients need
// no port); apps get 8080.
var proxyPorts = map[string]int{
	"postgres": 5432, "mysql": 3306, "mariadb": 3306, "mongodb": 27017, "redis": 6379, "valkey": 6379,
	"clickhouse": 8123, "libsql": 8080, "meilisearch": 7700, "nats": 4222, "s3": 3900,
	"rabbitmq": 5672, "qdrant": 6333, "redpanda": 9092,
}

// redpandaLocal is the local port a redpanda tunnel must listen on: the
// broker's proxy listener advertises 127.0.0.1:9092, and Kafka clients
// connect to what the broker advertises.
const redpandaLocal = 9092

// cmdProxy: flotila proxy TARGET [-p port] … opens a local port that
// tunnels to a database or an app's service through the control plane.
func cmdProxy(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runProxy(ctx, args, nil)
}

// runProxy serves until ctx ends; ready (tests) gets the local address.
func runProxy(ctx context.Context, args []string, ready func(net.Addr)) error {
	return serveProxy(ctx, args, ready, false)
}

// serveProxy is runProxy; quiet leaves out the hints for a person
// (flotila dev prints its own).
func serveProxy(ctx context.Context, args []string, ready func(net.Addr), quiet bool) error {
	fs := flag.NewFlagSet("proxy", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	port := fs.Int("p", 0, "local port (default: the usual one for the database, 8080 for an app, or a free one when that is busy; 0: a free one)")
	bind := fs.String("bind", "127.0.0.1", "local address to listen on")
	inst := fs.String("i", "", "instance (from status; default any running one)")
	pool := fs.Bool("pool", false, "the database's connection pooler")
	member := fs.Int("member", -1, "a database member (0: the first; default the primary)")
	mgmt := fs.Bool("management", false, "a rabbitmq service's management UI and API (local port 15672)")
	grpc := fs.Bool("grpc", false, "a qdrant service's gRPC API (local port 6334)")
	native := fs.Bool("native", false, "a clickhouse service's native TCP protocol (local port 9000)")
	sf := addSessionFlags(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: flotila proxy <project>/<environment>/<name>[/<service>] [-p port]")
	}
	parts := strings.Split(strings.ReplaceAll(pos[0], "--", "/"), "/")
	if len(parts) != 1 && len(parts) != 3 && len(parts) != 4 {
		return fmt.Errorf("%s: want <project>/<environment>/<name>[/<service>]", pos[0])
	}
	id := parts[0] // an old record: just the name
	if len(parts) > 1 {
		id = strings.Join(parts[:3], "--")
	}
	c, err := newClient()
	if err != nil {
		return err
	}

	// A database or an app?
	q := url.Values{}
	if *inst != "" {
		q.Set("alloc", *inst)
	}
	var path, what string
	def := 8080
	var db struct {
		Kind string `json:"kind"`
		DB   struct {
			Kind string `json:"kind"`
		} `json:"addon"`
	}
	body, code, dbErr := c.do("GET", "/api/addons/"+url.PathEscape(id), nil)
	if dbErr == nil && len(parts) != 4 {
		if err := json.Unmarshal(body, &db); err != nil {
			return err
		}
		if db.DB.Kind != "" { // GET /api/addons/{id} nests the record under "addon"
			db.Kind = db.DB.Kind
		}
		if *pool {
			q.Set("pool", "true")
			def = 6432
		} else if *mgmt {
			q.Set("management", "true")
			def = 15672
		} else if *grpc {
			q.Set("grpc", "true")
			def = 6334
		} else if *native {
			q.Set("native", "true")
			def = 9000
		} else if p, ok := proxyPorts[db.Kind]; ok {
			def = p
		}
		if *member >= 0 {
			q.Set("member", strconv.Itoa(*member))
		}
		path, what = "/api/addons/"+url.PathEscape(id)+"/proxy", db.Kind+" "+pos[0]
	} else {
		if dbErr != nil && code != http.StatusNotFound {
			return dbErr
		}
		if _, _, err := c.do("GET", appPath(id), nil); err != nil {
			return fmt.Errorf("%s: no such database or app (%w)", pos[0], err)
		}
		if len(parts) == 4 {
			q.Set("service", parts[3])
		}
		path, what = appPath(id, "/proxy"), "app "+pos[0]
	}
	kind := "apps"
	if strings.HasPrefix(path, "/api/addons/") {
		kind = "addons"
	}
	if err := c.sessionReady(kind, id, sf); err != nil {
		return err
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	chosen := false
	fs.Visit(func(f *flag.Flag) { chosen = chosen || f.Name == "p" })
	if !chosen {
		*port = def
	}
	kafka := db.Kind == "redpanda" && !*pool && !*mgmt && !*grpc
	if kafka && *port != redpandaLocal {
		return fmt.Errorf("redpanda: the local port must be %d (the broker advertises 127.0.0.1:%d to clients of the proxy)", redpandaLocal, redpandaLocal)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(*bind, strconv.Itoa(*port)))
	if err != nil && kafka {
		return fmt.Errorf("redpanda: local port %d is busy (%w); the broker advertises 127.0.0.1:%d, so the tunnel needs that port", redpandaLocal, err, redpandaLocal)
	}
	if err != nil && !chosen {
		// The usual port is taken (a local database?): any free one.
		ln, err = net.Listen("tcp", net.JoinHostPort(*bind, "0"))
	}
	if err != nil {
		return err
	}
	defer ln.Close()

	// Check the tunnel once before saying it is ready.
	probe, err := c.dialProxy(path)
	if err != nil {
		return err
	}
	probe.Close()
	if !quiet {
		fmt.Fprintf(os.Stderr, "Forwarding %s → %s (Ctrl-C to stop)\n", ln.Addr(), what)
	}
	if db.Kind != "" && !quiet {
		fmt.Fprintf(os.Stderr, "Credentials: the database page, or GET /api/addons/%s/credentials; connect to %s.\n", id, ln.Addr())
	}
	if kafka {
		fmt.Fprintf(os.Stderr, "Kafka clients: bootstrap 127.0.0.1:%d with SASL %s (user app).\n", redpandaLocal, "SCRAM-SHA-256")
	}

	if ready != nil {
		ready(ln.Addr())
	}
	go func() { <-ctx.Done(); ln.Close() }()
	var wg sync.WaitGroup
	for {
		local, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				wg.Wait()
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer local.Close()
			if err := c.tunnel(ctx, path, local); err != nil {
				fmt.Fprintf(os.Stderr, "connection from %s: %v\n", local.RemoteAddr(), err)
			}
		}()
	}
}

func (c *client) dialProxy(path string) (*websocket.Conn, error) {
	u, _ := url.Parse(c.base + path)
	u.Scheme = map[string]string{"https": "wss", "http": "ws"}[u.Scheme]
	d := websocket.Dialer{Subprotocols: []string{"flotila"}, HandshakeTimeout: 30 * time.Second, TLSClientConfig: c.tls}
	h := http.Header{}
	authorize(h, c.token)
	conn, res, err := d.Dial(u.String(), h)
	if err != nil {
		if res != nil {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
			return nil, fmt.Errorf("proxy: %s: %s", res.Status, apiError(b))
		}
		return nil, err
	}
	return conn, nil
}

// tunnel carries one local connection over its own websocket.
func (c *client) tunnel(ctx context.Context, path string, local net.Conn) error {
	conn, err := c.dialProxy(path)
	if err != nil {
		return err
	}
	defer conn.Close()
	done := make(chan error, 2)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := local.Read(buf)
			if n > 0 {
				if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					done <- werr
					return
				}
			}
			if err != nil {
				conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
				done <- nil
				return
			}
		}
	}()
	go func() {
		for {
			typ, b, err := conn.ReadMessage()
			if err != nil {
				done <- nil
				return
			}
			if typ == websocket.TextMessage {
				done <- errors.New(apiError(b))
				return
			}
			if _, err := local.Write(b); err != nil {
				done <- nil
				return
			}
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}
