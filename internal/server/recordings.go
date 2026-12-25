package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/mask"
	"github.com/pipozzz/flotila/internal/store"
)

// Terminal session recording: every terminal (the exec websocket, so the
// UI's terminal, `flotila exec` and interactive runs) is recorded as an
// asciicast v2 stream, input and output, into the central logs
// (VictoriaLogs) while they run: one log entry per second of activity
// with the stream field flotila_recording=<id> and the namespace
// flotila-recordings (outside every log search). When the session ends,
// a terminal_session event records who, where, how long and the
// recording's ID (absent when it was not recorded). Admins list and play
// recordings for the retention (flotila/recordings: retention_days).
// A project's terminal.require_recording refuses terminals that cannot be
// recorded.

const (
	recordingsPath      = "flotila/recordings"
	recordingNamespace  = "flotila-recordings"
	defaultRecRetention = 30
	// recordingMax bounds what one session records (input and output);
	// after it, the recording is cut and says so.
	recordingMax   = 16 << 20
	recordingChunk = 64 << 10
)

var recordingIDRe = regexp.MustCompile(`^[0-9]{10}-[0-9a-f]{16}$`)

// recordingRetention is how many days recordings are listed and played.
func (s *Server) recordingRetention() int {
	v, err := s.store.GetVar("default", recordingsPath)
	if err != nil || v == nil {
		return defaultRecRetention
	}
	if n, err := strconv.Atoi(v["retention_days"]); err == nil && n > 0 {
		return n
	}
	return defaultRecRetention
}

// GET /api/recordings/settings
func (s *Server) getRecordingSettings(w http.ResponseWriter, r *http.Request) {
	addr, err := s.logStore()
	up := err == nil && addr != "" && logsUp(addr)
	out := map[string]any{"retention_days": s.recordingRetention(), "recording": up}
	if err != nil {
		out["recording_error"] = "central logs: " + err.Error()
	} else if !up {
		out["recording_error"] = "central logs at " + addr + " do not answer"
	}
	writeJSON(w, out)
}

// PUT /api/recordings/settings {"retention_days"}
func (s *Server) putRecordingSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RetentionDays int `json:"retention_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.RetentionDays < 1 || body.RetentionDays > 3650 {
		httpErr(w, 422, errors.New("retention_days: 1-3650"))
		return
	}
	if err := s.store.PutVar("default", recordingsPath, map[string]string{"retention_days": strconv.Itoa(body.RetentionDays)}); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.getRecordingSettings(w, r)
}

// ---- recording ----

// recorder writes one session's asciicast to the central logs.
type recorder struct {
	s     *Server
	id    string
	addr  string
	start time.Time
	title string
	// target: the app whose terminal this is ("" for a database), kept
	// with the recording so playback masks the app's secrets.
	target string

	mu        sync.Mutex
	lines     []string // events not yet written
	pending   int      // their size
	tail      []byte   // an incomplete UTF-8 sequence of the output
	seq       int
	w, h      int
	size      int64 // recorded so far
	out, in   int64 // bytes of output and input
	cut       bool
	failed    error
	headerOut bool
}

func newRecordingID(t time.Time) string {
	b := make([]byte, 8)
	rand.Read(b)
	return fmt.Sprintf("%010d-%s", t.Unix(), hex.EncodeToString(b))
}

// startRecording returns a recorder, or nil when the central logs are not
// running.
func (s *Server) startRecording(title string) *recorder {
	addr, err := s.logStore()
	if err != nil || addr == "" || !logsUp(addr) {
		return nil
	}
	now := time.Now()
	return &recorder{s: s, id: newRecordingID(now), addr: addr, start: now, title: title, w: 80, h: 24}
}

func (rc *recorder) add(kind string, data string) {
	if rc.cut {
		return
	}
	t := time.Since(rc.start).Seconds()
	b, _ := json.Marshal([]any{float64(int64(t*1e6)) / 1e6, kind, data})
	if rc.size+int64(len(b)) > recordingMax {
		rc.cut = true
		b, _ = json.Marshal([]any{t, "o", "\r\n[flotila: the recording stops here: it reached its size limit]\r\n"})
	}
	rc.size += int64(len(b))
	rc.lines = append(rc.lines, string(b))
	rc.pending += len(b)
}

// output records what the instance printed.
func (rc *recorder) output(p []byte) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.out += int64(len(p))
	buf := append(rc.tail, p...)
	// Keep an incomplete UTF-8 sequence at the end for the next write.
	cut := len(buf)
	for i := len(buf) - 1; i >= 0 && i >= len(buf)-utf8.UTFMax; i-- {
		if utf8.RuneStart(buf[i]) {
			if !utf8.FullRune(buf[i:]) {
				cut = i
			}
			break
		}
	}
	rc.tail = append([]byte(nil), buf[cut:]...)
	if cut > 0 {
		rc.add("o", string(buf[:cut]))
	}
}

// input records what the user typed.
func (rc *recorder) input(p []byte) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.in += int64(len(p))
	rc.add("i", string(p))
}

// resize records a new terminal size (in the header before the first
// write).
func (rc *recorder) resize(w, h int) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if !rc.headerOut {
		rc.w, rc.h = w, h
		return
	}
	rc.add("r", fmt.Sprintf("%dx%d", w, h))
}

// flush writes what is pending as one log entry.
func (rc *recorder) flush(ctx context.Context) error {
	rc.mu.Lock()
	if len(rc.lines) == 0 && rc.headerOut {
		rc.mu.Unlock()
		return rc.failed
	}
	var entries []map[string]string
	if !rc.headerOut {
		h, _ := json.Marshal(map[string]any{"version": 2, "width": rc.w, "height": rc.h, "timestamp": rc.start.Unix(), "title": rc.title})
		entries = append(entries, rc.entry(string(h)))
		rc.headerOut = true
	}
	for len(rc.lines) > 0 {
		n, size := 0, 0
		for n < len(rc.lines) && (n == 0 || size+len(rc.lines[n]) < recordingChunk) {
			size += len(rc.lines[n]) + 1
			n++
		}
		entries = append(entries, rc.entry(strings.Join(rc.lines[:n], "\n")))
		rc.lines = rc.lines[n:]
	}
	rc.pending = 0
	rc.mu.Unlock()

	var body bytes.Buffer
	for _, e := range entries {
		b, _ := json.Marshal(e)
		body.Write(b)
		body.WriteByte('\n')
	}
	q := url.Values{"_stream_fields": {"flotila_recording"}, "_msg_field": {"_msg"}, "_time_field": {"_time"}}
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+rc.addr+"/insert/jsonline?"+q.Encode(), &body)
	req.Header.Set("Content-Type", "application/stream+json")
	resp, err := logHTTP.Do(req)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			err = fmt.Errorf("central logs answered %s", resp.Status)
		}
	}
	if err != nil {
		rc.mu.Lock()
		rc.failed = err
		rc.mu.Unlock()
	}
	return err
}

// entry is one log entry of the recording (call with mu held).
func (rc *recorder) entry(msg string) map[string]string {
	rc.seq++
	// Distinct, increasing times: VictoriaLogs orders by them too.
	t := rc.start.Add(time.Duration(rc.seq) * time.Microsecond)
	if now := time.Now(); now.After(t) {
		t = now
	}
	e := map[string]string{"_time": t.UTC().Format(time.RFC3339Nano), "_msg": msg, "flotila_recording": rc.id,
		"namespace": recordingNamespace, "seq": fmt.Sprintf("%08d", rc.seq)}
	if rc.target != "" {
		e["flotila_target"] = rc.target
	}
	return e
}

// run flushes every second until ctx ends, then once more. stop is called
// when a write fails (required recording ends the session).
func (rc *recorder) run(ctx context.Context, stop func(error)) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := rc.flush(fctx)
			cancel()
			if err != nil {
				slog.Warn("recording: write", "id", rc.id, "err", err)
				stop(err)
				return
			}
		}
	}
}

// finish writes the rest.
func (rc *recorder) finish() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc.mu.Lock()
	if len(rc.tail) > 0 {
		rc.add("o", string(rc.tail))
		rc.tail = nil
	}
	rc.mu.Unlock()
	return rc.flush(ctx)
}

var logHTTP = &http.Client{Timeout: 30 * time.Second}

// logsUp: whether the central logs answer (a session is not started on a
// recording that cannot be written).
func logsUp(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/health", nil)
	resp, err := logHTTP.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// ---- listing and playback ----

type recordingView struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	User     string    `json:"user"`
	Project  string    `json:"project,omitempty"`
	Target   string    `json:"target"`
	Duration int64     `json:"duration_s"`
	Detail   string    `json:"detail,omitempty"`
}

// GET /api/recordings[?project=&user=] lists the sessions of the
// retention, newest first (also those not recorded, without an ID).
func (s *Server) listRecordings(w http.ResponseWriter, r *http.Request) {
	project, user := r.URL.Query().Get("project"), r.URL.Query().Get("user")
	since := time.Now().Add(-time.Duration(s.recordingRetention()) * 24 * time.Hour)
	out := []recordingView{}
	var before uint64
	for range 100 {
		evs, next, err := s.store.EventsBefore(before, 2000, func(e *store.Event) bool { return true })
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		done := next == 0 || len(evs) == 0
		for _, e := range evs {
			if e.Time.Before(since) {
				done = true
				break
			}
			if (e.Type != "terminal_session" && e.Type != "file_copy") || (project != "" && e.Project != project) || (user != "" && e.User != user) {
				continue
			}
			out = append(out, recordingView{ID: e.Recording, Time: e.Time, User: e.User, Project: e.Project, Target: e.Name, Duration: e.Duration, Detail: e.Detail})
			if len(out) >= 500 {
				done = true
				break
			}
		}
		if done {
			break
		}
		before = next
	}
	writeJSON(w, map[string]any{"recordings": out, "retention_days": s.recordingRetention()})
}

// GET /api/recordings/{id}: the asciicast (application/x-asciicast).
func (s *Server) getRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !recordingIDRe.MatchString(id) {
		httpErr(w, 404, errors.New("no such recording"))
		return
	}
	sec, _ := strconv.ParseInt(id[:10], 10, 64)
	if time.Since(time.Unix(sec, 0)) > time.Duration(s.recordingRetention())*24*time.Hour {
		httpErr(w, 410, errors.New("the recording is older than the retention"))
		return
	}
	addr, err := s.logStore()
	if err != nil {
		httpErr(w, 503, fmt.Errorf("central logs: %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	lq := `flotila_recording:=` + logQuote(id) + ` | sort by (seq) | fields seq, _msg, flotila_target`
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/select/logsql/query", strings.NewReader(url.Values{"query": {lq}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := logHTTP.Do(req)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		httpErr(w, 502, fmt.Errorf("central logs: %s %s", resp.Status, readSome(resp)))
		return
	}
	var parts []string
	target := ""
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	for sc.Scan() {
		var m map[string]string
		if json.Unmarshal(sc.Bytes(), &m) == nil && m["_msg"] != "" {
			parts = append(parts, m["_msg"])
			if target == "" {
				target = m["flotila_target"]
			}
		}
	}
	if len(parts) == 0 {
		httpErr(w, 404, errors.New("no such recording (or the central logs no longer keep it)"))
		return
	}
	if target == "" { // recorded before the target was kept: the title names it
		target = recordingTitleTarget(parts[0])
	}
	if m := s.appMask(target); m != nil {
		var keys []string
		for i, p := range parts {
			parts[i], keys = maskCast(m, p, keys)
		}
		s.maskHit(target, "terminal recording", keys)
	}
	w.Header().Set("Content-Type", "application/x-asciicast")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.cast"`)
	io.WriteString(w, strings.Join(parts, "\n")+"\n")
}

// requireRecording: whether the project's terminals must be recorded.
// A project that cannot be read counts as one that requires it (a
// passing Nomad error must not let a session go unrecorded).
func (s *Server) requireRecording(project string) bool {
	if project == "" {
		return false
	}
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	return err != nil || p.Terminal != nil && p.Terminal.RequireRecording
}

// sessionEvent records a terminal session that ended.
func (s *Server) sessionEvent(id identity, r *http.Request, alloc string, start time.Time, rc *recorder, code int, runErr error) {
	project, name := s.auditTarget(r)
	d := time.Since(start)
	detail := fmt.Sprintf("terminal in allocation %s for %s", alloc, d.Round(time.Second))
	if run := r.URL.Query().Get("run"); run != "" {
		detail = fmt.Sprintf("interactive run %s for %s", run, d.Round(time.Second))
	}
	e := store.Event{Time: time.Now().UTC(), Type: "terminal_session", Project: project, Name: name, User: id.Name,
		Duration: int64(d.Seconds())}
	if rc != nil {
		rc.mu.Lock()
		failed, cut, out, in := rc.failed, rc.cut, rc.out, rc.in
		rc.mu.Unlock()
		detail += fmt.Sprintf(", %s out, %s in", humanBytes(out), humanBytes(in))
		switch {
		case failed != nil:
			detail += "; the recording failed: " + failed.Error()
		case cut:
			detail += "; recorded (cut at the size limit)"
		default:
			detail += "; recorded"
		}
		e.Recording = rc.id
	} else {
		detail += "; not recorded (central logs are not running)"
	}
	if runErr != nil {
		detail += "; error: " + runErr.Error()
	} else {
		detail += fmt.Sprintf("; exit code %d", code)
	}
	e.Detail = detail + sessionNote(r)
	s.emit(e)
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// forApp marks the recording as a terminal of the app the request is
// for (playback masks its secrets).
func (rc *recorder) forApp(r *http.Request) {
	if rc != nil && strings.HasPrefix(r.URL.Path, "/api/apps/") {
		rc.target = r.PathValue("name")
	}
}

var recordingTitleRe = regexp.MustCompile(`"title":"[^"]* in ([A-Za-z0-9_.-]+) \(allocation `)

// recordingTitleTarget is the app or database a recording's header names.
func recordingTitleTarget(header string) string {
	if m := recordingTitleRe.FindStringSubmatch(header); m != nil {
		return m[1]
	}
	return ""
}

// maskCast masks the output and input of the asciicast lines in part
// (the header and resizes stay) and adds the keys found to keys.
func maskCast(m *mask.Matcher, part string, keys []string) (string, []string) {
	lines := strings.Split(part, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "[") {
			continue
		}
		var ev []any
		if json.Unmarshal([]byte(l), &ev) != nil || len(ev) != 3 {
			continue
		}
		kind, _ := ev[1].(string)
		data, ok := ev[2].(string)
		if !ok || (kind != "o" && kind != "i") {
			continue
		}
		out, found := m.String(data)
		if found == nil {
			continue
		}
		for _, k := range found {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		ev[2] = out
		if b, err := json.Marshal(ev); err == nil {
			lines[i] = string(b)
		}
	}
	return strings.Join(lines, "\n"), keys
}
