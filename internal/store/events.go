package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// The event log: what happened (deploys, builds, rollouts, alerts, API
// writes), in the order it was recorded, in numbered segments of
// EventsPerSegment events. Event number seq lives in segment
// (seq-1)/EventsPerSegment, so a cursor finds its segment without an index.
// Appending is a check-and-set write of the newest segment; the oldest
// segments are dropped as new ones start.
const (
	eventSegPrefix = "flotila/events/seg/"
	eventHeadPath  = "flotila/events/head"

	// EventsPerSegment keeps a segment well under a variable's 64 KiB.
	EventsPerSegment = 50
	// EventSegmentsMax segments are kept (10,000 events).
	EventSegmentsMax = 200
)

// Event is one entry of the event log.
type Event struct {
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time"`
	Type    string    `json:"type"`
	Project string    `json:"project,omitempty"`
	Name    string    `json:"name,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	// Alerts: the rule and whether the condition cleared.
	Rule     string `json:"rule,omitempty"`
	Resolved bool   `json:"resolved,omitempty"`
	// Runbook: a firing alert's runbook link (its rule's, or the docs').
	Runbook string `json:"runbook,omitempty"`
	// Alert: the alert's condition key (kind/target[#rule]): one service,
	// volume or member of a name, so a resolved event matches its firing
	// one (TV mode works out what fires from them); Silenced: recorded
	// while a silence muted it.
	Alert    string `json:"alert,omitempty"`
	Silenced bool   `json:"silenced,omitempty"`
	// Lead (deploy_succeeded of a build's first deploy): seconds from its
	// commit to the healthy deploy (DORA lead time).
	Lead int64 `json:"lead_s,omitempty"`
	// Auto (secret_rotated): the project's rotation schedule did it.
	Auto bool `json:"auto,omitempty"`
	// Terminal sessions (terminal_session): the recording's ID (absent:
	// not recorded) and how long the session lasted.
	Recording string `json:"recording,omitempty"`
	Duration  int64  `json:"duration_s,omitempty"`
	// Audit (API writes and sign-ins): who did what and the response code.
	User   string `json:"user,omitempty"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	Status int    `json:"status,omitempty"`
	// Changes (audit of a write to a record: an app, a database, a
	// project, settings...): what changed, settings flattened into paths;
	// secret values never, only that they changed. Capped (CapChanges):
	// ChangesMore counts the changes left out.
	Changes     []Change `json:"changes,omitempty"`
	ChangesMore int      `json:"changes_more,omitempty"`
	// The hash chain (tamper evidence): Prev is the Hash of the event
	// before (Seq-1; "" for the first one, or one recorded before the
	// chain), Hash is EventHash of this one. Changing, removing or
	// reordering an event breaks the chain at that point.
	Prev string `json:"prev,omitempty"`
	Hash string `json:"hash,omitempty"`
}

// Change is one setting an API write changed.
type Change struct {
	Path string `json:"path"`           // services[web].cpu, env.API_KEY
	Kind string `json:"kind"`           // added | removed | changed
	From string `json:"from,omitempty"` // secrets: never ("(changed)", "(set)")
	To   string `json:"to,omitempty"`
}

// Change set limits: an event segment (EventsPerSegment events) must stay
// under a variable's 64 KiB, so an event with its changes stays within
// eventBytesMax and the changes get at most ChangesBytes of it.
const (
	ChangesBytes    = 520
	eventBytesMax   = 1250
	changeValueMax  = 60
	changePathMax   = 100
	changePathsOnly = 160 // bytes kept for path-only entries once values do not fit
)

// capEventChanges fits an event's changes into what its other fields leave
// of eventBytesMax (Prev and Hash, set later, counted).
func capEventChanges(e *Event) {
	if len(e.Changes) == 0 {
		return
	}
	base := *e
	base.Changes, base.ChangesMore = nil, len(e.Changes)+e.ChangesMore
	base.Prev, base.Hash = strings.Repeat("0", 64), strings.Repeat("0", 64)
	b, _ := json.Marshal(base)
	budget := min(ChangesBytes, eventBytesMax-len(b)-len(`,"changes":`))
	e.Changes, e.ChangesMore = CapChanges(e.Changes, e.ChangesMore, budget)
}

// CapChanges keeps changes within budget bytes of JSON: values clipped,
// whole entries while they fit, then entries without their values, the
// rest counted in more.
func CapChanges(cs []Change, more, budget int) ([]Change, int) {
	if len(cs) == 0 {
		return nil, more
	}
	out := make([]Change, 0, len(cs))
	size := 2
	for i, c := range cs {
		c.Path = clip(c.Path, changePathMax)
		c.From, c.To = clip(c.From, changeValueMax), clip(c.To, changeValueMax)
		n := changeSize(c)
		if size+n > budget-min(changePathsOnly, budget/3) {
			// The rest: paths alone while they fit.
			for _, c := range cs[i:] {
				c = Change{Path: clip(c.Path, changePathMax), Kind: c.Kind}
				if n := changeSize(c); size+n <= budget {
					out = append(out, c)
					size += n
				} else {
					more++
				}
			}
			break
		}
		out = append(out, c)
		size += n
	}
	if len(out) == 0 {
		return nil, more
	}
	return out, more
}

func changeSize(c Change) int {
	b, _ := json.Marshal(c)
	return len(b) + 1
}

// EventHash is the event's hash: SHA-256 (hex) over its JSON without
// Hash (Prev included, which links it to the one before).
func EventHash(e Event) string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func eventSegPath(seg uint64) string { return eventSegPrefix + strconv.FormatUint(seg, 10) }

func eventSeg(seq uint64) uint64 { return (seq - 1) / EventsPerSegment }

func (s *Store) eventHead(q *api.QueryOptions) (uint64, uint64, error) {
	v, _, err := s.c.Variables().Peek(eventHeadPath, q)
	if err != nil || v == nil {
		return 0, 0, err
	}
	n, _ := strconv.ParseUint(v.Items["seg"], 10, 64)
	return n, v.ModifyIndex, nil
}

func (s *Store) eventSegment(seg uint64, q *api.QueryOptions) ([]Event, uint64, bool, error) {
	v, _, err := s.c.Variables().Peek(eventSegPath(seg), q)
	if err != nil || v == nil {
		return nil, 0, false, err
	}
	var evs []Event
	return evs, v.ModifyIndex, true, json.Unmarshal([]byte(v.Items["events"]), &evs)
}

// moveEventHead points the head at seg unless it is there or further.
func (s *Store) moveEventHead(seg uint64) {
	for range 3 {
		cur, idx, err := s.eventHead(nil)
		if err != nil || (idx != 0 && cur >= seg) {
			return
		}
		if s.checkedPut(&api.Variable{Path: eventHeadPath, ModifyIndex: idx,
			Items: api.VariableItems{"seg": strconv.FormatUint(seg, 10)}}) == nil {
			return
		}
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// AppendEvents records events (their Seq is assigned here) and returns them
// numbered.
func (s *Store) AppendEvents(evs []Event) ([]Event, error) {
	out := make([]Event, 0, len(evs))
	for i := range evs {
		evs[i].Detail = clip(evs[i].Detail, 240)
		evs[i].Path = clip(evs[i].Path, 200)
		evs[i].Name = clip(evs[i].Name, 128)
		capEventChanges(&evs[i])
		// The stored form hashes the same after a round trip.
		evs[i].Time = evs[i].Time.UTC().Round(0)
		if evs[i].Time.IsZero() {
			evs[i].Time = time.Now().UTC()
		}
	}
	seg, _, err := s.eventHead(nil)
	if err != nil {
		return nil, err
	}
	for tries := 0; len(evs) > 0; tries++ {
		if tries > 20 {
			return out, errors.New("events: too many concurrent writers")
		}
		cur, idx, _, err := s.eventSegment(seg, nil)
		if err != nil {
			return out, err
		}
		if len(cur) >= EventsPerSegment {
			seg++
			continue
		}
		n := min(len(evs), EventsPerSegment-len(cur))
		batch := make([]Event, n)
		copy(batch, evs[:n])
		// The chain: the newest stored event's hash (of the segment
		// before when this one is new).
		prev := ""
		if len(cur) > 0 {
			prev = cur[len(cur)-1].Hash
		} else if seg > 0 {
			before, _, _, err := s.eventSegment(seg-1, nil)
			if err != nil {
				return out, err
			}
			if len(before) > 0 {
				prev = before[len(before)-1].Hash
			}
		}
		for i := range batch {
			batch[i].Seq = seg*EventsPerSegment + uint64(len(cur)+i) + 1
			batch[i].Prev, batch[i].Hash = prev, ""
			batch[i].Hash = EventHash(batch[i])
			prev = batch[i].Hash
		}
		b, _ := json.Marshal(append(cur, batch...))
		if err := s.checkedPut(&api.Variable{Path: eventSegPath(seg), ModifyIndex: idx,
			Items: api.VariableItems{"events": string(b)}}); err != nil {
			continue // another replica appended: read the segment again
		}
		if idx == 0 { // a new segment: move the head, drop the oldest
			s.moveEventHead(seg)
			if seg >= EventSegmentsMax {
				s.c.Variables().Delete(eventSegPath(seg-EventSegmentsMax), nil)
			}
		}
		out = append(out, batch...)
		evs = evs[n:]
	}
	return out, nil
}

// LatestEventSeq is the number of the newest event (0: none yet).
func (s *Store) LatestEventSeq() (uint64, error) {
	seg, _, err := s.eventHead(nil)
	if err != nil {
		return 0, err
	}
	var last uint64
	for {
		evs, _, ok, err := s.eventSegment(seg, nil)
		if err != nil {
			return 0, err
		}
		if !ok {
			return last, nil
		}
		if len(evs) > 0 {
			last = evs[len(evs)-1].Seq
		}
		if len(evs) < EventsPerSegment {
			return last, nil
		}
		seg++
	}
}

// EventScan is how far a read of the log may go.
const eventScanSegs = 20

// EventsAfter returns up to limit events with Seq > after, oldest first,
// that keep returns true for, and the cursor to continue from: the last
// event looked at (also when it was filtered out).
func (s *Store) EventsAfter(after uint64, limit int, keep func(*Event) bool) ([]Event, uint64, error) {
	out, next, _, err := s.eventsAfter(after, limit, keep, Stale, false)
	return out, next, err
}

// EventsAfterStrict is EventsAfter for a reader that must not pass an
// event unseen (audit log streaming): it reads from the leader and never
// reads across a gap in the numbers. When the events right after `after`
// left the log (dropped segments), it returns no events and gone, the
// number of the last missing one, so the caller can count them and move
// its cursor there; a gap after events it looked at ends the read there.
func (s *Store) EventsAfterStrict(after uint64, limit int, keep func(*Event) bool) (out []Event, next, gone uint64, err error) {
	return s.eventsAfter(after, limit, keep, nil, true)
}

func (s *Store) eventsAfter(after uint64, limit int, keep func(*Event) bool, q *api.QueryOptions, strict bool) ([]Event, uint64, uint64, error) {
	out := []Event{}
	next := after
	head, _, err := s.eventHead(q)
	if err != nil {
		return nil, after, 0, err
	}
	seg := after / EventsPerSegment
	if head >= EventSegmentsMax && seg < head-EventSegmentsMax+1 {
		seg = head - EventSegmentsMax + 1 // older ones were dropped
	}
	for range eventScanSegs {
		evs, _, ok, err := s.eventSegment(seg, q)
		if err != nil {
			return nil, after, 0, err
		}
		if !ok {
			if seg < head { // a hole (dropped while we read): skip it
				seg++
				continue
			}
			break
		}
		for i := range evs {
			if evs[i].Seq <= after {
				continue
			}
			if strict && evs[i].Seq != next+1 { // events in between left the log
				if next == after {
					return []Event{}, after, evs[i].Seq - 1, nil
				}
				return out, next, 0, nil
			}
			if len(out) >= limit {
				return out, next, 0, nil
			}
			next = evs[i].Seq
			if keep(&evs[i]) {
				out = append(out, evs[i])
			}
		}
		if len(evs) < EventsPerSegment {
			break
		}
		seg++
	}
	return out, next, 0, nil
}

// EventsBefore returns up to limit events with Seq < before (0 = from the
// newest), newest first, and the cursor to continue from (0: nothing older).
func (s *Store) EventsBefore(before uint64, limit int, keep func(*Event) bool) ([]Event, uint64, error) {
	out := []Event{}
	head, _, err := s.eventHead(Stale)
	if err != nil {
		return nil, 0, err
	}
	seg := head
	if before == 0 {
		for { // the head may lag behind a new segment
			if _, _, ok, err := s.eventSegment(seg+1, Stale); err != nil || !ok {
				break
			}
			seg++
		}
	} else if before == 1 {
		return out, 0, nil
	} else {
		seg = min(head+1, eventSeg(before-1))
	}
	var next uint64
	for range eventScanSegs {
		evs, _, ok, err := s.eventSegment(seg, Stale)
		if err != nil {
			return nil, 0, err
		}
		if ok {
			for i := len(evs) - 1; i >= 0; i-- {
				if before != 0 && evs[i].Seq >= before {
					continue
				}
				if len(out) >= limit {
					return out, next, nil
				}
				next = evs[i].Seq
				if keep(&evs[i]) {
					out = append(out, evs[i])
				}
			}
		} else if seg+1 < head {
			break // dropped: nothing older
		}
		if seg == 0 {
			return out, 0, nil
		}
		seg--
	}
	return out, next, nil
}

// ---------- webhooks ----------

const (
	webhookPrefix      = "flotila/webhooks/hooks/"
	webhookStatePrefix = "flotila/webhooks/state/"
	webhooksLeasePath  = "flotila/webhooks/lease"

	// WebhookRecentMax deliveries are kept per webhook.
	WebhookRecentMax = 30
)

// Webhook sends a project's events, signed with Secret, to URL.
type Webhook struct {
	ID      string    `json:"id"` // <project>--<name>
	Project string    `json:"project"`
	Name    string    `json:"name"`
	URL     string    `json:"url"`
	Secret  string    `json:"secret"`
	Events  []string  `json:"events,omitempty"` // empty = all
	Paused  bool      `json:"paused,omitempty"`
	By      string    `json:"created_by,omitempty"`
	Created time.Time `json:"created,omitzero"`
}

// WebhookDelivery is one attempt to send an event.
type WebhookDelivery struct {
	Seq     uint64    `json:"seq"`
	Type    string    `json:"type"`
	Time    time.Time `json:"time"`
	Attempt int       `json:"attempt"`
	Status  int       `json:"status,omitempty"` // HTTP status (0: no response)
	Error   string    `json:"error,omitempty"`
	Ms      int64     `json:"duration_ms"`
	GaveUp  bool      `json:"gave_up,omitempty"`
	Test    bool      `json:"test,omitempty"` // a test delivery
}

// WebhookState is where a webhook is in the event log.
type WebhookState struct {
	Cursor   uint64            `json:"cursor"`   // the last event handled
	Attempts int               `json:"attempts"` // failed attempts of event Cursor+...
	Next     time.Time         `json:"next,omitzero"`
	Recent   []WebhookDelivery `json:"recent"` // newest first
}

// Add records a delivery.
func (st *WebhookState) Add(d WebhookDelivery) {
	d.Error = clip(d.Error, 200)
	st.Recent = append([]WebhookDelivery{d}, st.Recent...)
	if len(st.Recent) > WebhookRecentMax {
		st.Recent = st.Recent[:WebhookRecentMax]
	}
}

func (s *Store) GetWebhook(id string) (*Webhook, error) {
	v, _, err := s.c.Variables().Peek(webhookPrefix+id, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var h Webhook
	return &h, json.Unmarshal([]byte(v.Items["webhook"]), &h)
}

func (s *Store) PutWebhook(h *Webhook) error {
	b, _ := json.Marshal(h)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: webhookPrefix + h.ID, Items: api.VariableItems{"webhook": string(b)}}, nil)
	return err
}

func (s *Store) DeleteWebhook(id string) error {
	if _, err := s.c.Variables().Delete(webhookPrefix+id, nil); err != nil {
		return err
	}
	_, err := s.c.Variables().Delete(webhookStatePrefix+id, nil)
	return err
}

func (s *Store) ListWebhooks() ([]*Webhook, error) {
	metas, _, err := s.c.Variables().PrefixList(webhookPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Webhook{}
	for _, m := range metas {
		if h, err := s.GetWebhook(strings.TrimPrefix(m.Path, webhookPrefix)); err == nil {
			out = append(out, h)
		}
	}
	return out, nil
}

func (s *Store) WebhookState(id string) (*WebhookState, error) {
	v, _, err := s.c.Variables().Peek(webhookStatePrefix+id, nil)
	if err != nil {
		return nil, err
	}
	st := &WebhookState{Recent: []WebhookDelivery{}}
	if v == nil {
		return st, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), st); err != nil {
		return nil, fmt.Errorf("webhook state %s: %w", id, err)
	}
	return st, nil
}

func (s *Store) PutWebhookState(id string, st *WebhookState) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: webhookStatePrefix + id, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// TakeWebhooksLease makes owner the replica that delivers webhooks.
func (s *Store) TakeWebhooksLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(webhooksLeasePath, owner, now, until)
}

// ChainBreak is where the hash chain does not hold.
type ChainBreak struct {
	Seq    uint64 `json:"seq"`
	Reason string `json:"reason"`
}

// ChainReport is the result of VerifyEvents.
type ChainReport struct {
	OK        bool         `json:"ok"`
	From      uint64       `json:"from"` // the first event checked
	To        uint64       `json:"to"`   // the last one
	Checked   int          `json:"checked"`
	Unchained int          `json:"unchained"` // recorded before the chain (no hash)
	Head      string       `json:"head,omitempty"`
	Breaks    []ChainBreak `json:"breaks"`
}

// VerifyEvents checks the chain from event from to event to (0: the
// newest), over the segments still kept: every hash matches its event,
// every Prev the hash before it, and no number is missing. Events
// recorded before the chain had no hash: they are counted, not checked.
func (s *Store) VerifyEvents(from, to uint64) (*ChainReport, error) {
	rep := &ChainReport{Breaks: []ChainBreak{}}
	head, _, err := s.eventHead(nil)
	if err != nil {
		return nil, err
	}
	first := uint64(0)
	if head >= EventSegmentsMax {
		first = head - EventSegmentsMax + 1
	}
	seg := first
	if from > 1 && eventSeg(from-1) > seg { // from the event before from
		seg = eventSeg(from - 1)
	}
	var last *Event // the event before, as stored
	brk := func(seq uint64, why string) {
		if len(rep.Breaks) < 100 {
			rep.Breaks = append(rep.Breaks, ChainBreak{seq, why})
		}
	}
	for ; ; seg++ {
		evs, _, ok, err := s.eventSegment(seg, nil)
		if err != nil {
			return nil, err
		}
		if !ok {
			if seg < head {
				brk(seg*EventsPerSegment+1, fmt.Sprintf("segment %d is missing", seg))
				last = nil
				continue
			}
			break
		}
		for i := range evs {
			e := &evs[i]
			if (from > 0 && e.Seq < from) || (to > 0 && e.Seq > to) {
				if from > 0 && e.Seq == from-1 {
					last = e
				}
				continue
			}
			if rep.From == 0 {
				rep.From = e.Seq
			}
			rep.To = e.Seq
			rep.Checked++
			if last != nil && e.Seq != last.Seq+1 {
				brk(e.Seq, fmt.Sprintf("events %d-%d are missing", last.Seq+1, e.Seq-1))
			}
			if e.Hash == "" {
				if last != nil && last.Hash != "" {
					brk(e.Seq, "no hash after a hashed event")
				} else {
					rep.Unchained++
				}
				last = e
				continue
			}
			if EventHash(*e) != e.Hash {
				brk(e.Seq, "the event does not match its hash (changed)")
			}
			if last != nil && e.Prev != last.Hash {
				brk(e.Seq, "prev does not match the hash of the event before (changed, removed or reordered)")
			}
			last = e
			rep.Head = e.Hash
		}
		if to > 0 && len(evs) > 0 && evs[len(evs)-1].Seq >= to {
			break
		}
		if len(evs) < EventsPerSegment {
			break
		}
	}
	rep.OK = len(rep.Breaks) == 0
	return rep, nil
}

// EventsRange calls fn for the kept events with from <= Seq <= to (0:
// the newest), oldest first, until fn returns false.
func (s *Store) EventsRange(from, to uint64, fn func(Event) bool) error {
	head, _, err := s.eventHead(Stale)
	if err != nil {
		return err
	}
	seg := uint64(0)
	if head >= EventSegmentsMax {
		seg = head - EventSegmentsMax + 1
	}
	if from > 0 && eventSeg(from) > seg {
		seg = eventSeg(from)
	}
	for ; ; seg++ {
		evs, _, ok, err := s.eventSegment(seg, Stale)
		if err != nil {
			return err
		}
		if !ok {
			if seg < head {
				continue
			}
			return nil
		}
		for _, e := range evs {
			if e.Seq < from || (to > 0 && e.Seq > to) {
				continue
			}
			if !fn(e) {
				return nil
			}
		}
		if len(evs) < EventsPerSegment || (to > 0 && len(evs) > 0 && evs[len(evs)-1].Seq >= to) {
			return nil
		}
	}
}
