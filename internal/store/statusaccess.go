package store

import (
	"strconv"

	"github.com/hashicorp/nomad/api"
)

// The secrets of a private status page (server/statusaccess.go), apart
// from the page's record so that no API response can carry them:
//
//	flotila/uptime/page-access/<page>   items hash (bcrypt), gen, feed_token
const statusAccessPrefix = "flotila/uptime/page-access/"

// StatusAccess is a page's password hash (access password), the
// generation that signed cookies carry (a new password ends them) and
// the token that feeds, status.json and the widget accept.
type StatusAccess struct {
	Hash      string
	Gen       int
	FeedToken string
	Index     uint64
}

// GetStatusAccess returns the page's secrets, or ErrNotFound.
func (s *Store) GetStatusAccess(page string) (*StatusAccess, error) {
	v, err := s.peekFresh(statusAccessPrefix + page)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	gen, _ := strconv.Atoi(v.Items["gen"])
	return &StatusAccess{Hash: v.Items["hash"], Gen: gen, FeedToken: v.Items["feed_token"], Index: v.ModifyIndex}, nil
}

// PutStatusAccess writes with check-and-set on Index (0: create).
func (s *Store) PutStatusAccess(page string, a *StatusAccess) error {
	items := api.VariableItems{"gen": strconv.Itoa(a.Gen), "feed_token": a.FeedToken}
	if a.Hash != "" {
		items["hash"] = a.Hash
	}
	return s.checkedPut(&api.Variable{Path: statusAccessPrefix + page, ModifyIndex: a.Index, Items: items})
}

func (s *Store) DeleteStatusAccess(page string) error {
	_, err := s.c.Variables().Delete(statusAccessPrefix+page, nil)
	return err
}
