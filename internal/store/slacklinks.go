package store

// Slack accounts linked to flotila users, so a button in a Slack message
// (approve, reject, acknowledge) runs as the user who clicked it
// (server/slack.go).
//
//	flotila/slack-codes/<sha256 of the code>   a one-time link code (item "code")
//	flotila/slack-links/<team>-<slack user>    a verified link (item "link")
//
// A code is made on the Account page by a signed-in user and typed into
// Slack (/flotila link CODE); taking it deletes the record with a
// check-and-set on the index read, so it links once. Links are keyed by
// the Slack workspace and user IDs Slack signs in every request.

import (
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	slackCodePrefix = "flotila/slack-codes/"
	slackLinkPrefix = "flotila/slack-links/"
)

// SlackIDRe: Slack's team and user IDs (T…, U…, W…, E…).
var SlackIDRe = regexp.MustCompile(`^[A-Z0-9]{2,24}$`)

// SlackCode is a one-time link code waiting to be typed into Slack.
type SlackCode struct {
	Hash    string    `json:"-"`
	User    string    `json:"user"`
	Gen     int       `json:"gen"` // the user's Gen when made
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`

	index uint64
}

// SlackLink: a Slack user acts as a flotila user.
type SlackLink struct {
	Team      string    `json:"team"`
	SlackUser string    `json:"slack_user"`
	SlackName string    `json:"slack_name,omitempty"` // the Slack username when linked (display only)
	User      string    `json:"user"`
	Via       string    `json:"via"` // code | sso_email
	Linked    time.Time `json:"linked"`
	// Gen: the user's Gen when linked; a password change, "sign out
	// everywhere" or a lockdown's revocation bumps it and ends the link.
	Gen int `json:"gen"`
}

// ID names a link: <team>-<slack user>.
func (l *SlackLink) ID() string { return l.Team + "-" + l.SlackUser }

// CreateSlackCode stores a new code only if its hash is still free.
func (s *Store) CreateSlackCode(c *SlackCode) error {
	j, _ := json.Marshal(c)
	return s.checkedPut(&api.Variable{Path: slackCodePrefix + c.Hash, Items: api.VariableItems{"code": string(j)}})
}

// TakeSlackCode reads a code from the leader and deletes it only if it is
// unchanged since: exactly one taker wins. nil, nil: no such code.
func (s *Store) TakeSlackCode(hash string) (*SlackCode, error) {
	v, _, err := s.c.Variables().Peek(slackCodePrefix+hash, nil)
	if err != nil || v == nil {
		return nil, err
	}
	var c SlackCode
	if err := json.Unmarshal([]byte(v.Items["code"]), &c); err != nil {
		return nil, err
	}
	c.Hash, c.index = hash, v.ModifyIndex
	if _, err := s.c.Variables().CheckedDelete(slackCodePrefix+hash, c.index, nil); err != nil {
		return nil, ErrChanged
	}
	return &c, nil
}

// PruneSlackCodes deletes codes made longer than maxAge ago (none is
// valid that long) and counts the rest.
func (s *Store) PruneSlackCodes(maxAge time.Duration, now time.Time) (int, error) {
	metas, _, err := s.c.Variables().PrefixList(slackCodePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range metas {
		if m.CreateTime > 0 && now.Sub(time.Unix(0, m.CreateTime)) > maxAge {
			s.c.Variables().Delete(m.Path, nil)
			continue
		}
		n++
	}
	return n, nil
}

// SlackLinkOf reads the link of a Slack user (nil: none).
func (s *Store) SlackLinkOf(team, user string) (*SlackLink, error) {
	if !SlackIDRe.MatchString(team) || !SlackIDRe.MatchString(user) {
		return nil, nil
	}
	v, _, err := s.c.Variables().Peek(slackLinkPrefix+team+"-"+user, nil)
	if err != nil || v == nil {
		return nil, err
	}
	var l SlackLink
	return &l, json.Unmarshal([]byte(v.Items["link"]), &l)
}

// PutSlackLink writes a link (a Slack user links to one flotila user; a
// new link replaces the old one).
func (s *Store) PutSlackLink(l *SlackLink) error {
	j, _ := json.Marshal(l)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: slackLinkPrefix + l.ID(), Items: api.VariableItems{"link": string(j)}}, nil)
	return err
}

// SlackLinks lists the links ("" = every user's).
func (s *Store) SlackLinks(user string) ([]*SlackLink, error) {
	metas, _, err := s.c.Variables().PrefixList(slackLinkPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*SlackLink{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil || v == nil {
			continue
		}
		var l SlackLink
		if json.Unmarshal([]byte(v.Items["link"]), &l) != nil || (user != "" && l.User != user) {
			continue
		}
		out = append(out, &l)
	}
	slices.SortFunc(out, func(a, b *SlackLink) int { return a.Linked.Compare(b.Linked) })
	return out, nil
}

// DeleteSlackLink removes one link by its ID.
func (s *Store) DeleteSlackLink(id string) error {
	_, err := s.c.Variables().Delete(slackLinkPrefix+id, nil)
	return err
}

// DeleteSlackLinksOf removes every link of a user (the user was deleted).
func (s *Store) DeleteSlackLinksOf(user string) error {
	ls, err := s.SlackLinks(user)
	if err != nil {
		return err
	}
	for _, l := range ls {
		if err := s.DeleteSlackLink(l.ID()); err != nil {
			return err
		}
	}
	return nil
}
