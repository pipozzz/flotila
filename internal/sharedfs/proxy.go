package sharedfs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// The mounts reach the primary through the daemon. JuiceFS takes a lost
// connection to Postgres for an I/O error and hands it to the app; it repeats
// a transaction only for errors that say "bad connection". So when a
// connection to the primary ends (another primary, or the daemon restarts),
// the proxy says exactly that, as Postgres would, but only when the
// transaction has certainly not been committed. With a COMMIT on its way
// nobody knows, repeating could apply it twice: that stays an I/O error.

const (
	retryText = "bad connection: the metadata database moved"
	// JuiceFS connects with connect_timeout=3 and must hear from us sooner.
	proxyDialFor  = 2 * time.Second
	proxyDrainFor = 3 * time.Second
)

// What a statement does when nobody saw its answer.
const (
	stmtHarmless = iota // may be repeated
	stmtWrite           // only inside a transaction
	stmtCommit          // never
)

func stmtClass(sql string) int {
	s := strings.ToLower(strings.TrimSpace(sql))
	if i := strings.IndexByte(s, ';'); i >= 0 && strings.TrimSpace(s[i+1:]) != "" {
		return stmtCommit // several: not looked into
	}
	w, _, _ := strings.Cut(strings.TrimRight(s, "; \t\n"), " ")
	switch w {
	case "", "select", "begin", "start", "rollback", "set", "show", "deallocate", "discard":
		return stmtHarmless
	case "insert", "update", "delete":
		return stmtWrite
	}
	return stmtCommit
}

// proxySession is one mount's connection.
type proxySession struct {
	mu      sync.Mutex
	server  net.Conn
	txn     byte // ReadyForQuery's status: I idle, T in a transaction, E failed
	waiting int  // answers the client waits for
	open    bool // messages were sent since the last answer
	unsafe  bool // one of them may have had an effect for good
	ending  bool // nothing more goes to the server
	drain   bool // ends with the transaction under way
	stmts   map[string]int
	bound   int
}

func (s *proxySession) quiet() bool { return s.txn == 'I' && s.waiting == 0 && !s.open }

// idle: nothing is under way, and nothing new begins from now on.
func (s *proxySession) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drain = true
	s.ending = s.ending || s.quiet()
	return s.ending
}

func (s *proxySession) end() {
	s.mu.Lock()
	s.ending = true
	s.mu.Unlock()
	s.server.Close()
}

// sent notes a message of the client: its type and the start of its text.
// false: it must not be passed on.
func (s *proxySession) sent(kind byte, head []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ending = s.ending || s.drain && s.quiet(); s.ending {
		return false
	}
	str := func() string { // a string of the message
		i := strings.IndexByte(string(head), 0)
		if i < 0 {
			i = len(head) - 1
		}
		v := string(head[:i])
		head = head[min(i+1, len(head)):]
		return v
	}
	run := func(class int) {
		if class == stmtCommit || class == stmtWrite && s.txn != 'T' {
			s.unsafe = true
		}
	}
	s.open = true
	switch kind {
	case 'Q':
		run(stmtClass(string(head)[:max(0, len(head)-1)]))
		s.waiting++
	case 'S':
		s.waiting++
	case 'P':
		name := str()
		s.stmts[name] = stmtClass(str())
	case 'B':
		str() // the portal
		var ok bool
		if s.bound, ok = s.stmts[str()]; !ok {
			s.bound = stmtCommit
		}
	case 'E':
		run(s.bound)
	case 'F':
		s.unsafe = true
	}
	return true
}

func (s *proxySession) ready(status byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.txn = status
	if s.waiting > 0 {
		s.waiting--
	}
	if s.waiting == 0 {
		s.open, s.unsafe = false, false
	}
}

func (s *proxySession) repeatable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ending = true
	return !s.unsafe
}

func sayRetry(c net.Conn) {
	b := []byte{'E', 0, 0, 0, 0}
	for _, f := range []string{"SFATAL", "VFATAL", "C08006", "M" + retryText} {
		b = append(append(b, f...), 0)
	}
	b = append(b, 0)
	binary.BigEndian.PutUint32(b[1:], uint32(len(b)-1))
	c.SetWriteDeadline(time.Now().Add(time.Second))
	c.Write(b)
	if t, ok := c.(*net.TCPConn); ok {
		t.CloseWrite()
	}
}

// Serve passes the mounts' connections on l to the primary until ctx ends.
// Then transactions under way get a moment to finish.
func (p *Primary) Serve(ctx context.Context, l net.Listener) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	all := map[*proxySession]bool{}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var err error
	for {
		var a net.Conn
		if a, err = l.Accept(); err != nil {
			break
		}
		wg.Go(func() {
			defer a.Close()
			p.serve(ctx, a, func(s *proxySession, there bool) {
				mu.Lock()
				defer mu.Unlock()
				if there {
					all[s] = true
				} else {
					delete(all, s)
				}
			})
		})
	}
	if ctx.Err() != nil {
		err = nil
	}
	for end := time.Now().Add(proxyDrainFor); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		left := len(all)
		for s := range all {
			if time.Now().After(end) || s.idle() {
				s.end()
				delete(all, s)
				left--
			}
		}
		mu.Unlock()
		if left == 0 {
			break
		}
	}
	wg.Wait()
	return err
}

func (p *Primary) serve(ctx context.Context, a net.Conn, note func(*proxySession, bool)) {
	client := bufio.NewReaderSize(a, 32<<10)
	// The client's first message has no type.
	a.SetReadDeadline(time.Now().Add(5 * time.Second))
	head, err := client.Peek(4)
	if err != nil {
		return
	}
	n := int(binary.BigEndian.Uint32(head))
	if n < 8 || n > 10000 {
		return
	}
	first := make([]byte, n)
	if _, err := io.ReadFull(client, first); err != nil {
		return
	}
	a.SetReadDeadline(time.Time{})
	hangUp := func() { // so that the client reads what we said
		a.SetReadDeadline(time.Now().Add(time.Second))
		io.Copy(io.Discard, client)
	}

	var b net.Conn
	for end := time.Now().Add(proxyDialFor); ; {
		c, cancel := context.WithDeadline(ctx, end)
		b, err = p.Dial(c)
		cancel()
		if err == nil {
			break
		}
		if ctx.Err() != nil || time.Until(end) < 100*time.Millisecond {
			sayRetry(a)
			hangUp()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	defer b.Close()
	s := &proxySession{server: b, open: true, stmts: map[string]int{}, bound: stmtCommit}
	note(s, true)
	defer note(s, false)
	if _, err := b.Write(first); err != nil {
		sayRetry(a)
		hangUp()
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if atEdge := s.answers(bufio.NewReaderSize(b, 32<<10), a); atEdge && s.repeatable() {
			sayRetry(a)
		} else if t, ok := a.(*net.TCPConn); ok {
			t.CloseWrite()
		}
		a.SetReadDeadline(time.Now().Add(time.Second))
	}()
	s.requests(client, b)
	b.Close()
	<-done
}

// requests passes the client's messages on, and throws them away once the
// session is ending, until the client hangs up.
func (s *proxySession) requests(from *bufio.Reader, to net.Conn) {
	w := bufio.NewWriterSize(to, 32<<10)
	for {
		h, err := from.Peek(5)
		if err != nil {
			return
		}
		kind, size := h[0], int64(binary.BigEndian.Uint32(h[1:]))+1
		if size < 5 {
			return
		}
		head, err := from.Peek(int(min(size, 1024)))
		if err != nil {
			return
		}
		dst := io.Writer(w)
		if !s.sent(kind, head[5:]) {
			dst = io.Discard
		}
		if _, err := io.CopyN(dst, from, size); err != nil && dst == io.Discard {
			return
		}
		if from.Buffered() == 0 {
			w.Flush() // an error shows when the answer is read
		}
	}
}

// answers passes the server's messages on until its connection ends. true:
// not in the middle of a message.
func (s *proxySession) answers(from *bufio.Reader, to net.Conn) bool {
	w := bufio.NewWriterSize(to, 32<<10)
	for {
		h, err := from.Peek(5)
		if err != nil {
			return w.Flush() == nil && from.Buffered() == 0
		}
		size := int64(binary.BigEndian.Uint32(h[1:])) + 1
		if size < 5 {
			return false
		}
		if h[0] == 'E' || h[0] == 'S' {
			m, _ := from.Peek(int(min(size, 32<<10)))
			switch {
			case h[0] == 'S' && bytes.HasPrefix(m[min(5, len(m)):], []byte("in_hot_standby\x00on\x00")),
				h[0] == 'E' && bytes.Contains(m, []byte("\x00C25006\x00")):
				// The primary of a moment ago is a standby now and p.look has
				// not seen it yet. Nothing was written here, whatever it was.
				s.mu.Lock()
				s.unsafe = false
				s.mu.Unlock()
				return s.repeatable() && w.Flush() == nil
			case h[0] == 'E' && bytes.Contains(m, []byte("\x00C57P0")) && s.repeatable():
				// The server is shutting down or not up yet (57P01-57P03):
				// the same as a connection that ends, which follows.
				return w.Flush() == nil
			}
		}
		if h[0] == 'Z' {
			if h, err = from.Peek(6); err != nil {
				return false
			}
			s.ready(h[5])
		}
		if _, err := io.CopyN(w, from, size); err != nil {
			w.Flush()
			return false
		}
		if from.Buffered() == 0 {
			if w.Flush() != nil {
				return false
			}
		}
	}
}
