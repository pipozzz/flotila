// Package gitssh is the control plane's side of git over SSH (#832):
// deploy keys, the host key seen at the first fetch (trust on first
// use), and listing a repository's branches with git-upload-pack's ref
// advertisement. Builds clone with OpenSSH in the build job; this
// package never clones.
package gitssh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/pipozzz/flotila/internal/app"
)

// Dial opens a TCP connection (a netguard policy's dialer).
type Dial func(ctx context.Context, network, addr string) (net.Conn, error)

// Timeout bounds a whole exchange with a git host.
const Timeout = 15 * time.Second

// GenerateKey makes an ed25519 deploy key: the private half in the
// OpenSSH format (what ssh -i reads) and the public half as an
// authorized_keys line with the comment.
func GenerateKey(comment string) (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(block)), PublicLine(sp, comment), nil
}

// PublicLine is an authorized_keys line of a key.
func PublicLine(k ssh.PublicKey, comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	if comment != "" {
		line += " " + comment
	}
	return line
}

// PublicOf is the public half of a stored private key, with its
// SHA256 fingerprint.
func PublicOf(private, comment string) (line, fingerprint string, err error) {
	s, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		return "", "", errors.New("deploy key: unreadable")
	}
	return PublicLine(s.PublicKey(), comment), ssh.FingerprintSHA256(s.PublicKey()), nil
}

// errSeen stops a handshake once the host key is known.
var errSeen = errors.New("host key seen")

// ScanHostKey connects to the repository's host and returns the
// known_hosts line of the key it presents (the handshake stops there:
// nothing is authenticated or sent).
func ScanHostKey(ctx context.Context, dial Dial, r app.SSHRepo) (string, error) {
	var seen ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User: r.User,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			seen = k
			return errSeen
		},
		Timeout: Timeout,
	}
	conn, err := dialConn(ctx, dial, r)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_, _, _, err = ssh.NewClientConn(conn, r.Addr(), cfg)
	if seen == nil {
		if err == nil {
			err = errors.New("no host key")
		}
		return "", fmt.Errorf("ssh %s: %w", r.Addr(), err)
	}
	return knownhosts.Line([]string{r.KnownHostsName()}, seen), nil
}

func dialConn(ctx context.Context, dial Dial, r app.SSHRepo) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	conn, err := dial(ctx, "tcp", r.Addr())
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", r.Addr(), err)
	}
	conn.SetDeadline(time.Now().Add(Timeout))
	return conn, nil
}

// HostKeyError: the host presented a key known_hosts does not have.
type HostKeyError struct {
	Host        string
	Fingerprint string
}

func (e *HostKeyError) Error() string {
	return fmt.Sprintf("the host key of %s (%s) is not the pinned one: if the host's key changed on purpose, pin it again or set source.known_hosts", e.Host, e.Fingerprint)
}

// strictCallback accepts only a key known_hosts pins for name, and
// lists the algorithms of those keys so the handshake picks one of them.
func strictCallback(knownHosts, name string) (ssh.HostKeyCallback, []string, error) {
	var keys []ssh.PublicKey
	rest := []byte(knownHosts)
	for len(rest) > 0 {
		marker, hosts, key, _, next, err := ssh.ParseKnownHosts(rest)
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, nil, err
		}
		rest = next
		if marker != "" {
			continue
		}
		for _, h := range hosts {
			if h == name {
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return nil, nil, fmt.Errorf("no pinned host key for %s", name)
	}
	var algos []string
	for _, k := range keys {
		switch k.Type() {
		case ssh.KeyAlgoRSA:
			algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		default:
			algos = append(algos, k.Type())
		}
	}
	cb := func(_ string, _ net.Addr, k ssh.PublicKey) error {
		for _, p := range keys {
			if bytes.Equal(p.Marshal(), k.Marshal()) {
				return nil
			}
		}
		return &HostKeyError{Host: name, Fingerprint: ssh.FingerprintSHA256(k)}
	}
	return cb, algos, nil
}

// Ref is one ref of a repository.
type Ref struct {
	Name string // refs/heads/main
	Hash string
}

// MaxRefs bounds what ListRefs reads.
const MaxRefs = 5000

// ListRefs signs in with the deploy key, checks the host key against
// knownHosts and reads git-upload-pack's ref advertisement (protocol
// v0), then hangs up without fetching anything.
func ListRefs(ctx context.Context, dial Dial, r app.SSHRepo, private, knownHosts string) ([]Ref, error) {
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		return nil, errors.New("deploy key: unreadable")
	}
	cb, algos, err := strictCallback(knownHosts, r.KnownHostsName())
	if err != nil {
		return nil, err
	}
	conn, err := dialConn(ctx, dial, r)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	c, chans, reqs, err := ssh.NewClientConn(conn, r.Addr(), &ssh.ClientConfig{
		User:              r.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   cb,
		HostKeyAlgorithms: algos,
		Timeout:           Timeout,
	})
	if err != nil {
		if he, ok := errors.AsType[*HostKeyError](err); ok {
			return nil, he
		}
		return nil, fmt.Errorf("ssh %s: %w", r.Addr(), err)
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	out, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	sess.Stderr = &limitWriter{w: &stderr, n: 2048}
	path := r.Path
	if strings.HasPrefix(path, "/~") {
		path = path[1:] // ssh://host/~user/repo: home-relative, as git sends it
	}
	if err := sess.Start("git-upload-pack " + shellQuote(path)); err != nil {
		return nil, err
	}
	refs, err := readAdvertisement(bufio.NewReader(out))
	in.Write([]byte("0000")) // done: nothing wanted
	in.Close()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("git-upload-pack: %s", firstLine(msg))
		}
		return nil, err
	}
	return refs, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// shellQuote quotes a repository path for the remote shell (paths are
// already limited to plain characters by app.ParseSSHRepo).
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	n := len(p)
	if l.n > 0 {
		q := p
		if len(q) > l.n {
			q = q[:l.n]
		}
		l.w.Write(q)
		l.n -= len(q)
	}
	return n, nil
}

// readAdvertisement reads pkt-lines "<hash> <ref>[\0caps]\n" up to the
// flush packet.
func readAdvertisement(rd *bufio.Reader) ([]Ref, error) {
	var refs []Ref
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(rd, hdr[:]); err != nil {
			return nil, fmt.Errorf("reading refs: %w", err)
		}
		n, err := strconv.ParseUint(string(hdr[:]), 16, 16)
		if err != nil {
			return nil, errors.New("reading refs: not a git server")
		}
		if n == 0 {
			return refs, nil
		}
		if n < 4 {
			return nil, errors.New("reading refs: bad packet")
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(rd, line); err != nil {
			return nil, fmt.Errorf("reading refs: %w", err)
		}
		s := strings.TrimSuffix(string(line), "\n")
		if strings.HasPrefix(s, "ERR ") {
			return nil, errors.New("git: " + strings.TrimPrefix(s, "ERR "))
		}
		if strings.HasPrefix(s, "version ") {
			continue // protocol v1 announces itself first
		}
		s, _, _ = strings.Cut(s, "\x00")
		hash, name, ok := strings.Cut(s, " ")
		if !ok || len(hash) < 40 {
			return nil, errors.New("reading refs: bad ref line")
		}
		if name == "capabilities^{}" {
			continue // an empty repository
		}
		if len(refs) < MaxRefs {
			refs = append(refs, Ref{Name: name, Hash: hash})
		}
	}
}

// Branches are the refs/heads/ names of refs.
func Branches(refs []Ref) []string {
	var out []string
	for _, r := range refs {
		if b, ok := strings.CutPrefix(r.Name, "refs/heads/"); ok {
			out = append(out, b)
		}
	}
	return out
}
