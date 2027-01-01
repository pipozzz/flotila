package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

func TestNextStorageUpdate(t *testing.T) {
	now := time.Now()
	host := func(n string) store.StorageHost { return store.StorageHost{Name: n} }
	members := func(leader, standby string) []sharedfs.Member {
		return []sharedfs.Member{{Name: leader, Role: "leader", State: "running"}, {Name: standby, Role: "sync_standby", State: "streaming"}}
	}
	reported := func(name, updated, tried, e string) map[string]map[string]string {
		return map[string]map[string]string{name: {"updated": updated, "update_tried": tried, "update_error": e}}
	}
	for name, c := range map[string]struct {
		u       store.StorageUpdate
		reports map[string]map[string]string
		members []sharedfs.Member
		want    storageUpdateStep
	}{
		"the standby first":    {u: store.StorageUpdate{}, members: members("a", "b"), want: storageUpdateStep{start: "b"}},
		"it is at it":          {u: store.StorageUpdate{Now: "b"}, members: members("a", "b"), reports: reported("b", "old", "u1", "")},
		"updated, restarting":  {u: store.StorageUpdate{Now: "b"}, members: members("a", "b")[:1], reports: reported("b", "u1", "u1", "")},
		"follows again":        {u: store.StorageUpdate{Now: "b"}, members: members("a", "b"), reports: reported("b", "u1", "u1", ""), want: storageUpdateStep{done: "b"}},
		"an earlier failure":   {u: store.StorageUpdate{Now: "b"}, members: members("a", "b"), reports: reported("b", "", "u0", "E: no")},
		"it failed":            {u: store.StorageUpdate{Now: "b"}, members: members("a", "b"), reports: reported("b", "", "u1", "E: no"), want: storageUpdateStep{fail: "b: E: no"}},
		"never came back":      {u: store.StorageUpdate{Now: "b", Since: now.Add(-time.Hour)}, members: members("a", "b")[:1], want: storageUpdateStep{fail: "b did not come back as a standby within 30 minutes"}},
		"removed":              {u: store.StorageUpdate{Now: "x"}, members: members("a", "b"), want: storageUpdateStep{fail: "x was removed"}},
		"hand over":            {u: store.StorageUpdate{Done: []string{"b"}}, members: members("a", "b"), want: storageUpdateStep{switchTo: "b"}},
		"not to one behind":    {u: store.StorageUpdate{Done: []string{"b"}}, members: members("a", "b")[:1]},
		"the old primary":      {u: store.StorageUpdate{Done: []string{"b"}}, members: members("b", "a"), want: storageUpdateStep{start: "a"}},
		"all":                  {u: store.StorageUpdate{Done: []string{"b", "a"}}, members: members("b", "a"), want: storageUpdateStep{finished: true}},
		"no primary: wait":     {u: store.StorageUpdate{}, members: members("a", "b")[1:]},
		"nothing known: wait":  {u: store.StorageUpdate{Done: []string{"b"}}},
		"a failover meanwhile": {u: store.StorageUpdate{Now: "b"}, members: members("b", "a"), reports: reported("b", "u1", "u1", ""), want: storageUpdateStep{done: "b"}},
	} {
		c.u.ID, c.u.Status = "u1", "running"
		if c.u.Since.IsZero() {
			c.u.Since = now
		}
		rec := &store.SharedStorage{Hosts: []store.StorageHost{host("a"), host("b")}, Update: &c.u}
		if got := nextStorageUpdate(rec, c.reports, c.members, now); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestStartStorageUpdateRefuses(t *testing.T) {
	s := storageCloudServer(t, "10.0.0.2")
	for _, hosts := range []int{0, 1} {
		rec, err := s.store.GetSharedStorage(nil)
		if err != nil {
			t.Fatal(err)
		}
		rec.Hosts = make([]store.StorageHost, hosts)
		if err := s.store.PutSharedStorage(rec); err != nil {
			t.Fatal(err)
		}
		if code, _, raw := storageCloudCall(t, s.startStorageUpdate, "POST", "", ""); code != 409 || !strings.Contains(raw, "add a second") {
			t.Errorf("%d servers: %d %s", hosts, code, raw)
		}
	}
	rec, _ := s.store.GetSharedStorage(nil)
	rec.Hosts, rec.Servers = []store.StorageHost{{Name: "storage-1", Address: "10.0.0.31"}, {Name: "storage-2", Address: "10.0.0.32"}}, []string{"10.0.0.31", "10.0.0.32"}
	if err := s.store.PutSharedStorage(rec); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := storageCloudCall(t, s.startStorageUpdate, "POST", "", ""); code != 409 || !strings.Contains(raw, "older release") {
		t.Errorf("old script: %d %s", code, raw)
	}
}
