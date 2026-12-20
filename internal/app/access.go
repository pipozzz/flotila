package app

import (
	"errors"
	"fmt"
)

// AccessPolicy lets users of a project ask for a higher role there for a
// while (just-in-time access, server/access.go): an admin of the project,
// or a member of Approvers, approves; the elevation ends by itself after
// the hours asked for. BreakGlass lets a user approve their own request
// (an emergency), which is notified (access_break_glass).
type AccessPolicy struct {
	// MaxHours caps a request (1-168). A policy without it is removed.
	MaxHours  int    `json:"max_hours"`
	Approvers string `json:"approvers,omitempty"` // a team, next to the project's admins
	// BreakGlass: a request may approve itself (notified).
	BreakGlass bool `json:"break_glass,omitempty"`
	// Credentials: temporary database credentials need an elevation in
	// force (and last at most until it ends).
	Credentials bool `json:"credentials,omitempty"`
}

// MaxAccessHours is the longest elevation a policy allows.
const MaxAccessHours = 168

func (a *AccessPolicy) validate() []error {
	if a == nil {
		return nil
	}
	var errs []error
	if a.MaxHours < 1 || a.MaxHours > MaxAccessHours {
		errs = append(errs, fmt.Errorf("access.max_hours: 1-%d", MaxAccessHours))
	}
	if a.Approvers != "" && !teamNameRe.MatchString(a.Approvers) {
		errs = append(errs, errors.New("access.approvers: a team name"))
	}
	return errs
}
