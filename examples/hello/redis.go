package main

// A minimal Redis client (RESP2): enough for a job queue and a few keys.
// REDIS_URL comes from the linked redis or valkey database:
// redis://[user]:password@host:port[/db].

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type redisClient struct {
	addr, user, pass string
	db               int
	pool             chan *rconn
}

type rconn struct {
	c net.Conn
	r *bufio.Reader
}

type redisError string

func (e redisError) Error() string { return "redis: " + string(e) }

// errNil is a nil reply (a missing key, a BRPOP that timed out).
var errNil = errors.New("redis: nil")

func newRedis(raw string) (*redisClient, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "redis" && u.Scheme != "rediss") || u.Host == "" {
		return nil, fmt.Errorf("REDIS_URL: want redis://[user:]password@host:port")
	}
	if u.Scheme == "rediss" {
		return nil, fmt.Errorf("REDIS_URL: TLS (rediss://) is not supported by the demo")
	}
	rc := &redisClient{addr: u.Host, pool: make(chan *rconn, 8)}
	if !strings.Contains(rc.addr, ":") {
		rc.addr += ":6379"
	}
	if u.User != nil {
		rc.user = u.User.Username()
		rc.pass, _ = u.User.Password()
		if _, ok := u.User.Password(); !ok { // redis://secret@host: the password alone
			rc.user, rc.pass = "", u.User.Username()
		}
	}
	if p := strings.Trim(u.Path, "/"); p != "" {
		if rc.db, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("REDIS_URL: database %q is not a number", p)
		}
	}
	return rc, nil
}

func (rc *redisClient) dial(ctx context.Context) (*rconn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", rc.addr)
	if err != nil {
		return nil, err
	}
	cn := &rconn{c: c, r: bufio.NewReader(c)}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if rc.pass != "" {
		args := []string{"AUTH", rc.pass}
		if rc.user != "" && rc.user != "default" {
			args = []string{"AUTH", rc.user, rc.pass}
		}
		if _, err := cn.do(args...); err != nil {
			c.Close()
			return nil, err
		}
	}
	if rc.db != 0 {
		if _, err := cn.do("SELECT", strconv.Itoa(rc.db)); err != nil {
			c.Close()
			return nil, err
		}
	}
	return cn, nil
}

// Do runs one command. wait is how long the server may hold the reply
// (BRPOP's timeout); the connection's deadline adds 5 seconds to it.
func (rc *redisClient) Do(ctx context.Context, wait time.Duration, args ...string) (any, error) {
	var cn *rconn
	select {
	case cn = <-rc.pool:
	default:
		var err error
		if cn, err = rc.dial(ctx); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(wait + 5*time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	cn.c.SetDeadline(deadline)
	v, err := cn.do(args...)
	var re redisError
	if err != nil && !errors.Is(err, errNil) && !errors.As(err, &re) {
		cn.c.Close() // the stream may be out of step
		return nil, err
	}
	select {
	case rc.pool <- cn:
	default:
		cn.c.Close()
	}
	return v, err
}

func (cn *rconn) do(args ...string) (any, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := io.WriteString(cn.c, b.String()); err != nil {
		return nil, err
	}
	return readReply(cn.r)
}

func readReply(r *bufio.Reader) (any, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\r\n")
	if line == "" {
		return nil, errors.New("redis: empty reply")
	}
	switch body := line[1:]; line[0] {
	case '+':
		return body, nil
	case '-':
		return nil, redisError(body)
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, errNil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, errNil
		}
		out := make([]any, n)
		for i := range out {
			v, err := readReply(r)
			if err != nil && !errors.Is(err, errNil) {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	return nil, fmt.Errorf("redis: unexpected reply %q", line)
}

// Helpers for the commands the demo uses.

func (rc *redisClient) Int(ctx context.Context, args ...string) (int64, error) {
	v, err := rc.Do(ctx, 0, args...)
	if err != nil {
		return 0, err
	}
	n, ok := v.(int64)
	if !ok {
		return 0, fmt.Errorf("redis: %s: not an integer", args[0])
	}
	return n, nil
}

func (rc *redisClient) String(ctx context.Context, args ...string) (string, error) {
	v, err := rc.Do(ctx, 0, args...)
	if err != nil {
		return "", err
	}
	s, _ := v.(string)
	return s, nil
}

// Pop waits up to wait for a job at the queue's tail (BRPOP); errNil when
// none came.
func (rc *redisClient) Pop(ctx context.Context, queue string, wait time.Duration) (string, error) {
	v, err := rc.Do(ctx, wait, "BRPOP", queue, strconv.Itoa(int(wait.Seconds())))
	if err != nil {
		return "", err
	}
	pair, ok := v.([]any)
	if !ok || len(pair) != 2 {
		return "", errNil
	}
	s, _ := pair[1].(string)
	return s, nil
}
