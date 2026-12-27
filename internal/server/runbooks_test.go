package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestValidRunbook(t *testing.T) {
	for _, ok := range []string{"", "https://wiki.example.com/runbooks/db#lag", "http://10.0.0.5/rb", "notes", "notes#on-call", "notes#db-2"} {
		if err := validRunbook(ok, true); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"javascript:alert(1)", "data:text/html,x", "ftp://example.com/x", "//example.com/x", "/relative", "example.com",
		"https://", "https://user:pw@example.com/", "https://example.com/a b", "https://example.com/\x00", "https://example.com/ ",
		"notes#", "notes#Heading", "notes#a b", "notes#-x", "notes/x", "https://example.com/" + strings.Repeat("a", runbookMax),
		"JAVASCRIPT:alert(1)", " javascript:alert(1)",
	} {
		if err := validRunbook(bad, true); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := validRunbook("notes#x", false); err == nil {
		t.Error("notes accepted for a node alert")
	}
	if err := validRunbook("https://example.com/rb", false); err != nil {
		t.Error(err)
	}
}

func TestRunbookLink(t *testing.T) {
	tg := runbookTargets{apps: map[string]bool{"shop--prod--web": true}, dbs: map[string]bool{"shop--prod--pg": true}}
	cases := []struct {
		rule         store.AlertRule
		target, base string
		want         string
	}{
		{store.AlertRule{Kind: "service_down"}, "shop--prod--web", "", "https://flotila.dev/guide/runbooks#service-down"},
		{store.AlertRule{Kind: "crash_loop", Runbook: "https://wiki.example.com/crash"}, "shop--prod--web", "", "https://wiki.example.com/crash"},
		{store.AlertRule{Kind: "crash_loop", Runbook: "notes#on-call"}, "shop--prod--web", "https://flotila.example.com", "https://flotila.example.com/#/apps/shop--prod--web?note=on-call"},
		{store.AlertRule{Kind: "db_connections", Runbook: "notes"}, "shop--prod--pg", "", "#/addons/shop--prod--pg"},
		{store.AlertRule{Kind: "check_down", Runbook: "notes#x"}, "homepage", "", "https://flotila.dev/guide/runbooks#check-down"}, // not an app
		{store.AlertRule{Kind: "nope"}, "x", "", ""},
	}
	for _, c := range cases {
		if got := runbookLink(&c.rule, c.target, tg, c.base); got != c.want {
			t.Errorf("%+v %s: %q, want %q", c.rule, c.target, got, c.want)
		}
	}
	// Every built-in kind has a section in the docs.
	for _, k := range alertKinds {
		if !strings.HasSuffix(defaultRunbook(k.Kind), "#"+strings.ReplaceAll(k.Kind, "_", "-")) || !isBareURL(defaultRunbook(k.Kind)) {
			t.Errorf("kind %s: %q", k.Kind, defaultRunbook(k.Kind))
		}
	}
}

// The runbook travels from the condition to the firing alert, the event,
// its text, the resolution and the template data.
func TestRunbookOnAlerts(t *testing.T) {
	st := &store.NotifyState{}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	c := condition{Key: "crash_loop/shop--prod--web/web", Event: "crash_loop", Name: "shop--prod--web", Project: "shop",
		Detail: "crashed 3 times", Rule: "crash_loop", Runbook: "https://wiki.example.com/crash"}
	_, out := evalAlerts(st, []condition{c}, nil, now, nil)
	if len(out) != 1 || out[0].Runbook != c.Runbook || st.Firing[c.Key].Runbook != c.Runbook {
		t.Fatalf("fired %+v %+v", out, st.Firing)
	}
	if txt := out[0].text(); !strings.Contains(txt, "\nRunbook: https://wiki.example.com/crash") {
		t.Fatalf("text %q", txt)
	}
	if d := notifyTemplateData(out[0]); d["Runbook"] != c.Runbook {
		t.Fatalf("template data %v", d["Runbook"])
	}
	_, out = evalAlerts(st, nil, nil, now.Add(time.Minute), nil)
	if len(out) != 1 || !out[0].Resolved || out[0].Runbook != c.Runbook || strings.Contains(out[0].text(), "Runbook") {
		t.Fatalf("resolved %+v %q", out, out[0].text())
	}
	// A UI address (notes without a public URL) is not printed.
	e := event{Event: "crash_loop", Name: "shop--prod--web", Runbook: "#/apps/shop--prod--web?note=x"}
	if strings.Contains(e.text(), "Runbook") || notifyTemplateData(e)["Runbook"] != "" {
		t.Fatalf("relative runbook printed: %q", e.text())
	}
}

func TestRunbookTemplatesAndKinds(t *testing.T) {
	e := tmplSample("crash_loop")
	if e.Runbook == "" {
		t.Fatal("sample alert without a runbook")
	}
	for _, kind := range []string{"slack", "discord", "teams", "mattermost", "googlechat", "webhook"} {
		out, err := renderNotifyTemplate("{{.Title}} {{.Runbook}}", kind, e)
		if err != nil || !strings.Contains(out, e.Runbook) {
			t.Errorf("%s: %q %v", kind, out, err)
		}
	}
	// A runbook with Markdown in it is escaped like any other value.
	e.Runbook = "https://example.com/a_(b)"
	if out, _ := renderNotifyTemplate("{{.Runbook}}", "discord", e); !strings.Contains(out, `\_\(b\)`) {
		t.Errorf("not escaped: %q", out)
	}
	e.Runbook = "https://example.com/rb"
	_, pd := pagerDutyEvent(&store.Channel{Token: "k"}, e, "")
	if b, _ := json.Marshal(pd["links"]); !strings.Contains(string(b), `"href":"https://example.com/rb"`) {
		t.Errorf("pagerduty links %s", b)
	}
	if d := opsgenieAlert(e)["details"].(map[string]string); d["runbook"] != e.Runbook {
		t.Errorf("opsgenie %v", d)
	}
	if b, _ := json.Marshal(teamsCard(e)); !strings.Contains(string(b), `"Action.OpenUrl"`) {
		t.Errorf("teams %s", b)
	}
	e.AckURL = ""
	if m := pushoverMessage(&store.Channel{}, e); m["url"] != e.Runbook {
		t.Errorf("pushover %v", m)
	}
	// The webhook's JSON carries it.
	if b, _ := json.Marshal(e); !strings.Contains(string(b), `"runbook":"https://example.com/rb"`) {
		t.Errorf("webhook %s", b)
	}
}

func TestRunbookDiagnoseAndInbound(t *testing.T) {
	c := judgeAlerts(nil, []dbHealthAlert{
		{Kind: "crash_loop", Rule: "crash_loop", State: "firing", Since: time.Now(), Runbook: "https://flotila.dev/guide/runbooks#crash-loop"},
		{Kind: "memory_high", Rule: "memory_high", State: "pending", Since: time.Now()},
	})
	if len(c.Links) != 1 || c.Links[0].URL != "https://flotila.dev/guide/runbooks#crash-loop" {
		t.Fatalf("links %+v", c.Links)
	}
	body := `{"status":"firing","alerts":[{"status":"firing","fingerprint":"a","labels":{"alertname":"X"},"annotations":{"runbook_url":"https://wiki.example.com/x"}},
	{"status":"firing","fingerprint":"b","labels":{"alertname":"Y"},"annotations":{"runbook_url":"javascript:alert(1)"}}]}`
	as, _, err := parseInbound("alertmanager", []byte(body))
	if err != nil || len(as) != 2 || as[0].Runbook != "https://wiki.example.com/x" || as[1].Runbook != "" {
		t.Fatalf("inbound %+v %v", as, err)
	}
	as, _, _ = parseInbound("generic", []byte(`{"title":"z","runbook":"https://wiki.example.com/z"}`))
	if len(as) != 1 || as[0].Runbook != "https://wiki.example.com/z" {
		t.Fatalf("generic %+v", as)
	}
}

// Every kind's default link has its section in docs/guide/runbooks.md.
func TestRunbookDocsAnchors(t *testing.T) {
	b, err := os.ReadFile("../../docs/guide/runbooks.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range alertKinds {
		anchor := strings.TrimPrefix(defaultRunbook(k.Kind), runbookDocs)
		if !strings.Contains(string(b), "{#"+anchor+"}") {
			t.Errorf("docs/guide/runbooks.md: no section {#%s} for %s", anchor, k.Kind)
		}
	}
}
