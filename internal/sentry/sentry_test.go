package sentry

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// pyEvent is shaped like sentry-python's: a chained exception, frames
// with module and in_app, user/request/breadcrumbs that must not stay.
const pyEvent = `{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","timestamp":"2026-12-26T11:59:30.123456Z","platform":"python",
"level":"error","release":"shop@1.4.2","environment":"production","server_name":"c0ffee",
"user":{"email":"ann@example.com","ip_address":"203.0.113.9"},
"request":{"url":"https://shop.example.com/cart","headers":{"Authorization":"Bearer abc","Cookie":"s=1"},"cookies":"s=1"},
"breadcrumbs":{"values":[{"message":"SELECT 1"}]},"tags":{"k":"v"},
"contexts":{"trace":{"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","span_id":"00f067aa0ba902b7"}},
"exception":{"values":[
 {"type":"KeyError","value":"'sku'","module":null,"stacktrace":{"frames":[
  {"filename":"shop/cart.py","abs_path":"/app/shop/cart.py","module":"shop.cart","function":"load","lineno":10,"in_app":true,"vars":{"password":"hunter2"}}]}},
 {"type":"ValueError","value":"bad cart for ann@example.com from 203.0.113.9","module":"builtins","stacktrace":{"frames":[
  {"filename":"django/core/handlers/base.py","module":"django.core.handlers.base","function":"_get_response","lineno":197,"in_app":false},
  {"filename":"shop/views.py","module":"shop.views","function":"checkout","lineno":42,"in_app":true},
  {"filename":"shop/cart.py","module":"shop.cart","function":"total","lineno":88,"in_app":true}]}}]}}`

// jsEvent is shaped like @sentry/browser's: the list form some older
// SDKs send, URLs as file names, a fingerprint with the default.
const jsEvent = `{"event_id":"b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6","timestamp":1798286390.5,"platform":"javascript",
"exception":{"values":[{"type":"TypeError","value":"Cannot read properties of undefined (reading 'id')","stacktrace":{"frames":[
 {"filename":"https://cdn.example.com/assets/vendor.js?v=3","function":"r","lineno":1,"in_app":false},
 {"filename":"https://shop.example.com/assets/app-4f2a.js?token=x","function":"renderCart","lineno":120,"colno":5,"in_app":true}]}}]},
"fingerprint":["{{ default }}","checkout"]}`

func envelope(items ...string) []byte {
	out := `{"event_id":"9ec79c33ec9942ab8353589fcb2e04dc","sent_at":"2026-12-26T12:00:00Z","dsn":"https://k@h/api/sentry/1"}` + "\n"
	for _, it := range items {
		out += it
	}
	return []byte(out)
}

func TestParsePython(t *testing.T) {
	// sentry-python writes lengths; a session item follows the event.
	b := envelope(`{"type":"event","length":`+strconv.Itoa(len(pyEvent))+`,"content_type":"application/json"}`+"\n"+pyEvent+"\n",
		`{"type":"session"}`+"\n"+`{"sid":"x","status":"ok"}`+"\n")
	env, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if env.EventID != "9ec79c33ec9942ab8353589fcb2e04dc" || len(env.Items) != 2 || env.Items[0].Type != "event" || env.Items[1].Type != "session" {
		t.Fatalf("%+v", env)
	}
	e, err := ParseEvent(env.Items[0].Payload, now)
	if err != nil {
		t.Fatal(err)
	}
	if !e.HasException() || e.Release != "shop@1.4.2" || e.Environment != "production" || e.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" ||
		!e.Time.Equal(time.Date(2026, 12, 26, 11, 59, 30, 123456000, time.UTC)) {
		t.Fatalf("%+v", e)
	}
	s := e.Summarize()
	if s.Type != "ValueError" || s.Culprit != "shop.cart in total" || len(s.Frames) != 2 || s.Frames[0] != "shop/cart.py:88 in total" ||
		s.Frames[1] != "shop/views.py:42 in checkout" || len(s.Fingerprint) != 16 {
		t.Fatalf("%+v", s)
	}
	if s.Title() != "ValueError: bad cart for <email> from <ip>" {
		t.Fatalf("title %q", s.Title())
	}
	text := e.Text()
	for _, bad := range []string{"ann@", "203.0.113.9", "hunter2", "Bearer", "SELECT", "c0ffee"} {
		if strings.Contains(text, bad) {
			t.Fatalf("%q kept: %s", bad, text)
		}
	}
	if !strings.HasPrefix(text, "ValueError: bad cart") || !strings.Contains(text, "Caused by: KeyError: 'sku'") ||
		!strings.Contains(text, "(release shop@1.4.2, environment production)") {
		t.Fatalf("text: %s", text)
	}
	// Another line number, another message: the same group.
	e2, _ := ParseEvent([]byte(strings.NewReplacer(`"lineno":88`, `"lineno":91`, "bad cart for", "bad basket of").Replace(pyEvent)), now)
	if e2.Summarize().Fingerprint != s.Fingerprint {
		t.Fatal("line numbers change the group")
	}
	// Another function: another group.
	e3, _ := ParseEvent([]byte(strings.Replace(pyEvent, `"function":"total"`, `"function":"subtotal"`, 1)), now)
	if e3.Summarize().Fingerprint == s.Fingerprint {
		t.Fatal("frames do not key the group")
	}
}

func TestParseJS(t *testing.T) {
	// The JS SDK writes no lengths.
	env, err := Parse(envelope(`{"type":"event"}` + "\n" + strings.ReplaceAll(jsEvent, "\n", "")))
	if err != nil || len(env.Items) != 1 {
		t.Fatalf("%v %+v", err, env)
	}
	e, err := ParseEvent(env.Items[0].Payload, now)
	if err != nil {
		t.Fatal(err)
	}
	s := e.Summarize()
	if s.Culprit != "assets/app-4f2a.js in renderCart" || s.Frames[0] != "assets/app-4f2a.js:120 in renderCart" || len(s.Frames) != 1 {
		t.Fatalf("%+v", s)
	}
	if strings.Contains(e.Text(), "token=") || strings.Contains(e.Text(), "shop.example.com") {
		t.Fatalf("text: %s", e.Text())
	}
	// The fingerprint keys it: without "checkout" another group.
	e2, _ := ParseEvent([]byte(strings.Replace(jsEvent, `,"checkout"`, "", 1)), now)
	if e2.Summarize().Fingerprint == s.Fingerprint {
		t.Fatal("fingerprint ignored")
	}
	// A timestamp far off: now.
	e3, _ := ParseEvent([]byte(strings.Replace(jsEvent, "1798286390.5", "1", 1)), now)
	if !e3.Time.Equal(now) {
		t.Fatalf("time %v", e3.Time)
	}
}

func TestParseRefuses(t *testing.T) {
	for name, b := range map[string]string{
		"header":     "not json\n",
		"item":       `{}` + "\n" + `{"type":` + "\n",
		"length":     `{}` + "\n" + `{"type":"event","length":99}` + "\n{}",
		"negative":   `{}` + "\n" + `{"type":"event","length":-1}` + "\n{}",
		"too many":   `{}` + "\n" + strings.Repeat(`{"type":"x"}`+"\n{}\n", MaxItems+1),
		"too large ": "{}\n" + strings.Repeat(" ", MaxEnvelope),
	} {
		if _, err := Parse([]byte(b)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	big := `{"type":"event","length":` + strconv.Itoa(MaxEvent+1) + "}\n" + strings.Repeat("x", MaxEvent+1)
	env, err := Parse(envelope(big))
	if err != nil || len(env.Items) != 1 || !env.Items[0].TooLarge || env.Items[0].Payload != nil {
		t.Fatalf("%v %+v", err, env)
	}
	// A message without an exception is no error group.
	e, err := ParseEvent([]byte(`{"message":"hello","exception":{"values":[{"stacktrace":{"frames":[]}}]}}`), now)
	if err != nil || e.HasException() {
		t.Fatalf("%v %+v", err, e)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(envelope(`{"type":"event","length":` + strconv.Itoa(len(pyEvent)) + "}\n" + pyEvent + "\n"))
	f.Add(envelope(`{"type":"event"}` + "\n" + strings.ReplaceAll(jsEvent, "\n", "")))
	f.Add([]byte("{}\n{\"type\":\"event\",\"length\":0}\n\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		env, err := Parse(b)
		if err != nil {
			return
		}
		for _, it := range env.Items {
			if len(it.Payload) > MaxEvent {
				t.Fatal("payload over the limit")
			}
			e, err := ParseEvent(it.Payload, now)
			if err != nil || !e.HasException() {
				continue
			}
			s := e.Summarize()
			if len(s.Fingerprint) != 16 || len(s.Title()) > 200 || len(e.Text()) > 8<<10 {
				t.Fatalf("%+v", s)
			}
		}
	})
}
