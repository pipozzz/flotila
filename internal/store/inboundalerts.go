package store

// Inbound alert endpoints: secret URLs where Alertmanager, Grafana or
// anything that posts JSON sends alerts into a project's on-call.
//
//	flotila/inbound-alerts/endpoints/<sha256 of the token>   an endpoint (item "endpoint")
//	flotila/inbound-alerts/open/<endpoint hash 16>/<key hash 32>   the open incident of one alert (item "incident")
//
// Endpoints are keyed by the token's hash like deploy hooks. The "open"
// variables are the dedup: created with check-and-set, so two replicas
// receiving the same alert at once open one incident.

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	inboundEndpointsPrefix = "flotila/inbound-alerts/endpoints/"
	inboundOpenPrefix      = "flotila/inbound-alerts/open/"

	// InboundEndpointsMax is how many endpoints a project takes.
	InboundEndpointsMax = 20
	// InboundRecentMax is how many payloads an endpoint keeps.
	InboundRecentMax = 5
	// InboundBodyKeep is how much of each kept payload is stored.
	InboundBodyKeep = 2048
)

// AlertEndpoint receives alerts in one format and pages one escalation
// policy of its project.
type AlertEndpoint struct {
	Hash    string    `json:"-"`
	ID      string    `json:"id"` // <project>--<name>
	Project string    `json:"project"`
	Name    string    `json:"name"`
	Format  string    `json:"format"` // alertmanager | grafana | generic
	Policy  string    `json:"policy"` // escalation policy ID
	Created time.Time `json:"created"`
	By      string    `json:"by,omitempty"`
	// The last call and the last payloads (newest first).
	LastUsed   time.Time        `json:"last_used,omitzero"`
	LastStatus int              `json:"last_status,omitempty"`
	LastError  string           `json:"last_error,omitempty"`
	Recent     []InboundPayload `json:"recent,omitempty"`
}

// InboundPayload is one call as received: counts, what it did and the
// start of its body.
type InboundPayload struct {
	Time     time.Time `json:"time"`
	Alerts   int       `json:"alerts"`
	Firing   int       `json:"firing"`
	Resolved int       `json:"resolved"`
	Dropped  int       `json:"dropped,omitempty"` // over the per-call limit
	Opened   int       `json:"opened,omitempty"`
	Updated  int       `json:"updated,omitempty"`
	Closed   int       `json:"closed,omitempty"`
	Error    string    `json:"error,omitempty"`
	Body     string    `json:"body"`
}

// AlertEndpoints lists the endpoints of a project ("" = all), by ID.
func (s *Store) AlertEndpoints(project string) ([]*AlertEndpoint, error) {
	metas, _, err := s.c.Variables().PrefixList(inboundEndpointsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*AlertEndpoint{}
	for _, m := range metas {
		e, err := s.alertEndpoint(m.Path[len(inboundEndpointsPrefix):], Stale)
		if err != nil || e == nil || (project != "" && e.Project != project) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// AlertEndpoint finds an endpoint by its ID (ErrNotFound: none).
func (s *Store) AlertEndpoint(id string) (*AlertEndpoint, error) {
	es, err := s.AlertEndpoints("")
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.ID == id {
			return e, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Store) alertEndpoint(hash string, q *api.QueryOptions) (*AlertEndpoint, error) {
	v, _, err := s.c.Variables().Peek(inboundEndpointsPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var e AlertEndpoint
	if err := json.Unmarshal([]byte(v.Items["endpoint"]), &e); err != nil {
		return nil, err
	}
	e.Hash = hash
	return &e, nil
}

// AlertEndpointByToken finds the endpoint of a token (nil: none).
func (s *Store) AlertEndpointByToken(token string) (*AlertEndpoint, error) {
	return s.alertEndpoint(HookHash(token), nil)
}

func (s *Store) PutAlertEndpoint(e *AlertEndpoint) error {
	b, _ := json.Marshal(e)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: inboundEndpointsPrefix + e.Hash, Items: api.VariableItems{"endpoint": string(b)}}, nil)
	return err
}

// DeleteAlertEndpoint removes an endpoint and its dedup records.
func (s *Store) DeleteAlertEndpoint(e *AlertEndpoint) error {
	if _, err := s.c.Variables().Delete(inboundEndpointsPrefix+e.Hash, nil); err != nil {
		return err
	}
	prefix := inboundOpenPrefix + e.Hash[:16] + "/"
	if metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true}); err == nil {
		for _, m := range metas {
			s.c.Variables().Delete(m.Path, nil)
		}
	}
	return nil
}

// AddInboundPayload records a call on the endpoint (best effort: two
// calls at once may keep only one).
func (s *Store) AddInboundPayload(token string, p InboundPayload, status int) {
	e, err := s.AlertEndpointByToken(token)
	if err != nil || e == nil {
		return
	}
	if len(p.Body) > InboundBodyKeep {
		p.Body = p.Body[:InboundBodyKeep]
	}
	e.LastUsed, e.LastStatus, e.LastError = p.Time, status, p.Error
	e.Recent = append([]InboundPayload{p}, e.Recent...)
	if len(e.Recent) > InboundRecentMax {
		e.Recent = e.Recent[:InboundRecentMax]
	}
	s.PutAlertEndpoint(e)
}

func inboundOpenPath(e *AlertEndpoint, key string) string {
	return inboundOpenPrefix + e.Hash[:16] + "/" + HookHash(key)[:32]
}

// InboundOpen is the incident an alert of the endpoint opened ("": none)
// and the record's index for ReleaseInbound.
func (s *Store) InboundOpen(e *AlertEndpoint, key string) (string, uint64, error) {
	v, _, err := s.c.Variables().Peek(inboundOpenPath(e, key), nil)
	if err != nil || v == nil {
		return "", 0, err
	}
	return v.Items["incident"], v.ModifyIndex, nil
}

// ClaimInbound records incident as the alert's open incident if there is
// none: false when another one got there first.
func (s *Store) ClaimInbound(e *AlertEndpoint, key, incident string) (bool, error) {
	_, _, err := s.c.Variables().CheckedCreate(&api.Variable{Path: inboundOpenPath(e, key), Items: api.VariableItems{"incident": incident}}, nil)
	var cas api.ErrCASConflict
	if errors.As(err, &cas) {
		return false, nil
	}
	return err == nil, err
}

// ReleaseInbound forgets the alert's open incident (index from
// InboundOpen; 0 = whatever it is).
func (s *Store) ReleaseInbound(e *AlertEndpoint, key string, index uint64) error {
	var err error
	if index == 0 {
		_, err = s.c.Variables().Delete(inboundOpenPath(e, key), nil)
	} else {
		_, err = s.c.Variables().CheckedDelete(inboundOpenPath(e, key), index, nil)
	}
	return err
}
