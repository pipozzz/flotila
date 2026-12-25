package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintEnvMatrix(t *testing.T) {
	var m envMatrixOut
	raw := `{"project":"shop","app":"web","environments":[{"name":"staging","app":"shop--staging--web"},{"name":"production","app":"shop--production--web","protected":true}],
	"keys":[{"key":"API_KEY","secret":true,"cells":{"staging":{"state":"set","source":"app","class":1},"production":{"state":"missing"}}},
	{"key":"LOG","same":true,"cells":{"staging":{"state":"set","source":"group","group":"common","class":1,"same_as":["production"]},"production":{"state":"set","source":"app","class":1,"group":"common","overrides":true}}},
	{"key":"worker:QUEUE","same":true,"cells":{"staging":{"state":"empty","source":"service","class":1},"production":{"state":"no_service"}}}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	printEnvMatrix(&b, m)
	out := b.String()
	for _, want := range []string{"PRODUCTION (protected)", "* API_KEY 🔒", "MISSING", "set #1 (group common)", "set #1 (over common)", "empty #1", "·"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestSplitAppArg(t *testing.T) {
	if p, e, n, ok := splitAppArg("shop/staging/web"); !ok || p != "shop" || e != "staging" || n != "web" {
		t.Errorf("%s %s %s %v", p, e, n, ok)
	}
	if _, _, _, ok := splitAppArg("web"); ok {
		t.Error("a bare name")
	}
	project := "shop"
	if n := matrixTarget(&project, "web"); n != "web" || project != "shop" {
		t.Errorf("%s %s", n, project)
	}
}
