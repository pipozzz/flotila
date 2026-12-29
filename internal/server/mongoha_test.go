package server

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseMongoHello(t *testing.T) {
	at := time.UnixMilli(1798542810000).UTC()
	raw := []byte("\x08isWritablePrimary\x00\x01\x02setName\x00\x08\x00\x00\x00flotila\x00\x02me\x00\x10\x00\x00\x0010.0.0.2:11001\x00" +
		"\x020\x00\x10\x00\x00\x0010.0.0.2:11001\x00\x021\x00\x10\x00\x00\x0010.0.0.1:11000\x00\x09lastWriteDate\x00")
	raw = binary.LittleEndian.AppendUint64(raw, uint64(at.UnixMilli()))
	h, err := parseMongoHello("primary|" + base64.StdEncoding.EncodeToString(raw) + "\n")
	want := mongoHello{Role: "primary", InSet: true, Members: []string{"10.0.0.1:11000", "10.0.0.2:11001"}, Written: at}
	if err != nil || !reflect.DeepEqual(h, want) {
		t.Errorf("%+v, %v; want %+v", h, err, want)
	}
	for _, bad := range []string{"", "primary", "primary|", "primary|***"} {
		if _, err := parseMongoHello(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPlanMongoSet(t *testing.T) {
	d := &app.Database{Kind: "mongodb", Replicas: 2, MemberPort: 11000}
	one := &app.Database{Kind: "mongodb", MemberPort: 11000}
	node := func(m int, role string, members ...string) mongoNode {
		return mongoNode{member: m, addr: []string{"a:0", "b:1", "c:2"}[m], hello: mongoHello{Role: role, InSet: members != nil, Members: members}}
	}
	down := node(1, "")
	down.err = errors.New("no answer")
	all := []string{"a:0", "b:1", "c:2"}
	for name, c := range map[string]struct {
		d       *app.Database
		nodes   []mongoNode
		do      string
		on      int
		primary int
	}{
		"complete":                   {d, []mongoNode{node(0, "secondary", all...), node(1, "primary", all...), node(2, "secondary", all...)}, "", 0, 1},
		"first start":                {d, []mongoNode{node(0, "other"), node(1, "other"), node(2, "other")}, "initiate", 0, -1},
		"first start, one not up":    {d, []mongoNode{node(0, "other"), node(1, "other")}, "", 0, -1},
		"first start, one silent":    {d, []mongoNode{node(0, "other"), down, node(2, "other")}, "", 0, -1},
		"set of one grows":           {d, []mongoNode{node(0, "primary", "a:0"), node(1, "other"), node(2, "other")}, "add", 0, 0},
		"a member moved":             {d, []mongoNode{node(0, "other"), node(1, "primary", "old:0", "b:1", "c:2"), node(2, "secondary", all...)}, "add", 1, 1},
		"a new disk, no primary yet": {d, []mongoNode{node(0, "other"), node(1, "secondary", all...), node(2, "secondary", all...)}, "", 0, -1},
		"a member down":              {d, []mongoNode{node(0, "primary", all...), node(2, "secondary", all...)}, "", 0, 0},
		"left alone":                 {one, []mongoNode{node(0, "secondary", all...)}, "alone", 0, -1},
		"alone":                      {one, []mongoNode{node(0, "primary", "a:0")}, "", 0, 0},
	} {
		st := planMongoSet(c.d, c.nodes)
		if st.do != c.do || st.on != c.on || st.primary != c.primary {
			t.Errorf("%s: do %q on %d, primary %d; want %q on %d, primary %d", name, st.do, st.on, st.primary, c.do, c.on, c.primary)
		}
		if st.do != "" {
			if js := mongoSetScript(st); !strings.Contains(js, `"host":"a:0"`) {
				t.Errorf("%s: script without the members:\n%s", name, js)
			}
		}
	}
}

func TestNextUpdateMembers(t *testing.T) {
	d := &app.Database{Kind: "mongodb", Replicas: 2, Primary: 1}
	run := &store.UpdateRun{}
	var got [][]int
	for range 3 {
		next := nextUpdateMembers(d, run)
		got = append(got, next)
		run.Status, d.Updating = "replicas", &app.DBMemberUpdate{Members: next}
	}
	if want := [][]int{{0}, {0, 2}, nil}; !reflect.DeepEqual(got, want) {
		t.Errorf("mongodb: %v, want %v", got, want)
	}
	pg := &app.Database{Kind: "postgres", Replicas: 2}
	if a, b := nextUpdateMembers(pg, &store.UpdateRun{}), nextUpdateMembers(pg, &store.UpdateRun{Status: "replicas"}); !reflect.DeepEqual(a, []int{1, 2}) || b != nil {
		t.Errorf("postgres: %v, then %v", a, b)
	}
}
