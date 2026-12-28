package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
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

func TestPreviousValuesUndo(t *testing.T) {
	a := &app.App{ID: "p--e--x", Name: "x", Project: "p", Environment: "e", Image: "ghost:5.1",
		Env:      map[string]string{"A": "1"},
		Services: []app.Service{{Name: "web", Port: 2368, Count: 1, CPU: 100, MemoryMB: 128, Health: "/"}}}
	var patch map[string]any
	json.Unmarshal([]byte(`{"image":"ghost:5.2","env":{"A":"2","B":"new"},"services":{"web":{"count":3}},"labels":{"t":"ghost"}}`), &patch)
	prev, err := previousValues(a, patch)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := mergedApp(a, patch)
	var after app.App
	json.Unmarshal(body, &after)
	if after.Image != "ghost:5.2" || after.Env["B"] != "new" || after.Services[0].Count != 3 || after.Labels["t"] != "ghost" {
		t.Fatalf("after: %+v", after)
	}
	var undo map[string]any
	json.Unmarshal(prev, &undo)
	body, _ = mergedApp(&after, undo)
	var back app.App
	json.Unmarshal(body, &back)
	if back.Image != "ghost:5.1" || back.Env["A"] != "1" || len(back.Env) != 1 || back.Services[0].Count != 1 || back.Labels != nil {
		t.Fatalf("undo: %+v", back)
	}
}

func TestPatchCronByName(t *testing.T) {
	a := &app.App{ID: "p--e--x", Name: "x", Project: "p", Environment: "e", Image: "app:1",
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 128, Health: "/"}},
		Cron:     []app.Cron{{Name: "a", Schedule: "0 3 * * *", Command: []string{"a"}}, {Name: "b", Schedule: "0 4 * * *", Command: []string{"b"}}}}
	var patch map[string]any
	json.Unmarshal([]byte(`{"cron":{"a":{"suspended":true},"b":null,"c":{"schedule":"*/5 * * * *","command":["c"]}}}`), &patch)
	prev, _ := previousValues(a, patch)
	body, _ := mergedApp(a, patch)
	var after app.App
	json.Unmarshal(body, &after)
	if len(after.Cron) != 2 || !after.CronEntry("a").Suspended || after.HasCron("b") || after.CronEntry("c").Schedule != "*/5 * * * *" {
		t.Fatalf("after: %+v", after.Cron)
	}
	var undo map[string]any
	json.Unmarshal(prev, &undo)
	body, _ = mergedApp(&after, undo)
	var back app.App
	json.Unmarshal(body, &back)
	if !reflect.DeepEqual(back.Cron, a.Cron) {
		t.Fatalf("undo: %+v", back.Cron)
	}
}

// A patch with the names from before the add-on rename still changes the links.
func TestMergedAppOldLinkKeys(t *testing.T) {
	old := &app.App{Image: "x", Databases: []app.DBLink{{DB: "p--e--a"}}}
	b, err := mergedApp(old, map[string]any{"databases": []any{map[string]any{"db": "p--e--b"}}})
	if err != nil {
		t.Fatal(err)
	}
	var a app.App
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	if len(a.Databases) != 1 || a.Databases[0].DB != "p--e--b" {
		t.Fatalf("links = %+v", a.Databases)
	}
}

func TestNestedOutside(t *testing.T) {
	var db, web map[string]any
	json.Unmarshal([]byte(`{"kind":"postgres","failover":{"after":"60s","after_seconds":60},"params":{"any":"1"}}`), &db)
	json.Unmarshal([]byte(`{"services":[{"name":"web","env":{"ANY":"x"},"health":{"pth":"/"},"volumes":[{"name":"d","pth":"/d"}]}]}`), &web)
	if got := nestedOutside(reflect.TypeFor[app.Database](), "", db); fmt.Sprint(got) != "[failover.after]" {
		t.Error(got)
	}
	if got := nestedOutside(reflect.TypeFor[app.App](), "", web); fmt.Sprint(got) != "[services.web.health.pth services.web.volumes.d.pth]" {
		t.Error(got)
	}
}

func TestUnknownKeys(t *testing.T) {
	for in, want := range map[string]string{
		`{"image":"a:1","env":{"ANY":"x"},"restarted":"now"}`:               "",
		`{"databases":[{"db":"main","env":"DATABASE_URL"}]}`:                "", // old clients
		`{"port":80,"domains":["a.example.com"],"count":2}`:                 "", // old clients
		`{"services":{"web":{"count":2,"health":{"path":"/"}},"old":null}}`: "",
		`{"services":[{"name":"web","env":{"ANY":"x"}}]}`:                   "",
		`{"cron":{"clean":{"suspended":true}}}`:                             "",
		`{"imgae":"a:1","zzz":1}`:                                           "imgae zzz",
		`{"services":{"web":{"cuont":2}}}`:                                  "services.web.cuont",
		`{"services":[{"name":"web","cuont":2}]}`:                           "services.web.cuont",
		`{"cron":{"clean":{"suspend":true}}}`:                               "cron.clean.suspend",
	} {
		var patch map[string]any
		if err := json.Unmarshal([]byte(in), &patch); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(unknownKeys(patch), " "); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
