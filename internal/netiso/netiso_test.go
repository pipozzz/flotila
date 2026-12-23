package netiso

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	projects := map[string]bool{"shop": true, "blog": true, "flotila-x": true}
	trusted := []string{"monitoring/prometheus", "ops/agent-*"}
	for _, c := range []struct {
		j    Job
		want string
	}{
		{Job{Namespace: "default", ID: "shop--prod--web", Meta: map[string]string{"flotila": "app", "flotila.project": "shop"}}, "p:shop"},
		{Job{Namespace: "default", ID: "shop--prod--pg", Meta: map[string]string{"flotila": "db", "flotila.project": "shop"}}, "p:shop"},
		{Job{Namespace: "default", ID: "shop--prod--web--cron-x/periodic-1", ParentID: "shop--prod--web--cron-x"}, "p:shop"},
		{Job{Namespace: "default", ID: "blog--dev--api--release"}, "p:blog"}, // no meta yet: the prefix
		{Job{Namespace: "default", ID: "nope--dev--api"}, ""},                // not a project
		{Job{Namespace: "default", ID: "web", Meta: map[string]string{"flotila": "app"}}, Legacy},
		{Job{Namespace: "default", ID: "flotila"}, Platform},
		{Job{Namespace: "default", ID: "flotila-edge"}, Platform},
		{Job{Namespace: "default", ID: "flotila-pitr-shop--prod--pg"}, Platform},
		{Job{Namespace: "default", ID: "flotila-x--prod--web"}, "p:flotila-x"}, // a project named flotila-x
		{Job{Namespace: "", ID: "flotila"}, Platform},
		{Job{Namespace: SystemNamespace, ID: "flotila-backup-shop--prod--pg"}, Platform},
		{Job{Namespace: SystemNamespace, ID: "flotila-build-shop--prod--web"}, "p:shop"},
		{Job{Namespace: SystemNamespace, ID: "flotila-build-web"}, Legacy},
		{Job{Namespace: SystemNamespace, ID: "flotila-build-web/dispatch-1", ParentID: "flotila-build-web"}, Legacy},
		{Job{Namespace: "monitoring", ID: "prometheus"}, Platform},
		{Job{Namespace: "monitoring", ID: "grafana"}, ""},
		{Job{Namespace: "ops", ID: "agent-1"}, Platform},
		{Job{Namespace: "default", ID: "x", Meta: map[string]string{"flotila.project": "Bad Name"}}, ""},
	} {
		if got := Classify(c.j, projects, trusted); got != c.want {
			t.Errorf("Classify(%s/%s) = %q, want %q", c.j.Namespace, c.j.ID, got, c.want)
		}
	}
}

func sample(mode string) Input {
	return Input{
		Mode:     mode,
		Projects: []string{"shop", "blog"},
		Jobs: []Job{
			{Namespace: "default", ID: "shop--prod--web", Name: "shop--prod--web", Meta: map[string]string{"flotila": "app", "flotila.project": "shop"}},
			{Namespace: "default", ID: "shop--prod--pg", Name: "shop--prod--pg", Meta: map[string]string{"flotila": "db", "flotila.project": "shop"}},
			{Namespace: "default", ID: "blog--prod--web", Name: "blog--prod--web", Meta: map[string]string{"flotila": "app", "flotila.project": "blog"}},
			{Namespace: "default", ID: "flotila", Name: "flotila"},
			{Namespace: SystemNamespace, ID: "flotila-autoscaler", Name: "flotila-autoscaler"},
			{Namespace: "other", ID: "thing", Name: "thing"},
		},
		Allocs: []Alloc{
			{ID: "11111111-1111-1111-1111-111111111111", Namespace: "default", JobID: "shop--prod--web", NodeID: "n1", Ports: []Port{{Label: "http", HostIP: "10.0.0.1", Value: 23001}}},
			{ID: "22222222-2222-2222-2222-222222222222", Namespace: "default", JobID: "shop--prod--pg", NodeID: "n2", Ports: []Port{{Label: "db", HostIP: "", Value: 25432}}},
			{ID: "33333333-3333-3333-3333-333333333333", Namespace: "default", JobID: "blog--prod--web", NodeID: "n1", Ports: []Port{{Label: "http", HostIP: "10.0.0.1", Value: 23002}}},
			{ID: "44444444-4444-4444-4444-444444444444", Namespace: "default", JobID: "flotila", NodeID: "n2", Ports: []Port{{Label: "http", HostIP: "10.0.0.2", Value: 24000}}},
			{ID: "55555555-5555-5555-5555-555555555555", Namespace: "other", JobID: "thing", NodeID: "n2"},
			// A job created after the job list was read.
			{ID: "66666666-6666-6666-6666-666666666666", Namespace: "default", JobID: "blog--prod--new", NodeID: "n2", Ports: []Port{{HostIP: "10.0.0.2", Value: 23003}}},
		},
		NodeAddrs: map[string]string{"n1": "10.0.0.1", "n2": "10.0.0.2"},
	}
}

func TestBuild(t *testing.T) {
	rs := Build(sample(ModeEnforce))
	if !slices.Equal(rs.Groups, []string{"p:blog", "p:shop"}) {
		t.Fatalf("groups %v", rs.Groups)
	}
	if !slices.Equal(rs.Unknown, []string{"other/thing"}) {
		t.Errorf("unknown %v", rs.Unknown)
	}
	// Platform ports are never protected; a port without a host IP uses
	// the node's address.
	var eps []string
	for _, e := range rs.Endpoints {
		eps = append(eps, e.Addr+":"+strconv.Itoa(e.Port)+" "+e.Group)
	}
	want := []string{"10.0.0.1:23001 p:shop", "10.0.0.1:23002 p:blog", "10.0.0.2:23003 p:blog", "10.0.0.2:25432 p:shop"}
	if !slices.Equal(eps, want) {
		t.Errorf("endpoints\n%v\nwant\n%v", eps, want)
	}
	if rs.Allocs["44444444-4444-4444-4444-444444444444"] != Platform || rs.Allocs["66666666-6666-6666-6666-666666666666"] != "p:blog" {
		t.Errorf("allocs %v", rs.Allocs)
	}
	if _, ok := rs.Allocs["55555555-5555-5555-5555-555555555555"]; ok {
		t.Error("an unknown allocation is in the table")
	}
	shop, blog := Chain("p:shop"), Chain("p:blog")
	wantRules := []string{
		"-A FLOTILA-ISO -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN",
		"-A FLOTILA-ISO -s @{platform} -j RETURN",
		"-A FLOTILA-ISO -d @{p:blog} -j " + blog,
		"-A FLOTILA-ISO -d @{p:shop} -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p tcp -m tcp --dport 23001 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p udp -m udp --dport 23001 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p tcp -m tcp --dport 23002 -j " + blog,
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p udp -m udp --dport 23002 -j " + blog,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p tcp -m tcp --dport 23003 -j " + blog,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p udp -m udp --dport 23003 -j " + blog,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p tcp -m tcp --dport 25432 -j " + shop,
		"-A FLOTILA-ISO -d 10.0.0.2/32 -p udp -m udp --dport 25432 -j " + shop,
		"-A " + blog + " -s @{p:blog} -j RETURN",
		"-A " + blog + " -j DROP",
		"-A " + shop + " -s @{p:shop} -j RETURN",
		"-A " + shop + " -j DROP",
	}
	if !slices.Equal(rs.Rules, wantRules) {
		t.Errorf("rules\n%s\nwant\n%s", strings.Join(rs.Rules, "\n"), strings.Join(wantRules, "\n"))
	}
	for _, r := range rs.Rules {
		if !ValidRule(r) {
			t.Errorf("outside the grammar: %s", r)
		}
	}
	if err := Validate(rs.Text()); err != nil {
		t.Fatal(err)
	}
	// Audit counts and returns instead of dropping.
	a := Build(sample(ModeAudit))
	if a.Rules[len(a.Rules)-1] != "-A "+shop+" -j RETURN" || !strings.Contains(a.Text(), "\nmode audit\n") {
		t.Errorf("audit: %v", a.Rules[len(a.Rules)-1])
	}
	// The same cluster gives the same document (written only on a change).
	in := sample(ModeEnforce)
	slices.Reverse(in.Allocs)
	slices.Reverse(in.Jobs)
	if Hash(Build(in).Text()) != Hash(rs.Text()) {
		t.Error("the document depends on the input's order")
	}
	if rs.GroupOfChain()[shop] != "p:shop" || !slices.Equal(rs.Nodes("p:blog"), []string{"n1", "n2"}) {
		t.Error("chain or node lookup")
	}
}

func TestBuildSkipsBadPorts(t *testing.T) {
	in := Input{Mode: ModeEnforce, Projects: []string{"a"},
		Jobs:   []Job{{Namespace: "default", ID: "a--b--c", Meta: map[string]string{"flotila.project": "a"}}},
		Allocs: []Alloc{{ID: "x", JobID: "a--b--c", NodeID: "n", Ports: []Port{{HostIP: "::1", Value: 1}, {HostIP: "0.0.0.0", Value: 2}, {HostIP: "10.0.0.9", Value: 0}, {HostIP: "10.0.0.9", Value: 70000}}}},
	}
	rs := Build(in)
	if len(rs.Endpoints) != 0 {
		t.Errorf("endpoints %v", rs.Endpoints)
	}
	if len(rs.Allocs) != 0 {
		t.Error("an allocation ID that is not a UUID made it into the document")
	}
	// The group is still protected on its node (its containers' ports).
	if !slices.Equal(rs.Groups, []string{"p:a"}) {
		t.Errorf("groups %v", rs.Groups)
	}
}

func TestGrammarRefuses(t *testing.T) {
	for _, l := range []string{
		"-A FLOTILA-ISO -j ACCEPT",
		"-A INPUT -j DROP",
		"-A FLOTILA-ISO -s 0.0.0.0/0 -j RETURN",
		"-A FLOTILA-ISO -d @{p:x} -j DOCKER",
		"-A FLOTILA-ISO -d @{p:x;rm} -j DROP",
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p tcp -m tcp --dport 1 -j DROP -t nat",
		"-I FLOTILA-ISO -j DROP",
		"-A FLOTILA-ISO-1234ABCD -j DNAT --to 1.2.3.4",
		"-A FLOTILA-ISO -d 10.0.0.1/32 -p tcp -m tcp --dport 1 -j DROP\n-A INPUT -j ACCEPT",
	} {
		if ValidRule(l) {
			t.Errorf("accepted: %q", l)
		}
	}
	for _, doc := range []string{
		"",
		"flotila-netiso 2\nmode enforce\n",
		"flotila-netiso 1\nmode off\n",
		"flotila-netiso 1\nmode enforce\njob default/a b c\n",
		"flotila-netiso 1\nmode enforce\nalloc x p:a\n",
		"flotila-netiso 1\nmode enforce\nchain DOCKER p:a\n",
		"flotila-netiso 1\nmode enforce\nexec rm -rf /\n",
		"flotila-netiso 1\nmode enforce\nrule -A FLOTILA-ISO -j ACCEPT\n",
	} {
		if Validate(doc) == nil {
			t.Errorf("valid: %q", doc)
		}
	}
}

func TestPack(t *testing.T) {
	rs := Build(sample(ModeEnforce))
	p, err := Pack(rs.Text())
	if err != nil {
		t.Fatal(err)
	}
	back, err := Unpack(p)
	if err != nil || back != rs.Text() {
		t.Fatalf("round trip: %v", err)
	}
	// A large cluster still fits: 2000 endpoints.
	in := sample(ModeEnforce)
	for i := range 2000 {
		in.Allocs = append(in.Allocs, Alloc{ID: "00000000-0000-0000-0000-" + strings.Repeat("0", 8) + hex4(i), JobID: "shop--prod--web", NodeID: "n1",
			Ports: []Port{{HostIP: "10.0.0.1", Value: 20000 + i}}})
	}
	if _, err := Pack(Build(in).Text()); err != nil {
		t.Errorf("2000 endpoints: %v", err)
	}
}

func hex4(i int) string {
	const h = "0123456789abcdef"
	return string([]byte{h[i>>12&15], h[i>>8&15], h[i>>4&15], h[i&15]})
}

func TestTrusted(t *testing.T) {
	p := []string{"ops/agent-*", "mon/prom"}
	if !Trusted(p, "ops", "agent-7") || !Trusted(p, "mon", "prom") || Trusted(p, "mon", "prom2") || Trusted(p, "ops2", "agent-1") {
		t.Error("Trusted")
	}
	for _, v := range []string{"ops/agent-*", "default/x", "a.b/c@d"} {
		if !TrustedRe.MatchString(v) {
			t.Errorf("refused %q", v)
		}
	}
	for _, v := range []string{"x", "/x", "a/", "a b/c", "a/*", "a/b*c", "a/b c"} {
		if TrustedRe.MatchString(v) {
			t.Errorf("accepted %q", v)
		}
	}
}
