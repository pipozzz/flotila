package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Personal notification preferences: what a user wants to hear about and
// where (flotila/notify-prefs/<user>), and what was held for them during
// their quiet hours (flotila/notify-held/<user>), sent as one summary when
// the quiet hours end.

const (
	notifyPrefsPrefix = "flotila/notify-prefs/"
	notifyHeldPrefix  = "flotila/notify-held/"

	NotifyHeldMax = 50 // notices held per user; older ones are dropped
)

// NotifyPrefs are one user's subscriptions and quiet hours.
type NotifyPrefs struct {
	Subscriptions []NotifySub `json:"subscriptions"`
	Quiet         *QuietHours `json:"quiet,omitempty"`
}

// NotifySub: events of a project ("*" = every project the user sees),
// sent through Via: "email" (the user's email) or "contacts" (all their
// contact methods) or "contact-<n>" (the n-th, from 1).
type NotifySub struct {
	Project string   `json:"project"`
	Events  []string `json:"events"`
	// OnlyMine: deploy events only of deploys the user started.
	OnlyMine bool     `json:"only_mine,omitempty"`
	Via      []string `json:"via"`
}

// QuietHours: from From to To (HH:MM, To before From = past midnight)
// in TimeZone (IANA, default UTC) notices are held.
type QuietHours struct {
	From     string `json:"from"`
	To       string `json:"to"`
	TimeZone string `json:"time_zone,omitempty"`
}

// HeldNotice is one notice held during quiet hours.
type HeldNotice struct {
	Time    time.Time `json:"time"`
	Event   string    `json:"event"`
	Name    string    `json:"name,omitempty"`
	Project string    `json:"project,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	Via     []string  `json:"via"`
}

// NotifyPrefsOf returns a user's preferences (none: empty ones).
func (s *Store) NotifyPrefsOf(user string) (*NotifyPrefs, error) {
	p := &NotifyPrefs{}
	if _, err := s.getItem(notifyPrefsPrefix+user, "prefs", p, Stale); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if p.Subscriptions == nil {
		p.Subscriptions = []NotifySub{}
	}
	return p, nil
}

// PutNotifyPrefs stores a user's preferences; none at all removes them.
func (s *Store) PutNotifyPrefs(user string, p *NotifyPrefs) error {
	if p == nil || (len(p.Subscriptions) == 0 && p.Quiet == nil) {
		_, err := s.c.Variables().Delete(notifyPrefsPrefix+user, nil)
		return err
	}
	return s.putItem(notifyPrefsPrefix+user, "prefs", p)
}

// NotifyPrefsUsers lists the users with preferences.
func (s *Store) NotifyPrefsUsers() ([]string, error) { return s.listIDs(notifyPrefsPrefix) }

// HeldUsers lists the users with held notices.
func (s *Store) HeldUsers() ([]string, error) { return s.listIDs(notifyHeldPrefix) }

// HeldNotices returns a user's held notices and the modify index (0 =
// none held).
func (s *Store) HeldNotices(user string) ([]HeldNotice, uint64, error) {
	var hs []HeldNotice
	idx, err := s.getItem(notifyHeldPrefix+user, "held", &hs, nil)
	if errors.Is(err, ErrNotFound) {
		return nil, 0, nil
	}
	return hs, idx, err
}

// HoldNotices adds notices to a user's held ones (check-and-set, keeping
// the newest NotifyHeldMax).
func (s *Store) HoldNotices(user string, add []HeldNotice) error {
	for range 5 {
		hs, idx, err := s.HeldNotices(user)
		if err != nil {
			return err
		}
		hs = append(hs, add...)
		if n := len(hs) - NotifyHeldMax; n > 0 {
			hs = hs[n:]
		}
		b, _ := json.Marshal(hs)
		err = s.checkedPut(&api.Variable{Path: notifyHeldPrefix + user, ModifyIndex: idx, Items: api.VariableItems{"held": string(b)}})
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("held notices: too many concurrent writes")
}

// TakeHeldNotices removes a user's held notices if nobody wrote them
// since idx: only the replica whose delete wins sends them.
func (s *Store) TakeHeldNotices(user string, idx uint64) error {
	_, err := s.c.Variables().CheckedDelete(notifyHeldPrefix+user, idx, nil)
	return err
}

// DeleteNotifyPrefs removes a user's preferences and held notices.
func (s *Store) DeleteNotifyPrefs(user string) error {
	if _, err := s.c.Variables().Delete(notifyHeldPrefix+user, nil); err != nil {
		return err
	}
	_, err := s.c.Variables().Delete(notifyPrefsPrefix+user, nil)
	return err
}
