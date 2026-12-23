// Package netiso computes the network isolation rules between projects:
// one document for the whole cluster that every node agent turns into
// iptables rules for its own containers (DESIGN.md "Network isolation
// between projects").
//
// The document is text, one entry per line:
//
//	flotila-netiso 1
//	mode enforce|audit
//	project <name>                  a project (the agent's fallback for new jobs)
//	job <namespace>/<job> <group>   a job's group (by Nomad's job name label)
//	alloc <alloc id> <group>        an allocation's group
//	chain <chain> <group>           a protected group's chain
//	rule <iptables rule>            -A lines; @{group} = each local container of it
//
// Groups: "platform", "legacy" (apps and databases from before projects)
// and "p:<project>". A container in no group is unknown: it reaches
// platform ports and the outside, never a protected group's ports.
package netiso

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	ModeOff     = "off"
	ModeAudit   = "audit"
	ModeEnforce = "enforce"

	Platform = "platform"
	Legacy   = "legacy"

	// Main is the chain the agent hooks into DOCKER-USER for traffic
	// that starts in a local container.
	Main = "FLOTILA-ISO"

	// SystemNamespace holds platform jobs (render.SystemNamespace).
	SystemNamespace = "flotila-system"
	buildPrefix     = "flotila-build-"
	sep             = "--"

	// MaxDoc: the compressed document must fit one Nomad variable
	// (64 KiB) with its other items.
	MaxDoc = 60 << 10
)

// ValidMode reports whether m is a mode.
func ValidMode(m string) bool { return m == ModeOff || m == ModeAudit || m == ModeEnforce }

// Job is what the rules need of a Nomad job.
type Job struct {
	Namespace string
	ID        string
	Name      string
	ParentID  string
	Meta      map[string]string
}

// Alloc is a running (or starting) allocation with its host ports.
type Alloc struct {
	ID        string
	Namespace string
	JobID     string
	NodeID    string
	Ports     []Port
}

// Port is a host port of an allocation.
type Port struct {
	Label  string
	HostIP string
	Value  int
}

// Input is the cluster as the rules see it.
type Input struct {
	Mode     string
	Jobs     []Job
	Allocs   []Alloc
	Projects []string
	// Trusted: admin's namespace/job patterns treated as platform (a
	// trailing * matches a prefix).
	Trusted []string
	// NodeAddrs: node ID -> its private address, for ports without a
	// host IP.
	NodeAddrs map[string]string
}

// Endpoint is a protected host port.
type Endpoint struct {
	Addr  string `json:"addr"`
	Port  int    `json:"port"`
	Group string `json:"group"`
	Alloc string `json:"alloc"`
	Node  string `json:"node"`
	Job   string `json:"job"`
}

// Ruleset is the computed document.
type Ruleset struct {
	Mode      string
	Projects  []string
	Jobs      map[string]string // namespace/job -> group
	Allocs    map[string]string // alloc ID -> group
	Groups    []string          // protected groups, sorted
	Endpoints []Endpoint
	Unknown   []string // namespace/job of running allocations in no group
	Rules     []string
}

var (
	projectRe = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	// jobKeyRe: the namespace/job names the document carries (anything
	// else stays unknown: a space would break the line format).
	jobKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.~:-]{1,128}/[A-Za-z0-9_.~:@-]{1,256}$`)
	allocRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	groupRe  = regexp.MustCompile(`^(platform|legacy|p:[a-z][a-z0-9-]{0,62})$`)
	chainRe  = regexp.MustCompile(`^FLOTILA-ISO-[0-9A-F]{8}$`)
	// TrustedRe: one trusted_jobs entry.
	TrustedRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}/[A-Za-z0-9_.@-]{1,128}\*?$`)
)

// RuleRe is the grammar of a rule line. The agent applies only lines
// that match the same expression (NETISO_RULE_RE in bootstrap.sh; a test
// keeps them equal): a document cannot add any other iptables rule.
const RuleRe = `^-A FLOTILA-ISO(-[0-9A-F]{8})? (-m conntrack --ctstate RELATED,ESTABLISHED |-s @\{[a-z0-9:-]+\} |-d @\{[a-z0-9:-]+\} |-d [0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}/32 -p (tcp|udp) -m (tcp|udp) --dport [0-9]{1,5} )?-j (RETURN|DROP|FLOTILA-ISO-[0-9A-F]{8})$`

var ruleRe = regexp.MustCompile(RuleRe)

// ValidRule reports whether a rule line is in the grammar.
func ValidRule(l string) bool { return ruleRe.MatchString(l) }

// Chain is a protected group's chain: FLOTILA-ISO- and 8 hex digits
// (iptables chain names are at most 28 characters).
func Chain(group string) string {
	h := sha256.Sum256([]byte(group))
	return Main + "-" + strings.ToUpper(hex.EncodeToString(h[:4]))
}

// ProjectOf is the project of a group ("" for platform and legacy).
func ProjectOf(group string) string {
	p, _ := strings.CutPrefix(group, "p:")
	if p == group {
		return ""
	}
	return p
}

// projectPrefix is the project an ID starts with (<project>--...).
func projectPrefix(id string) string {
	p, _, ok := strings.Cut(id, sep)
	if !ok || !projectRe.MatchString(p) {
		return ""
	}
	return p
}

// Trusted reports whether namespace/job matches one of the patterns.
func Trusted(patterns []string, ns, job string) bool {
	key := ns + "/" + job
	for _, p := range patterns {
		if pre, ok := strings.CutSuffix(p, "*"); ok {
			if strings.HasPrefix(key, pre) {
				return true
			}
		} else if key == p {
			return true
		}
	}
	return false
}

// appKinds: jobs of apps and databases that carry flotila.project (empty
// for records from before projects).
var appKinds = map[string]bool{"app": true, "db": true, "cron": true, "release": true, "run": true}

// Classify is a job's group ("" = unknown). A child job (periodic,
// dispatch) is classified by its parent.
func Classify(j Job, projects map[string]bool, trusted []string) string {
	id := j.ID
	if j.ParentID != "" {
		id = j.ParentID
	}
	ns := j.Namespace
	if ns == "" {
		ns = "default"
	}
	if Trusted(trusted, ns, id) {
		return Platform
	}
	if p := j.Meta["flotila.project"]; p != "" {
		if projectRe.MatchString(p) {
			return "p:" + p
		}
		return ""
	}
	switch ns {
	case SystemNamespace:
		if app, ok := strings.CutPrefix(id, buildPrefix); ok {
			// A build runs the project's Dockerfile: the project's.
			if p := projectPrefix(app); p != "" {
				return "p:" + p
			}
			return Legacy
		}
		return Platform
	case "default":
		if appKinds[j.Meta["flotila"]] {
			return Legacy
		}
		if p := projectPrefix(id); p != "" && projects[p] {
			return "p:" + p
		}
		if id == "flotila" || strings.HasPrefix(id, "flotila-") {
			return Platform
		}
	}
	return ""
}

// Build computes the rules.
func Build(in Input) *Ruleset {
	rs := &Ruleset{Mode: in.Mode, Jobs: map[string]string{}, Allocs: map[string]string{}}
	if rs.Mode != ModeAudit {
		rs.Mode = ModeEnforce
	}
	projects := map[string]bool{}
	for _, p := range in.Projects {
		if projectRe.MatchString(p) && !projects[p] {
			projects[p] = true
			rs.Projects = append(rs.Projects, p)
		}
	}
	sort.Strings(rs.Projects)
	byJob := map[string]string{} // ns/id -> group (also unknown "")
	for _, j := range in.Jobs {
		ns := cmpOr(j.Namespace, "default")
		g := Classify(j, projects, in.Trusted)
		byJob[ns+"/"+j.ID] = g
		if j.ParentID != "" || g == "" {
			continue
		}
		for _, n := range []string{j.ID, j.Name} {
			if k := ns + "/" + n; n != "" && jobKeyRe.MatchString(k) {
				rs.Jobs[k] = g
			}
		}
	}
	protected := map[string]bool{}
	seen := map[string]bool{}
	unknown := map[string]bool{}
	for _, a := range in.Allocs {
		ns := cmpOr(a.Namespace, "default")
		g, ok := byJob[ns+"/"+a.JobID]
		if !ok {
			// The job list was read before the allocation's job existed:
			// classify by its ID alone.
			g = Classify(Job{Namespace: ns, ID: a.JobID}, projects, in.Trusted)
		}
		if g == "" {
			unknown[ns+"/"+a.JobID] = true
			continue
		}
		if allocRe.MatchString(a.ID) {
			rs.Allocs[a.ID] = g
		}
		if g == Platform {
			continue
		}
		protected[g] = true
		for _, p := range a.Ports {
			addr := p.HostIP
			if ip, err := netip.ParseAddr(addr); err != nil || !ip.Is4() || ip.IsUnspecified() {
				addr = in.NodeAddrs[a.NodeID]
			}
			ip, err := netip.ParseAddr(addr)
			if err != nil || !ip.Is4() || ip.IsUnspecified() || p.Value < 1 || p.Value > 65535 {
				continue
			}
			k := addr + ":" + strconv.Itoa(p.Value)
			if seen[k] {
				continue
			}
			seen[k] = true
			rs.Endpoints = append(rs.Endpoints, Endpoint{Addr: addr, Port: p.Value, Group: g, Alloc: a.ID, Node: a.NodeID, Job: ns + "/" + a.JobID})
		}
	}
	for g := range protected {
		rs.Groups = append(rs.Groups, g)
	}
	sort.Strings(rs.Groups)
	for k := range unknown {
		rs.Unknown = append(rs.Unknown, k)
	}
	sort.Strings(rs.Unknown)
	sort.Slice(rs.Endpoints, func(i, j int) bool {
		a, b := rs.Endpoints[i], rs.Endpoints[j]
		if a.Addr != b.Addr {
			return netip.MustParseAddr(a.Addr).Less(netip.MustParseAddr(b.Addr))
		}
		return a.Port < b.Port
	})
	rs.Rules = rs.rules()
	return rs
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (rs *Ruleset) rules() []string {
	last := "DROP"
	if rs.Mode == ModeAudit {
		last = "RETURN"
	}
	out := []string{
		"-A " + Main + " -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN",
		"-A " + Main + " -s @{" + Platform + "} -j RETURN",
	}
	for _, g := range rs.Groups {
		out = append(out, fmt.Sprintf("-A %s -d @{%s} -j %s", Main, g, Chain(g)))
	}
	for _, e := range rs.Endpoints {
		for _, proto := range []string{"tcp", "udp"} {
			out = append(out, fmt.Sprintf("-A %s -d %s/32 -p %s -m %s --dport %d -j %s", Main, e.Addr, proto, proto, e.Port, Chain(e.Group)))
		}
	}
	for _, g := range rs.Groups {
		c := Chain(g)
		out = append(out, fmt.Sprintf("-A %s -s @{%s} -j RETURN", c, g), fmt.Sprintf("-A %s -j %s", c, last))
	}
	return out
}

// Text is the document the agents read.
func (rs *Ruleset) Text() string {
	var b strings.Builder
	b.WriteString("flotila-netiso 1\n")
	b.WriteString("mode " + rs.Mode + "\n")
	for _, p := range rs.Projects {
		b.WriteString("project " + p + "\n")
	}
	for _, k := range sortedKeys(rs.Jobs) {
		b.WriteString("job " + k + " " + rs.Jobs[k] + "\n")
	}
	for _, k := range sortedKeys(rs.Allocs) {
		b.WriteString("alloc " + k + " " + rs.Allocs[k] + "\n")
	}
	for _, g := range rs.Groups {
		b.WriteString("chain " + Chain(g) + " " + g + "\n")
	}
	for _, r := range rs.Rules {
		b.WriteString("rule " + r + "\n")
	}
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Hash identifies a document (the agents report the hash they applied).
func Hash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:8])
}

// Pack compresses a document for its variable (gzip, base64).
func Pack(text string) (string, error) {
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if _, err := io.WriteString(z, text); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	s := base64.StdEncoding.EncodeToString(b.Bytes())
	if len(s) > MaxDoc {
		return "", fmt.Errorf("the isolation rules take %d KiB compressed, more than a variable holds (%d endpoints)", len(s)>>10, strings.Count(text, "\nrule ")/2)
	}
	return s, nil
}

// Unpack reverses Pack.
func Unpack(s string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(z, 16<<20))
	return string(b), err
}

// Validate checks a document line by line as the agent does.
func Validate(text string) error {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 2 || lines[0] != "flotila-netiso 1" {
		return fmt.Errorf("not a flotila-netiso 1 document")
	}
	for i, l := range lines[1:] {
		kind, rest, _ := strings.Cut(l, " ")
		f := strings.Fields(rest)
		ok := false
		switch kind {
		case "mode":
			ok = len(f) == 1 && (f[0] == ModeAudit || f[0] == ModeEnforce)
		case "project":
			ok = len(f) == 1 && projectRe.MatchString(f[0])
		case "job":
			ok = len(f) == 2 && jobKeyRe.MatchString(f[0]) && groupRe.MatchString(f[1])
		case "alloc":
			ok = len(f) == 2 && allocRe.MatchString(f[0]) && groupRe.MatchString(f[1])
		case "chain":
			ok = len(f) == 2 && chainRe.MatchString(f[0]) && groupRe.MatchString(f[1])
		case "rule":
			ok = ValidRule(rest)
		}
		if !ok {
			return fmt.Errorf("line %d: not in the grammar: %q", i+2, l)
		}
	}
	return nil
}

// GroupOfChain maps the chains back to groups (the agents report packet
// counts by chain).
func (rs *Ruleset) GroupOfChain() map[string]string {
	m := map[string]string{}
	for _, g := range rs.Groups {
		m[Chain(g)] = g
	}
	return m
}

// Nodes is the set of nodes that host a group's endpoints.
func (rs *Ruleset) Nodes(group string) []string {
	var out []string
	for _, e := range rs.Endpoints {
		if e.Group == group && !slices.Contains(out, e.Node) {
			out = append(out, e.Node)
		}
	}
	sort.Strings(out)
	return out
}
