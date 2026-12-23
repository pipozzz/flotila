package store

// Browser logins of the CLI (flotila login without a token): a request a
// signed-in user approves in the UI, which then mints an API token for the
// CLI that made the request.
//
//	flotila/cli-auth/<sha256 of the user code>   a request (item "request")
//
// Keyed by the hash of the short code both sides show, so the UI finds a
// request with one read. The CLI's device secret is kept only as a hash,
// and the minted token only sealed to the CLI's public key: neither can be
// read back from Nomad. Collecting the token deletes the record with a
// check-and-set on the index read, so it is handed out once.

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const cliAuthPrefix = "flotila/cli-auth/"

// CLIAuthMax bounds the requests waiting at once.
const CLIAuthMax = 500

// CLIAuth is one browser login request of the CLI.
type CLIAuth struct {
	Hash       string `json:"-"` // sha256 of the user code (the variable's name)
	SecretHash string `json:"secret_hash"`
	// PublicKey: the CLI's X25519 key the token is sealed to (base64).
	PublicKey string    `json:"public_key"`
	Host      string    `json:"host"`  // the CLI's machine, as it says
	Name      string    `json:"name"`  // the token's name: cli@<host>
	Addr      string    `json:"addr"`  // the client address that asked
	Agent     string    `json:"agent"` // its User-Agent, shortened
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
	// Status: pending, approved or denied.
	Status  string    `json:"status"`
	User    string    `json:"user,omitempty"` // who approved or denied it
	Decided time.Time `json:"decided,omitempty"`
	// Sealed: the API token sealed to PublicKey (approved only).
	Sealed       string    `json:"sealed,omitempty"`
	TokenID      string    `json:"token_id,omitempty"`
	TokenExpires time.Time `json:"token_expires,omitempty"`

	index uint64
}

// Expired: the request cannot be approved or collected any more.
func (c *CLIAuth) Expired(now time.Time) bool { return !now.Before(c.Expires) }

// CLIAuthByHash reads a request from the leader (nil: none): it may have
// been made a moment ago through another replica, and its index guards
// every change.
func (s *Store) CLIAuthByHash(hash string) (*CLIAuth, error) {
	v, _, err := s.c.Variables().Peek(cliAuthPrefix+hash, nil)
	if err != nil || v == nil {
		return nil, err
	}
	var c CLIAuth
	if err := json.Unmarshal([]byte(v.Items["request"]), &c); err != nil {
		return nil, err
	}
	c.Hash, c.index = hash, v.ModifyIndex
	return &c, nil
}

// CLIAuthList counts the requests stored and returns the hashes of those
// made longer than maxAge ago (expired ones nobody collected), from the
// variables' create times without reading them.
func (s *Store) CLIAuthList(maxAge time.Duration, now time.Time) (n int, old []string, err error) {
	metas, _, err := s.c.Variables().PrefixList(cliAuthPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0, nil, err
	}
	for _, m := range metas {
		if m.CreateTime > 0 && now.Sub(time.Unix(0, m.CreateTime)) > maxAge {
			old = append(old, m.Path[len(cliAuthPrefix):])
			continue
		}
		n++
	}
	return n, old, nil
}

// CreateCLIAuth writes a new request only if its code is still free.
func (s *Store) CreateCLIAuth(c *CLIAuth) error {
	j, _ := json.Marshal(c)
	return s.checkedPut(&api.Variable{Path: cliAuthPrefix + c.Hash, Items: api.VariableItems{"request": string(j)}})
}

// UpdateCLIAuth writes a decision only if nobody changed the request since
// it was read.
func (s *Store) UpdateCLIAuth(c *CLIAuth) error {
	if c.index == 0 {
		return ErrNotFound
	}
	j, _ := json.Marshal(c)
	err := s.checkedPut(&api.Variable{Path: cliAuthPrefix + c.Hash, ModifyIndex: c.index, Items: api.VariableItems{"request": string(j)}})
	return err
}

// TakeCLIAuth deletes the request only if it is unchanged since it was
// read: exactly one collection wins.
func (s *Store) TakeCLIAuth(c *CLIAuth) error {
	if c.index == 0 {
		return ErrNotFound
	}
	_, err := s.c.Variables().CheckedDelete(cliAuthPrefix+c.Hash, c.index, nil)
	return err
}
