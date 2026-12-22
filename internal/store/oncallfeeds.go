package store

// Calendar feeds of on-call shifts: a secret URL per user that calendar
// apps subscribe to without signing in.
//
//	flotila/oncall/feeds/<sha256 of the token>   a feed (item "feed")
//
// Keyed by the token's hash like badges and deploy hooks: a calendar
// app's poll finds its record with one read and the token itself is
// never stored. A user has at most one feed; a new one replaces it.

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const oncallFeedPrefix = "flotila/oncall/feeds/"

// CalendarFeed is a user's on-call calendar URL; its token is shown once.
type CalendarFeed struct {
	Hash    string    `json:"-"`
	User    string    `json:"user"`
	Created time.Time `json:"created"`
}

func (s *Store) calendarFeed(hash string, q *api.QueryOptions) (*CalendarFeed, error) {
	v, _, err := s.c.Variables().Peek(oncallFeedPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var f CalendarFeed
	if err := json.Unmarshal([]byte(v.Items["feed"]), &f); err != nil {
		return nil, err
	}
	f.Hash = hash
	return &f, nil
}

// CalendarFeedByToken finds the feed of a token (nil: none), from any
// server.
func (s *Store) CalendarFeedByToken(token string) (*CalendarFeed, error) {
	return s.calendarFeed(HookHash(token), Stale)
}

// CalendarFeedsOf lists a user's feeds (normally one), read from the
// leader so a feed made a moment ago is seen.
func (s *Store) CalendarFeedsOf(user string) ([]*CalendarFeed, error) {
	metas, _, err := s.c.Variables().PrefixList(oncallFeedPrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []*CalendarFeed
	for _, m := range metas {
		f, err := s.calendarFeed(m.Path[len(oncallFeedPrefix):], nil)
		if err != nil {
			return nil, err
		}
		if f != nil && f.User == user {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *Store) PutCalendarFeed(f *CalendarFeed) error {
	j, _ := json.Marshal(f)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: oncallFeedPrefix + f.Hash, Items: api.VariableItems{"feed": string(j)}}, nil)
	return err
}

// DeleteCalendarFeedsOf removes a user's feeds and reports how many.
func (s *Store) DeleteCalendarFeedsOf(user string) (int, error) {
	fs, err := s.CalendarFeedsOf(user)
	if err != nil {
		return 0, err
	}
	for _, f := range fs {
		if _, err := s.c.Variables().Delete(oncallFeedPrefix+f.Hash, nil); err != nil {
			return 0, err
		}
	}
	return len(fs), nil
}
