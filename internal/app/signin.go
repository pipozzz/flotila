package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// SignIn puts a service's domains behind flotila's own sign-in: the edge
// asks the control plane about every request (Caddy forward_auth), and
// only users who can see the app's project get through, then as the app's
// X-Flotila-User header. Teams and Users narrow it further: when either
// is set, a user must be in one of the teams or among the users (admins
// always pass). An empty SignIn ({}) lets every user of the project in.
type SignIn struct {
	Teams []string `json:"teams,omitempty"`
	Users []string `json:"users,omitempty"`
}

// MaxSignInNames bounds the teams and the users of a sign_in.
const MaxSignInNames = 50

// Allows reports whether a user in these teams passes the lists (the
// project role is checked by the caller).
func (s *SignIn) Allows(user string, teams []string) bool {
	if len(s.Teams) == 0 && len(s.Users) == 0 {
		return true
	}
	if slices.Contains(s.Users, user) {
		return true
	}
	for _, t := range teams {
		if slices.Contains(s.Teams, t) {
			return true
		}
	}
	return false
}

func (s *SignIn) normalize() {
	clean := func(in []string) []string {
		var out []string
		for _, n := range in {
			if n = strings.ToLower(strings.TrimSpace(n)); n != "" && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		return out
	}
	s.Teams, s.Users = clean(s.Teams), clean(s.Users)
}

func (sv *Service) validateSignIn(pre string) []error {
	s := sv.SignIn
	if s == nil {
		return nil
	}
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"sign_in needs an HTTP service with a domain"))
	}
	if len(sv.BasicAuth) > 0 {
		errs = append(errs, errors.New(pre+"sign_in and basic_auth cannot both be on (pick one)"))
	}
	return append(errs, s.listErrs(pre)...)
}

func (s *SignIn) listErrs(pre string) []error {
	var errs []error
	if len(s.Teams)+len(s.Users) > MaxSignInNames {
		errs = append(errs, fmt.Errorf(pre+"sign_in: at most %d teams and users", MaxSignInNames))
	}
	for _, t := range s.Teams {
		if !teamNameRe.MatchString(t) {
			errs = append(errs, fmt.Errorf(pre+"sign_in: invalid team %q", t))
		}
	}
	for _, u := range s.Users {
		if !teamNameRe.MatchString(u) { // the same form as user names
			errs = append(errs, fmt.Errorf(pre+"sign_in: invalid user %q", u))
		}
	}
	return errs
}

// Clean normalizes the lists and checks them (a status page's sign_in,
// server/statusaccess.go).
func (s *SignIn) Clean() error {
	s.normalize()
	return errors.Join(s.listErrs("")...)
}
