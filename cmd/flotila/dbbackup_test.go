package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// addon backup -wait follows its own run and tells a failed one apart.
func TestAddonBackupWait(t *testing.T) {
	backupWaitEvery = time.Millisecond
	defer func() { backupWaitEvery = 3 * time.Second }()
	status, job, polls := "succeeded", `,"job":"b/periodic-2"`, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprintf(w, `{"eval_id":"e"%s}`, job)
			return
		}
		if r.URL.Query().Get("run") != "b/periodic-2" {
			t.Errorf("status of %q", r.URL.RawQuery)
		}
		switch polls++; polls {
		case 1:
			io.WriteString(w, `{"running":true}`)
		case 2: // an older control plane ignores run: the run before
			io.WriteString(w, `{"last":{"job":"b/periodic-1","status":"failed"}}`)
		default:
			fmt.Fprintf(w, `{"last":{"job":"b/periodic-2","status":%q}}`, status)
		}
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "t")
	t.Setenv("HOME", t.TempDir())
	run := func() (err error) {
		polls = 0
		captureStdout(t, func() { err = cmdDB([]string{"backup", "shop/prod/pg", "-wait"}) })
		return err
	}
	if err := run(); err != nil || polls != 3 {
		t.Fatalf("%v after %d looks", err, polls)
	}
	status = "failed"
	if err := run(); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("failed run: %v", err)
	}
	job = ""
	if err := run(); err == nil || polls != 0 {
		t.Fatalf("no job: %v", err)
	}
}

// flotila deploy of an image app without -image deploys its image again.
func TestDeployAgain(t *testing.T) {
	var patch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			b, _ := io.ReadAll(r.Body)
			patch = string(b)
		}
		io.WriteString(w, `{"app":{"image":"web:1"}}`)
	}))
	defer srv.Close()
	t.Setenv("FLOTILA_URL", srv.URL)
	t.Setenv("FLOTILA_TOKEN", "t")
	t.Setenv("HOME", t.TempDir())
	var err error
	captureStdout(t, func() { err = cmdDeploy([]string{"-a", "shop/prod/web"}) })
	if err != nil || !strings.HasPrefix(patch, `{"restarted":"2`) {
		t.Fatalf("%v, PATCH %s", err, patch)
	}
	if err := cmdDeploy([]string{"-a", "shop/prod/web", "-ref", "main"}); err == nil {
		t.Fatal("-ref of an image app")
	}
}
