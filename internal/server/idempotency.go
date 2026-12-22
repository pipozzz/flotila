package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Idempotency keys: a POST that creates something (a build, run, dump,
// backup, restore, import or token) sent with an Idempotency-Key header
// runs once per credential and key. The first response is kept for a day
// in flotila/idempotency/<hash> and a retry with the same key and the
// same request gets it again (Idempotent-Replayed: true); the same key
// with another request is 422, and while the first one still runs 409.
// A 5xx, 409 or 429 is not kept: the client may retry it as a new
// request. The record's name hashes the credential and the key, and the
// response is sealed with a key derived from them (the Idempotency-Key
// itself is never stored), so the stored response of a token's creation
// does not give the secret away.

const (
	idemTTL      = 24 * time.Hour
	idemMaxKey   = 255
	idemMaxBody  = 16 << 20  // request bodies hashed (imports are the largest)
	idemMaxReply = 256 << 10 // responses kept
	idemPending  = 2 * time.Minute
)

// idempotent wraps a creating POST (inside need()).
func (s *Server) idempotent(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" || r.Context().Value(internalCtx{}) != nil {
			h(w, r)
			return
		}
		if len(key) > idemMaxKey || !printableASCII(key) {
			httpErr(w, 400, fmt.Errorf("Idempotency-Key: 1-%d printable ASCII characters", idemMaxKey))
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, idemMaxBody))
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		id := who(r)
		cred := cmp.Or(id.credential(), id.Via+":"+id.Name)
		name, seal := idemNames(cred, key)
		reqHash := idemRequestHash(r, body)
		now := time.Now().UTC()
		var index uint64
		for attempt := 0; ; attempt++ {
			rec, idx, err := s.store.GetIdem(name)
			if err != nil {
				httpErr(w, 500, err)
				return
			}
			if rec != nil && now.Before(rec.Expires) && !(rec.State == store.IdemPending && now.Sub(rec.Created) > idemPending) {
				if rec.Request != reqHash {
					httpErr(w, 422, fmt.Errorf("Idempotency-Key %q was used for another request (%s %s): use a new key", key, rec.Method, rec.Path))
					return
				}
				if rec.State == store.IdemPending {
					w.Header().Set("Retry-After", "2")
					httpErr(w, 409, fmt.Errorf("a request with Idempotency-Key %q is still running; retry in a moment", key))
					return
				}
				replayIdem(w, rec, seal)
				return
			}
			// None, expired, or a pending one whose replica died: claim it.
			pending := &store.IdemRecord{State: store.IdemPending, Request: reqHash, Method: r.Method, Path: r.URL.Path,
				Created: now, Expires: now.Add(idemTTL)}
			index, err = s.store.PutIdem(name, pending, idx)
			if err == nil {
				break
			}
			if !errors.Is(err, store.ErrConflict) || attempt >= 2 {
				httpErr(w, 500, err)
				return
			}
		}
		rw := &idemWriter{ResponseWriter: w}
		h(rw, r)
		code := cmp.Or(rw.code, http.StatusOK)
		if code >= 500 || code == http.StatusConflict || code == http.StatusTooManyRequests || rw.over {
			if rw.over {
				slog.Warn("idempotency: response too large to keep", "path", r.URL.Path, "bytes", rw.size)
			}
			if err := s.store.DeleteIdem(name, index); err != nil {
				slog.Warn("idempotency: drop", "err", err)
			}
			return
		}
		sealed, err := sealIdem(seal, rw.buf.Bytes())
		if err != nil {
			slog.Warn("idempotency: seal", "err", err)
			s.store.DeleteIdem(name, index)
			return
		}
		done := &store.IdemRecord{State: store.IdemDone, Request: reqHash, Method: r.Method, Path: r.URL.Path,
			Status: code, ContentType: w.Header().Get("Content-Type"), Location: w.Header().Get("Location"),
			Body: sealed, Created: now, Expires: now.Add(idemTTL)}
		if _, err := s.store.PutIdem(name, done, index); err != nil {
			slog.Warn("idempotency: keep response", "path", r.URL.Path, "err", err)
		}
	}
}

// idemNames derives a key's record name and its sealing key from the
// credential and the Idempotency-Key.
func idemNames(cred, key string) (name string, seal []byte) {
	n := sha256.Sum256([]byte("flotila-idempotency\x00" + cred + "\x00" + key))
	k := sha256.Sum256([]byte("flotila-idempotency-seal\x00" + cred + "\x00" + key))
	return hex.EncodeToString(n[:]), k[:]
}

// idemRequestHash: the same request is the same method, path, query and
// body.
func idemRequestHash(r *http.Request, body []byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", r.Method, r.URL.Path, r.URL.RawQuery)
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func sealIdem(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func openIdem(key, sealed []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("short record")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

// replayIdem answers with a kept response.
func replayIdem(w http.ResponseWriter, rec *store.IdemRecord, seal []byte) {
	body, err := openIdem(seal, rec.Body)
	if err != nil {
		httpErr(w, 500, fmt.Errorf("idempotency: the kept response cannot be read: %w", err))
		return
	}
	if rec.ContentType != "" {
		w.Header().Set("Content-Type", rec.ContentType)
	}
	if rec.Location != "" {
		w.Header().Set("Location", rec.Location)
	}
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(rec.Status)
	w.Write(body)
}

// idemWriter passes a response through and keeps a copy (up to
// idemMaxReply).
type idemWriter struct {
	http.ResponseWriter
	code int
	buf  bytes.Buffer
	size int
	over bool
}

func (w *idemWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *idemWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	w.size += len(b)
	if w.size > idemMaxReply {
		w.over = true
		w.buf.Reset()
	} else {
		w.buf.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *idemWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// IdempotencyKeys removes expired keys' records (hourly, under a lease).
func (s *Server) IdempotencyKeys(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("idempotency", func() { s.idempotencyOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) idempotencyOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeIdemLease(replicaID, now, now.Add(30*time.Minute)); err != nil || !held {
		return
	}
	if n, err := s.store.PurgeIdem(now); err != nil {
		slog.Warn("idempotency: purge", "err", err)
	} else if n > 0 {
		slog.Info("idempotency: expired keys removed", "count", n)
	}
}
