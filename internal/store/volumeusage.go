package store

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Volume usage: the sizes of the dynamic host volumes, measured by a
// periodic job (server/volumeusage.go), kept per owner (an app or a
// database) with a short daily history, and the nodes' disks.
const (
	volumeUsagePrefix    = "flotila/volumes/usage/"
	volumeUsageStatePath = "flotila/volumes/state"
	volumeUsageLease     = "flotila/volumes/lease"

	// VolumeHistoryDays daily points are kept per volume.
	VolumeHistoryDays = 30
	// volumeGrowthDays: growth per day is taken over at most this many days.
	volumeGrowthDays = 7
)

// VolumePoint is a volume's size on one day (UTC, the day's last measurement).
type VolumePoint struct {
	Day   string `json:"day"` // 2006-01-02
	Bytes int64  `json:"bytes"`
}

// VolumeSize is one measured host volume.
type VolumeSize struct {
	Name     string        `json:"name"`             // the host volume's name
	Shared   bool          `json:"shared,omitempty"` // on shared storage: no node
	NodeID   string        `json:"node_id,omitempty"`
	Node     string        `json:"node,omitempty"` // node name
	Bytes    int64         `json:"bytes"`
	Measured time.Time     `json:"measured,omitzero"`
	Error    string        `json:"error,omitempty"` // the last measurement failed (Bytes is the one before)
	History  []VolumePoint `json:"history,omitempty"`
}

// Record adds a measurement: today's point is replaced, older days kept
// (at most VolumeHistoryDays).
func (v *VolumeSize) Record(bytes int64, now time.Time) {
	day := now.UTC().Format(time.DateOnly)
	v.Bytes, v.Measured, v.Error = bytes, now.UTC(), ""
	if n := len(v.History); n > 0 && v.History[n-1].Day == day {
		v.History[n-1].Bytes = bytes
	} else {
		v.History = append(v.History, VolumePoint{Day: day, Bytes: bytes})
	}
	if n := len(v.History); n > VolumeHistoryDays {
		v.History = v.History[n-VolumeHistoryDays:]
	}
}

// GrowthPerDay is how many bytes a day the volume grew over the last
// days of its history (up to a week); ok is false with less than a day.
func (v *VolumeSize) GrowthPerDay() (perDay int64, ok bool) {
	n := len(v.History)
	if n < 2 {
		return 0, false
	}
	last := v.History[n-1]
	lastDay, err := time.Parse(time.DateOnly, last.Day)
	if err != nil {
		return 0, false
	}
	for _, p := range v.History[:n-1] {
		d, err := time.Parse(time.DateOnly, p.Day)
		if err != nil {
			continue
		}
		days := int64(lastDay.Sub(d).Hours() / 24)
		if days < 1 || days > volumeGrowthDays {
			continue
		}
		return (last.Bytes - p.Bytes) / days, true // the oldest point within the window
	}
	return 0, false
}

// VolumeUsage is what is known of one owner's volumes.
type VolumeUsage struct {
	Owner   string        `json:"owner"` // app or database ID
	Volumes []*VolumeSize `json:"volumes"`
}

// Volume returns the named volume, nil if not there.
func (u *VolumeUsage) Volume(name string) *VolumeSize {
	for _, v := range u.Volumes {
		if v.Name == name {
			return v
		}
	}
	return nil
}

// Bytes is the sum of the measured volumes, and how many there are.
func (u *VolumeUsage) Bytes() (sum int64, n int) {
	for _, v := range u.Volumes {
		if !v.Measured.IsZero() {
			sum += v.Bytes
			n++
		}
	}
	return sum, n
}

// NodeDisk is the filesystem holding a node's volumes.
type NodeDisk struct {
	Name         string    `json:"name"`
	TotalBytes   int64     `json:"total_bytes"`
	FreeBytes    int64     `json:"free_bytes"`
	Volumes      int       `json:"volumes"`
	VolumeBytes  int64     `json:"volume_bytes"`
	GrowthPerDay int64     `json:"growth_per_day"` // of its volumes together
	Measured     time.Time `json:"measured,omitzero"`
	Error        string    `json:"error,omitempty"`
}

// VolumeUsageState is the measuring job in flight and the last run.
type VolumeUsageState struct {
	Job       string               `json:"job,omitempty"`
	Started   time.Time            `json:"started,omitzero"`
	Last      time.Time            `json:"last,omitzero"` // the last run ended
	Requested bool                 `json:"requested,omitempty"`
	Error     string               `json:"error,omitempty"` // of the last run, as a whole
	Nodes     map[string]*NodeDisk `json:"nodes,omitempty"` // by node ID
}

// VolumeUsage returns one owner's record (ErrNotFound without one).
func (s *Store) VolumeUsage(owner string) (*VolumeUsage, error) {
	v, _, err := s.c.Variables().Peek(volumeUsagePrefix+owner, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var u VolumeUsage
	return &u, json.Unmarshal([]byte(v.Items["usage"]), &u)
}

// PutVolumeUsage stores an owner's record; one without volumes is removed.
func (s *Store) PutVolumeUsage(u *VolumeUsage) error {
	if len(u.Volumes) == 0 {
		_, err := s.c.Variables().Delete(volumeUsagePrefix+u.Owner, nil)
		return err
	}
	b, _ := json.Marshal(u)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: volumeUsagePrefix + u.Owner, Items: api.VariableItems{"usage": string(b)}}, nil)
	return err
}

// ListVolumeUsage returns every owner's record; prefix narrows the owners
// (a project: "<project>--").
func (s *Store) ListVolumeUsage(prefix string) ([]*VolumeUsage, error) {
	metas, _, err := s.c.Variables().PrefixList(volumeUsagePrefix+prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*VolumeUsage{}
	for _, m := range metas {
		if !strings.HasPrefix(m.Path, volumeUsagePrefix+prefix) {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var u VolumeUsage
		if json.Unmarshal([]byte(v.Items["usage"]), &u) == nil {
			out = append(out, &u)
		}
	}
	return out, nil
}

// VolumeUsageState returns the state and its modify index.
func (s *Store) VolumeUsageState() (*VolumeUsageState, uint64, error) {
	v, _, err := s.c.Variables().Peek(volumeUsageStatePath, nil)
	st := &VolumeUsageState{}
	if err != nil || v == nil {
		return st, 0, err
	}
	return st, v.ModifyIndex, json.Unmarshal([]byte(v.Items["state"]), st)
}

// PutVolumeUsageState writes the state if nobody wrote since idx.
func (s *Store) PutVolumeUsageState(st *VolumeUsageState, idx uint64) error {
	b, _ := json.Marshal(st)
	return s.checkedPut(&api.Variable{Path: volumeUsageStatePath, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}})
}

// TakeVolumeUsageLease makes owner the replica that measures the volumes.
func (s *Store) TakeVolumeUsageLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(volumeUsageLease, owner, now, until)
}
