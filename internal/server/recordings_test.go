package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// fakeLogs is a VictoriaLogs that keeps terminal recordings: it takes
// /insert/jsonline and answers /select/logsql/query for one recording.
type fakeLogs struct {
	*httptest.Server
	mu      sync.Mutex
	entries map[string][]map[string]string // recording → entries
}

var recQueryRe = regexp.MustCompile(`flotila_recording:="([^"]+)"`)

func newFakeLogs() *fakeLogs {
	f := &fakeLogs{entries: map[string][]map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/insert/jsonline":
			sc := bufio.NewScanner(r.Body)
			sc.Buffer(make([]byte, 1<<20), 8<<20)
			f.mu.Lock()
			for sc.Scan() {
				var m map[string]string
				if json.Unmarshal(sc.Bytes(), &m) != nil {
					http.Error(w, "bad line", 400)
					f.mu.Unlock()
					return
				}
				f.entries[m["flotila_recording"]] = append(f.entries[m["flotila_recording"]], m)
			}
			f.mu.Unlock()
		case "/select/logsql/query":
			r.ParseForm()
			m := recQueryRe.FindStringSubmatch(r.Form.Get("query"))
			if m == nil {
				return
			}
			f.mu.Lock()
			es := append([]map[string]string(nil), f.entries[m[1]]...)
			f.mu.Unlock()
			sort.Slice(es, func(i, j int) bool { return es[i]["seq"] < es[j]["seq"] })
			for _, e := range es {
				b, _ := json.Marshal(map[string]string{"seq": e["seq"], "_msg": e["_msg"]})
				w.Write(append(b, '\n'))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	return f
}

func (f *fakeLogs) addr() string { return strings.TrimPrefix(f.URL, "http://") }

func TestRecorder(t *testing.T) {
	logs := newFakeLogs()
	defer logs.Close()
	rc := &recorder{id: newRecordingID(time.Now()), addr: logs.addr(), start: time.Now(), title: "root in shop--prod--web", w: 80, h: 24}
	if !recordingIDRe.MatchString(rc.id) {
		t.Fatal(rc.id)
	}
	rc.resize(120, 40) // before the header: its size
	rc.input([]byte("ls\r"))
	é := []byte("é")
	rc.output([]byte("caf"))
	rc.output(é[:1]) // half a character waits for the rest
	rc.output(append(é[1:], '\n'))
	if err := rc.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rc.resize(100, 30)
	rc.output([]byte("bye"))
	if err := rc.finish(); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range logs.entries[rc.id] {
		if e["namespace"] != recordingNamespace {
			t.Fatalf("entry %v", e)
		}
		lines = append(lines, strings.Split(e["_msg"], "\n")...)
	}
	var h map[string]any
	if json.Unmarshal([]byte(lines[0]), &h) != nil || h["version"] != 2.0 || h["width"] != 120.0 || h["height"] != 40.0 {
		t.Fatalf("header %s", lines[0])
	}
	var got []string
	for _, l := range lines[1:] {
		var ev []any
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			t.Fatal(l, err)
		}
		got = append(got, ev[1].(string)+":"+ev[2].(string))
	}
	if strings.Join(got, "|") != "i:ls\r|o:caf|o:é\n|r:100x30|o:bye" {
		t.Fatalf("events %q", got)
	}
	if rc.out != 9 || rc.in != 3 {
		t.Fatalf("bytes %d %d", rc.out, rc.in)
	}
}

func TestRecorderLimit(t *testing.T) {
	rc := &recorder{start: time.Now()}
	big := strings.Repeat("x", 1<<20)
	for range 20 {
		rc.output([]byte(big))
	}
	if !rc.cut || rc.size > recordingMax+1024 || !strings.Contains(rc.lines[len(rc.lines)-1], "size limit") {
		t.Fatalf("cut %v size %d", rc.cut, rc.size)
	}
}

// TestRequireRecordingFailsClosed: only a project that is known not to
// require recording lets an unrecorded session through.
func TestRequireRecordingFailsClosed(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutProject(&app.Project{Name: "open"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutProject(&app.Project{Name: "strict", Terminal: &app.TerminalPolicy{RequireRecording: true}}); err != nil {
		t.Fatal(err)
	}
	if s.requireRecording("open") || !s.requireRecording("strict") || s.requireRecording("missing") || s.requireRecording("") {
		t.Error("projects read wrong")
	}
	down.Store(true)
	if !s.requireRecording("open") {
		t.Error("a project that cannot be read let a session go unrecorded")
	}
}
