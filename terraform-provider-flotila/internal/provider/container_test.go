package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestContainerStateKeepsSpelling(t *testing.T) {
	prior := &containerModel{User: types.StringValue("1000"), WorkingDir: types.StringValue("/app/"), Init: types.BoolNull(),
		Hostname: types.StringValue("Web"), ShmSizeMB: types.Int64Value(512),
		Tmpfs:      []tmpfsModel{{Path: types.StringValue("/tmp/x"), SizeMB: types.Int64Null()}},
		Ulimits:    types.MapValueMust(types.StringType, map[string]attr.Value{"nofile": types.StringValue("1024"), "memlock": types.StringValue("unlimited")}),
		ExtraHosts: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("db=10.0.0.5")})}
	body := containerBody(context.Background(), prior)
	if body["user"] != "1000" || body["init"] != nil || body["shm_size_mb"] != int64(512) {
		t.Fatalf("body %v", body)
	}
	api := &apiContainer{User: "1000", WorkingDir: "/app", Hostname: "web", ShmSizeMB: 512, Tmpfs: []apiTmpfs{{Path: "/tmp/x", SizeMB: 64}},
		Ulimits: map[string]string{"nofile": "1024:1024", "memlock": "-1:-1"}, ExtraHosts: []string{"db:10.0.0.5"}}
	got := containerState(api, prior)
	if !got.WorkingDir.Equal(prior.WorkingDir) || !got.Hostname.Equal(prior.Hostname) || !got.Tmpfs[0].SizeMB.IsNull() ||
		!got.Ulimits.Equal(prior.Ulimits) || !got.ExtraHosts.Equal(prior.ExtraHosts) || !got.Init.IsNull() {
		t.Fatalf("state %+v", got)
	}
	// Changed on the server: the API's values.
	api.Ulimits["nofile"] = "2048:2048"
	if got := containerState(api, prior); got.Ulimits.Equal(prior.Ulimits) {
		t.Fatal("ulimits drift hidden")
	}
	// An empty block stays.
	empty := &containerModel{User: types.StringNull(), Ulimits: types.MapNull(types.StringType), ExtraHosts: types.ListNull(types.StringType)}
	if containerState(nil, empty) != empty || containerState(nil, nil) != nil {
		t.Fatal("empty block")
	}
}

func TestContainerStateHardening(t *testing.T) {
	yes, no := true, false
	// Only the server's default for a new service: no block in the state.
	if containerState(&apiContainer{NoNewPriv: &yes}, nil) != nil {
		t.Fatal("default block")
	}
	prior := &containerModel{User: types.StringNull(), Ulimits: types.MapNull(types.StringType), ExtraHosts: types.ListNull(types.StringType),
		ReadOnly: types.BoolValue(true), CapDrop: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("cap_net_raw")}),
		NoNewPriv: types.BoolNull()}
	body := containerBody(context.Background(), prior)
	if body["read_only"] != true || body["no_new_privileges"] != nil {
		t.Fatalf("body %v", body)
	}
	got := containerState(&apiContainer{ReadOnly: true, CapDrop: []string{"NET_RAW"}, NoNewPriv: &yes}, prior)
	if !got.CapDrop.Equal(prior.CapDrop) || !got.NoNewPriv.IsNull() || !got.ReadOnly.ValueBool() {
		t.Fatalf("state %+v", got)
	}
	prior.NoNewPriv = types.BoolValue(false)
	if containerBody(context.Background(), prior)["no_new_privileges"] != false {
		t.Fatal("explicit false not sent")
	}
	if got := containerState(&apiContainer{ReadOnly: true, CapDrop: []string{"NET_RAW"}, NoNewPriv: &no}, prior); got.NoNewPriv.ValueBool() {
		t.Fatal("false")
	}
	if got := containerState(&apiContainer{ReadOnly: true, CapDrop: []string{"NET_RAW"}, NoNewPriv: &yes}, prior); !got.NoNewPriv.ValueBool() {
		t.Fatal("drift to true hidden")
	}
}
