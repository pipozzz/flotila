package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Temporary address blocks for the API: addresses or networks refused
// until a time (flotila/address-blocks), set by an admin, from a
// suspicious activity finding (anomalyresponse.go) or by an automatic
// response. They sit with the rate limits: checked in need() and on the
// routes without sign-in (s.open), against the client address as the
// allowlists read it (clientaddr.go: X-Forwarded-For only through trusted
// proxies). The list is cached blockTTL per replica, so a block reaches
// the other replicas within that; the replica that wrote it applies it at
// once. The root token is never blocked (break glass must work), nor are
// in-process calls. Private ranges, loopback and the trusted proxies
// cannot be blocked (that would block the edge, not a client), nor
// networks wider than /16 (IPv4) or /32 (IPv6).

const (
	blockTTL       = 30 * time.Second
	blockMinBits4  = 16
	blockMinBits6  = 32
	codeAddrBlock  = "address_blocked"
	blockReasonMax = 200
)

type blockCache struct {
	mu   sync.Mutex
	at   time.Time
	list []parsedBlock
	read bool
}

type parsedBlock struct {
	p     netip.Prefix
	until time.Time
}

func parseBlocks(bs []store.AddressBlock) []parsedBlock {
	out := make([]parsedBlock, 0, len(bs))
	for _, b := range bs {
		if p, err := netip.ParsePrefix(b.Prefix); err == nil {
			out = append(out, parsedBlock{p, b.Until})
		}
	}
	return out
}

// blockedAt: the block covering a (zero time: none).
func (s *Server) blockedAt(a netip.Addr) time.Time {
	if s.store == nil || !a.IsValid() {
		return time.Time{}
	}
	c := &s.blocks
	c.mu.Lock()
	if !c.read || time.Since(c.at) >= blockTTL {
		c.at = time.Now()
		if bs, _, err := s.store.AddressBlocks(time.Now()); err == nil {
			c.list, c.read = parseBlocks(bs), true
		} else {
			slog.Debug("address blocks: not read", "err", err) // the last list stays
		}
	}
	list := c.list
	c.mu.Unlock()
	a = a.Unmap()
	now := time.Now()
	for _, b := range list {
		if now.Before(b.until) && b.p.Contains(a) {
			return b.until
		}
	}
	return time.Time{}
}

// setBlocks puts a fresh list into this replica's cache.
func (s *Server) setBlocks(bs []store.AddressBlock) {
	s.blocks.mu.Lock()
	s.blocks.list, s.blocks.at, s.blocks.read = parseBlocks(bs), time.Now(), true
	s.blocks.mu.Unlock()
}

// refuseBlocked answers 403 when the request's address is blocked.
// false: refused.
func (s *Server) refuseBlocked(w http.ResponseWriter, r *http.Request) bool {
	if r.Context().Value(internalCtx{}) != nil {
		return true
	}
	until := s.blockedAt(s.requestAddr(r))
	if until.IsZero() || s.rootBearer(r) {
		return true
	}
	cp.rateLimited.Inc("blocked")
	w.Header().Set("Retry-After", fmt.Sprint(max(1, int(time.Until(until).Seconds()))))
	writeJSONCode(w, http.StatusForbidden, map[string]string{"error": "this address is blocked until " + until.UTC().Format(time.RFC3339), "code": codeAddrBlock})
	return false
}

// checkBlockPrefix reads an address or network to block and refuses what
// must not be.
func (s *Server) checkBlockPrefix(v string) (netip.Prefix, error) {
	v = strings.TrimSpace(v)
	var p netip.Prefix
	if strings.Contains(v, "/") {
		q, err := netip.ParsePrefix(v)
		if err != nil {
			return p, fmt.Errorf("address: %q is not an address or a CIDR", v)
		}
		p = q.Masked()
	} else {
		a, err := netip.ParseAddr(v)
		if err != nil {
			return p, fmt.Errorf("address: %q is not an address or a CIDR", v)
		}
		a = a.Unmap()
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4() && p.Bits() < blockMinBits4 || p.Addr().Is6() && p.Bits() < blockMinBits6 {
		return p, fmt.Errorf("address: %s is too wide (at most /%d for IPv4, /%d for IPv6)", p, blockMinBits4, blockMinBits6)
	}
	a := p.Addr()
	if a.IsUnspecified() || a.IsMulticast() {
		return p, fmt.Errorf("address: %s cannot be blocked", p)
	}
	for _, t := range s.trustedProxies() {
		if t.Overlaps(p) {
			return p, fmt.Errorf("address: %s is or contains a private address or a trusted proxy (%s); blocking it would block the edge, not a client", p, t)
		}
	}
	return p, nil
}

// addBlock blocks prefix for d (an existing block of the same prefix is
// extended, never shortened) and returns the block.
func (s *Server) addBlock(prefix netip.Prefix, d time.Duration, by, reason, finding string) (store.AddressBlock, error) {
	now := time.Now().UTC()
	b := store.AddressBlock{ID: randomHex(6), Prefix: prefix.String(), Until: now.Add(d).Truncate(time.Second), By: by, At: now,
		Reason: clipStr(reason, blockReasonMax), Finding: finding}
	var kept []store.AddressBlock
	err := s.store.UpdateAddressBlocks(now, func(cur []store.AddressBlock) ([]store.AddressBlock, bool, error) {
		if i := slices.IndexFunc(cur, func(x store.AddressBlock) bool { return x.Prefix == b.Prefix }); i >= 0 {
			if cur[i].Until.After(b.Until) {
				b.Until = cur[i].Until
			}
			b.ID = cur[i].ID
			cur[i] = b
		} else {
			cur = append(cur, b)
		}
		kept = cur
		return cur, true, nil
	})
	if err != nil {
		return b, err
	}
	s.setBlocks(kept)
	return b, nil
}

// removeBlock lifts a block by ID (false: there was none in force).
func (s *Server) removeBlock(id string) (bool, error) {
	found := false
	var kept []store.AddressBlock
	err := s.store.UpdateAddressBlocks(time.Now(), func(cur []store.AddressBlock) ([]store.AddressBlock, bool, error) {
		n := len(cur)
		cur = slices.DeleteFunc(cur, func(b store.AddressBlock) bool { return b.ID == id })
		found, kept = len(cur) < n, cur
		return cur, found, nil
	})
	if err == nil && found {
		s.setBlocks(kept)
	}
	return found, err
}

// ---------- API (admin) ----------

// listBlocks: GET /api/security/blocks.
func (s *Server) listBlocks(w http.ResponseWriter, r *http.Request) {
	bs, _, err := s.store.AddressBlocks(time.Now())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	slices.SortFunc(bs, func(a, b store.AddressBlock) int { return b.At.Compare(a.At) })
	mine := ""
	if a := s.requestAddr(r); a.IsValid() {
		mine = a.String()
	}
	writeJSON(w, map[string]any{"blocks": bs, "your_address": mine})
}

// postBlock: POST /api/security/blocks {"address","minutes","reason",
// "confirm"}: block an address or network; the caller's own address
// needs confirm.
func (s *Server) postBlock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Address string `json:"address"`
		Minutes int    `json:"minutes"`
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	b, err := s.blockFor(r, body.Address, body.Minutes, body.Reason, "", body.Confirm)
	if err != nil {
		writeRespondErr(w, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("blocked %s until %s", b.Prefix, b.Until.Format(time.RFC3339)))
	writeJSONCode(w, http.StatusCreated, b)
}

// blockFor checks and adds a manual block for the caller.
func (s *Server) blockFor(r *http.Request, address string, minutes int, reason, finding string, confirm bool) (store.AddressBlock, error) {
	if minutes == 0 {
		minutes = app.AnomalyBlockDefault
	}
	if minutes < app.AnomalyBlockMin || minutes > app.AnomalyBlockMax {
		return store.AddressBlock{}, unprocessable(fmt.Errorf("minutes: %d-%d", app.AnomalyBlockMin, app.AnomalyBlockMax))
	}
	p, err := s.checkBlockPrefix(address)
	if err != nil {
		return store.AddressBlock{}, unprocessable(err)
	}
	if a := s.requestAddr(r); a.IsValid() && p.Contains(a.Unmap()) && !confirm && who(r).Via != "root" {
		return store.AddressBlock{}, affectsYou(fmt.Sprintf("%s is your own address (%s): you would lock yourself out of the API; send confirm to block it anyway", p, a))
	}
	return s.addBlock(p, time.Duration(minutes)*time.Minute, who(r).Name, reason, finding)
}

// deleteBlock: DELETE /api/security/blocks/{id}.
func (s *Server) deleteBlock(w http.ResponseWriter, r *http.Request) {
	found, err := s.removeBlock(r.PathValue("id"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !found {
		httpErr(w, 404, errors.New("no such block in force"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
