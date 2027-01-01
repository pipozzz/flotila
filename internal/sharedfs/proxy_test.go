package sharedfs

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStmtClass(t *testing.T) {
	for sql, want := range map[string]int{
		"SELECT 1": stmtHarmless, "begin isolation level repeatable read": stmtHarmless, "ROLLBACK;": stmtHarmless, "": stmtHarmless,
		"INSERT INTO a VALUES (1)": stmtWrite, " update a set b=1": stmtWrite, "delete from a": stmtWrite,
		"COMMIT": stmtCommit, "commit;": stmtCommit, "END": stmtCommit, "CREATE TABLE a()": stmtCommit, "with x as (delete from a) select 1": stmtCommit,
		"select 1; commit": stmtCommit,
	} {
		if got := stmtClass(sql); got != want {
			t.Errorf("%q: %d, want %d", sql, got, want)
		}
	}
}

func pgMsg(kind byte, body string) []byte {
	b := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(body)+4))
	return append(b, body...)
}

func readMsg(c io.Reader) (byte, string, error) {
	h := make([]byte, 5)
	if _, err := io.ReadFull(c, h); err != nil {
		return 0, "", err
	}
	b := make([]byte, binary.BigEndian.Uint32(h[1:])-4)
	_, err := io.ReadFull(c, b)
	return h[0], string(b), err
}

// standby: fakePG says it is one.
var standby atomic.Bool

// fakePG answers a statement with ReadyForQuery ("T" after begin and inside a
// transaction), and says nothing to one with "hang" in it.
func fakePG(t *testing.T, conf *tls.Config) (addr string, seen chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	seen = make(chan string, 100)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.ReadFull(c, make([]byte, 8))
				c.Write([]byte("S"))
				s := tls.Server(c, conf)
				h := make([]byte, 4)
				if _, err := io.ReadFull(s, h); err != nil {
					return
				}
				io.ReadFull(s, make([]byte, binary.BigEndian.Uint32(h)-4))
				if standby.Load() {
					s.Write(pgMsg('S', "in_hot_standby\x00on\x00"))
				} else {
					s.Write(pgMsg('S', "in_hot_standby\x00off\x00"))
				}
				s.Write(pgMsg('Z', "I"))
				st := "I"
				for {
					_, q, err := readMsg(s)
					if err != nil {
						return
					}
					q = strings.TrimRight(q, "\x00")
					seen <- q
					switch {
					case strings.Contains(q, "hang"):
						continue
					case strings.Contains(q, "shutdown"):
						s.Write(pgMsg('E', "SFATAL\x00VFATAL\x00C57P01\x00Mterminating connection\x00\x00"))
						continue
					case strings.Contains(q, "readonly"):
						s.Write(pgMsg('E', "SERROR\x00VERROR\x00C25006\x00Mcannot execute INSERT in a read-only transaction\x00\x00"))
						continue
					case q == "begin":
						st = "T"
					case q == "commit":
						st = "I"
					}
					s.Write(pgMsg('Z', st))
				}
			}()
		}
	}()
	return l.Addr().String(), seen
}

// What a mount hears when the connection to the primary ends at each point of
// its work: "bad connection" (JuiceFS repeats the transaction) unless a
// commit may have happened.
func TestProxyRetry(t *testing.T) {
	authority := newCA()
	addr, seen := fakePG(t, authority.server("127.0.0.1"))
	for _, c := range []struct {
		name  string
		done  []string // answered
		last  string   // without an answer when the connection ends
		after string   // sent when it has ended already
		retry bool
	}{
		{name: "idle", done: []string{"select 1"}, after: "select 2", retry: true},
		{name: "reading", last: "select hang", retry: true},
		{name: "write in a transaction", done: []string{"begin"}, last: "insert hang", retry: true},
		{name: "transaction between statements", done: []string{"begin", "insert 1"}, after: "commit", retry: true},
		{name: "commit under way", done: []string{"begin", "insert 1"}, last: "commit hang", retry: false},
		{name: "server shutting down", done: []string{"begin"}, last: "insert shutdown", retry: true},
		{name: "server shutting down at a commit", done: []string{"begin"}, last: "commit shutdown", retry: false},
		{name: "a standby since a moment ago", done: []string{"begin"}, last: "select readonly for update", retry: true},
		{name: "a write on its own to a standby", last: "insert readonly", retry: true},
		{name: "write on its own", last: "insert hang", retry: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := NewPrimary([]string{"127.0.0.1"}, authority.pem)
			_, p.PGPort, _ = net.SplitHostPort(addr)
			p.cur = "127.0.0.1"
			l, _ := net.Listen("tcp", "127.0.0.1:0")
			ctx, cancel := context.WithCancel(t.Context())
			served := make(chan error, 1)
			go func() { served <- p.Serve(ctx, l) }()
			m, err := net.Dial("tcp", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			m.SetDeadline(time.Now().Add(10 * time.Second))
			m.Write([]byte{0, 0, 0, 8, 0, 3, 0, 0})
			if k, _, err := readMsg(m); k != 'S' {
				t.Fatal(k, err)
			}
			if k, _, err := readMsg(m); k != 'Z' {
				t.Fatal(k, err)
			}
			for _, q := range c.done {
				m.Write(pgMsg('Q', q+"\x00"))
				if k, _, err := readMsg(m); k != 'Z' {
					t.Fatal(k, err)
				}
				<-seen
			}
			if c.last != "" {
				m.Write(pgMsg('Q', c.last+"\x00"))
				<-seen
			}
			p.mu.Lock()
			for conn := range p.conns {
				if !strings.Contains(c.last, "readonly") { // that one answers
					conn.Close()
				}
			}
			p.mu.Unlock()
			if c.after != "" {
				time.Sleep(50 * time.Millisecond)
				m.Write(pgMsg('Q', c.after+"\x00"))
			}
			k, body, err := readMsg(m)
			if got := k == 'E' && strings.Contains(body, "bad connection"); got != c.retry {
				t.Errorf("retry %v, want %v (%q %v)", got, c.retry, body, err)
			}
			select {
			case q := <-seen:
				t.Errorf("%q still reached the server", q)
			default:
			}
			cancel()
			if err := <-served; err != nil {
				t.Error(err)
			}
		})
	}
}

// A daemon that stops lets a transaction finish and takes no new one.
func TestProxyDrain(t *testing.T) {
	authority := newCA()
	addr, _ := fakePG(t, authority.server("127.0.0.1"))
	p := NewPrimary([]string{"127.0.0.1"}, authority.pem)
	_, p.PGPort, _ = net.SplitHostPort(addr)
	p.cur = "127.0.0.1"
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- p.Serve(ctx, l) }()
	m, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetDeadline(time.Now().Add(10 * time.Second))
	m.Write([]byte{0, 0, 0, 8, 0, 3, 0, 0})
	readMsg(m)
	readMsg(m)
	say := func(q string) (byte, string) {
		m.Write(pgMsg('Q', q+"\x00"))
		k, b, _ := readMsg(m)
		return k, b
	}
	say("begin")
	cancel()
	time.Sleep(100 * time.Millisecond)
	if k, b := say("insert 1"); k != 'Z' || b != "T" {
		t.Fatalf("the transaction was cut: %c %q", k, b)
	}
	if k, b := say("commit"); k != 'Z' || b != "I" {
		t.Fatalf("the commit was cut: %c %q", k, b)
	}
	if k, b := say("begin"); k != 'E' || !strings.Contains(b, "bad connection") {
		t.Fatalf("a new transaction: %c %q", k, b)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

// A server that became a standby a moment ago is never read from: it may not
// have the latest, and cannot write.
func TestProxyStandby(t *testing.T) {
	standby.Store(true)
	defer standby.Store(false)
	authority := newCA()
	addr, _ := fakePG(t, authority.server("127.0.0.1"))
	p := NewPrimary([]string{"127.0.0.1"}, authority.pem)
	_, p.PGPort, _ = net.SplitHostPort(addr)
	p.cur = "127.0.0.1"
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	go p.Serve(t.Context(), l)
	m, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetDeadline(time.Now().Add(10 * time.Second))
	m.Write([]byte{0, 0, 0, 8, 0, 3, 0, 0})
	if k, b, err := readMsg(m); k != 'E' || !strings.Contains(b, "bad connection") {
		t.Fatalf("%c %q %v", k, b, err)
	}
}
