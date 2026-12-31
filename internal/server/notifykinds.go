package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

// Channel kinds besides the chat webhooks: email over SMTP, ntfy,
// Microsoft Teams (a workflow webhook), PagerDuty (Events API v2),
// Mattermost and Google Chat (incoming webhooks), Gotify, Pushover,
// Matrix (client-server API) and Opsgenie (Alert API).

// pagerDutyURL is the Events API (a variable for tests).
var pagerDutyURL = "https://events.pagerduty.com"

// pushoverURL is Pushover's API (a variable for tests).
var pushoverURL = "https://api.pushover.net"

// opsgenieURLs are the Alert API's hosts per region (a variable for tests).
var opsgenieURLs = map[string]string{"us": "https://api.opsgenie.com", "eu": "https://api.eu.opsgenie.com"}

// severity ranks an event for ntfy's priority and PagerDuty's severity:
// 1 info, 2 warning, 3 error, 4 critical.
func (e event) severity() int {
	switch {
	case e.Resolved, strings.HasSuffix(e.Event, "_succeeded"), e.Event == "app_sleep", e.Event == "app_wake", e.Event == "test", e.Event == "digest":
		return 1
	case e.Event == "node_down", e.Event == "storage_down", e.Event == "service_down", e.Event == "check_down", e.Event == "db_failover", e.Event == "lockdown_enabled":
		return 4
	case e.Event == "update_available", e.Event == "flotila_update_available", e.Event == "vulnerabilities_found", slices.Contains(alertEvents, e.Event):
		return 2
	}
	return 3
}

// title is the first line of the text: the subject of an email, the
// title of an ntfy message or a Teams card, PagerDuty's summary.
func (e event) title() string {
	t, _, _ := strings.Cut(e.text(), "\n")
	return t
}

func (e event) detail() string {
	_, d, _ := strings.Cut(e.text(), "\n")
	return d
}

// ntfyMessage is a JSON publish to the server's root URL.
func ntfyMessage(c *store.Channel, e event) map[string]any {
	prio := []int{3, 3, 4, 4, 5}[e.severity()]
	if e.Event == "test" {
		prio = 3
	} else if e.severity() == 1 {
		prio = 2
	}
	title, body := e.title(), e.detail()
	if body == "" {
		body = title
	}
	return map[string]any{"topic": c.Topic, "title": title, "message": body, "priority": prio,
		"tags": []string{"flotila", e.Event}}
}

// teamsCard is an Adaptive Card for a Teams workflow ("When a Teams
// webhook request is received"), which posts it to a chat or channel.
func teamsCard(e event) map[string]any {
	body := []map[string]any{{"type": "TextBlock", "text": e.title(), "weight": "Bolder", "size": "Medium", "wrap": true}}
	if d := e.detail(); d != "" {
		body = append(body, map[string]any{"type": "TextBlock", "text": d, "wrap": true})
	}
	facts := []map[string]string{{"title": "Event", "value": e.Event}}
	if e.Project != "" {
		facts = append(facts, map[string]string{"title": "Project", "value": e.Project})
	}
	facts = append(facts, map[string]string{"title": "Time", "value": e.Time.UTC().Format(time.RFC3339)})
	body = append(body, map[string]any{"type": "FactSet", "facts": facts})
	content := map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"type": "AdaptiveCard", "version": "1.4", "body": body}
	if rb := absoluteRunbook(e.Runbook); rb != "" && !e.Resolved {
		content["actions"] = []map[string]string{{"type": "Action.OpenUrl", "title": "Runbook", "url": rb}}
	}
	return map[string]any{"type": "message", "attachments": []map[string]any{{
		"contentType": "application/vnd.microsoft.card.adaptive", "content": content,
	}}}
}

// pagerDutyEvent: alerts trigger an incident and resolve it when their
// condition clears (one dedup key per alert); failures trigger one per
// event; successes, sleep and wake are change events, not incidents.
func pagerDutyEvent(c *store.Channel, e event, action string) (string, map[string]any) {
	if action == "" && (strings.HasSuffix(e.Event, "_succeeded") || e.Event == "app_sleep" || e.Event == "app_wake" || e.Event == "update_available" || e.Event == "flotila_update_available") {
		return pagerDutyURL + "/v2/change/enqueue", map[string]any{"routing_key": c.Token,
			"payload": map[string]any{"summary": trunc(e.title(), 1024), "source": "flotila",
				"timestamp": e.Time.UTC().Format(time.RFC3339), "custom_details": e}}
	}
	if action == "" {
		action = "trigger"
		if e.Resolved {
			action = "resolve"
		}
	}
	key := e.alertKey
	if key == "" {
		key = e.Key
	}
	if key == "" {
		key = e.Event + "/" + e.Name + "/" + strconv.FormatInt(e.Time.UnixNano(), 36)
	}
	ev := map[string]any{"routing_key": c.Token, "event_action": action, "dedup_key": trunc("flotila/"+key, 255)}
	if action == "trigger" {
		src := e.Name
		if src == "" {
			src = "flotila"
		}
		ev["payload"] = map[string]any{"summary": trunc(e.title(), 1024), "source": src,
			"severity":  []string{"info", "info", "warning", "error", "critical"}[e.severity()],
			"timestamp": e.Time.UTC().Format(time.RFC3339), "component": e.Project, "class": e.Event,
			"custom_details": map[string]any{"detail": e.detail(), "event": e.Event, "rule": e.Rule}}
		if rb := absoluteRunbook(e.Runbook); rb != "" {
			ev["links"] = []map[string]string{{"href": rb, "text": "Runbook"}}
		}
	}
	return pagerDutyURL + "/v2/enqueue", ev
}

// mattermostMessage is an incoming webhook post in Markdown: the title
// in bold, the detail, then the event, project and time in small print.
func mattermostMessage(e event) map[string]any {
	text := "**" + e.title() + "**"
	if d := e.detail(); d != "" {
		text += "\n" + d
	}
	text += "\n_" + e.Event
	if e.Project != "" {
		text += " · " + e.Project
	}
	text += " · " + e.Time.UTC().Format(time.RFC3339) + "_"
	return map[string]any{"username": "flotila", "text": text}
}

// googleChatMessage is a text message for a space's incoming webhook
// (Google Chat's own markup: *bold*).
func googleChatMessage(e event) map[string]any {
	text := "*" + e.title() + "*"
	if d := e.detail(); d != "" {
		text += "\n" + d
	}
	if e.Project != "" {
		text += "\nProject: " + e.Project
	}
	return map[string]any{"text": text}
}

// gotifyMessage is a message for Gotify's POST /message; priority 0-10
// (the Android app notifies from 4 and pops up from 8).
func gotifyMessage(e event) map[string]any {
	prio := []int{5, 2, 5, 7, 9}[e.severity()]
	if e.Event == "test" {
		prio = 5
	}
	title, body := e.title(), e.detail()
	if body == "" {
		body = title
	}
	return map[string]any{"title": title, "message": body, "priority": prio,
		"extras": map[string]any{"client::display": map[string]string{"contentType": "text/plain"}}}
}

// pushoverEmergency: a critical alert (node, service or check down) pages
// with Pushover's emergency priority, repeated until acknowledged.
func pushoverEmergency(e event) bool {
	f := e
	f.Resolved = false
	return f.severity() == 4 && slices.Contains(alertEvents, e.Event)
}

// pushoverTag names an alert's emergency message so its resolution can
// cancel the retries (receipts/cancel_by_tag).
func pushoverTag(e event) string {
	key := e.alertKey
	if key == "" {
		key = e.Event + "/" + e.Name
	}
	h := sha256.Sum256([]byte(key))
	return "flotila-" + hex.EncodeToString(h[:8])
}

// pushoverMessage is a message for Pushover's API: priority -1 (quiet)
// for successes and resolutions, 0 for warnings, 1 (high) for failures
// and 2 (emergency, with retry/expire and a tag) for firing critical alerts.
func pushoverMessage(c *store.Channel, e event) map[string]any {
	prio := []int{0, -1, 0, 1, 1}[e.severity()]
	if e.Event == "test" {
		prio = 0
	}
	title, body := e.title(), e.detail()
	if body == "" {
		body = title
	}
	m := map[string]any{"token": c.Token, "user": c.User, "title": truncRunes(title, 250),
		"message": truncRunes(body, 1024), "priority": prio, "timestamp": e.Time.Unix()}
	if !e.Resolved && pushoverEmergency(e) {
		m["priority"], m["retry"], m["expire"], m["tags"] = 2, c.Retry, c.Expire, pushoverTag(e)
	}
	if e.AckURL != "" {
		m["url"], m["url_title"] = e.AckURL, "Acknowledge"
	} else if rb := absoluteRunbook(e.Runbook); rb != "" && !e.Resolved {
		m["url"], m["url_title"] = rb, "Runbook"
	}
	return m
}

// sendPushover sends the message; a resolved critical alert first
// cancels the retries of the emergency message it sent when it fired.
func sendPushover(c *store.Channel, e event) error {
	if e.Resolved && pushoverEmergency(e) {
		if err := post(c, pushoverURL+"/1/receipts/cancel_by_tag/"+pushoverTag(e)+".json", map[string]string{"token": c.Token}, http.Header{}); err != nil {
			slog.Info("notify: pushover emergency not cancelled", "channel", c.Name, "err", err)
		}
	}
	return post(c, pushoverURL+"/1/messages.json", pushoverMessage(c, e), http.Header{})
}

// matrixMessage is an m.room.message: plain text in body, the title in
// bold in formatted_body (HTML, escaped). Firing alerts and failures are
// m.text; successes, resolutions and info are m.notice, which the default
// push rules keep quiet.
func matrixMessage(e event) map[string]any {
	title, detail := e.title(), e.detail()
	h := "<strong>" + html.EscapeString(title) + "</strong>"
	if detail != "" {
		h += "<br>" + strings.ReplaceAll(html.EscapeString(detail), "\n", "<br>")
	}
	meta := e.Event
	if e.Project != "" {
		meta += " · " + e.Project
	}
	h += "<br><em>" + html.EscapeString(meta+" · "+e.Time.UTC().Format(time.RFC3339)) + "</em>"
	msgtype := "m.text"
	if e.severity() == 1 && e.Event != "test" {
		msgtype = "m.notice"
	}
	return map[string]any{"msgtype": msgtype, "body": truncRunes(e.text(), 16000),
		"format": "org.matrix.custom.html", "formatted_body": truncRunes(h, 32000)}
}

// matrixTxnID is the transaction ID of an event's message: the same event
// (a retry) gets the same ID, so the homeserver sends it once.
func matrixTxnID(e event) string {
	h := sha256.Sum256([]byte(e.Event + "\x00" + e.Name + "\x00" + e.Project + "\x00" + e.alertKey + "\x00" +
		strconv.FormatBool(e.Resolved) + "\x00" + strconv.FormatInt(e.Time.UnixNano(), 36) + "\x00" + e.Detail))
	return "flotila-" + hex.EncodeToString(h[:12])
}

// sendMatrix puts the message into the room with the access token
// (PUT /_matrix/client/v3/rooms/{room}/send/m.room.message/{txnId}).
func sendMatrix(c *store.Channel, e event) error {
	target := c.URL + "/_matrix/client/v3/rooms/" + url.PathEscape(c.Chat) + "/send/m.room.message/" + matrixTxnID(e)
	return sendJSON(c, "PUT", target, matrixMessage(e), http.Header{"Authorization": {"Bearer " + c.Token}})
}

// opsgenieAlias is the alert's alias: one per alert condition (so the
// resolution closes it), one per event otherwise. No slashes: it goes
// into the close request's path.
func opsgenieAlias(e event) string {
	key := e.alertKey
	if key == "" {
		key = e.Key
	}
	if key == "" {
		key = e.Event + "/" + e.Name + "/" + strconv.FormatInt(e.Time.UnixNano(), 36)
	}
	return truncRunes("flotila:"+strings.ReplaceAll(key, "/", ":"), 512)
}

// opsgenieAlert is a create request of the Alert API: priority P1
// (critical) to P5 (info) from the event's severity.
func opsgenieAlert(e event) map[string]any {
	prio := []string{"P5", "P5", "P3", "P2", "P1"}[e.severity()]
	entity := strings.ReplaceAll(e.Name, app.Sep, "/")
	if entity == "" {
		entity = "flotila"
	}
	tags := []string{"flotila", e.Event}
	if e.Project != "" {
		tags = append(tags, "project:"+e.Project)
	}
	details := map[string]string{"event": e.Event}
	if e.Project != "" {
		details["project"] = e.Project
	}
	if e.Rule != "" {
		details["rule"] = e.Rule
	}
	if e.AckURL != "" {
		details["ack_url"] = e.AckURL
	}
	if rb := absoluteRunbook(e.Runbook); rb != "" {
		details["runbook"] = rb
	}
	return map[string]any{"message": truncRunes(e.title(), 130), "alias": opsgenieAlias(e),
		"description": truncRunes(e.detail(), 15000), "priority": prio, "source": "flotila",
		"entity": truncRunes(entity, 512), "tags": tags, "details": details}
}

// sendOpsgenie: a firing alert or a failure creates an Opsgenie alert; a
// resolved alert closes the one of its condition (same alias). A test,
// successes and other info events create a P5 alert and close it at once,
// so they are recorded without staying open.
func sendOpsgenie(c *store.Channel, e event) error {
	base, ok := opsgenieURLs[c.Region]
	if !ok {
		base = opsgenieURLs["us"]
	}
	hdr := http.Header{"Authorization": {"GenieKey " + c.Token}}
	closeAlert := func() error {
		return post(c, base+"/v2/alerts/"+url.PathEscape(opsgenieAlias(e))+"/close?identifierType=alias",
			map[string]string{"source": "flotila", "note": truncRunes(e.title(), 25000)}, hdr)
	}
	if e.Resolved {
		return closeAlert()
	}
	if err := post(c, base+"/v2/alerts", opsgenieAlert(e), hdr); err != nil {
		return err
	}
	if e.severity() == 1 {
		return closeAlert()
	}
	return nil
}

// truncRunes cuts s to at most n characters (not bytes).
func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// sendMail sends the event as a plain-text email.
func sendMail(c *store.Channel, e event) error {
	return sendMailBytes(c, mailMessage(c, e))
}

// sendMailBytes sends a whole message (headers and body) to c.To,
// retrying failures that may pass.
func sendMailBytes(c *store.Channel, msg []byte) error {
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		var temp bool
		if temp, err = sendMailOnce(c, msg); err == nil || !temp {
			return err
		}
	}
	return err
}

// sendMailOnce reports whether a failure may pass on retry (network,
// 4xx replies) rather than being permanent (5xx: auth, recipients).
func sendMailOnce(c *store.Channel, msg []byte) (temp bool, err error) {
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	// The SMTP server is an admin's channel: private networks allowed,
	// never loopback, metadata or the cluster's ports (netguard).
	dial := netguard.Private.Dialer(10 * time.Second)
	cfg := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		return !netguard.Refused(err), err
	}
	if c.TLS == "tls" {
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return true, err
		}
		conn = tc
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return true, err
	}
	defer cl.Close()
	if err := cl.Hello("flotila"); err != nil {
		return smtpTemp(err), err
	}
	if c.TLS == "" || c.TLS == "starttls" {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return false, errors.New("the server does not offer STARTTLS (set tls to \"tls\" or \"none\")")
		}
		if err := cl.StartTLS(cfg); err != nil {
			return false, fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if c.User != "" {
		// PlainAuth refuses to send the password without TLS (except to
		// localhost), which is what we want for tls "none".
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
			return smtpTemp(err), fmt.Errorf("auth: %w", err)
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return smtpTemp(err), err
	}
	for _, to := range c.To {
		if err := cl.Rcpt(to); err != nil {
			return smtpTemp(err), fmt.Errorf("%s: %w", to, err)
		}
	}
	w, err := cl.Data()
	if err != nil {
		return smtpTemp(err), err
	}
	if _, err := w.Write(msg); err != nil {
		return true, err
	}
	if err := w.Close(); err != nil {
		return smtpTemp(err), err
	}
	_ = cl.Quit()
	return false, nil
}

func smtpTemp(err error) bool {
	var te *textproto.Error
	if errors.As(err, &te) {
		return te.Code < 500
	}
	return true
}

func mailMessage(c *store.Channel, e event) []byte {
	var b strings.Builder
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", c.From)
	hdr("To", strings.Join(c.To, ", "))
	// A template's first line can be long: a header line must stay under
	// 998 bytes, so cap it and fold between encoded words.
	hdr("Subject", strings.ReplaceAll(mime.QEncoding.Encode("utf-8", truncRunes(e.title(), 250)), "?= =?", "?=\r\n =?"))
	hdr("Date", e.Time.Format(time.RFC1123Z))
	hdr("Message-ID", fmt.Sprintf("<%d.%s@flotila>", time.Now().UnixNano(), e.Event))
	hdr("MIME-Version", "1.0")
	hdr("Auto-Submitted", "auto-generated")
	body := e.text()
	if e.Project != "" {
		body += "\n\nProject: " + e.Project
	}
	body += "\nEvent: " + e.Event + "\nTime: " + e.Time.UTC().Format(time.RFC3339) + "\n"
	// Dot-stuffing is done by the smtp package's data writer; normalize
	// line ends to CRLF.
	crlf := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n") }
	// The body: plain text, or text and HTML as alternatives; with files
	// it is the first part of a multipart/mixed.
	var ctype string
	var content strings.Builder
	if e.html == "" {
		ctype = "text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit"
		content.WriteString(crlf(body))
	} else {
		boundary := fmt.Sprintf("flotila-%x", time.Now().UnixNano())
		ctype = `multipart/alternative; boundary="` + boundary + `"`
		for _, part := range [][2]string{{"text/plain", body}, {"text/html", e.html}} {
			content.WriteString("--" + boundary + "\r\nContent-Type: " + part[0] + "; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
			content.WriteString(crlf(part[1]) + "\r\n")
		}
		content.WriteString("--" + boundary + "--\r\n")
	}
	if len(e.files) == 0 {
		hdr("Content-Type", ctype)
		b.WriteString("\r\n" + content.String())
		return []byte(b.String())
	}
	mixed := fmt.Sprintf("flotila-mixed-%x", time.Now().UnixNano())
	hdr("Content-Type", `multipart/mixed; boundary="`+mixed+`"`)
	b.WriteString("\r\n--" + mixed + "\r\nContent-Type: " + ctype + "\r\n\r\n" + content.String() + "\r\n")
	for _, f := range e.files {
		b.WriteString("--" + mixed + "\r\nContent-Type: " + f.Type + "\r\nContent-Transfer-Encoding: base64\r\n")
		b.WriteString(`Content-Disposition: attachment; filename="` + f.Name + "\"\r\n\r\n")
		enc := base64.StdEncoding.EncodeToString(f.Data)
		for len(enc) > 76 {
			b.WriteString(enc[:76] + "\r\n")
			enc = enc[76:]
		}
		b.WriteString(enc + "\r\n")
	}
	b.WriteString("--" + mixed + "--\r\n")
	return []byte(b.String())
}

// mailFile is an email attachment (Name: plain ASCII, no quotes).
type mailFile struct {
	Name, Type string
	Data       []byte
}

var (
	smtpHostRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$`)
	ntfyTopicRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	pdRoutingKey = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)
	gotifyToken  = regexp.MustCompile(`^[A-Za-z0-9._-]{8,128}$`)
	pushoverKey  = regexp.MustCompile(`^[A-Za-z0-9]{30}$`)
	// A room ID: !opaque:server, or !opaque alone (room version 12).
	matrixRoomRe  = regexp.MustCompile(`^![A-Za-z0-9._=~+/-]{1,200}(:[A-Za-z0-9.:\[\]-]{1,200})?$`)
	matrixTokenRe = regexp.MustCompile(`^[\x21-\x7e]{8,1000}$`)
	opsgenieKeyRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	cgnat         = netip.MustParsePrefix("100.64.0.0/10")
)

// privateHost: an address of a private network (RFC 1918, ULA, loopback,
// link-local, CGNAT as used by Tailscale) or a name that only resolves
// inside one (no dot, localhost, .local, .lan, .internal, .home.arpa,
// .consul). Gotify and Matrix may be plain http there.
func privateHost(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || cgnat.Contains(a)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa", ".consul"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// httpsHookURL: an https URL with a host and no user info.
func httpsHookURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// checkChannel validates the kinds of this file and clears the fields
// another kind uses.
func checkChannel(c *store.Channel) error {
	switch c.Kind {
	case "email":
		if !smtpHostRe.MatchString(c.Host) {
			return errors.New("host: the SMTP server's host name")
		}
		if c.TLS == "" {
			c.TLS = "starttls"
		}
		if !slices.Contains([]string{"starttls", "tls", "none"}, c.TLS) {
			return errors.New("tls: starttls, tls or none")
		}
		if c.Port == 0 {
			c.Port = map[string]int{"starttls": 587, "tls": 465, "none": 25}[c.TLS]
		}
		if c.Port < 1 || c.Port > 65535 {
			return errors.New("port: 1-65535")
		}
		if c.User == "" {
			c.Password = ""
		} else if c.Password == "" {
			return errors.New("password: required with a user")
		}
		if a, err := mail.ParseAddress(c.From); err != nil || a.Name != "" {
			return errors.New("from: an email address")
		}
		if len(c.To) == 0 || len(c.To) > 20 {
			return errors.New("to: 1-20 email addresses")
		}
		for _, to := range c.To {
			if a, err := mail.ParseAddress(to); err != nil || a.Name != "" {
				return fmt.Errorf("to: %q is not an email address", to)
			}
		}
		c.URL, c.Token, c.Chat, c.Topic = "", "", "", ""
	case "ntfy":
		if c.URL == "" {
			c.URL = "https://ntfy.sh"
		}
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" {
			return errors.New("url: the ntfy server, e.g. https://ntfy.sh")
		}
		c.URL = strings.TrimRight(c.URL, "/")
		if !ntfyTopicRe.MatchString(c.Topic) {
			return errors.New("topic: letters, digits, _ and -")
		}
		c.Chat = ""
		clearMail(c)
	case "teams":
		if u, err := url.Parse(c.URL); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("url: the https URL of the Teams workflow's webhook trigger")
		}
		c.Token, c.Chat, c.Topic = "", "", ""
		clearMail(c)
	case "pagerduty":
		if !pdRoutingKey.MatchString(c.Token) {
			return errors.New("token: the integration key (routing key, 32 characters) of a PagerDuty Events API v2 integration")
		}
		c.URL, c.Chat, c.Topic = "", "", ""
		clearMail(c)
	case "mattermost":
		if !httpsHookURL(c.URL) {
			return errors.New("url: the https URL of a Mattermost incoming webhook")
		}
		c.Token, c.Chat, c.Topic = "", "", ""
		clearMail(c)
	case "googlechat":
		if !httpsHookURL(c.URL) {
			return errors.New("url: the https URL of a Google Chat space's webhook")
		}
		c.Token, c.Chat, c.Topic = "", "", ""
		clearMail(c)
	case "gotify":
		if !serverURL(c.URL) {
			return errors.New("url: the Gotify server, https (http only on a private address), e.g. https://gotify.example.com")
		}
		c.URL = strings.TrimRight(c.URL, "/")
		if !gotifyToken.MatchString(c.Token) {
			return errors.New("token: the token of a Gotify application")
		}
		c.Chat, c.Topic = "", ""
		clearMail(c)
	case "pushover":
		if !pushoverKey.MatchString(c.Token) {
			return errors.New("token: the API token of a Pushover application (30 characters)")
		}
		if !pushoverKey.MatchString(c.User) {
			return errors.New("user: a Pushover user or group key (30 characters)")
		}
		retry, expire := c.Retry, c.Expire
		if retry == 0 {
			retry = 60
		}
		if expire == 0 {
			expire = 3600
		}
		if retry < 30 || retry > 10800 {
			return errors.New("retry: 30-10800 seconds between emergency repeats")
		}
		if expire < retry || expire > 10800 {
			return errors.New("expire: retry-10800 seconds of emergency repeats")
		}
		user := c.User
		c.URL, c.Chat, c.Topic = "", "", ""
		clearMail(c)
		c.User, c.Retry, c.Expire = user, retry, expire
	case "matrix":
		if !serverURL(c.URL) {
			return errors.New("url: the homeserver, https (http only on a private address), e.g. https://matrix.example.org")
		}
		c.URL = strings.TrimRight(c.URL, "/")
		c.Chat = strings.TrimSpace(c.Chat)
		if !matrixRoomRe.MatchString(c.Chat) {
			return errors.New("chat: the room ID, e.g. !AbCdEf:example.org (room settings → Advanced; not an #alias)")
		}
		if !matrixTokenRe.MatchString(c.Token) {
			return errors.New("token: the access token of the bot account that is in the room")
		}
		c.Topic = ""
		clearMail(c)
	case "opsgenie":
		if !opsgenieKeyRe.MatchString(c.Token) {
			return errors.New("token: the API key of an Opsgenie API integration (a UUID)")
		}
		region := c.Region
		if region == "" {
			region = "us"
		}
		if _, ok := opsgenieURLs[region]; !ok {
			return errors.New("region: us or eu (where the Opsgenie account lives)")
		}
		c.URL, c.Chat, c.Topic = "", "", ""
		clearMail(c)
		c.Region = region
	}
	return nil
}

// serverURL: a server's base URL without user info, query or fragment,
// https or (on a private address) http.
func serverURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		(u.Scheme == "https" || (u.Scheme == "http" && privateHost(u.Hostname())))
}

// clearMail clears the fields of email, pushover and opsgenie (when
// another kind is saved).
func clearMail(c *store.Channel) {
	c.Host, c.Port, c.TLS, c.User, c.Password, c.From, c.To = "", 0, "", "", "", "", nil
	c.Retry, c.Expire, c.Region = 0, 0, ""
}
