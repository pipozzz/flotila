package secretscan

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Test values are assembled at run time so this file holds no string a
// scanner (ours or a forge's) takes for a real credential.
func fake(parts ...string) string { return strings.Join(parts, "") }

var (
	awsKey    = fake("AKIA", "Q3EGTKZ7X5NB2WPL")
	ghToken   = fake("ghp_", strings.Repeat("aB3dE5", 6))
	glToken   = fake("glpat-", "x7Y9z1A3b5C7d9E1f3G5")
	slackTok  = fake("xoxb-", "1234567890-abcdefghij")
	stripeKey = fake("sk_", "live_", "4eC39HqLyjWDarjtT1zdp7dc")
	gcpKey    = fake("AIza", "SyD-9tSrke72PouQMnMX-a7eZSW0jkFMBWY")
	jwtTok    = fake("eyJ", "hbGciOiJIUzI1NiJ9", ".eyJ", "zdWIiOiIxMjM0NTY3ODkwIn0", ".dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U")
	generic   = fake("Zq8", "xK2vP9mW4tR7yB1nL6")
)

func TestScan(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string // rule:line
	}{
		{"aws", "id = " + awsKey + "\n", []string{"aws_access_key:1"}},
		{"github in env", "\nGITHUB_TOKEN=" + ghToken + "\n", []string{"github_token:2"}},
		{"gitlab", "x: " + glToken, []string{"gitlab_token:1"}},
		{"slack", "token: '" + slackTok + "'", []string{"slack_token:1"}},
		{"stripe", "STRIPE=" + stripeKey, []string{"stripe_key:1"}},
		{"gcp", `"api": "` + gcpKey + `"`, []string{"gcp_api_key:1"}},
		{"jwt", "Authorization: Bearer " + jwtTok, []string{"jwt:1"}},
		{"private key", "a\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----\n", []string{"private_key:2"}},
		{"generic", `API_KEY = "` + generic + `"`, []string{"generic_secret:1"}},
		{"generic yaml", "  client_secret: " + generic, []string{"generic_secret:1"}},
		{"generic low entropy", `password = "aaaaaaaaaaaaaaaa1"`, nil},
		{"generic no digit", `secret_key_base = "Rails.application.credentials"`, nil},
		{"generic short", `token = "ab12"`, nil},
		{"reference", `DATABASE_PASSWORD=${{db.PASSWORD}}`, nil},
		{"two on a line", awsKey + " " + ghToken, []string{"aws_access_key:1", "github_token:1"}},
		{"plain", "hello world\nnothing here\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, h := range Scan([]byte(c.in)) {
				got = append(got, fmt.Sprintf("%s:%d", h.Rule, h.Line))
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestRulesPortable(t *testing.T) {
	for _, r := range Rules {
		if strings.Contains(strings.ReplaceAll(r.Pattern, `\t`, ""), `\`) {
			t.Errorf("%s: backslash in the pattern", r.Name)
		}
		if !ruleRe.MatchString(r.Name) || r.Title == "" {
			t.Errorf("%s: name or title", r.Name)
		}
		if strings.Contains(r.Pattern, "${") {
			t.Errorf("%s: Nomad would interpolate ${", r.Name)
		}
	}
	if strings.Contains(AWK(), "${") {
		t.Error("the awk program holds ${ (Nomad interpolates it)")
	}
}

func TestIgnoreRE(t *testing.T) {
	re := regexp.MustCompilePOSIX(IgnoreRE([]string{"testdata/", "*.pem", "docs/**/*.md", "a?c.txt", "**/fixtures/*", "../x", "/abs"}))
	for p, want := range map[string]bool{
		"testdata/key":     true,
		"testdata/sub/key": true,
		"x/testdata/key":   true,
		"key.pem":          true,
		"a/b/key.pem":      true,
		"docs/x.md":        true,
		"docs/a/b/x.md":    true,
		"src/docs/x.md":    false,
		"abc.txt":          true,
		"sub/abc.txt":      true,
		"fixtures/k":       true,
		"a/b/fixtures/k":   true,
		"a/b/fixtures/c/k": false,
		"main.go":          false,
		"keyxpem":          false,
		"testdatax/key":    false,
		"../x":             false,
		"abs":              false,
	} {
		if re.MatchString(p) != want {
			t.Errorf("%s: got %v", p, !want)
		}
	}
	if IgnoreRE(nil) != "" || IgnoreRE([]string{"../x"}) != "" {
		t.Error("no globs: empty")
	}
	if strings.Contains(IgnoreRE([]string{"a.b/*+c @-_"}), `\`) {
		t.Error("backslash")
	}
}

func TestParseLog(t *testing.T) {
	f := Finding{File: "config/prod.env", Line: 3, Rule: "aws_access_key", Hash: Hash(awsKey)}
	log := strings.Join([]string{
		"flotila: building x",
		MarkLine(FindingMark, f, Prefix(awsKey)),
		FindingMark + "bad line",
		FindingMark + "jwt 0123456789abcdef 1 " + "!!! eA==",
		SummaryMark + "block changed 0123456789abcdef0123456789abcdef01234567 10 1 2 3 1 0 0",
		BlockedLine + ": remove",
		FindingMark + "jwt 0123456789abcdef 1 - eA==", // after the summary: not the scan's
		SummaryMark + "warn all - 1 0 0 0 0 0 0",
	}, "\n")
	res := ParseLog([]byte(log))
	if res == nil || len(res.Findings) != 1 || res.Findings[0] != (Finding{File: "config/prod.env", Line: 3, Rule: "aws_access_key", Hash: Hash(awsKey), Prefix: "AKIA"}) {
		t.Fatalf("%+v", res)
	}
	s := res.Summary
	if s == nil || s.Mode != "block" || s.Scope != "changed" || s.Scanned != 10 || s.Skipped != 1 || s.Excluded != 2 || s.Total != 3 || s.Ignored != 1 || s.Truncated || !res.Blocked {
		t.Fatalf("%+v", s)
	}
	if ParseLog([]byte("flotila: building x\n")) != nil {
		t.Fatal("no scan: nil")
	}
}

// awkPrograms are the awk interpreters at hand: busybox's (the build
// image's) first.
func awkPrograms(t *testing.T) [][]string {
	var out [][]string
	if p, err := exec.LookPath("busybox"); err == nil {
		out = append(out, []string{p, "awk"})
	}
	for _, n := range []string{"mawk", "gawk"} {
		if p, err := exec.LookPath(n); err == nil {
			out = append(out, []string{p})
		}
	}
	if len(out) == 0 {
		t.Skip("no awk")
	}
	return out
}

// runAWK scans files (path -> content) with the awk program and answers
// "<path>:<line>:<rule>:<value>" per finding and the summary line.
func runAWK(t *testing.T, awk []string, files map[string]string, changed []string, ign string) ([]string, string) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	out := filepath.Join(dir, "v")
	os.MkdirAll(out, 0o755)
	var list []string
	for p, c := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(src, p)), 0o755)
		if err := os.WriteFile(filepath.Join(src, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		list = append(list, p)
	}
	slices.Sort(list)
	os.WriteFile(filepath.Join(dir, "list"), []byte(strings.Join(list, "\n")+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "big"), nil, 0o644)
	ch := ""
	if changed != nil {
		ch = filepath.Join(dir, "changed")
		os.WriteFile(ch, []byte(strings.Join(changed, "\n")+"\n"), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "scan.awk"), []byte(AWK()), 0o644)
	args := append(slices.Clone(awk[1:]), "-v", "LIST="+filepath.Join(dir, "list"), "-v", "BIG="+filepath.Join(dir, "big"),
		"-v", "CHANGED="+ch, "-v", "OUT="+out, "-v", "IGN="+ign, "-f", filepath.Join(dir, "scan.awk"))
	cmd := exec.Command(awk[0], args...)
	cmd.Dir = src
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", awk, err, b)
	}
	var got []string
	sum := ""
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		p := strings.Fields(l)
		switch {
		case len(p) == 4 && p[0] == "F":
			v, _ := os.ReadFile(filepath.Join(out, p[1]+".v"))
			f, _ := os.ReadFile(filepath.Join(out, p[1]+".f"))
			got = append(got, fmt.Sprintf("%s:%s:%s:%s", f, p[3], p[2], v))
		case len(p) == 7 && p[0] == "S":
			sum = l
		default:
			t.Fatalf("%v: unexpected output %q", awk, l)
		}
	}
	return got, sum
}

func goScan(files map[string]string) []string {
	var keys []string
	for k := range files {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		for _, h := range Scan([]byte(files[k])) {
			out = append(out, fmt.Sprintf("%s:%d:%s:%s", k, h.Line, h.Rule, h.Value))
		}
	}
	return out
}

var corpus = []string{
	"id = " + awsKey + "\nGITHUB_TOKEN=" + ghToken + "\n",
	"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n",
	"-----BEGIN EC PRIVATE KEY-----",
	`API_KEY = "` + generic + `"` + "\n  token: '" + slackTok + "'\r\n",
	"export AUTH_TOKEN:=" + generic + " # " + glToken,
	"jwt " + jwtTok + " and " + jwtTok,
	"stripe " + stripeKey + "\x01\x7f é ü " + gcpKey,
	"AccountKey=" + strings.Repeat("aB3+", 21) + "xY==;",
	"abc8Q~" + strings.Repeat("aZ_9.", 7) + "\n",
	"https://hooks.slack.com/services/T0000/B0000/" + strings.Repeat("x", 24),
	"password=" + generic + "\npassword=" + generic + awsKey,
	"",
	"\n\n\n",
}

func TestAWKMatchesGo(t *testing.T) {
	for _, awk := range awkPrograms(t) {
		files := map[string]string{}
		for i, c := range corpus {
			files[fmt.Sprintf("d%d/f%d.txt", i%3, i)] = c
		}
		files["-"] = "x " + awsKey
		files[`q"t\tb\\s.env`] = "k=" + glToken
		files["a b.env"] = "k=" + ghToken
		got, sum := runAWK(t, awk, files, nil, "")
		want := goScan(files)
		if !slices.Equal(sortCopy(got), sortCopy(want)) {
			t.Errorf("%v:\n got %q\nwant %q", awk, got, want)
		}
		if sum != fmt.Sprintf("S %d 0 0 %d 0 0", len(files), len(want)) {
			t.Errorf("%v: summary %q", awk, sum)
		}
		// Only changed files, ignored paths left out.
		got, sum = runAWK(t, awk, files, []string{"d0/f0.txt", "d1/f1.txt", "a b.env"}, IgnoreRE([]string{"d1/"}))
		if want := goScan(map[string]string{"d0/f0.txt": files["d0/f0.txt"], "a b.env": files["a b.env"]}); !slices.Equal(sortCopy(got), sortCopy(want)) {
			t.Errorf("%v changed:\n got %q\nwant %q", awk, got, want)
		}
		if !strings.HasPrefix(sum, "S 2 0 1 ") {
			t.Errorf("%v: summary %q", awk, sum)
		}
	}
}

func sortCopy(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

func FuzzScan(f *testing.F) {
	for _, c := range corpus {
		f.Add(c)
	}
	f.Fuzz(func(t *testing.T, s string) {
		hits := Scan([]byte(s))
		if !slices.Equal(hits, scan([]byte(s), false)) {
			t.Fatalf("the anchors change the result: %q", s)
		}
		lines := strings.Count(s, "\n") + 1
		for _, h := range hits {
			if h.Line < 1 || h.Line > lines || h.Value == "" || RuleTitle(h.Rule) == "" {
				t.Fatalf("%+v", h)
			}
			if !strings.Contains(s, strings.SplitN(h.Value, "\n", 2)[0]) {
				t.Fatalf("value not in the input: %+v", h)
			}
			if len(Hash(h.Value)) != 16 || len(Prefix(h.Value)) > 4 {
				t.Fatal("hash or prefix")
			}
		}
	})
}

func FuzzParseLog(f *testing.F) {
	f.Add(MarkLine(FindingMark, Finding{File: "a", Line: 1, Rule: "jwt", Hash: "0123456789abcdef"}, "eyJh") + "\n" + SummaryMark + "warn all - 1 0 0 1 0 0 0")
	f.Add(FindingMark + "x 0123456789abcdef 1 - " + "AA==")
	f.Fuzz(func(t *testing.T, s string) {
		res := ParseLog([]byte(s))
		if res == nil {
			return
		}
		for _, x := range res.Findings {
			if len(x.Prefix) > 4*3 || !IsHash(x.Hash) || x.Line < 1 || x.File == "" {
				t.Fatalf("%+v", x)
			}
			if strings.ContainsAny(x.File+x.Prefix, "\x00\n\r") {
				t.Fatalf("control character: %q", x.File)
			}
		}
		if len(res.Findings) > MaxFindings {
			t.Fatal("too many")
		}
		_ = strconv.Itoa(len(res.Findings))
	})
}

func TestLog2(t *testing.T) {
	for _, x := range []float64{1, 0.5, 0.25, 0.3, 0.01, 1.0 / 3, 0.9999} {
		if d := log2(x) - math.Log2(x); d > 1e-12 || d < -1e-12 {
			t.Errorf("log2(%v) = %v, want %v", x, log2(x), math.Log2(x))
		}
	}
}
