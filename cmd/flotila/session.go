package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Sessions inside an app or database (exec, cp, proxy, console writes)
// may need a reason and, in a protected environment, an approved grant
// (docs/guide/terminal-recording.md#reasons-and-approvals). -reason (or
// FLOTILA_REASON) is sent as X-Flotila-Reason; without a grant the CLI
// asks for one and waits until it is decided.

const reasonEnv = "FLOTILA_REASON"

// accessPoll: how often the CLI asks whether a request was decided.
var accessPoll = 3 * time.Second

type sessionFlags struct {
	reason  *string
	minutes *int
	noWait  *bool
}

func addSessionFlags(set *flag.FlagSet) sessionFlags {
	return sessionFlags{
		reason:  set.String("reason", "", "why (kept in the recording and the audit log; default "+reasonEnv+")"),
		minutes: set.Int("minutes", 60, "how long a grant asked for lasts, 15-240, in a protected environment that requires approval"),
		noWait:  set.Bool("no-wait", false, "ask for approval but do not wait for it"),
	}
}

// apply sets the reason every request of this command sends.
func (f sessionFlags) apply() string {
	if v := strings.TrimSpace(*f.reason); v != "" {
		os.Setenv(reasonEnv, v)
	}
	return strings.TrimSpace(os.Getenv(reasonEnv))
}

type sessionAccessInfo struct {
	RequireReason   bool   `json:"require_reason"`
	RequireApproval bool   `json:"require_approval"`
	Environment     string `json:"environment"`
	MaxMinutes      int    `json:"max_minutes"`
	Grant           *struct {
		ID    string    `json:"id"`
		Until time.Time `json:"until"`
	} `json:"grant"`
	Request *struct {
		ID string `json:"id"`
	} `json:"request"`
}

// sessionReady checks what a session in the app or database (kind "apps"
// or "addons") needs and, without a grant where one is needed, asks for one
// and waits for the decision.
func (c *client) sessionReady(kind, id string, f sessionFlags) error {
	return c.sessionGranted(kind, id, f.apply(), *f.minutes, *f.noWait)
}

// sessionAccess: what a session in the app or add-on needs.
func (c *client) sessionAccess(kind, id string) (info sessionAccessInfo, err error) {
	b, code, err := c.do("GET", "/api/"+kind+"/"+url.PathEscape(id)+"/session-access", nil)
	if code == 404 || code == 405 {
		return info, nil // a control plane from before it: it checks nothing
	} else if err != nil {
		return info, err
	}
	return info, json.Unmarshal(b, &info)
}

func (c *client) sessionGranted(kind, id, reason string, minutes int, noWait bool) error {
	info, err := c.sessionAccess(kind, id)
	if err != nil {
		return err
	}
	if !info.RequireApproval || info.Grant != nil {
		if info.RequireReason && reason == "" && info.Grant == nil {
			return usagef("this project asks why: give -reason \"…\" (or " + reasonEnv + ")")
		}
		return nil
	}
	req := ""
	if info.Request != nil {
		req = info.Request.ID
		fmt.Fprintf(os.Stderr, "Waiting for request %s to be approved…\n", plain(req))
	} else {
		if reason == "" {
			return usagef("environment %s is protected: sessions need an approved request; give -reason \"…\" to ask for one", info.Environment)
		}
		var a cliAccess
		if err := c.doJSON("POST", "/api/access", map[string]any{"kind": "session", "target": id, "minutes": minutes, "reason": reason}, &a); err != nil {
			return err
		}
		req = a.ID
		fmt.Fprintf(os.Stderr, "Asked for approval of sessions in %s for %d min (request %s): an admin of the project approves it on the Access page or with `flotila access approve %s`.\n", id, minutes, plain(req), plain(req))
	}
	if noWait {
		return approvalError{msg: fmt.Sprintf("request %s waits for approval; run the command again once it is approved", req)}
	}
	ctx, stop := signal.NotifyContext(c.context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return c.waitAccess(ctx, req, accessPoll)
}

// waitAccess polls the request until it is decided.
func (c *client) waitAccess(ctx context.Context, id string, every time.Duration) error {
	for {
		var out struct {
			Requests []cliAccess `json:"requests"`
		}
		if err := c.getJSON("/api/access", &out); err != nil {
			return err
		}
		state := ""
		for _, a := range out.Requests {
			if a.ID == id {
				state = a.State
				if state == "approved" {
					fmt.Fprintf(os.Stderr, "Approved by %s until %s.\n", plain(a.DecidedBy), a.Until.Local().Format("15:04"))
					return nil
				}
				if state != "pending" {
					msg := fmt.Sprintf("request %s is %s", id, state)
					if a.Note != "" {
						msg += ": " + a.Note
					}
					return errors.New(msg)
				}
			}
		}
		if state == "" {
			return fmt.Errorf("request %s is gone", id)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting; request %s stays pending (flotila access cancel %s)", id, id)
		case <-time.After(every):
		}
	}
}
