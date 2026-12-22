package provider

import (
	"encoding/base64"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestClientAuthState(t *testing.T) {
	blk := func(b string) string {
		return "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString([]byte(b)) + "\n-----END CERTIFICATE-----\n"
	}
	stored := blk("a") + blk("b")
	conf := "# our CAs\n" + blk("b") + blk("a") + blk("a")
	got := clientAuthState(&apiClientAuth{Mode: "require", CA: stored}, &clientAuthModel{Mode: types.StringNull(), CA: types.StringValue(conf)})
	if got.CA.ValueString() != conf || !got.Mode.IsNull() {
		t.Fatalf("same set kept as configured: %+v", got)
	}
	got = clientAuthState(&apiClientAuth{Mode: "verify_if_given", CA: blk("a")}, &clientAuthModel{Mode: types.StringValue("Verify_If_Given"), CA: types.StringValue(conf)})
	if got.CA.ValueString() != blk("a") || got.Mode.ValueString() != "Verify_If_Given" {
		t.Fatalf("another set: %+v", got)
	}
	if clientAuthState(nil, nil) != nil {
		t.Fatal("none")
	}
	if got := clientAuthState(&apiClientAuth{Mode: "require", CA: stored}, nil); !got.Mode.IsNull() || got.CA.ValueString() != stored { // the default mode reads as unset
		t.Fatalf("import: %+v", got)
	}
}
