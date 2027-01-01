package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const machinesPrefix = "flotila/cluster/machines/"

// NodeMachine is a cloud server flotila made for a client node, under the
// node's name. It stays until the node is removed, then the server goes too.
type NodeMachine struct {
	Name     string    `json:"name"`
	Cloud    string    `json:"cloud"` // the account's name
	Provider string    `json:"provider"`
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	Location string    `json:"location"`
	Pool     string    `json:"pool"`
	Edge     bool      `json:"edge,omitempty"`
	By       string    `json:"by,omitempty"`
	At       time.Time `json:"at"`
	// Group: an autoscaling group made it. Such a machine has no record of
	// its own: the cloud account lists it (server/autoscaling.go).
	Group string `json:"group,omitempty"`
}

func (s *Store) ListMachines() ([]NodeMachine, error) {
	vars, _, err := s.c.Variables().PrefixList(machinesPrefix, nil)
	if err != nil {
		return nil, err
	}
	out := []NodeMachine{}
	for _, v := range vars {
		m, err := s.GetMachine(strings.TrimPrefix(v.Path, machinesPrefix))
		if err == ErrNotFound {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) GetMachine(name string) (*NodeMachine, error) {
	v, _, err := s.c.Variables().Peek(machinesPrefix+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var m NodeMachine
	if err := json.Unmarshal([]byte(v.Items["machine"]), &m); err != nil {
		return nil, fmt.Errorf("decode machine %s: %w", name, err)
	}
	return &m, nil
}

func (s *Store) PutMachine(m *NodeMachine) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: machinesPrefix + m.Name, Items: api.VariableItems{"machine": string(b)}}, nil)
	return err
}

func (s *Store) DeleteMachine(name string) error {
	_, err := s.c.Variables().Delete(machinesPrefix+name, nil)
	return err
}
