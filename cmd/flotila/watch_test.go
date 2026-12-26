package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSnapshotDir(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Dockerfile": "FROM busybox", "src/main.go": "package main",
		".dockerignore": "*.log\n", ".flotilaignore": "tmp\n",
	})
	snap := func() (string, int) {
		t.Helper()
		fp, n, err := snapshotDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return fp, n
	}
	fp0, n := snap()
	if n != 4 {
		t.Fatalf("files %d, want 4", n)
	}
	if fp, _ := snap(); fp != fp0 {
		t.Fatal("fingerprint changed without a change")
	}
	// What the upload leaves out does not count.
	writeFiles(t, dir, map[string]string{"app.log": "x", "tmp/cache": "y", ".git/HEAD": "ref"})
	if fp, _ := snap(); fp != fp0 {
		t.Fatal("an ignored file changed the fingerprint")
	}
	// A new file, a changed size, a changed time, a removal all do.
	writeFiles(t, dir, map[string]string{"src/new.go": "package main"})
	fp1, _ := snap()
	if fp1 == fp0 {
		t.Fatal("a new file did not change the fingerprint")
	}
	writeFiles(t, dir, map[string]string{"src/main.go": "package main // more"})
	fp2, _ := snap()
	if fp2 == fp1 {
		t.Fatal("a changed size did not change the fingerprint")
	}
	later := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(dir, "Dockerfile"), later, later)
	fp3, _ := snap()
	if fp3 == fp2 {
		t.Fatal("a changed time did not change the fingerprint")
	}
	os.Remove(filepath.Join(dir, "src/new.go"))
	if fp, _ := snap(); fp == fp3 {
		t.Fatal("a removal did not change the fingerprint")
	}
	// .flotilaignore applies to the upload too.
	writeFiles(t, dir, map[string]string{"tmp/big": "z"})
	files, err := uploadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(f, "tmp/") || strings.HasSuffix(f, ".log") || strings.HasPrefix(f, ".git") {
			t.Errorf("uploaded %s", f)
		}
	}
}

func TestDebouncer(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	// The first look starts a round at once.
	d := &debouncer{wait: 2 * time.Second, seen: "a"}
	if !d.observe("a", at(0)) {
		t.Fatal("first round did not start at once")
	}
	d.started("a")
	if d.observe("a", at(10)) {
		t.Fatal("a round without a change")
	}
	// Changes in quick succession: one round, after the last is quiet.
	steps := []struct {
		fp   string
		s    float64
		fire bool
	}{
		{"b", 11, false}, {"c", 12, false}, {"c", 13.5, false}, {"d", 13.9, false},
		{"d", 15, false}, {"d", 15.9, true},
	}
	for _, st := range steps {
		if got := d.observe(st.fp, at(st.s)); got != st.fire {
			t.Fatalf("%s at %vs: fire %v, want %v", st.fp, st.s, got, st.fire)
		}
	}
	d.started("d")
	// Changes while the round ran (rounds are synchronous: the next look
	// comes after it): only the newest state is built, b and c skipped.
	if d.observe("e", at(100)) {
		t.Fatal("fired before the quiet time")
	}
	if !d.observe("e", at(102)) {
		t.Fatal("the newest state was not built")
	}
	d.started("e")
	// Back to what was built last: nothing to do.
	if d.observe("e", at(200)) {
		t.Fatal("rebuilt the same state")
	}
	// A change reverted before the quiet time: no round.
	d.observe("f", at(300))
	if d.observe("e", at(303)) {
		t.Fatal("a reverted change started a round")
	}
	// No debounce: at once.
	d0 := &debouncer{done: "x", seen: "x"}
	if !d0.observe("y", at(0)) {
		t.Fatal("-debounce 0 waited")
	}
}

func TestFatalUpload(t *testing.T) {
	for code, want := range map[int]bool{0: false, 202: true, 403: true, 404: true, 409: true, 413: false, 423: false, 429: false, 500: false, 502: false} {
		if got := fatalUpload(code); got != want {
			t.Errorf("%d: fatal %v, want %v", code, got, want)
		}
	}
	for code, want := range map[int]bool{0: true, 408: true, 413: false, 423: false, 429: true, 500: true, 503: true} {
		if got := retryUpload(code); got != want {
			t.Errorf("%d: retry %v, want %v", code, got, want)
		}
	}
}

// fakeUploadAPI answers what a round reads: the deployment, the upload,
// the builds and, after a build, a newer live version.
func fakeUploadAPI(t *testing.T, buildStatus string, uploadCode int, project map[string]any) (*client, *atomic.Int32) {
	uploads := &atomic.Int32{}
	var built atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/apps/{id}", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"app": map[string]any{"project": "p", "environment": "prod", "source": map[string]any{"upload": true}}})
	})
	mux.HandleFunc("GET /api/projects/{p}", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(project)
	})
	mux.HandleFunc("GET /api/apps/{id}/deployment", func(w http.ResponseWriter, r *http.Request) {
		v := 1
		if built.Load() {
			v = 2
		}
		json.NewEncoder(w).Encode(map[string]any{"version": v, "deployment": map[string]any{"version": v, "status": "successful"}})
	})
	mux.HandleFunc("GET /api/apps/{id}/release", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	mux.HandleFunc("POST /api/apps/{id}/source", func(w http.ResponseWriter, r *http.Request) {
		uploads.Add(1)
		if uploadCode != 0 {
			w.WriteHeader(uploadCode)
			if uploadCode == 202 {
				w.Write([]byte(`{"message":"held for approval","approval":{"id":"ap1"}}`))
				return
			}
			w.Write([]byte(`{"error":"environment prod of p is protected"}`))
			return
		}
		w.Write([]byte(`{"build_id":"b1"}`))
	})
	mux.HandleFunc("GET /api/apps/{id}/builds", func(w http.ResponseWriter, r *http.Request) {
		built.Store(buildStatus == "succeeded")
		json.NewEncoder(w).Encode([]map[string]string{{"id": "b1", "status": buildStatus}})
	})
	mux.HandleFunc("GET /api/apps/{id}/builds/{b}/explain", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"kind":"compile","summary":"the code did not compile"}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return &client{base: ts.URL, token: "tok", http: ts.Client()}, uploads
}

func TestWatchRound(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Dockerfile": "FROM busybox"})

	c, uploads := fakeUploadAPI(t, "succeeded", 0, nil)
	var out bytes.Buffer
	ok, err := c.watchRound(&out, "p--prod--web", dir, 1)
	if err != nil || !ok || uploads.Load() != 1 {
		t.Fatalf("round: ok %v err %v uploads %d", ok, err, uploads.Load())
	}
	line := out.String()
	if strings.Count(line, "\n") != 1 || !strings.Contains(line, "#1: 1 files") || !strings.Contains(line, "build b1") || !strings.Contains(line, "version 2 is live") {
		t.Fatalf("line %q", line)
	}

	// A failed build: not healthy, not fatal, explained.
	c, _ = fakeUploadAPI(t, "failed", 0, nil)
	out.Reset()
	ok, err = c.watchRound(&out, "p--prod--web", dir, 2)
	var fe watchFatal
	if ok || err == nil || errors.As(err, &fe) || !strings.Contains(err.Error(), "did not compile") || !strings.Contains(out.String(), "failed") {
		t.Fatalf("failed build: ok %v err %v out %q", ok, err, out.String())
	}

	// A rate limit is retried, not fatal.
	c, _ = fakeUploadAPI(t, "succeeded", 429, nil)
	var ue uploadErr
	if _, err = c.watchRound(&out, "p--prod--web", dir, 3); errors.As(err, &fe) || !errors.As(err, &ue) || ue.code != 429 {
		t.Fatalf("429: %v", err)
	}

	// A change held for approval ends watching (each save would ask again).
	c, _ = fakeUploadAPI(t, "succeeded", 202, nil)
	if _, err = c.watchRound(&out, "p--prod--web", dir, 3); !errors.As(err, &fe) {
		t.Fatalf("202 not fatal: %v", err)
	}

	// A refused upload ends watching.
	c, _ = fakeUploadAPI(t, "succeeded", 403, nil)
	out.Reset()
	if _, err = c.watchRound(&out, "p--prod--web", dir, 3); !errors.As(err, &fe) {
		t.Fatalf("403 not fatal: %v", err)
	}
}

func TestWatchCheck(t *testing.T) {
	c, _ := fakeUploadAPI(t, "succeeded", 0, map[string]any{"protected": []map[string]string{{"environment": "prod"}}})
	if err := c.watchCheck("p--prod--web"); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("protected environment: %v", err)
	}
	c, _ = fakeUploadAPI(t, "succeeded", 0, map[string]any{"protected": []map[string]string{{"environment": "staging"}}})
	if err := c.watchCheck("p--prod--web"); err != nil {
		t.Fatal(err)
	}
}

func TestWatchDeployOnceHealthy(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Dockerfile": "FROM busybox"})
	c, uploads := fakeUploadAPI(t, "succeeded", 0, map[string]any{})
	done := make(chan error, 1)
	go func() {
		done <- c.watchDeploy("p--prod--web", dir, watchOpts{onceHealthy: true, interval: 10 * time.Millisecond})
	}()
	select {
	case err := <-done:
		if err != nil || uploads.Load() != 1 {
			t.Fatalf("err %v uploads %d", err, uploads.Load())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("-once-healthy did not exit")
	}
}

func TestWatchRetriesUpload(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Dockerfile": "FROM busybox"})
	old := uploadRetry
	uploadRetry = 20 * time.Millisecond
	t.Cleanup(func() { uploadRetry = old })
	var uploads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/apps/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"app":{"project":"p","environment":"dev","source":{"upload":true}}}`))
	})
	mux.HandleFunc("GET /api/projects/{p}", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	mux.HandleFunc("GET /api/apps/{id}/deployment", func(w http.ResponseWriter, r *http.Request) {
		v := 1
		if uploads.Load() > 1 {
			v = 2
		}
		json.NewEncoder(w).Encode(map[string]any{"version": v, "deployment": map[string]any{"version": v, "status": "successful"}})
	})
	mux.HandleFunc("GET /api/apps/{id}/release", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	mux.HandleFunc("POST /api/apps/{id}/source", func(w http.ResponseWriter, r *http.Request) {
		if uploads.Add(1) == 1 {
			w.WriteHeader(503)
			w.Write([]byte(`{"error":"restarting"}`))
			return
		}
		w.Write([]byte(`{"build_id":"b1"}`))
	})
	mux.HandleFunc("GET /api/apps/{id}/builds", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"b1","status":"succeeded"}]`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	c := &client{base: ts.URL, token: "tok", http: ts.Client()}
	done := make(chan error, 1)
	go func() {
		done <- c.watchDeploy("p--dev--web", dir, watchOpts{onceHealthy: true, interval: 5 * time.Millisecond})
	}()
	select {
	case err := <-done:
		if err != nil || uploads.Load() != 2 {
			t.Fatalf("err %v uploads %d", err, uploads.Load())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the failed upload was not tried again")
	}
}

func TestUploadIgnoreSeparate(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Dockerfile": "FROM busybox", ".env": "SECRET=1", "notes.md": "x", "keep.md": "y",
		".dockerignore": ".env\n", ".flotilaignore": "*.md\n!keep.md\n!.env\n",
	})
	files, err := uploadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(files, ",")
	if strings.Contains(got, ".env") || strings.Contains(got, "notes.md") || !strings.Contains(got, "keep.md") {
		t.Fatalf("files %s", got)
	}
}
