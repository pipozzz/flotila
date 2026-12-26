// Package secretscan finds credentials committed to a repository: the
// rule set of a git build's secret scan (source.secret_scan, #829).
//
// The scan runs inside the build job (internal/render), where only a shell
// and busybox awk are at hand: AWK renders the rules as a POSIX awk
// program. Scan is the same algorithm in Go: the reference the awk
// program is tested against (secretscan_test.go runs both on the same
// inputs) and what the fuzzer explores. Patterns are POSIX extended
// regular expressions (leftmost-longest in awk and in Go's CompilePOSIX)
// without backslashes, so an awk string carries them unchanged.
//
// A finding's value never leaves the build job: the job prints a hash
// (Hash) and at most the first 4 characters (MarkLine).
package secretscan

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Rule is one kind of credential.
type Rule struct {
	Name string
	// Pattern: a POSIX ERE without backslashes (a tab is written as \t
	// in the Go string, which awk's string reads the same way).
	Pattern string
	// Lower: matched against the line in ASCII lower case (keywords in any
	// case); the value is still taken from the original line.
	Lower bool
	// Kind: "" the match is the value, "pk" a private key (the header
	// and the next line), "generic" a keyword assignment (the value after
	// the separator, kept only when it looks random).
	Kind string
	// Title: what it is, for people.
	Title string
	// Anchors: literal parts every match contains (one of them, in the
	// line or its lower case per Lower): a cheap index() before the
	// regular expression.
	Anchors []string
}

// Rules is the built-in rule set, specific rules before the generic one
// (a generic hit that contains an earlier rule's value on the same line is
// not reported twice).
var Rules = []Rule{
	{Name: "private_key", Pattern: `-----BEGIN[ A-Z0-9]*PRIVATE KEY-----`, Kind: "pk", Title: "Private key", Anchors: []string{"-----BEGIN"}},
	{Name: "aws_access_key", Pattern: `(AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}`, Title: "AWS access key ID", Anchors: []string{"AKIA", "ASIA", "ABIA", "ACCA"}},
	{Name: "gcp_api_key", Pattern: `AIza[0-9A-Za-z_-]{35}`, Title: "Google Cloud API key", Anchors: []string{"AIza"}},
	{Name: "azure_storage_key", Pattern: `AccountKey=[A-Za-z0-9+/]{86}==`, Title: "Azure storage account key", Anchors: []string{"AccountKey="}},
	{Name: "azure_client_secret", Pattern: `[A-Za-z0-9_~.-]{3}8Q~[A-Za-z0-9_~.-]{31,34}`, Title: "Azure client secret", Anchors: []string{"8Q~"}},
	{Name: "github_token", Pattern: `gh[pousr]_[A-Za-z0-9]{36}`, Title: "GitHub token", Anchors: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}},
	{Name: "github_pat", Pattern: `github_pat_[A-Za-z0-9_]{82}`, Title: "GitHub fine-grained token", Anchors: []string{"github_pat_"}},
	{Name: "gitlab_token", Pattern: `gl(pat|dt|ptt|rt)-[A-Za-z0-9_-]{20}`, Title: "GitLab token", Anchors: []string{"glpat-", "gldt-", "glptt-", "glrt-"}},
	{Name: "slack_token", Pattern: `xox[baprse]-[A-Za-z0-9-]{10,}`, Title: "Slack token", Anchors: []string{"xoxb-", "xoxa-", "xoxp-", "xoxr-", "xoxs-", "xoxe-"}},
	{Name: "slack_webhook", Pattern: `https://hooks[.]slack[.]com/services/[A-Za-z0-9_/]{20,}`, Title: "Slack webhook URL", Anchors: []string{"https://hooks.slack.com/services/"}},
	{Name: "stripe_key", Pattern: `(sk|rk)_live_[A-Za-z0-9]{20,}`, Title: "Stripe live key", Anchors: []string{"_live_"}},
	{Name: "jwt", Pattern: `eyJ[A-Za-z0-9_-]{10,}[.]eyJ[A-Za-z0-9_-]{10,}[.][A-Za-z0-9_-]{10,}`, Title: "JSON Web Token", Anchors: []string{"eyJ"}},
	{Name: "generic_secret", Pattern: `(key|secret|token|passwd|password|pwd|credential)[a-z0-9_.-]*["']?[ \t]*(:=|=|:)[ \t]*["']?[a-z0-9+/=_.~-]{16,}`, Lower: true, Kind: "generic", Title: "High-entropy value assigned to a secret-looking name", Anchors: []string{"key", "secret", "token", "passwd", "password", "pwd", "credential"}},
}

// Limits of a scan.
const (
	// MaxFileSize: larger files are skipped (counted as skipped).
	MaxFileSize = 1 << 20
	// MaxFiles: files scanned at most; the rest is left out (truncated).
	MaxFiles = 10000
	// MaxFindings: findings reported at most (all are counted).
	MaxFindings = 100
	// MinGenericLen and MinEntropy: what a generic assignment's value must
	// have to count (bits per character).
	MinGenericLen = 16
	MinEntropy    = 3.5
)

// RuleTitle is a rule's title ("" for an unknown name).
func RuleTitle(name string) string {
	for _, r := range Rules {
		if r.Name == name {
			return r.Title
		}
	}
	return ""
}

var compiled = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(Rules))
	for i, r := range Rules {
		out[i] = regexp.MustCompilePOSIX(r.Pattern)
	}
	return out
}()

// Hit is a finding with its value: only in the scanning process.
type Hit struct {
	Line  int
	Rule  string
	Value string
}

// Scan scans one text file's content the way the awk program does: lines
// split at "\n" (a last line without one counts), each rule's matches left
// to right.
func Scan(content []byte) []Hit { return scan(content, true) }

// scan without anchors is what the anchors must not change (FuzzScan).
func scan(content []byte, anchors bool) []Hit {
	var out []Hit
	lines := bytes.Split(content, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	pk, pkLine := "", 0
	for i, l := range lines {
		line := string(l)
		if pk != "" {
			out = append(out, Hit{Line: pkLine, Rule: "private_key", Value: pk + "\n" + line})
			pk = ""
		}
		low := asciiLower(line)
		var hits []string
		for ri, r := range Rules {
			s := line
			if r.Lower {
				s = low
			}
			if anchors && !anchored(s, r.Anchors) {
				continue
			}
			off := 0
			for off <= len(s) {
				loc := compiled[ri].FindStringIndex(s[off:])
				if loc == nil || loc[1] == loc[0] {
					break
				}
				m := line[off+loc[0] : off+loc[1]]
				off += loc[1]
				switch r.Kind {
				case "pk":
					pk, pkLine = m, i+1
				case "generic":
					v, ok := genericValue(m)
					if !ok || containsAny(v, hits) {
						continue
					}
					out = append(out, Hit{Line: i + 1, Rule: r.Name, Value: v})
				default:
					hits = append(hits, m)
					out = append(out, Hit{Line: i + 1, Rule: r.Name, Value: m})
				}
			}
		}
	}
	if pk != "" {
		out = append(out, Hit{Line: pkLine, Rule: "private_key", Value: pk})
	}
	return out
}

func anchored(s string, anchors []string) bool {
	for _, a := range anchors {
		if strings.Contains(s, a) {
			return true
		}
	}
	return false
}

func containsAny(v string, hits []string) bool {
	for _, h := range hits {
		if strings.Contains(v, h) {
			return true
		}
	}
	return false
}

// genericValue takes the value out of a generic match (after the first
// ":=", "=" or ":", spaces and a quote) and keeps it when it is long,
// mixes letters and digits and is random enough.
func genericValue(m string) (string, bool) {
	i := strings.IndexAny(m, ":=")
	if i < 0 {
		return "", false
	}
	if m[i] == ':' && i+1 < len(m) && m[i+1] == '=' {
		i++
	}
	v := strings.TrimLeft(m[i+1:], " \t")
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		v = v[1:]
	}
	if len(v) < MinGenericLen {
		return "", false
	}
	letter, digit := false, false
	for _, c := range []byte(v) {
		switch {
		case c >= '0' && c <= '9':
			digit = true
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			letter = true
		}
	}
	if !letter || !digit || Entropy(v) < MinEntropy {
		return "", false
	}
	return v, true
}

// Entropy is the Shannon entropy of s in bits per byte.
func Entropy(s string) float64 {
	if s == "" {
		return 0
	}
	var n [256]int
	for _, c := range []byte(s) {
		n[c]++
	}
	h, l := 0.0, float64(len(s))
	for _, c := range n {
		if c > 0 {
			p := float64(c) / l
			h -= p * log2(p)
		}
	}
	return h
}

// log2 of x in (0, 1] with arithmetic only: busybox awk may be built
// without its math functions, and the awk program computes it the same
// way (halvings, then 2·atanh((x-1)/(x+1)) as a series).
func log2(x float64) float64 {
	k := 0.0
	for x < 0.5 {
		x *= 2
		k--
	}
	z := (x - 1) / (x + 1)
	z2, t, sum := z*z, z, 0.0
	for i := 1; i < 40; i += 2 {
		sum += t / float64(i)
		t *= z2
	}
	return k + 2*sum/0.6931471805599453
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// Hash is a finding's identity: the first 16 hex digits of the value's
// SHA-256 (what source.secret_scan.ignore lists).
func Hash(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])[:16]
}

// Prefix is at most the first 4 bytes of a value.
func Prefix(value string) string { return value[:min(4, len(value))] }

// ConfigHash identifies what a scan looked for: the rules (the awk
// program) and the ignore list. A clean scan is a base for the next build
// only under the same config (a removed ignore entry or new rules read
// every file again).
func ConfigHash(ignore []string) string {
	return Hash(AWK() + "\x00" + strings.Join(ignore, "\n"))
}

var hashRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// IsHash reports whether an ignore entry is a finding's hash.
func IsHash(s string) bool { return hashRe.MatchString(s) }

// AWK is the scan as a POSIX awk program (busybox, mawk and gawk). Its
// variables: LIST (the text files, one path per line), BIG (files over
// MaxFileSize), CHANGED (only these paths; "" all), IGN (an ERE of paths
// left out; "" none) and OUT (a directory). It writes each finding's value
// to OUT/<n>.v and its path to OUT/<n>.f, never to the output, and prints
// "F <n> <rule> <line>" per finding and "S <scanned> <skipped> <ignored
// files> <findings> <truncated> <unreadable>" at the end. The rules are
// regular expression literals (busybox compiles a string given to match()
// on every call, a literal once).
func AWK() string {
	var b strings.Builder
	fmt.Fprintf(&b, "BEGIN {\n  maxfind = %d; maxfiles = %d; minlen = %d; minent = %s\n",
		MaxFindings, MaxFiles, MinGenericLen, strconv.FormatFloat(MinEntropy, 'f', -1, 64))
	b.WriteString(awkHead)
	// Each line through every rule, unrolled: busybox's function calls
	// cost more than the regular expressions.
	b.WriteString("      if (pk != \"\") { emit(\"private_key\", pk \"\\n\" line, f, pkln); pk = \"\" }\n")
	// One pass over the line for every rule's anchors first: most lines
	// have none.
	var cs, lc []string
	for _, r := range Rules {
		for _, a := range r.Anchors {
			e := strings.NewReplacer(".", "[.]", "/", `\/`).Replace(a)
			if r.Lower {
				lc = append(lc, e)
			} else {
				cs = append(cs, e)
			}
		}
	}
	fmt.Fprintf(&b, "      low = tolower(line); nh = 0\n      if (line ~ /%s/ || low ~ /%s/) {\n", strings.Join(cs, "|"), strings.Join(lc, "|"))
	for _, r := range Rules {
		src := "line"
		if r.Lower {
			src = "low"
		}
		var c []string
		for _, a := range r.Anchors {
			c = append(c, fmt.Sprintf("index(%s, %q)", src, a))
		}
		fmt.Fprintf(&b, "      if (%s) {\n        s = %s; off = 0\n", strings.Join(c, " || "), src)
		fmt.Fprintf(&b, "        while (match(s, /%s/) && RLENGTH > 0) {\n", strings.ReplaceAll(r.Pattern, "/", `\/`))
		b.WriteString("          m = substr(line, off + RSTART, RLENGTH); off += RSTART + RLENGTH - 1; s = substr(s, RSTART + RLENGTH)\n")
		switch r.Kind {
		case "pk":
			b.WriteString("          pk = m; pkln = ln\n")
		case "generic":
			fmt.Fprintf(&b, "          v = generic(m)\n          if (v != \"\") { dup = 0; for (j = 1; j <= nh; j++) if (index(v, hit[j]) > 0) dup = 1; if (!dup) emit(%q, v, f, ln) }\n", r.Name)
		default:
			fmt.Fprintf(&b, "          hit[++nh] = m; emit(%q, m, f, ln)\n", r.Name)
		}
		b.WriteString("        }\n      }\n")
	}
	b.WriteString("      }\n")
	b.WriteString(awkTail)
	return b.String()
}

const awkHead = `  while ((getline f < BIG) > 0) big[f] = 1
  close(BIG)
  if (CHANGED != "") {
    while ((getline f < CHANGED) > 0) changed[f] = 1
    close(CHANGED)
  }
  while ((getline f < LIST) > 0) {
    if (f in big) { skipped++; continue }
    if (CHANGED != "" && !(f in changed)) continue
    if (IGN != "" && f ~ IGN) { ignored++; continue }
    if (scanned >= maxfiles) { truncated = 1; break }
    scanned++
    ln = 0; pk = ""
    fp = "./" f
    r = (getline line < fp)
    if (r < 0) { unread++; scanned--; continue }
    while (r > 0) {
      ln++
`

const awkTail = `      r = (getline line < fp)
    }
    close(fp)
    if (pk != "") emit("private_key", pk, f, pkln)
  }
  close(LIST)
  print "S", scanned + 0, skipped + 0, ignored + 0, found + 0, truncated + 0, unread + 0
}
function emit(rule, v, f, ln) {
  found++
  if (found > maxfind) return
  printf "%s", v > (OUT "/" found ".v"); close(OUT "/" found ".v")
  printf "%s", f > (OUT "/" found ".f"); close(OUT "/" found ".f")
  print "F", found, rule, ln
}
function entropy(v,   i, c, n, h, L, cnt) {
  L = length(v); h = 0
  for (i = 1; i <= L; i++) { c = substr(v, i, 1); cnt[c]++ }
  for (c in cnt) { n = cnt[c] / L; h -= n * log2(n) }
  return h
}
function log2(x,   k, z, z2, t, s, i) {
  k = 0
  while (x < 0.5) { x *= 2; k-- }
  z = (x - 1) / (x + 1); z2 = z * z; t = z; s = 0
  for (i = 1; i < 40; i += 2) { s += t / i; t *= z2 }
  return k + 2 * s / 0.6931471805599453
}
function generic(m,   v) {
  if (!match(m, /(:=|=|:)/)) return ""
  v = substr(m, RSTART + RLENGTH)
  sub(/^[ \t]*/, "", v)
  if (substr(v, 1, 1) == "\"" || substr(v, 1, 1) == "'") v = substr(v, 2)
  if (length(v) < minlen) return ""
  if (v !~ /[0-9]/ || v !~ /[A-Za-z]/) return ""
  if (entropy(v) < minent) return ""
  return v
}
`

// MarkLine is the build log line of one finding: rule, hash, line,
// base64 of the value's first 4 bytes and of the path. The shell prints
// the same (render.secretScanStep).
func MarkLine(mark string, f Finding, prefix string) string {
	return fmt.Sprintf("%s%s %s %d %s %s", mark, f.Rule, f.Hash, f.Line,
		b64OrDash(prefix), b64OrDash(f.File))
}

func b64OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// Finding is what the control plane keeps of one: never the value.
type Finding struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Rule   string `json:"rule"`
	Hash   string `json:"hash"`
	Prefix string `json:"prefix,omitempty"`
	// Ignored: the hash or path is on the source's ignore list now (set
	// when read; ignored findings at build time are not printed).
	Ignored bool `json:"ignored,omitempty"`
}

// Summary is a scan's summary line.
type Summary struct {
	Mode      string `json:"mode"`
	Scope     string `json:"scope"`          // "all" or "changed"
	Base      string `json:"base,omitempty"` // the commit changes are from
	Scanned   int    `json:"scanned"`
	Skipped   int    `json:"skipped"`  // over the size limit
	Excluded  int    `json:"excluded"` // paths on the ignore list
	Total     int    `json:"total"`    // findings, ignored ones too
	Ignored   int    `json:"ignored"`  // findings whose hash is ignored
	Truncated bool   `json:"truncated,omitempty"`
	// Unreadable: listed files that could not be opened (a name with a
	// newline); a blocking scan fails on them.
	Unreadable int `json:"unreadable,omitempty"`
}

// Result is what a build's log says about its scan.
type Result struct {
	Summary  *Summary  `json:"summary,omitempty"`
	Findings []Finding `json:"findings"`
	// Blocked: the build stopped on its findings (mode block).
	Blocked bool `json:"blocked,omitempty"`
	// Failed: the scan could not run.
	Failed bool `json:"failed,omitempty"`
}

// Marker lines of the build log (render.secretScanStep prints them).
const (
	FindingMark = "flotila-secret: "
	SummaryMark = "flotila-secret-scan: "
	BlockedLine = "flotila: secret scan: the build is blocked"
	FailedLine  = "flotila: secret scan failed"
)

var ruleRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// ParseLog reads the scan's lines from a build's stdout; nil without a
// summary or a failure line (no scan ran). Only the scan's own lines
// count: nothing after its summary (or failure) but the blocked line, so
// what the build prints later cannot pass for a scan.
func ParseLog(stdout []byte) *Result {
	res := &Result{Findings: []Finding{}}
	seen := false
	for _, line := range bytes.Split(stdout, []byte("\n")) {
		l := string(bytes.TrimRight(line, "\r"))
		if seen {
			if strings.HasPrefix(l, BlockedLine) {
				res.Blocked = true
			}
			continue
		}
		switch {
		case strings.HasPrefix(l, FindingMark):
			if f, ok := parseFinding(strings.TrimPrefix(l, FindingMark)); ok && len(res.Findings) < MaxFindings {
				res.Findings = append(res.Findings, f)
			}
		case strings.HasPrefix(l, SummaryMark):
			if s, ok := parseSummary(strings.TrimPrefix(l, SummaryMark)); ok {
				res.Summary, seen = s, true
			}
		case strings.HasPrefix(l, BlockedLine):
			res.Blocked, seen = true, true
		case strings.HasPrefix(l, FailedLine):
			res.Failed, seen = true, true
		}
	}
	if !seen {
		return nil
	}
	return res
}

func parseFinding(s string) (Finding, bool) {
	p := strings.Fields(s)
	if len(p) != 5 || !ruleRe.MatchString(p[0]) || !IsHash(p[1]) {
		return Finding{}, false
	}
	n, err := strconv.Atoi(p[2])
	if err != nil || n < 1 {
		return Finding{}, false
	}
	f := Finding{Rule: p[0], Hash: p[1], Line: n}
	if p[3] != "-" {
		b, err := base64.StdEncoding.DecodeString(p[3])
		if err != nil || len(b) > 4 {
			return Finding{}, false
		}
		f.Prefix = printable(string(b))
	}
	b, err := base64.StdEncoding.DecodeString(p[4])
	if err != nil || len(b) == 0 || len(b) > 1024 {
		return Finding{}, false
	}
	f.File = printable(string(b))
	return f, true
}

// printable replaces control characters and invalid UTF-8 with "?".
func printable(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError || r < 0x20 || r == 0x7f {
			b.WriteByte('?')
		} else {
			b.WriteString(s[:n])
		}
		s = s[n:]
	}
	return b.String()
}

var baseRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// "<mode> <scope> <base|-> <scanned> <skipped> <excluded> <total> <ignored> <truncated> <unreadable>"
func parseSummary(s string) (*Summary, bool) {
	p := strings.Fields(s)
	if len(p) != 10 || (p[0] != "warn" && p[0] != "block") || (p[1] != "all" && p[1] != "changed") {
		return nil, false
	}
	sum := &Summary{Mode: p[0], Scope: p[1]}
	if p[2] != "-" {
		if !baseRe.MatchString(p[2]) {
			return nil, false
		}
		sum.Base = p[2]
	}
	n := make([]int, 7)
	for i := range n {
		v, err := strconv.Atoi(p[3+i])
		if err != nil || v < 0 {
			return nil, false
		}
		n[i] = v
	}
	sum.Scanned, sum.Skipped, sum.Excluded, sum.Total, sum.Ignored, sum.Truncated, sum.Unreadable = n[0], n[1], n[2], n[3], n[4], n[5] == 1, n[6]
	return sum, true
}

// globChars: what an ignore path may hold.
var globRe = regexp.MustCompile(`^[A-Za-z0-9._/*?@+ -]{1,200}$`)

// ValidGlob reports whether an ignore entry is a usable path glob.
func ValidGlob(g string) bool {
	return globRe.MatchString(g) && !strings.HasPrefix(g, "/") && !strings.Contains(g, "..")
}

// IgnoreRE is an ERE of the path globs (without backslashes): "**"
// any part of a path, "*" and "?" within one segment, a glob without "/"
// (but a trailing one) matches in any directory, a trailing "/" a
// directory's files. "" without globs.
func IgnoreRE(globs []string) string {
	var alts []string
	for _, g := range globs {
		if !ValidGlob(g) {
			continue
		}
		var b strings.Builder
		if !strings.Contains(strings.TrimSuffix(g, "/"), "/") {
			b.WriteString("(.*/)?")
		}
		pat := g
		if strings.HasSuffix(pat, "/") {
			pat += "**"
		}
		for i := 0; i < len(pat); i++ {
			c := pat[i]
			switch {
			case strings.HasPrefix(pat[i:], "**/"):
				b.WriteString("(.*/)?")
				i += 2
			case strings.HasPrefix(pat[i:], "**"):
				b.WriteString(".*")
				i++
			case c == '*':
				b.WriteString("[^/]*")
			case c == '?':
				b.WriteString("[^/]")
			case c == '.' || c == '+':
				b.WriteString("[" + string(c) + "]")
			default:
				b.WriteByte(c)
			}
		}
		alts = append(alts, b.String())
	}
	if len(alts) == 0 {
		return ""
	}
	return "^(" + strings.Join(alts, "|") + ")$"
}
