package store

// Temporary database credentials: users made for a person for a while.
//
//	flotila/db-temp/<db>/<user>   a credential (item "cred"); no password
//	flotila/db-temp-lease         the expiry loop's lease

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

const (
	tempCredsPrefix = "flotila/db-temp/"
	tempCredsLease  = "flotila/db-temp-lease"
)

// TempCredential is a database user made for someone until Expires; the
// password was shown once and is not kept.
type TempCredential struct {
	User string `json:"user"`
	DB   string `json:"addon"`
	Role string `json:"role"` // readonly | readwrite
	// The database inside the add-on ("" = the main one).
	Database string    `json:"database,omitempty"`
	By       string    `json:"by"`
	Reason   string    `json:"reason,omitempty"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`
}

// TempCredentials lists a database's credentials ("" = every database),
// oldest first.
func (s *Store) TempCredentials(db string) ([]*TempCredential, error) {
	prefix := tempCredsPrefix
	if db != "" {
		prefix += db + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*TempCredential{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil || v == nil {
			continue
		}
		var c TempCredential
		if json.Unmarshal(app.RenameOldKey([]byte(v.Items["cred"]), "db", "addon"), &c) == nil {
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Store) PutTempCredential(c *TempCredential) error {
	b, _ := json.Marshal(c)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: tempCredsPrefix + c.DB + "/" + c.User, Items: api.VariableItems{"cred": string(b)}}, nil)
	return err
}

func (s *Store) DeleteTempCredential(db, user string) error {
	_, err := s.c.Variables().Delete(tempCredsPrefix+db+"/"+user, nil)
	return err
}

func (s *Store) TakeTempCredsLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(tempCredsLease, holder, now, until)
}
