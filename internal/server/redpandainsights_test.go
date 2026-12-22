package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRedpandaInsights(t *testing.T) {
	sep := "\n" + redpandaInsightsSep + "\n"
	brokers := `{"cluster_name":"redpanda.x","controller_id":0,"brokers":[{"id":0,"host":"10.0.0.5","port":24012,"cores":1,"membership":"active","is_alive":true,"version":"v26.2.8","disk_space":[{"path":"/var/lib/redpanda/data","free":1000,"total":4000,"used_percent":75}]}],"topics":null}`
	topics := `[{"summary":{"name":"orders","internal":false,"partitions":2,"replicas":1,"error":""},
"configs":[{"key":"cleanup.policy","value":"delete","source":"DEFAULT_CONFIG"},{"key":"retention.ms","value":"604800000","source":"DEFAULT_CONFIG"},{"key":"retention.bytes","value":"-1","source":"DEFAULT_CONFIG"}],
"partitions":[{"partition":0,"leader":0,"epoch":1,"replicas":[0],"log_start_offset":0,"high_watermark":40},{"partition":1,"leader":0,"epoch":1,"replicas":[0],"log_start_offset":10,"high_watermark":12}]},
{"summary":{"name":"<script>alert(1)</script>","internal":false,"partitions":1,"replicas":1,"error":""},"configs":[],"partitions":[{"partition":0,"log_start_offset":-1,"high_watermark":0}]},
{"summary":{"name":"__consumer_offsets","internal":true,"partitions":3,"replicas":1,"error":""},"configs":[],"partitions":[]},
{"summary":{"name":"_schemas","internal":false,"partitions":1,"replicas":1,"error":""},"configs":[],"partitions":[]}]`
	groups := `[{"group_name":"billing","coordinator_partition":"__consumer_offsets/1","state":"Stable","balancer":"range","members":2,"coordinator_node":0,"total_lag":7,
"partitions":[{"partition":0,"current_offset":35,"log_start_offset":0,"log_end_offset":40,"lag":5,"topic":"orders","member_id":"m1","client_id":"c","host":"/10.0.0.9"},
{"partition":1,"current_offset":10,"log_start_offset":10,"log_end_offset":12,"lag":2,"topic":"orders","member_id":"m2","client_id":"c","host":"/10.0.0.9"}],"members_details":[]},
{"group_name":"idle","state":"Empty","members":0,"total_lag":0,"partitions":[]}]`
	d, err := parseRedpandaInsights(brokers + sep + topics + sep + groups + sep + "2048\n")
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "v26.2.8" || d.Alive == nil || !*d.Alive || d.DiskFree != 1000 || d.DiskTotal != 4000 || d.DataBytes != 2048<<10 {
		t.Fatalf("broker %+v", d)
	}
	if d.TopicCount != 2 || d.Topics[0].Name != "orders" || d.Topics[0].Messages != 42 || d.Topics[0].Partitions != 2 ||
		*d.Topics[0].RetentionMS != 604800000 || *d.Topics[0].RetentionBytes != -1 || d.Topics[0].CleanupPolicy != "delete" ||
		d.Topics[1].Name != "<script>alert(1)</script>" || d.Topics[1].Messages != 0 || d.Messages != 42 || d.Partitions != 3 {
		t.Fatalf("topics %+v", d.Topics)
	}
	if d.GroupCount != 2 || d.Groups[0].Name != "billing" || d.Groups[0].Lag != 7 || d.Groups[0].Members != 2 ||
		len(d.Groups[0].Topics) != 1 || d.Groups[0].Topics[0] != (redpandaGroupTopic{Topic: "orders", Partitions: 2, Lag: 7}) ||
		d.Groups[1].Name != "idle" || d.TotalLag != 7 || d.Truncated {
		t.Fatalf("groups %+v", d.Groups)
	}

	// An empty broker: rpk's messages instead of JSON, an older brokers
	// list (an array).
	d, err = parseRedpandaInsights(`[{"id":0,"version":"v25.1.1"}]` + sep + "null" + sep + "did not match any groups, exiting." + sep + "")
	if err != nil || d.Version != "v25.1.1" || len(d.Topics) != 0 || len(d.Groups) != 0 || d.Topics == nil || d.Groups == nil {
		t.Fatalf("empty %+v %v", d, err)
	}
	if _, err := parseRedpandaInsights("unable to dial"); err == nil {
		t.Fatal("garbage accepted")
	}

	// The script: credentials from the task's environment, none on a
	// command line; the loopback listeners.
	s := redpandaInsightsScript()
	for _, want := range []string{`RPK_PASS="${RP_BOOTSTRAP_USER#*:}"`, "RPK_BROKERS=127.0.0.1:9094", "RPK_ADMIN_HOSTS=127.0.0.1:9644", "RPK_SASL_MECHANISM=SCRAM-SHA-256"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "-X pass") || strings.Contains(s, "--password") {
		t.Errorf("password on a command line:\n%s", s)
	}
}

func TestRedpandaCredentials(t *testing.T) {
	d := &app.Database{ID: "p--e--events", Name: "events", Kind: "redpanda"}
	c := credentialsOf(d, "pw", "10.0.0.5:24012")
	if c["user"] != "app" || c["password"] != "pw" || c["sasl_mechanism"] != "SCRAM-SHA-256" || c["brokers"] != "10.0.0.5:24012" || c["url"] != "" {
		t.Fatalf("credentials %v", c)
	}
}
