package render

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// LogCollectorJob is the log collector's job (deploy/jobs/log-collector.nomad.hcl);
// its variable nomad/jobs/flotila-log-collector holds the drains' config.
const LogCollectorJob = "flotila-log-collector"

// LogDrainsItem is the item of the collector's variable with the drains'
// Vector config (JSON), rendered into local/drains.json.
const LogDrainsItem = "drains"

// LogDrains renders the Vector config of log drains: per drain a filter
// on the collector's shaped app lines (transform "shape"), a remap for the
// kind's fields and a sink with its own memory buffer that drops the
// newest lines when full, so a slow or unreachable drain never holds up
// the central store or the other drains. Values are taken as they are
// (Vector 0.63 does not interpolate environment variables in them; the
// integration test sends a token with a $).
//
// This is the config of a collector from before log exclusions (its
// job file has no LogKept): drains read the shaped lines directly.
func LogDrains(drains []*app.LogDrain) string {
	return logCollector(drains, nil, false)
}

func logCollector(drains []*app.LogDrain, projects []*app.Project, kept bool) string {
	transforms := map[string]any{}
	sinks := map[string]any{}
	input := "shape"
	if kept {
		input = logExclusions(transforms, projects)
	}
	for _, d := range drains {
		if d.Disabled {
			continue
		}
		id := d.ID()
		transforms[id+"__in"] = map[string]any{
			"type": "remap", "inputs": []string{input}, "drop_on_abort": true,
			"source": drainFilter(d) + drainShape(d),
		}
		sinks[id] = drainSink(d, []string{id + "__in"})
	}
	b, _ := json.MarshalIndent(map[string]any{"transforms": transforms, "sinks": sinks}, "", "  ")
	return string(b)
}

// vrlList is a VRL array of strings (names validated by app.LogDrain).
func vrlList(xs []string) string {
	b, _ := json.Marshal(xs)
	return string(b)
}

func drainFilter(d *app.LogDrain) string {
	var b strings.Builder
	fmt.Fprintf(&b, "if .namespace != \"default\" || .project != %q { abort }\n", d.Project)
	if len(d.Environments) > 0 {
		fmt.Fprintf(&b, "if !includes(%s, .environment) { abort }\n", vrlList(d.Environments))
	}
	if len(d.Apps) > 0 {
		fmt.Fprintf(&b, "if !includes(%s, .app) { abort }\n", vrlList(d.Apps))
	}
	switch d.MinLevel {
	case "warn":
		b.WriteString("if !includes([\"warn\", \"error\"], .level) { abort }\n")
	case "error":
		b.WriteString("if .level != \"error\" { abort }\n")
	case "info":
		b.WriteString("if .level == \"debug\" { abort }\n")
	}
	return b.String()
}

// drainShape adds the fields a kind expects.
func drainShape(d *app.LogDrain) string {
	switch d.Kind {
	case app.DrainDatadog:
		return `.ddsource = "flotila"
.service = .app
.hostname = .node
.status = if .level == "" { "info" } else { .level }
.ddtags = "project:" + string!(.project) + ",env:" + string!(.environment) + ",flotila_service:" + (string(.group) ?? "")
`
	case app.DrainBetterStack:
		return ".dt = .timestamp\n"
	case app.DrainSyslog:
		// RFC 5424, facility local0: <PRI>1 TIME HOST APP PROCID MSGID SD MSG.
		return `sev = 6
if .level == "error" { sev = 3 } else if .level == "warn" { sev = 4 } else if .level == "debug" { sev = 7 }
host = string(.node) ?? "-"
if host == "" { host = "-" }
appname = slice(string!(.job), 0, 48) ?? "-"
procid = string(.group) ?? "-"
if procid == "" { procid = "-" }
ts = format_timestamp(.timestamp, "%Y-%m-%dT%H:%M:%S%.6fZ") ?? format_timestamp!(now(), "%Y-%m-%dT%H:%M:%S%.6fZ")
. = {"message": "<" + to_string(128 + sev) + ">1 " + ts + " " + host + " " + appname + " " + procid + " - - " + (string(.message) ?? "")}
`
	}
	return ""
}

var drainBuffer = map[string]any{"type": "memory", "max_events": 10000, "when_full": "drop_newest"}

func drainSink(d *app.LogDrain, inputs []string) map[string]any {
	auth := func(s map[string]any) {
		switch {
		case d.User != "":
			s["auth"] = map[string]any{"strategy": "basic", "user": d.User, "password": d.Password}
		case d.Token != "":
			s["auth"] = map[string]any{"strategy": "bearer", "token": d.Token}
		}
	}
	retry := map[string]any{"retry_attempts": 5}
	s := map[string]any{"inputs": inputs, "buffer": drainBuffer, "healthcheck": map[string]any{"enabled": false}}
	switch d.Kind {
	case app.DrainHTTP:
		s["type"] = "http"
		s["uri"] = d.URL
		s["encoding"] = map[string]any{"codec": "json"}
		s["framing"] = map[string]any{"method": "newline_delimited"}
		s["request"] = map[string]any{"retry_attempts": 5, "headers": map[string]any{"Content-Type": "application/x-ndjson"}}
		auth(s)
	case app.DrainLoki:
		s["type"] = "loki"
		s["endpoint"] = strings.TrimRight(d.URL, "/")
		s["encoding"] = map[string]any{"codec": "json"}
		s["labels"] = map[string]any{
			"project": "{{ project }}", "environment": "{{ environment }}", "app": "{{ app }}",
			"service": "{{ group }}", "level": "{{ level }}", "source": "flotila",
		}
		s["out_of_order_action"] = "accept"
		s["request"] = retry
		if d.Tenant != "" {
			s["tenant_id"] = d.Tenant
		}
		auth(s)
	case app.DrainDatadog:
		s["type"] = "datadog_logs"
		s["default_api_key"] = d.Token
		if d.Site != "" {
			s["site"] = d.Site
		}
		if d.URL != "" {
			s["endpoint"] = d.URL
		}
		s["request"] = retry
	case app.DrainBetterStack:
		s["type"] = "http"
		s["uri"] = cmp.Or(d.URL, app.BetterStackURL)
		s["encoding"] = map[string]any{"codec": "json"}
		s["request"] = retry
		s["auth"] = map[string]any{"strategy": "bearer", "token": d.Token}
	case app.DrainSyslog:
		mode, addr, _ := d.SyslogAddr()
		s["type"] = "socket"
		s["address"] = addr
		s["encoding"] = map[string]any{"codec": "text"}
		if mode == "udp" {
			s["mode"] = "udp"
		} else {
			s["mode"] = "tcp"
			s["framing"] = map[string]any{"method": "newline_delimited"}
			if mode == "tls" {
				s["tls"] = map[string]any{"enabled": true}
			}
		}
	}
	return s
}
