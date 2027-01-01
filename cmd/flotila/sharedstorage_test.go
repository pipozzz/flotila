package main

import (
	"strings"
	"testing"
)

func TestStorage(t *testing.T) {
	f, _ := newFakeAPI(t, map[string]string{
		"GET /api/shared-storage": `{"configured":true,"status":"warn","problems":["something is off"],"bucket":"vols","primary":"10.0.0.2",
			"installed":[{"name":"storage-1","address":"10.0.0.1","state":"running","role":"primary","disk_free":1073741824,"disk_size":2147483648},
				{"name":"storage-2","address":"10.0.0.2","state":"running","role":"replica"}],
			"nodes":[{"name":"n1","ready":true},{"name":"n2"}],"backup":{"bucket":"bk","files":true},
			"volumes":[{"name":"v1","label":"shop--prod--web.data","state":"held","app":"shop--prod--web","service":"web","volume":"data","bytes":2048,
				"holders":[{"state":"held","node_name":"n1"},{"state":"idle","node_name":"n2"}]}]}`,
		"POST /api/shared-storage/servers/storage-1/primary": ``,
		"DELETE /api/shared-storage/servers/storage-1":       ``,
	})
	out, code := runArgs(t, "storage")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, want := range []string{"1 of 2 can mount", "problem  something is off", "metadata none yet, files none yet, in bk", "1.0 GiB of 2.0 GiB", "shop/prod/web web:data", "2.0 KiB"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	// Patroni says who the primary is; the servers' reports are a minute old.
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "storage-1") && strings.Contains(l, "primary") || strings.HasPrefix(l, "storage-2") && !strings.Contains(l, "primary") {
			t.Error(l)
		}
	}
	if out, code := runArgs(t, "storage", "primary", "storage-1"); code != 0 || !strings.Contains(out, "storage-1 is the primary") {
		t.Errorf("exit %d: %s", code, out)
	}
	if _, ok := f.body["POST /api/shared-storage/servers/storage-1/primary"]; !ok {
		t.Error("nothing was asked for")
	}
	for _, args := range [][]string{{"storage", "primary"}, {"storage", "backup", "x"}, {"storage", "nope"}, {"storage", "copy", "-force"}} {
		if _, code := runArgs(t, args...); code == 0 {
			t.Errorf("%v accepted", args)
		}
	}
}
