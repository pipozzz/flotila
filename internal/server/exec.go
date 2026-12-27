package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/nomad/api"
)

// Browser <-> flotila protocol on the websocket:
//   binary frames carry terminal bytes (stdin up, stdout/stderr down);
//   text frames carry JSON control messages:
//     up:   {"resize": {"cols": 120, "rows": 30}} or {"eof": true} (stdin ends)
//     down: {"exit": 0}, {"error": "..."} or, without a terminal,
//           {"stderr": "<base64>"}
// The browser cannot set an Authorization header on a websocket, so a UI
// signed in with an API token sends it as the subprotocol "bearer.<token>"
// (never echoed back); a session cookie needs no extra step.

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"flotila"},
	// need() already authenticated the request and, for cookie sessions,
	// refused other origins (see authenticate).
	CheckOrigin: func(*http.Request) bool { return true },
}

// shell prefers bash and falls back to sh.
var shell = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}

func isWebsocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// bearerSubprotocol returns the token a browser passed as "bearer.<token>".
func bearerSubprotocol(r *http.Request) string {
	for _, p := range websocket.Subprotocols(r) {
		if t, ok := strings.CutPrefix(p, "bearer."); ok {
			return t
		}
	}
	return ""
}

// execCommandHeader on the upgrade's answer says that ?cmd= was taken: a
// client must not send a command's input to an older server's shell.
const execCommandHeader = "X-Flotila-Command"

// execCommand reads ?cmd= (one per word; none is a shell) and ?tty=false.
func execCommand(q url.Values) (cmd []string, tty bool, err error) {
	cmd, tty = q["cmd"], q.Get("tty") != "false"
	switch n := len(strings.Join(cmd, " ")); {
	case len(cmd) > 0 && cmd[0] == "":
		return nil, false, errors.New("cmd: the command is empty")
	case len(cmd) > 256 || n > 16<<10:
		return nil, false, errors.New("cmd: at most 256 words and 16 KiB")
	case len(cmd) == 0 && !tty:
		return nil, false, errors.New("tty=false needs a command (cmd)")
	}
	return cmd, tty, nil
}

// exec opens an interactive shell in one instance of an app or database,
// or runs the command ?cmd=…&cmd=… there, with tty=false without a terminal.
// With ?run=<job> of an interactive run it runs that run's command instead,
// and removes the run when the session ends.
func (s *Server) exec(w http.ResponseWriter, r *http.Request) {
	job, task, ok := s.workload(w, r)
	if !ok {
		return
	}
	cmd, alloc, runJob := shell, r.URL.Query().Get("alloc"), ""
	own, tty, err := execCommand(r.URL.Query())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	what, respHeader := "terminal", http.Header(nil)
	if len(own) > 0 {
		cmd, what = own, "command "+truncate(strconv.Quote(strings.Join(own, " ")), 300)
		respHeader = http.Header{execCommandHeader: {"1"}}
	}
	if run := r.URL.Query().Get("run"); run != "" {
		if len(own) > 0 {
			httpErr(w, 422, errors.New("cmd: a run has its own command"))
			return
		}
		j, err := s.runJob(job, run)
		if err != nil || task != "app" {
			httpErr(w, 404, errors.New("not a run of this app"))
			return
		}
		v := s.runState(j)
		if !v.Interactive {
			httpErr(w, 409, errors.New("not an interactive run: read its output with GET …/logs?run="))
			return
		}
		if v.Status == "pending" {
			httpErr(w, 409, errors.New("the run is starting; try again in a moment"))
			return
		}
		job, cmd, alloc, runJob = *j.ID, v.Command, v.Alloc, *j.ID
	}
	if alloc == "" && strings.HasPrefix(r.URL.Path, "/api/addons/") {
		// Without an instance: the primary (flotila addon exec).
		d, ok := s.loadDB(w, job)
		if !ok {
			return
		}
		al, err := s.primaryAlloc(d)
		if err != nil {
			httpErr(w, 409, err)
			return
		}
		alloc = al.ID
	}
	al, err := s.findAlloc(job, alloc)
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	if runJob == "" && !allocHasTask(w, r, al, task) {
		return
	}
	if al.ClientStatus != "running" {
		httpErr(w, 409, fmt.Errorf("instance %s is %s", al.ID[:8], al.ClientStatus))
		return
	}
	r, ok = s.gateSession(w, r, "a terminal")
	if !ok {
		return
	}
	project, target := s.auditTarget(r)
	title := fmt.Sprintf("%s in %s (allocation %s)", who(r).Name, target, al.ID[:8])
	if len(own) > 0 {
		title += "; " + what
	}
	rc := s.startRecording(title + sessionNote(r))
	rc.forApp(r)
	if rc == nil && s.requireRecording(project) {
		httpErr(w, 412, fmt.Errorf("terminals in project %s must be recorded, and the central logs that keep recordings are not running", project))
		return
	}
	conn, err := upgrader.Upgrade(w, r, respHeader)
	if err != nil {
		return // Upgrade already answered
	}
	defer conn.Close()
	if runJob != "" {
		defer func() {
			if err := s.removeRun(runJob); err != nil {
				slog.Warn("run: remove after exec", "job", runJob, "err", err)
			}
		}()
	}
	id := who(r)
	start := time.Now()
	slog.Info("audit", "user", id.Name, "via", id.Via, "method", "EXEC", "path", r.URL.Path, "alloc", al.ID[:8])
	s.audit(id.Name, "EXEC", r, http.StatusSwitchingProtocols, what+" in allocation "+al.ID[:8]+sessionNote(r))

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var wmu sync.Mutex // gorilla allows one concurrent writer
	send := func(typ int, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(typ, b)
	}
	sendJSON := func(v any) { b, _ := json.Marshal(v); send(websocket.TextMessage, b) }
	var recFailed atomic.Pointer[error]
	if rc != nil {
		sendJSON(map[string]string{"recording": rc.id})
		required := s.requireRecording(project)
		go rc.run(ctx, func(err error) {
			if required { // no terminal without its recording
				e := fmt.Errorf("the session ended: its recording failed (%v)", err)
				recFailed.Store(&e)
				cancel()
			}
		})
	}

	stdinR, stdinW := io.Pipe()
	defer stdinR.Close() // ends a write no command reads any more
	sizes := make(chan api.TerminalSize, 4)

	// Reader: browser -> stdin / resize. Ends the session when the socket closes.
	conn.SetReadLimit(1 << 20)
	go func() {
		defer cancel()
		defer stdinW.Close()
		for {
			typ, b, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if typ == websocket.BinaryMessage {
				if rc != nil {
					rc.input(b)
				}
				if _, err := stdinW.Write(b); err != nil {
					return
				}
				continue
			}
			var msg struct {
				Resize *struct{ Cols, Rows int } `json:"resize"`
				EOF    bool                      `json:"eof"`
			}
			if json.Unmarshal(b, &msg) != nil {
				continue
			}
			if msg.EOF {
				stdinW.Close()
			}
			if msg.Resize != nil && msg.Resize.Cols > 0 && msg.Resize.Rows > 0 {
				if rc != nil {
					rc.resize(msg.Resize.Cols, msg.Resize.Rows)
				}
				select {
				case sizes <- api.TerminalSize{Width: msg.Resize.Cols, Height: msg.Resize.Rows}:
				default:
				}
			}
		}
	}()
	// Keepalive through proxies.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				wmu.Lock()
				conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				wmu.Unlock()
			}
		}
	}()

	out := wsWriter{send: send, rec: rc}
	errOut := out
	if !tty {
		errOut.send = func(_ int, b []byte) error {
			j, _ := json.Marshal(map[string][]byte{"stderr": b})
			return send(websocket.TextMessage, j)
		}
	}
	var code int
	if tty {
		code, err = s.nomad.Allocations().Exec(ctx, al, task, true, cmd, stdinR, out, errOut, sizes, nil)
	} else {
		code, err = s.execFull(ctx, al, task, cmd, stdinR, out, errOut)
	}
	if rc != nil {
		if ferr := rc.finish(); ferr != nil {
			slog.Warn("recording: write", "id", rc.id, "err", ferr)
		}
	}
	var recErr error
	if p := recFailed.Load(); p != nil {
		recErr, err = *p, *p
	}
	defer s.sessionEvent(id, r, al.ID[:8], start, rc, code, err)
	switch {
	case recErr != nil:
		sendJSON(map[string]string{"error": recErr.Error()})
	case ctx.Err() != nil: // browser went away
	case err != nil:
		sendJSON(map[string]string{"error": err.Error()})
	default:
		sendJSON(map[string]int{"exit": code})
	}
	slog.Info("exec ended", "user", id.Name, "path", r.URL.Path, "alloc", al.ID[:8], "duration", time.Since(start).Round(time.Second))
	wmu.Lock()
	conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	wmu.Unlock()
}

type wsWriter struct {
	send func(int, []byte) error
	rec  *recorder // nil: not recorded
}

func (w wsWriter) Write(b []byte) (int, error) {
	if w.rec != nil {
		w.rec.output(b)
	}
	if err := w.send(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}
