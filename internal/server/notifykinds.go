package server

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Channel kinds besides the chat webhooks: email over SMTP, ntfy,
// Microsoft Teams (a workflow webhook) and PagerDuty (Events API v2).

// pagerDutyURL is the Events API (a variable for tests).
var pagerDutyURL = "https://events.pagerduty.com"

// severity ranks an event for ntfy's priority and PagerDuty's severity:
// 1 info, 2 warning, 3 error, 4 critical.
func (e event) severity() int {
	switch {
	case e.Resolved, strings.HasSuffix(e.Event, "_succeeded"), e.Event == "app_sleep", e.Event == "app_wake", e.Event == "test", e.Event == "digest":
		return 1
	case e.Event == "node_down", e.Event == "service_down", e.Event == "check_down", e.Event == "db_failover":
		return 4
	case e.Event == "update_available", e.Event == "vulnerabilities_found", slices.Contains(alertEvents, e.Event):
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
	return map[string]any{"type": "message", "attachments": []map[string]any{{
		"contentType": "application/vnd.microsoft.card.adaptive",
		"content": map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
			"type": "AdaptiveCard", "version": "1.4", "body": body},
	}}}
}

// pagerDutyEvent: alerts trigger an incident and resolve it when their
// condition clears (one dedup key per alert); failures trigger one per
// event; successes, sleep and wake are change events, not incidents.
func pagerDutyEvent(c *store.Channel, e event, action string) (string, map[string]any) {
	if action == "" && (strings.HasSuffix(e.Event, "_succeeded") || e.Event == "app_sleep" || e.Event == "app_wake" || e.Event == "update_available") {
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
	}
	return pagerDutyURL + "/v2/enqueue", ev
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
	d := &net.Dialer{Timeout: 10 * time.Second}
	cfg := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if c.TLS == "tls" {
		conn, err = tls.DialWithDialer(d, "tcp", addr, cfg)
	} else {
		conn, err = d.Dial("tcp", addr)
	}
	if err != nil {
		return true, err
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
	hdr("Subject", mime.QEncoding.Encode("utf-8", e.title()))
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
)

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
	}
	return nil
}

func clearMail(c *store.Channel) {
	c.Host, c.Port, c.TLS, c.User, c.Password, c.From, c.To = "", 0, "", "", "", "", nil
}
