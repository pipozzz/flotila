// Package mask replaces known secret values in text: an app's output
// (logs, build output, runs, cron tails, terminal recordings) shown to
// people with ••••<KEY> in place of each value, so a viewer sees which
// secret leaked but not the secret itself.
//
// A Matcher is built once from the values (and their URL-encoded and
// base64 forms) as one Aho-Corasick automaton: a line is scanned once
// whatever the number of secrets, and a line without any costs no
// allocation.
package mask

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Prefix starts every replacement.
const Prefix = "••••"

// MinLen is the shortest value masked: shorter ones match ordinary text.
const MinLen = 8

// Limits keep a matcher small whatever an app's env holds.
const (
	MaxSecrets  = 500
	MaxValueLen = 8 << 10
	maxPatterns = 4000
	maxBytes    = 1 << 20
)

// Secret is one value to hide and the key it is shown as.
type Secret struct {
	Key   string
	Value string
}

// Matcher finds and replaces the secrets' values. A nil *Matcher masks
// nothing.
type Matcher struct {
	root  [256]int32
	nodes []node
	pats  []pattern
	// keys: the distinct keys, for Keys.
	keys []string
}

type edge struct {
	b    byte
	next int32
}

type node struct {
	edges []edge // sorted by b (the root uses root)
	fail  int32
	out   int32 // pattern ending here, -1: none
	dict  int32 // nearest node on the fail chain with out >= 0, -1: none
}

type pattern struct {
	n   int    // length
	key string // shown as Prefix+key
}

// Eligible says whether a value is worth masking: long enough, not a
// boolean or a number, not a reference left unresolved, and not one of
// the exclude values (the app's own domains).
func Eligible(v string, exclude ...string) bool {
	v = strings.TrimSpace(v)
	if len(v) < MinLen || len(v) > MaxValueLen || strings.Contains(v, "${{") {
		return false
	}
	switch strings.ToLower(v) {
	case "true", "false", "yes", "no", "on", "off", "null", "none", "disabled", "enabled":
		return false
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return false
	}
	for _, x := range exclude {
		if x != "" && strings.EqualFold(v, x) {
			return false
		}
	}
	return true
}

// Variants are the forms of a value that are looked for: itself, URL
// query and path encoding, base64 (standard and URL alphabets, without
// padding so a padded text matches too) and, for a multi-line value (a
// PEM key), each long line on its own (output is masked line by line).
func Variants(v string) []string {
	out := []string{v}
	add := func(s string) {
		if len(s) >= MinLen && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(url.QueryEscape(v))
	add(url.PathEscape(v))
	add(base64.RawStdEncoding.EncodeToString([]byte(v)))
	add(base64.RawURLEncoding.EncodeToString([]byte(v)))
	if strings.ContainsAny(v, "\r\n") {
		for _, l := range strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == '\r' }) {
			if l = strings.TrimSpace(l); len(l) >= 16 {
				add(l)
			}
		}
	}
	return out
}

// New builds a matcher of the secrets' eligible values and their
// variants (nil when there is nothing to mask). The same value under two
// keys is shown as the first key in sorted order.
func New(secrets []Secret) *Matcher {
	secrets = slices.Clone(secrets)
	slices.SortStableFunc(secrets, func(a, b Secret) int { return strings.Compare(a.Key, b.Key) })
	m := &Matcher{nodes: []node{{fail: 0, out: -1, dict: -1}}}
	seen := map[string]bool{}
	total, count := 0, 0
	for _, s := range secrets {
		if count >= MaxSecrets {
			break
		}
		if !Eligible(s.Value) {
			continue
		}
		count++
		added := false
		for _, p := range Variants(strings.TrimSpace(s.Value)) {
			if seen[p] || len(m.pats) >= maxPatterns || total+len(p) > maxBytes {
				continue
			}
			seen[p] = true
			total += len(p)
			m.insert(p, s.Key)
			added = true
		}
		if added && !slices.Contains(m.keys, s.Key) {
			m.keys = append(m.keys, s.Key)
		}
	}
	if len(m.pats) == 0 {
		return nil
	}
	m.build()
	return m
}

// Keys are the keys whose values the matcher hides.
func (m *Matcher) Keys() []string {
	if m == nil {
		return nil
	}
	return slices.Clone(m.keys)
}

// Len is the number of patterns (values and their variants).
func (m *Matcher) Len() int {
	if m == nil {
		return 0
	}
	return len(m.pats)
}

func (m *Matcher) child(n int32, b byte) int32 {
	es := m.nodes[n].edges
	for _, e := range es {
		if e.b == b {
			return e.next
		}
		if e.b > b {
			break
		}
	}
	return -1
}

func (m *Matcher) insert(p, key string) {
	cur := int32(0)
	for i := 0; i < len(p); i++ {
		b := p[i]
		nx := m.child(cur, b)
		if nx < 0 {
			nx = int32(len(m.nodes))
			m.nodes = append(m.nodes, node{out: -1, dict: -1})
			es := m.nodes[cur].edges
			j, _ := slices.BinarySearchFunc(es, b, func(e edge, b byte) int { return int(e.b) - int(b) })
			m.nodes[cur].edges = slices.Insert(es, j, edge{b: b, next: nx})
		}
		cur = nx
	}
	if m.nodes[cur].out < 0 {
		m.nodes[cur].out = int32(len(m.pats))
		m.pats = append(m.pats, pattern{n: len(p), key: key})
	}
}

// build sets the fail and dictionary links (breadth first) and the
// root's dense table.
func (m *Matcher) build() {
	for i := range m.root {
		m.root[i] = 0
	}
	var queue []int32
	for _, e := range m.nodes[0].edges {
		m.root[e.b] = e.next
		m.nodes[e.next].fail = 0
		queue = append(queue, e.next)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, e := range m.nodes[n].edges {
			f := m.nodes[n].fail
			for {
				if c := m.step(f, e.b); c >= 0 {
					m.nodes[e.next].fail = c
					break
				}
				if f == 0 {
					m.nodes[e.next].fail = 0
					break
				}
				f = m.nodes[f].fail
			}
			fn := m.nodes[e.next].fail
			if m.nodes[fn].out >= 0 {
				m.nodes[e.next].dict = fn
			} else {
				m.nodes[e.next].dict = m.nodes[fn].dict
			}
			queue = append(queue, e.next)
		}
	}
}

// step: the node after b from n without following fail links (the root
// always has one: itself when nothing starts with b).
func (m *Matcher) step(n int32, b byte) int32 {
	if n == 0 {
		return m.root[b]
	}
	return m.child(n, b)
}

type match struct {
	start, end int
	pat        int32
}

// find returns the matches to replace: leftmost first, the longest at a
// position, never overlapping.
func (m *Matcher) find(b []byte) []match {
	var all []match
	cur := int32(0)
	for i := 0; i < len(b); i++ {
		c := b[i]
		for {
			if nx := m.step(cur, c); nx >= 0 {
				cur = nx
				break
			}
			cur = m.nodes[cur].fail
		}
		for o := cur; o > 0; o = m.nodes[o].dict {
			if p := m.nodes[o].out; p >= 0 {
				all = append(all, match{start: i + 1 - m.pats[p].n, end: i + 1, pat: p})
			}
			if m.nodes[o].dict < 0 {
				break
			}
		}
	}
	if len(all) <= 1 {
		return all
	}
	slices.SortFunc(all, func(x, y match) int {
		if x.start != y.start {
			return x.start - y.start
		}
		return y.end - x.end
	})
	out := all[:0]
	last := -1
	for _, x := range all {
		if x.start >= last {
			out = append(out, x)
			last = x.end
		}
	}
	return out
}

// Bytes returns b with every secret replaced (b itself when none is in
// it) and the keys found, in order of appearance (a key once).
func (m *Matcher) Bytes(b []byte) ([]byte, []string) {
	if m == nil || len(b) < MinLen {
		return b, nil
	}
	ms := m.find(b)
	if len(ms) == 0 {
		return b, nil
	}
	var buf bytes.Buffer
	buf.Grow(len(b))
	var keys []string
	at := 0
	for _, x := range ms {
		buf.Write(b[at:x.start])
		k := m.pats[x.pat].key
		buf.WriteString(Prefix)
		buf.WriteString(k)
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
		at = x.end
	}
	buf.Write(b[at:])
	return buf.Bytes(), keys
}

// String is Bytes for a string.
func (m *Matcher) String(s string) (string, []string) {
	if m == nil || len(s) < MinLen {
		return s, nil
	}
	if out, keys := m.Bytes([]byte(s)); keys != nil {
		return string(out), keys
	}
	return s, nil
}
