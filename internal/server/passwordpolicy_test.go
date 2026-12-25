package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
)

func TestPasswordPolicyRecord(t *testing.T) {
	for _, bad := range []passwordPolicy{{MinLength: 9}, {MinLength: 65}} {
		if bad.validate() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	p := passwordPolicy{MinLength: 14, CheckBreached: true}
	if got := readPasswordPolicy(p.items()); got != p {
		t.Errorf("round trip %+v", got)
	}
	if got := readPasswordPolicy(nil); got != (passwordPolicy{MinLength: auth.MinPassword}) {
		t.Errorf("default %+v", got)
	}
	if got := readPasswordPolicy(map[string]string{"min_length": "3"}); got.MinLength != auth.MinPassword {
		t.Errorf("invalid stored length read as %d", got.MinLength)
	}
}

func TestCheckNewPasswordBreach(t *testing.T) {
	var calls atomic.Int32
	var slow atomic.Bool
	hibp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if slow.Load() {
			time.Sleep(breachTimeout + time.Second)
		}
		// Padding, then breachedPW's suffix (other passwords: not in it).
		fmt.Fprint(w, "0018A45C4D1DEF81644B54AB7F969B88D65:0\r\n")
		fmt.Fprint(w, breachedSuffix+":3\r\n")
	}))
	defer hibp.Close()
	s := &Server{breachURL: hibp.URL}
	set := func(p passwordPolicy) {
		s.pwPol.mu.Lock()
		s.pwPol.pol, s.pwPol.at, s.pwPol.ok = p, time.Now(), true
		s.pwPol.mu.Unlock()
	}
	ctx := context.Background()
	set(passwordPolicy{MinLength: 10})
	if err := s.checkNewPassword(ctx, breachedPW); err != nil || calls.Load() != 0 {
		t.Fatalf("breach check off: %v, %d calls", err, calls.Load())
	}
	if err := s.checkNewPassword(ctx, "Password1234"); err == nil {
		t.Error("common password accepted")
	}
	if err := s.checkNewPassword(ctx, "Jane.Doe.1990", "jane.doe@example.com"); err == nil {
		t.Error("username inside accepted")
	}
	set(passwordPolicy{MinLength: 12, CheckBreached: true})
	if err := s.checkNewPassword(ctx, "kQ7#mv2!Lp"); err == nil || !strings.Contains(err.Error(), "12") {
		t.Errorf("min length: %v", err)
	}
	if err := s.checkNewPassword(ctx, breachedPW); !errors.Is(err, auth.ErrBreached) {
		t.Errorf("breached: %v", err)
	}
	if err := s.checkNewPassword(ctx, "kQ7#mv2!Lp-zz9"); err != nil {
		t.Errorf("unbreached: %v", err)
	}
	slow.Store(true)
	start := time.Now()
	if err := s.checkNewPassword(ctx, breachedPW); err != nil {
		t.Errorf("a timeout falls back to the local rules: %v", err)
	}
	if time.Since(start) > breachTimeout+500*time.Millisecond {
		t.Errorf("took %v", time.Since(start))
	}
}

// breachedPW and the 35-character suffix of its SHA-1.
const (
	breachedPW     = "tR4v!9qLzW2m-breached"
	breachedSuffix = "626E757C58AC902D4643B29B6B0C9375DF6"
)
