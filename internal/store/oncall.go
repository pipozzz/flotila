package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// On-call: schedules (who is on call when), escalation policies (who is
// paged in which order) per project, contact methods per user, and the
// incidents an alert rule with a policy opens, escalated by a loop under
// a lease until someone acknowledges.

const (
	oncallSchedulePrefix = "flotila/oncall/schedules/"
	oncallPolicyPrefix   = "flotila/oncall/policies/"
	oncallIncidentPrefix = "flotila/oncall/incidents/"
	oncallContactPrefix  = "flotila/oncall/contacts/"
	oncallSettingsPath   = "flotila/oncall/settings"
	oncallLeasePath      = "flotila/oncall/lease"

	// An incident's timeline (Log) keeps the first entry (opened) and the
	// newest ones: at most OncallLogMax entries and about OncallLogBytes,
	// so the record stays well within a variable's 64 KiB.
	OncallLogMax   = 200
	OncallLogBytes = 32 << 10
)

// Schedule is who is on call when: layers of rotations, a later layer
// taking precedence where it applies, and overrides above all of them.
type Schedule struct {
	ID        string     `json:"id"` // <project>--<name>
	Project   string     `json:"project"`
	Name      string     `json:"name"`
	TimeZone  string     `json:"time_zone,omitempty"` // IANA, default UTC
	Layers    []Layer    `json:"layers"`
	Overrides []Override `json:"overrides,omitempty"`
}

// Layer is one rotation: Users take turns of RotationDays from Start;
// with Days/From/To only within that weekly window (schedule time zone).
type Layer struct {
	Name         string    `json:"name,omitempty"`
	Users        []string  `json:"users"`
	Start        time.Time `json:"start"`          // the first handoff
	RotationDays int       `json:"rotation_days"`  // 7 = weekly
	Days         []string  `json:"days,omitempty"` // mon..sun; empty = every day
	From         string    `json:"from,omitempty"` // HH:MM; empty = all day
	To           string    `json:"to,omitempty"`   // HH:MM; before From = past midnight
}

// Override puts User on call from From until Until.
type Override struct {
	User  string    `json:"user"`
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
	By    string    `json:"by,omitempty"`
}

// EscalationPolicy pages its levels in order until an acknowledgement.
type EscalationPolicy struct {
	ID      string            `json:"id"` // <project>--<name>
	Project string            `json:"project"`
	Name    string            `json:"name"`
	Levels  []EscalationLevel `json:"levels"`
	Repeat  int               `json:"repeat,omitempty"` // times to start over after the last level
}

// EscalationLevel: its targets are paged DelayMinutes after the previous
// level (the first level at once).
type EscalationLevel struct {
	DelayMinutes int          `json:"delay_minutes"`
	Targets      []PageTarget `json:"targets"`
}

// PageTarget is a schedule (its on-call user), a user or a channel.
type PageTarget struct {
	Type string `json:"type"` // schedule | user | channel
	Name string `json:"name"` // schedule ID, user name or channel name
}

// Contact is a way to reach one user: a channel of its own (kinds as
// channels; email through an email channel's SMTP server, Via).
type Contact struct {
	Kind  string   `json:"kind"`
	URL   string   `json:"url,omitempty"`
	Token string   `json:"token,omitempty"`
	Chat  string   `json:"chat,omitempty"`
	Topic string   `json:"topic,omitempty"`
	To    []string `json:"to,omitempty"`
	Via   string   `json:"via,omitempty"`
}

// OncallIncident is an alert being escalated.
type OncallIncident struct {
	ID       string `json:"id"` // <project>--<random>
	Project  string `json:"project"`
	Policy   string `json:"policy"`
	AlertKey string `json:"alert_key"`
	Rule     string `json:"rule,omitempty"`
	Event    string `json:"event"`
	Name     string `json:"name,omitempty"`
	Detail   string `json:"detail"`
	// Inbound alerts (an alert endpoint opened it): the endpoint, the
	// alert's severity, link and labels.
	Source   string            `json:"source,omitempty"`
	Severity string            `json:"severity,omitempty"`
	URL      string            `json:"url,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Started  time.Time         `json:"started"`
	Level    int               `json:"level"`            // the level paged last
	Round    int               `json:"round"`            // repeats so far
	NextAt   time.Time         `json:"next_at,omitzero"` // the next level; zero = none left
	Acked    time.Time         `json:"acked,omitzero"`
	AckedBy  string            `json:"acked_by,omitempty"`
	Resolved time.Time         `json:"resolved,omitzero"`
	// Paged: users and channels paged so far (the resolution goes to them).
	Paged []PageTarget `json:"paged,omitempty"`
	// Log is the incident's timeline, oldest first; LogDropped counts the
	// entries dropped after the first one to keep it in size.
	Log        []OncallNote `json:"log"`
	LogDropped int          `json:"log_dropped,omitempty"`
	// Postmortem: the state of its postmortem (draft | published), ""
	// without one. An incident with a postmortem is kept.
	Postmortem string `json:"postmortem,omitempty"`
	Token      string `json:"-"` // the acknowledge link's secret
	Index      uint64 `json:"-"`
}

// OncallNote is an entry of an incident's timeline. Kind: opened, page,
// escalated, ack, update, resolved, note, postmortem; "" (older records
// and other remarks) is plain text.
type OncallNote struct {
	Time time.Time `json:"time"`
	Kind string    `json:"kind,omitempty"`
	Text string    `json:"text"`
	By   string    `json:"by,omitempty"`
	// Pages: the level, who (user or channel), how (the channel kind) and
	// the result ("sent" or the error).
	Level  int    `json:"level,omitempty"`
	Target string `json:"target,omitempty"`
	Method string `json:"method,omitempty"`
	Result string `json:"result,omitempty"`
}

func (n OncallNote) size() int {
	return len(n.Kind) + len(n.Text) + len(n.By) + len(n.Target) + len(n.Method) + len(n.Result) + 100
}

// Note adds a plain line to the incident's timeline.
func (in *OncallIncident) Note(t time.Time, text string) {
	in.Add(OncallNote{Time: t, Text: text})
}

// Add adds an entry to the timeline, dropping the oldest after the first
// past OncallLogMax entries or OncallLogBytes.
func (in *OncallIncident) Add(n OncallNote) {
	in.Log = append(in.Log, n)
	size := 0
	for _, e := range in.Log {
		size += e.size()
	}
	for len(in.Log) > 2 && (len(in.Log) > OncallLogMax || size > OncallLogBytes) {
		size -= in.Log[1].size()
		in.Log = append(in.Log[:1], in.Log[2:]...)
		in.LogDropped++
	}
}

// Open: not resolved.
func (in *OncallIncident) Open() bool { return in.Resolved.IsZero() }

// OncallSettings: PublicURL is where acknowledge links point
// (FLOTILA_PUBLIC_URL wins).
type OncallSettings struct {
	PublicURL string `json:"public_url,omitempty"`
}

func (s *Store) getItem(path, item string, v any, q *api.QueryOptions) (uint64, error) {
	nv, _, err := s.c.Variables().Peek(path, q)
	if err != nil {
		return 0, err
	}
	if nv == nil {
		return 0, ErrNotFound
	}
	return nv.ModifyIndex, json.Unmarshal([]byte(nv.Items[item]), v)
}

func (s *Store) putItem(path, item string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: path, Items: api.VariableItems{item: string(b)}}, nil)
	return err
}

func (s *Store) listIDs(prefix string) ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		ids = append(ids, strings.TrimPrefix(m.Path, prefix))
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) GetSchedule(id string) (*Schedule, error) {
	var sc Schedule
	_, err := s.getItem(oncallSchedulePrefix+id, "schedule", &sc, nil)
	return &sc, err
}

func (s *Store) PutSchedule(sc *Schedule) error {
	return s.putItem(oncallSchedulePrefix+sc.ID, "schedule", sc)
}

func (s *Store) DeleteSchedule(id string) error {
	_, err := s.c.Variables().Delete(oncallSchedulePrefix+id, nil)
	return err
}

func (s *Store) ListSchedules() ([]*Schedule, error) {
	ids, err := s.listIDs(oncallSchedulePrefix)
	if err != nil {
		return nil, err
	}
	out := []*Schedule{}
	for _, id := range ids {
		var sc Schedule
		if _, err := s.getItem(oncallSchedulePrefix+id, "schedule", &sc, Stale); err == nil {
			out = append(out, &sc)
		}
	}
	return out, nil
}

func (s *Store) GetPolicy(id string) (*EscalationPolicy, error) {
	var p EscalationPolicy
	_, err := s.getItem(oncallPolicyPrefix+id, "policy", &p, nil)
	return &p, err
}

func (s *Store) PutPolicy(p *EscalationPolicy) error {
	return s.putItem(oncallPolicyPrefix+p.ID, "policy", p)
}

func (s *Store) DeletePolicy(id string) error {
	_, err := s.c.Variables().Delete(oncallPolicyPrefix+id, nil)
	return err
}

func (s *Store) ListPolicies() ([]*EscalationPolicy, error) {
	ids, err := s.listIDs(oncallPolicyPrefix)
	if err != nil {
		return nil, err
	}
	out := []*EscalationPolicy{}
	for _, id := range ids {
		var p EscalationPolicy
		if _, err := s.getItem(oncallPolicyPrefix+id, "policy", &p, Stale); err == nil {
			out = append(out, &p)
		}
	}
	return out, nil
}

// Contacts are a user's contact methods (none: nil).
func (s *Store) Contacts(user string) ([]Contact, error) {
	var cs []Contact
	if _, err := s.getItem(oncallContactPrefix+user, "contacts", &cs, Stale); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return cs, nil
}

func (s *Store) PutContacts(user string, cs []Contact) error {
	if len(cs) == 0 {
		_, err := s.c.Variables().Delete(oncallContactPrefix+user, nil)
		return err
	}
	return s.putItem(oncallContactPrefix+user, "contacts", cs)
}

func (s *Store) OncallSettings() (*OncallSettings, error) {
	var st OncallSettings
	if _, err := s.getItem(oncallSettingsPath, "settings", &st, Stale); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return &st, nil
}

func (s *Store) PutOncallSettings(st *OncallSettings) error {
	return s.putItem(oncallSettingsPath, "settings", st)
}

// GetOncallIncident reads an incident with its token (kept apart from
// the JSON the API returns).
func (s *Store) GetOncallIncident(id string) (*OncallIncident, error) {
	v, _, err := s.c.Variables().Peek(oncallIncidentPrefix+id, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var in OncallIncident
	if err := json.Unmarshal([]byte(v.Items["incident"]), &in); err != nil {
		return nil, err
	}
	in.Token, in.Index = v.Items["token"], v.ModifyIndex
	return &in, nil
}

// PutOncallIncident writes in if it is unchanged since read (Index; 0 =
// new): api.ErrCASConflict otherwise.
func (s *Store) PutOncallIncident(in *OncallIncident) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: oncallIncidentPrefix + in.ID, ModifyIndex: in.Index,
		Items: api.VariableItems{"incident": string(b), "token": in.Token}})
}

func (s *Store) DeleteOncallIncident(id string) error {
	_, err := s.c.Variables().Delete(oncallIncidentPrefix+id, nil)
	return err
}

// ListOncallIncidents returns every incident, newest first.
func (s *Store) ListOncallIncidents() ([]*OncallIncident, error) {
	ids, err := s.listIDs(oncallIncidentPrefix)
	if err != nil {
		return nil, err
	}
	out := []*OncallIncident{}
	for _, id := range ids {
		if in, err := s.GetOncallIncident(id); err == nil {
			out = append(out, in)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	return out, nil
}

// TakeOncallLease makes owner the replica that escalates incidents.
func (s *Store) TakeOncallLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(oncallLeasePath, owner, now, until)
}

// OncallProjects: the projects with an on-call schedule or escalation
// policy, and those with an incident, from the variables' paths alone
// (IDs are <project>--<name>), for the sidebar's features.
func (s *Store) OncallProjects() (setUp, incidents map[string]bool, err error) {
	setUp, incidents = map[string]bool{}, map[string]bool{}
	for _, p := range []struct {
		prefix string
		into   map[string]bool
	}{{oncallSchedulePrefix, setUp}, {oncallPolicyPrefix, setUp}, {oncallIncidentPrefix, incidents}} {
		ids, err := s.listIDs(p.prefix)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range ids {
			if project, _, ok := strings.Cut(id, "--"); ok {
				p.into[project] = true
			}
		}
	}
	return setUp, incidents, nil
}

// Indexes: the modify index of each variable under the rollouts' or the
// watches' prefix by its ID (what = "rollouts" or "watches"), so a
// caller re-reads only the records that changed.
func (s *Store) Indexes(what string) (map[string]uint64, error) {
	prefix := map[string]string{"rollouts": rolloutPrefix, "watches": watchPrefix}[what]
	if prefix == "" {
		return nil, fmt.Errorf("unknown records %q", what)
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make(map[string]uint64, len(metas))
	for _, m := range metas {
		out[strings.TrimPrefix(m.Path, prefix)] = m.ModifyIndex
	}
	return out, nil
}
