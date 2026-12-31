package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestDomainsOfKeepsAuto(t *testing.T) {
	prior := listOf([]string{"auto", "shop.example.com"}, types.ListNull(types.StringType))
	got := domainsOf([]string{"api-production-shop.apps.example.com", "www.example.com"}, prior)
	if want := listOf([]string{"auto", "www.example.com"}, prior); !got.Equal(want) {
		t.Errorf("got %s, want %s", got, want)
	}
	// A domain added or removed elsewhere shows as it is.
	if got := domainsOf([]string{"a.example.com"}, prior); len(got.Elements()) != 1 || got.Elements()[0].Equal(types.StringValue("auto")) {
		t.Errorf("another number of domains: %s", got)
	}
	if got := domainsOf(nil, types.ListNull(types.StringType)); !got.IsNull() {
		t.Errorf("none: %s", got)
	}
}
