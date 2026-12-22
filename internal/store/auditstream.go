package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Audit log streaming: cluster-wide sinks (syslog, an S3 bucket, an HTTP
// endpoint) that receive the event log. A sink's record and its write-only
// credentials live in one variable (items "sink" and "secrets", so the
// record never carries a secret); where it is in the event log lives in
// its own state variable, written check-and-set by the replica holding
// the streaming lease.
const (
	auditSinkPrefix  = "flotila/audit-stream/sinks/"
	auditStatePrefix = "flotila/audit-stream/state/"
	auditLeasePath   = "flotila/audit-stream/lease"
)

// AuditSink is where the event log is streamed to.
type AuditSink struct {
	Name   string   `json:"name"`
	Kind   string   `json:"kind"`            // syslog | s3 | http
	Types  []string `json:"types,omitempty"` // event types; empty = all
	Paused bool     `json:"paused,omitempty"`

	// syslog: RFC 5424 with octet-counting framing over TLS (default) or
	// plain TCP.
	Address    string `json:"address,omitempty"`   // host:port
	Transport  string `json:"transport,omitempty"` // tls | tcp
	Facility   string `json:"facility,omitempty"`  // local0 (default), auth, authpriv, ...
	CACert     string `json:"ca_cert,omitempty"`   // PEM: trust only this CA (else the system's)
	ClientCert string `json:"client_cert,omitempty"`

	// s3: JSON lines objects per hour under Prefix.
	Endpoint string `json:"endpoint,omitempty"` // https://s3.example.com
	Region   string `json:"region,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	Interval int    `json:"interval_s,omitempty"` // write at least this often while events wait

	// http: NDJSON batches POSTed to URL.
	URL       string `json:"url,omitempty"`
	BatchSize int    `json:"batch_size,omitempty"`

	By        string    `json:"created_by,omitempty"`
	Created   time.Time `json:"created,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
}

// AuditSinkSecrets are a sink's write-only credentials.
type AuditSinkSecrets struct {
	ClientKey string            `json:"client_key,omitempty"` // syslog TLS client key (PEM)
	AccessKey string            `json:"access_key,omitempty"` // s3
	SecretKey string            `json:"secret_key,omitempty"` // s3
	Headers   map[string]string `json:"headers,omitempty"`    // http: e.g. Authorization
}

// AuditStreamState is where a sink is in the event log.
type AuditStreamState struct {
	Cursor   uint64    `json:"cursor"` // the last event handled (sent or filtered out)
	Sent     uint64    `json:"sent"`   // events delivered
	LastSent time.Time `json:"last_sent,omitzero"`
	LastSeq  uint64    `json:"last_seq,omitempty"` // the newest event delivered
	// Consecutive failed attempts, the next one, the last error.
	Attempts  int       `json:"attempts"`
	Next      time.Time `json:"next,omitzero"`
	LastError string    `json:"last_error,omitempty"`
	ErrorAt   time.Time `json:"error_at,omitzero"`
	// FailingSince: the start of the current failure period (zero: none).
	FailingSince time.Time `json:"failing_since,omitzero"`
	Recovered    time.Time `json:"recovered,omitzero"`
	// Lost: events dropped from the log (it keeps 10,000) before they were
	// sent; LostAt: when that was last found.
	Lost   uint64    `json:"lost,omitempty"`
	LostAt time.Time `json:"lost_at,omitzero"`
	// The audit_stream_failed raised last: when, the period it was about
	// (FailingSince then, or LostAt) and its text.
	Alerted       time.Time `json:"alerted,omitzero"`
	AlertedPeriod time.Time `json:"alerted_period,omitzero"`
	AlertDetail   string    `json:"alert_detail,omitempty"`
	// FailAlerted: the failure period (FailingSince) already alerted.
	FailAlerted time.Time `json:"fail_alerted,omitzero"`
}

// Fail records a failed attempt.
func (st *AuditStreamState) Fail(msg string, now time.Time) {
	st.Attempts++
	st.LastError, st.ErrorAt = clip(msg, 300), now
	if st.FailingSince.IsZero() {
		st.FailingSince = now
	}
}

// GetAuditSink reads a sink, its credentials and the variable's index.
func (s *Store) GetAuditSink(name string) (*AuditSink, *AuditSinkSecrets, uint64, error) {
	v, _, err := s.c.Variables().Peek(auditSinkPrefix+name, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	if v == nil {
		return nil, nil, 0, ErrNotFound
	}
	var k AuditSink
	sec := &AuditSinkSecrets{}
	if err := json.Unmarshal([]byte(v.Items["sink"]), &k); err != nil {
		return nil, nil, 0, fmt.Errorf("audit sink %s: %w", name, err)
	}
	if b := v.Items["secrets"]; b != "" {
		if err := json.Unmarshal([]byte(b), sec); err != nil {
			return nil, nil, 0, fmt.Errorf("audit sink %s: %w", name, err)
		}
	}
	return &k, sec, v.ModifyIndex, nil
}

// PutAuditSink writes a sink if nobody did since idx (0: it must be new).
func (s *Store) PutAuditSink(k *AuditSink, sec *AuditSinkSecrets, idx uint64) error {
	b, _ := json.Marshal(k)
	sb, _ := json.Marshal(sec)
	if err := s.checkedPut(&api.Variable{Path: auditSinkPrefix + k.Name, ModifyIndex: idx,
		Items: api.VariableItems{"sink": string(b), "secrets": string(sb)}}); err != nil {
		return casErr(err)
	}
	return nil
}

// casErr turns a failed check-and-set into ErrConflict.
func casErr(err error) error {
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrConflict
	}
	return err
}

// DeleteAuditSink removes a sink and its state.
func (s *Store) DeleteAuditSink(name string) error {
	if _, err := s.c.Variables().Delete(auditSinkPrefix+name, nil); err != nil {
		return err
	}
	_, err := s.c.Variables().Delete(auditStatePrefix+name, nil)
	return err
}

// ListAuditSinks lists the sinks (names in order) with their credentials.
func (s *Store) ListAuditSinks() ([]*AuditSink, []*AuditSinkSecrets, error) {
	metas, _, err := s.c.Variables().PrefixList(auditSinkPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, nil, err
	}
	var ks []*AuditSink
	var secs []*AuditSinkSecrets
	for _, m := range metas {
		k, sec, _, err := s.GetAuditSink(strings.TrimPrefix(m.Path, auditSinkPrefix))
		if err != nil {
			continue // removed meanwhile
		}
		ks, secs = append(ks, k), append(secs, sec)
	}
	return ks, secs, nil
}

// AuditState reads a sink's state and its index (0: none yet).
func (s *Store) AuditState(name string) (*AuditStreamState, uint64, error) {
	v, _, err := s.c.Variables().Peek(auditStatePrefix+name, nil)
	if err != nil {
		return nil, 0, err
	}
	st := &AuditStreamState{}
	if v == nil {
		return st, 0, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), st); err != nil {
		return nil, 0, fmt.Errorf("audit stream state %s: %w", name, err)
	}
	return st, v.ModifyIndex, nil
}

// PutAuditState writes a sink's state if nobody did since idx (0: it must
// be new): a sink deleted meanwhile is not brought back.
func (s *Store) PutAuditState(name string, st *AuditStreamState, idx uint64) error {
	b, _ := json.Marshal(st)
	return casErr(s.checkedPut(&api.Variable{Path: auditStatePrefix + name, ModifyIndex: idx,
		Items: api.VariableItems{"state": string(b)}}))
}

// TakeAuditStreamLease makes owner the replica that streams the event log.
func (s *Store) TakeAuditStreamLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(auditLeasePath, owner, now, until)
}

// OldestEventSeq is the number of the oldest event still kept (older
// segments are dropped as new ones start).
func (s *Store) OldestEventSeq() (uint64, error) {
	head, _, err := s.eventHead(Stale)
	if err != nil {
		return 0, err
	}
	if head >= EventSegmentsMax {
		return (head-EventSegmentsMax+1)*EventsPerSegment + 1, nil
	}
	return 1, nil
}
