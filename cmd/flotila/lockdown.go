package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

// flotila lockdown on|off|status: lockdown mode for incident response
// (docs/guide/hardening.md#lockdown).
//
//	flotila lockdown on -reason "…" [-scope cluster|PROJECT] [-allow USER/TOKEN-ID|ci:PROJECT/RULE]… [-revoke-sessions] [-revoke-tokens]
//	flotila lockdown off
//	flotila lockdown status [-json]

type cliLockdown struct {
	On              bool      `json:"on"`
	Scope           string    `json:"scope"`
	Since           time.Time `json:"since"`
	By              string    `json:"by"`
	Reason          string    `json:"reason"`
	AllowTokens     []string  `json:"allow_tokens"`
	RevokedSessions int       `json:"revoked_sessions"`
	RevokedTokens   int       `json:"revoked_tokens"`
	LiftedBy        string    `json:"lifted_by"`
	LiftedAt        time.Time `json:"lifted_at"`
	Exempt          bool      `json:"exempt"`
}

const lockdownUsage = `usage: flotila lockdown on -reason "…" [-scope cluster|PROJECT] [-allow USER/TOKEN-ID|ci:PROJECT/RULE]... [-revoke-sessions] [-revoke-tokens]
       flotila lockdown off
       flotila lockdown status [-json]`

func cmdLockdown(args []string) error {
	fs := flag.NewFlagSet("lockdown", flag.ContinueOnError)
	reason := fs.String("reason", "", "why (3-500 characters; required for on)")
	scope := fs.String("scope", "", "cluster (default) or one project's name")
	var allow listFlag
	fs.Var(&allow, "allow", "a non-admin token that keeps working: USER/TOKEN-ID or ci:PROJECT/RULE (repeatable)")
	revSessions := fs.Bool("revoke-sessions", false, "end every browser session but yours")
	revTokens := fs.Bool("revoke-tokens", false, "delete API tokens that do not act as a cluster admin (except -allow ones and yours)")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New(lockdownUsage)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var b []byte
	switch pos[0] {
	case "on":
		if strings.TrimSpace(*reason) == "" {
			return errors.New("lockdown on: say why with -reason")
		}
		body, _ := json.Marshal(map[string]any{"reason": *reason, "scope": *scope, "allow_tokens": []string(allow),
			"revoke_sessions": *revSessions, "revoke_tokens": *revTokens})
		b, _, err = c.do("POST", "/api/hardening/lockdown", body)
	case "off":
		b, _, err = c.do("DELETE", "/api/hardening/lockdown", nil)
	case "status":
		b, _, err = c.do("GET", "/api/hardening/lockdown", nil)
	default:
		return errors.New(lockdownUsage)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		os.Stdout.Write(b)
		fmt.Println()
		return nil
	}
	var l cliLockdown
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	printLockdown(l)
	return nil
}

func printLockdown(l cliLockdown) {
	if !l.On {
		fmt.Println("lockdown: off")
		if l.LiftedBy != "" {
			fmt.Printf("last lifted by %s at %s\n", l.LiftedBy, l.LiftedAt.Local().Format(time.RFC3339))
		}
		return
	}
	fmt.Printf("lockdown: ON (%s) since %s by %s\n", l.Scope, l.Since.Local().Format(time.RFC3339), l.By)
	if l.Reason != "" {
		fmt.Println("reason:  ", l.Reason)
	}
	if len(l.AllowTokens) > 0 {
		fmt.Println("allowed: ", strings.Join(l.AllowTokens, ", "))
	}
	if l.RevokedSessions > 0 || l.RevokedTokens > 0 {
		fmt.Printf("revoked:  %d sessions, %d tokens\n", l.RevokedSessions, l.RevokedTokens)
	}
	if l.Exempt {
		fmt.Println("you are a cluster admin: your changes keep working")
	} else {
		fmt.Println("changes are refused until an admin lifts it")
	}
}
