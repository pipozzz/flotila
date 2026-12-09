package server

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMergePatch(t *testing.T) {
	var target, patch, want any
	json.Unmarshal([]byte(`{"a":1,"b":{"c":2,"d":3},"e":[1]}`), &target)
	json.Unmarshal([]byte(`{"a":null,"b":{"c":5},"e":[2],"f":"x"}`), &patch)
	json.Unmarshal([]byte(`{"b":{"c":5,"d":3},"e":[2],"f":"x"}`), &want)
	if got := mergePatch(target, patch); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
