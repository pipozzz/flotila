package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TerminalPolicy is a project's policy for sessions inside its apps and
// databases: terminals (exec, interactive runs), file copies, proxy
// tunnels and writes from the SQL console (server/sessiongate.go).
type TerminalPolicy struct {
	// RequireRecording refuses a terminal or file copy unless it can be
	// recorded (server/recordings.go).
	RequireRecording bool `json:"require_recording,omitempty"`
	// RequireReason: every session says why (3-500 characters), kept in
	// the recording, the session's event and the audit log.
	RequireReason bool `json:"require_reason,omitempty"`
	// RequireApproval: in the project's protected environments a session
	// needs a grant: a request (an access request of kind "session")
	// that an admin of the project, or the environment's or the access
	// policy's approvers team, approves for SessionMinMinutes to
	// MaxMinutes, for that user and that app or database.
	RequireApproval bool `json:"require_approval,omitempty"`
	// MaxMinutes caps a grant (0: SessionMaxMinutes).
	MaxMinutes int `json:"max_minutes,omitempty"`
}

// Session grants last 15 minutes to 4 hours.
const (
	SessionMinMinutes = 15
	SessionMaxMinutes = 240
	// SessionReasonMax: the longest reason a session gives.
	SessionReasonMax = 500
)

// GrantMinutes is the longest grant the policy allows.
func (t *TerminalPolicy) GrantMinutes() int {
	if t == nil || t.MaxMinutes == 0 {
		return SessionMaxMinutes
	}
	return t.MaxMinutes
}

func (t *TerminalPolicy) validate() []error {
	if t == nil {
		return nil
	}
	if t.MaxMinutes != 0 && (t.MaxMinutes < SessionMinMinutes || t.MaxMinutes > SessionMaxMinutes) {
		return []error{fmt.Errorf("terminal.max_minutes: %d-%d", SessionMinMinutes, SessionMaxMinutes)}
	}
	return nil
}

// CheckReason checks a session's reason (already trimmed): 3-500
// characters of text, no control or invisible formatting characters
// (they would disguise it in logs and notifications).
func CheckReason(v string) error {
	switch {
	case !utf8.ValidString(v):
		return errors.New("reason: not UTF-8")
	case strings.ContainsFunc(v, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }):
		return errors.New("reason: control or invisible formatting characters are not allowed")
	case utf8.RuneCountInString(v) < 3 || utf8.RuneCountInString(v) > SessionReasonMax:
		return fmt.Errorf("reason: 3-%d characters", SessionReasonMax)
	}
	return nil
}
