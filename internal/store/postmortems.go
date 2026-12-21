package store

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Postmortems: one per on-call incident, in flotila/postmortems/<incident
// id>, written by the project's admins (server/postmortems.go).

const postmortemPrefix = "flotila/postmortems/"

// Postmortem is what an incident taught: Markdown text (shown without
// HTML), action items, and where it was published.
type Postmortem struct {
	Incident  string       `json:"incident"`
	Project   string       `json:"project"`
	Summary   string       `json:"summary"`
	Impact    string       `json:"impact,omitempty"`
	RootCause string       `json:"root_cause,omitempty"`
	Actions   []ActionItem `json:"action_items"`
	Status    string       `json:"status"` // draft | published
	Author    string       `json:"author"`
	Updated   time.Time    `json:"updated"`
	// Published: the status page incident it was last published to.
	Published *PostmortemPublication `json:"published,omitempty"`
	Index     uint64                 `json:"-"`
}

// ActionItem is a follow-up of a postmortem.
type ActionItem struct {
	Text  string `json:"text"`
	Owner string `json:"owner,omitempty"`
	Done  bool   `json:"done,omitempty"`
}

// PostmortemPublication: the page, its incident and the update written
// (its time tells it apart for the next publish).
type PostmortemPublication struct {
	Page     string    `json:"page"`
	Incident string    `json:"incident"`
	Update   time.Time `json:"update"` // the update's time
	By       string    `json:"by"`
}

// GetPostmortem reads an incident's postmortem (ErrNotFound: none).
func (s *Store) GetPostmortem(incident string) (*Postmortem, error) {
	v, _, err := s.c.Variables().Peek(postmortemPrefix+incident, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var pm Postmortem
	if err := json.Unmarshal([]byte(v.Items["postmortem"]), &pm); err != nil {
		return nil, err
	}
	pm.Index = v.ModifyIndex
	return &pm, nil
}

// PutPostmortem writes pm if unchanged since read (Index; 0 = new).
func (s *Store) PutPostmortem(pm *Postmortem) error {
	b, err := json.Marshal(pm)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: postmortemPrefix + pm.Incident, ModifyIndex: pm.Index,
		Items: api.VariableItems{"postmortem": string(b)}})
}

func (s *Store) DeletePostmortem(incident string) error {
	_, err := s.c.Variables().Delete(postmortemPrefix+incident, nil)
	return err
}
