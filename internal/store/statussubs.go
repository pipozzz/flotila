package store

// Status page subscribers and the messages waiting for them.
//
//	flotila/status-subs/<page>/<id>      a subscriber (item "sub")
//	flotila/status-outbox/<page>/<id>    a message to send (item "msg")
//	flotila/status-seen/<page>           component statuses last told (item "seen")
//	flotila/status-subs-lease            the sender loop's lease

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	statusSubsPrefix   = "flotila/status-subs/"
	statusOutboxPrefix = "flotila/status-outbox/"
	statusSeenPrefix   = "flotila/status-seen/"
	statusSubsLease    = "flotila/status-subs-lease"
	// StatusSubsMax is how many subscribers a page takes.
	StatusSubsMax = 2000
)

// StatusSubscriber of a status page: an email address (confirmed through
// a link before anything else is sent) or a webhook (added by the page's
// deployers, signed with its own secret).
type StatusSubscriber struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // email | webhook
	Email     string    `json:"email,omitempty"`
	URL       string    `json:"url,omitempty"`
	Secret    string    `json:"secret,omitempty"` // webhook signing key (never listed)
	Confirmed bool      `json:"confirmed"`
	Token     string    `json:"token,omitempty"` // confirm and unsubscribe links (never listed)
	Base      string    `json:"base,omitempty"`  // the page's URL the links start with
	Created   time.Time `json:"created"`
	By        string    `json:"by,omitempty"` // a deployer who added it ("" = the visitor)
}

// StatusMessage waits in the outbox until the loop sent it to every
// confirmed subscriber.
type StatusMessage struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"` // incident_created, incident_updated, incident_resolved, component_status, maintenance_*
	Subject   string    `json:"subject"`
	Text      string    `json:"text"`
	Time      time.Time `json:"time"`
	Incident  string    `json:"incident,omitempty"`
	Component string    `json:"component,omitempty"`
	Status    string    `json:"status,omitempty"`
}

func (s *Store) StatusSubscribers(page string) ([]*StatusSubscriber, error) {
	metas, _, err := s.c.Variables().PrefixList(statusSubsPrefix+page+"/", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*StatusSubscriber{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var sub StatusSubscriber
		if json.Unmarshal([]byte(v.Items["sub"]), &sub) == nil {
			out = append(out, &sub)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Store) PutStatusSubscriber(page string, sub *StatusSubscriber) error {
	b, _ := json.Marshal(sub)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: statusSubsPrefix + page + "/" + sub.ID, Items: api.VariableItems{"sub": string(b)}}, nil)
	return err
}

func (s *Store) DeleteStatusSubscriber(page, id string) error {
	_, err := s.c.Variables().Delete(statusSubsPrefix+page+"/"+id, nil)
	return err
}

// DeleteStatusPageData removes a page's subscribers, outbox and state.
func (s *Store) DeleteStatusPageData(page string) {
	for _, prefix := range []string{statusSubsPrefix + page + "/", statusOutboxPrefix + page + "/"} {
		metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
		if err != nil {
			continue
		}
		for _, m := range metas {
			s.c.Variables().Delete(m.Path, nil)
		}
	}
	s.c.Variables().Delete(statusSeenPrefix+page, nil)
	s.DeleteStatusAccess(page)
}

func (s *Store) QueueStatusMessage(page string, m *StatusMessage) error {
	b, _ := json.Marshal(m)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: statusOutboxPrefix + page + "/" + m.ID, Items: api.VariableItems{"msg": string(b)}}, nil)
	return err
}

// StatusOutbox lists the waiting messages per page, oldest first.
func (s *Store) StatusOutbox() (map[string][]*StatusMessage, error) {
	metas, _, err := s.c.Variables().PrefixList(statusOutboxPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string][]*StatusMessage{}
	for _, m := range metas {
		page, _, ok := strings.Cut(strings.TrimPrefix(m.Path, statusOutboxPrefix), "/")
		if !ok {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil || v == nil {
			continue
		}
		var msg StatusMessage
		if json.Unmarshal([]byte(v.Items["msg"]), &msg) == nil {
			out[page] = append(out[page], &msg)
		}
	}
	for _, ms := range out {
		sort.Slice(ms, func(i, j int) bool { return ms[i].Time.Before(ms[j].Time) })
	}
	return out, nil
}

func (s *Store) DeleteStatusMessage(page, id string) error {
	_, err := s.c.Variables().Delete(statusOutboxPrefix+page+"/"+id, nil)
	return err
}

// StatusSeen: the component statuses subscribers were last told of.
func (s *Store) StatusSeen(page string) (map[string]string, error) {
	v, _, err := s.c.Variables().Peek(statusSeenPrefix+page, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	if v != nil {
		if err := json.Unmarshal([]byte(v.Items["seen"]), &out); err != nil {
			return nil, fmt.Errorf("decode %s: %w", statusSeenPrefix+page, err)
		}
	}
	return out, nil
}

func (s *Store) PutStatusSeen(page string, seen map[string]string) error {
	b, _ := json.Marshal(seen)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: statusSeenPrefix + page, Items: api.VariableItems{"seen": string(b)}}, nil)
	return err
}

func (s *Store) TakeStatusSubsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(statusSubsLease, owner, now, until)
}
