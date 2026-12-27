package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// RabbitMQ insights: the broker's overview (versions, totals, message
// rates), the node's memory and disk against their alarms, and the
// queues of the service's vhost with messages ready and unacknowledged,
// consumers and rates. Read from the management API on 127.0.0.1 through
// exec in the broker's task (busybox wget, curl as a fallback), with the
// credentials from the task's own environment, so nothing listens for the
// control plane and the password is not on a command line.

const (
	rabbitInsightsSep = "@@flotila-insights@@"
	rabbitMaxQueues   = 500 // the management API's largest page
)

// rabbitQueueColumns keep the queue list small.
const rabbitQueueColumns = "name,type,durable,auto_delete,state,messages,messages_ready,messages_unacknowledged,consumers,memory,idle_since," +
	"message_stats.publish_details.rate,message_stats.deliver_get_details.rate,message_stats.ack_details.rate"

// rabbitInsightsScript prints the overview, the node and a page of the
// vhost's queues ($1), busiest first, separated by rabbitInsightsSep.
func rabbitInsightsScript() string {
	return `set -e
U=http://127.0.0.1:` + fmt.Sprint(app.RabbitMQManagementPort) + `/api
A="Authorization: Basic $(printf '%s' "$RABBITMQ_DEFAULT_USER:$RABBITMQ_DEFAULT_PASS" | base64 | tr -d '\n')"
get() { if command -v wget >/dev/null 2>&1; then wget -qO- --header "$A" "$U/$1"; else curl -fsS -H "$A" "$U/$1"; fi; }
get overview
echo; echo ` + rabbitInsightsSep + `
get 'nodes?columns=name,uptime,mem_used,mem_limit,mem_alarm,disk_free,disk_free_limit,disk_free_alarm,fd_used,fd_total'
echo; echo ` + rabbitInsightsSep + `
get "queues/$1?page=1&page_size=` + fmt.Sprint(rabbitMaxQueues) + `&sort=messages&sort_reverse=true&columns=` + rabbitQueueColumns + `"`
}

// rabbitInsightsView is GET /api/addons/{name}/insights for rabbitmq.
type rabbitInsightsView struct {
	Kind string             `json:"kind"` // rabbitmq
	Data rabbitInsightsData `json:"data"`
}

type rabbitInsightsData struct {
	Version string        `json:"version"`
	Erlang  string        `json:"erlang"`
	UptimeS int64         `json:"uptime_s"`
	Vhost   string        `json:"vhost"`
	Totals  rabbitTotals  `json:"totals"`
	Rates   rabbitRates   `json:"rates"` // messages per second, the whole broker
	Memory  rabbitLimit   `json:"memory"`
	Disk    rabbitLimit   `json:"disk"`
	Queues  []rabbitQueue `json:"queues"` // most messages first
	// QueueCount: queues in the vhost; Truncated: more than were listed.
	QueueCount int  `json:"queue_count"`
	Truncated  bool `json:"truncated,omitempty"`
}

type rabbitTotals struct {
	Messages    int64 `json:"messages"`
	Ready       int64 `json:"ready"`
	Unacked     int64 `json:"unacked"`
	Queues      int64 `json:"queues"`
	Exchanges   int64 `json:"exchanges"`
	Consumers   int64 `json:"consumers"`
	Connections int64 `json:"connections"`
	Channels    int64 `json:"channels"`
}

type rabbitRates struct {
	Publish float64 `json:"publish"`
	Deliver float64 `json:"deliver"`
	Ack     float64 `json:"ack"`
}

// rabbitLimit: memory used against the high watermark, or free disk
// against the free disk limit; Alarm: publishers are blocked.
type rabbitLimit struct {
	Used  int64 `json:"used,omitempty"`
	Free  int64 `json:"free,omitempty"`
	Limit int64 `json:"limit"`
	Alarm bool  `json:"alarm"`
}

type rabbitQueue struct {
	Name        string  `json:"name"`
	Type        string  `json:"type"` // classic, quorum, stream
	Durable     bool    `json:"durable"`
	AutoDelete  bool    `json:"auto_delete,omitempty"`
	State       string  `json:"state,omitempty"`
	Messages    int64   `json:"messages"`
	Ready       int64   `json:"ready"`
	Unacked     int64   `json:"unacked"`
	Consumers   int64   `json:"consumers"`
	MemoryBytes int64   `json:"memory_bytes"`
	PublishRate float64 `json:"publish_rate"`
	DeliverRate float64 `json:"deliver_rate"`
	AckRate     float64 `json:"ack_rate"`
	IdleSince   string  `json:"idle_since,omitempty"`
}

// rabbitDetails is a management API counter with its rate.
type rabbitDetails struct {
	Rate float64 `json:"rate"`
}

type rabbitStats struct {
	Publish    rabbitDetails `json:"publish_details"`
	DeliverGet rabbitDetails `json:"deliver_get_details"`
	Ack        rabbitDetails `json:"ack_details"`
}

// parseRabbitInsights reads the script's three JSON documents.
func parseRabbitInsights(out, vhost string) (rabbitInsightsData, error) {
	d := rabbitInsightsData{Vhost: vhost, Queues: []rabbitQueue{}}
	parts := strings.Split(out, rabbitInsightsSep)
	if len(parts) != 3 {
		return d, fmt.Errorf("unexpected answer from the management API: %.200s", out)
	}
	var ov struct {
		Version string      `json:"rabbitmq_version"`
		Erlang  string      `json:"erlang_version"`
		Stats   rabbitStats `json:"message_stats"`
		Queue   struct {
			Messages int64 `json:"messages"`
			Ready    int64 `json:"messages_ready"`
			Unacked  int64 `json:"messages_unacknowledged"`
		} `json:"queue_totals"`
		Objects struct {
			Queues      int64 `json:"queues"`
			Exchanges   int64 `json:"exchanges"`
			Consumers   int64 `json:"consumers"`
			Connections int64 `json:"connections"`
			Channels    int64 `json:"channels"`
		} `json:"object_totals"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(parts[0])), &ov); err != nil {
		return d, fmt.Errorf("overview: %w", err)
	}
	d.Version, d.Erlang = ov.Version, ov.Erlang
	d.Rates = rabbitRates{Publish: ov.Stats.Publish.Rate, Deliver: ov.Stats.DeliverGet.Rate, Ack: ov.Stats.Ack.Rate}
	d.Totals = rabbitTotals{Messages: ov.Queue.Messages, Ready: ov.Queue.Ready, Unacked: ov.Queue.Unacked,
		Queues: ov.Objects.Queues, Exchanges: ov.Objects.Exchanges, Consumers: ov.Objects.Consumers,
		Connections: ov.Objects.Connections, Channels: ov.Objects.Channels}

	var nodes []struct {
		Uptime        int64 `json:"uptime"` // ms
		MemUsed       int64 `json:"mem_used"`
		MemLimit      int64 `json:"mem_limit"`
		MemAlarm      bool  `json:"mem_alarm"`
		DiskFree      int64 `json:"disk_free"`
		DiskFreeLimit int64 `json:"disk_free_limit"`
		DiskAlarm     bool  `json:"disk_free_alarm"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(parts[1])), &nodes); err != nil {
		return d, fmt.Errorf("nodes: %w", err)
	}
	if len(nodes) > 0 {
		n := nodes[0]
		d.UptimeS = n.Uptime / 1000
		d.Memory = rabbitLimit{Used: n.MemUsed, Limit: n.MemLimit, Alarm: n.MemAlarm}
		d.Disk = rabbitLimit{Free: n.DiskFree, Limit: n.DiskFreeLimit, Alarm: n.DiskAlarm}
	}

	var page struct {
		Total int `json:"filtered_count"`
		Items []struct {
			Name       string      `json:"name"`
			Type       string      `json:"type"`
			Durable    bool        `json:"durable"`
			AutoDelete bool        `json:"auto_delete"`
			State      string      `json:"state"`
			Messages   int64       `json:"messages"`
			Ready      int64       `json:"messages_ready"`
			Unacked    int64       `json:"messages_unacknowledged"`
			Consumers  int64       `json:"consumers"`
			Memory     int64       `json:"memory"`
			IdleSince  string      `json:"idle_since"`
			Stats      rabbitStats `json:"message_stats"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(parts[2])), &page); err != nil {
		return d, fmt.Errorf("queues: %w", err)
	}
	for _, q := range page.Items {
		d.Queues = append(d.Queues, rabbitQueue{Name: q.Name, Type: q.Type, Durable: q.Durable, AutoDelete: q.AutoDelete,
			State: q.State, Messages: q.Messages, Ready: q.Ready, Unacked: q.Unacked, Consumers: q.Consumers,
			MemoryBytes: q.Memory, PublishRate: q.Stats.Publish.Rate, DeliverRate: q.Stats.DeliverGet.Rate,
			AckRate: q.Stats.Ack.Rate, IdleSince: q.IdleSince})
	}
	d.QueueCount = max(page.Total, len(d.Queues))
	d.Truncated = d.QueueCount > len(d.Queues)
	return d, nil
}

func (s *Server) getRabbitInsights(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation) {
	out, err := s.execOutFor(r.Context(), al, d.Kind, []string{"sh", "-c", rabbitInsightsScript(), "sh", url.PathEscape(d.Name)}, 20*time.Second)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	data, err := parseRabbitInsights(out, d.Name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, rabbitInsightsView{Kind: d.Kind, Data: data})
}
