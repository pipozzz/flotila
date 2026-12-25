package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Temporary address blocks for the API (server/addressblocks.go): an
// address or network refused before authentication until a time, set by
// an admin or an automatic response to a suspicious activity finding.
// One variable holds them all; expired ones are dropped on each write.
const (
	addressBlocksPath = "flotila/address-blocks"
	// AddressBlocksMax blocks are in force at once.
	AddressBlocksMax = 500
)

// AddressBlock is one blocked address or network (a prefix).
type AddressBlock struct {
	ID     string    `json:"id"`
	Prefix string    `json:"prefix"`
	Until  time.Time `json:"until"`
	Reason string    `json:"reason,omitempty"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
	// Finding: the suspicious activity finding it answers.
	Finding string `json:"finding,omitempty"`
}

// AddressBlocks lists the blocks in force at now (stale reads: any
// server) and the variable's index.
func (s *Store) AddressBlocks(now time.Time) ([]AddressBlock, uint64, error) {
	v, _, err := s.c.Variables().Peek(addressBlocksPath, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, 0, err
	}
	out := []AddressBlock{}
	if v == nil {
		return out, 0, nil
	}
	if err := json.Unmarshal([]byte(v.Items["blocks"]), &out); err != nil {
		return nil, 0, fmt.Errorf("address blocks: %w", err)
	}
	return slices.DeleteFunc(out, func(b AddressBlock) bool { return !now.Before(b.Until) }), v.ModifyIndex, nil
}

// UpdateAddressBlocks changes the blocks check-and-set (a few tries,
// reading the leader); fn sees only those in force and returns false to
// write nothing.
func (s *Store) UpdateAddressBlocks(now time.Time, fn func([]AddressBlock) ([]AddressBlock, bool, error)) error {
	for range 5 {
		v, _, err := s.c.Variables().Peek(addressBlocksPath, nil)
		if err != nil {
			return err
		}
		cur, idx := []AddressBlock{}, uint64(0)
		if v != nil {
			idx = v.ModifyIndex
			if err := json.Unmarshal([]byte(v.Items["blocks"]), &cur); err != nil {
				return fmt.Errorf("address blocks: %w", err)
			}
		}
		cur = slices.DeleteFunc(cur, func(b AddressBlock) bool { return !now.Before(b.Until) })
		next, ok, err := fn(cur)
		if err != nil || !ok {
			return err
		}
		if len(next) > AddressBlocksMax {
			return fmt.Errorf("at most %d address blocks at once", AddressBlocksMax)
		}
		b, _ := json.Marshal(next)
		err = casErr(s.checkedPut(&api.Variable{Path: addressBlocksPath, ModifyIndex: idx, Items: api.VariableItems{"blocks": string(b)}}))
		if err != ErrConflict {
			return err
		}
	}
	return ErrConflict
}
