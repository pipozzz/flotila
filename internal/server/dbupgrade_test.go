package server

import (
	"reflect"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestParseUpgradeTables(t *testing.T) {
	out := "flotila: copying a into b\nflotila: table 3 3 public.t\nflotila: table 0 - odd name\nnoise\nflotila: check failed"
	want := []app.TableCheck{{Name: "public.t", Source: 3, Target: 3}, {Name: "odd name", Source: 0, Target: -1}}
	if got := parseUpgradeTables(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
