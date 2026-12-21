package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestParseRabbitInsights(t *testing.T) {
	out := `{"rabbitmq_version":"4.4.2","erlang_version":"28.1","message_stats":{"publish":10,"publish_details":{"rate":2.5},"deliver_get_details":{"rate":1.5},"ack_details":{"rate":1}},
"queue_totals":{"messages":7,"messages_ready":5,"messages_unacknowledged":2},"object_totals":{"queues":2,"exchanges":8,"consumers":1,"connections":1,"channels":1}}
` + rabbitInsightsSep + `
[{"name":"rabbit@rabbitmq","uptime":61000,"mem_used":100,"mem_limit":200,"mem_alarm":false,"disk_free":5000,"disk_free_limit":50,"disk_free_alarm":false}]
` + rabbitInsightsSep + `
{"filtered_count":3,"item_count":2,"items":[{"name":"jobs","type":"quorum","durable":true,"state":"running","messages":7,"messages_ready":5,"messages_unacknowledged":2,"consumers":1,"memory":4096,"message_stats":{"publish_details":{"rate":2.5},"deliver_get_details":{"rate":1.5},"ack_details":{"rate":1}}},
{"name":"idle","type":"classic","durable":false,"messages":0,"messages_ready":0,"messages_unacknowledged":0,"consumers":0,"memory":100,"idle_since":"2026-12-21T10:00:00.000+00:00"}],"page":1,"page_count":2,"page_size":2,"total_count":3}`
	d, err := parseRabbitInsights(out, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "4.4.2" || d.UptimeS != 61 || d.Rates.Publish != 2.5 || d.Totals.Ready != 5 || d.Totals.Exchanges != 8 ||
		d.Memory.Used != 100 || d.Memory.Limit != 200 || d.Disk.Free != 5000 || d.Vhost != "orders" {
		t.Fatalf("overview %+v", d)
	}
	if len(d.Queues) != 2 || d.Queues[0].Name != "jobs" || d.Queues[0].Type != "quorum" || d.Queues[0].Unacked != 2 || d.Queues[0].DeliverRate != 1.5 ||
		d.Queues[1].IdleSince == "" || d.QueueCount != 3 || !d.Truncated {
		t.Fatalf("queues %+v", d)
	}
	if _, err := parseRabbitInsights("not json", "x"); err == nil {
		t.Fatal("garbage must fail")
	}
	if s := rabbitInsightsScript(); !strings.Contains(s, `"queues/$1?page=1&page_size=500`) || !strings.Contains(s, "$RABBITMQ_DEFAULT_PASS") {
		t.Fatalf("script %s", s)
	}

	c := credentialsOf(&app.Database{Kind: "rabbitmq", Name: "orders"}, "pw", "10.0.0.1:25672")
	if c["url"] != "amqp://app:pw@10.0.0.1:25672/orders" || c["vhost"] != "orders" || c["user"] != "app" {
		t.Fatalf("credentials %v", c)
	}
}
