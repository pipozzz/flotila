package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// validateGroup runs ValidateConfig on a config with args set and every
// other attribute null.
func validateGroup(t *testing.T, args map[string]tftypes.Value) string {
	t.Helper()
	ctx := context.Background()
	r := newGroupResource().(*groupResource)
	var sr resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sr)
	typ := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range typ.AttributeTypes {
		if v, ok := args[name]; ok {
			vals[name] = v
		} else {
			vals[name] = tftypes.NewValue(at, nil)
		}
	}
	var resp resource.ValidateConfigResponse
	r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, vals)}}, &resp)
	var msgs []string
	for _, d := range resp.Diagnostics.Errors() {
		msgs = append(msgs, d.Detail())
	}
	return strings.Join(msgs, "; ")
}

func TestGroupValidateConfig(t *testing.T) {
	ctx := context.Background()
	var sr resource.SchemaResponse
	newGroupResource().Schema(ctx, resource.SchemaRequest{}, &sr)
	doType := sr.Schema.Type().TerraformType(ctx).(tftypes.Object).AttributeTypes["digitalocean"].(tftypes.Object)
	list := func(v ...string) tftypes.Value {
		el := []tftypes.Value{}
		for _, s := range v {
			el = append(el, str(s))
		}
		return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, el)
	}
	do := tftypes.NewValue(doType, map[string]tftypes.Value{
		"sizes": list("s-4vcpu-8gb"), "region": str("fra1"), "image": str("ubuntu-24-04-x64"),
		"vpc": str("5a4e1b2c-0000-4000-8000-000000000001"), "tags": tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, nil),
		"ssh_keys": tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, nil),
	})
	hetzner := map[string]tftypes.Value{"server_types": list("cpx32"), "location": str("nbg1"), "network": str("1")}
	// An existing Hetzner configuration is valid as before.
	if msg := validateGroup(t, hetzner); msg != "" {
		t.Fatalf("hetzner: %s", msg)
	}
	// Without the attributes that used to be required, and without a
	// digitalocean block: refused at plan time.
	if msg := validateGroup(t, map[string]tftypes.Value{"location": str("nbg1")}); !strings.Contains(msg, "server_types is required") || !strings.Contains(msg, "network is required") {
		t.Fatalf("missing hetzner attributes: %q", msg)
	}
	if msg := validateGroup(t, map[string]tftypes.Value{"digitalocean": do}); msg != "" {
		t.Fatalf("digitalocean: %s", msg)
	}
	hetzner["digitalocean"] = do
	if msg := validateGroup(t, hetzner); !strings.Contains(msg, "location is for Hetzner") {
		t.Fatalf("both: %q", msg)
	}
}
