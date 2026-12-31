package server

import (
	"slices"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/sharedfs"
	"github.com/pipozzz/flotila/internal/store"
)

func TestLostStorageServer(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := func(ago time.Duration) map[string]string {
		return map[string]string{"time": now.Add(-ago).Format(time.RFC3339), "state": "running"}
	}
	m := &store.StorageMachine{Cloud: "hz", Name: "x", Type: "cpx22", Location: "nbg1"}
	base := func() (*store.SharedStorage, map[string]map[string]string, []sharedfs.Member) {
		return &store.SharedStorage{Managed: true, Replace: true, Hosts: []store.StorageHost{{Name: "storage-1", Machine: m}, {Name: "storage-2", Machine: m}}},
			map[string]map[string]string{"storage-1": at(20 * time.Minute), "storage-2": at(time.Minute)},
			[]sharedfs.Member{{Name: "storage-2", Role: "leader", State: "running"}}
	}
	r, rep, mem := base()
	if h := lostStorageServer(r, rep, mem, now); h == nil || h.Name != "storage-1" {
		t.Fatalf("%+v", h)
	}
	for what, change := range map[string]func(*store.SharedStorage, map[string]map[string]string, *[]sharedfs.Member){
		"off": func(r *store.SharedStorage, _ map[string]map[string]string, _ *[]sharedfs.Member) { r.Replace = false },
		"a reboot": func(_ *store.SharedStorage, p map[string]map[string]string, _ *[]sharedfs.Member) {
			p["storage-1"] = at(10 * time.Minute)
		},
		"never installed": func(_ *store.SharedStorage, p map[string]map[string]string, _ *[]sharedfs.Member) {
			delete(p, "storage-1")
		},
		"nobody reports": func(_ *store.SharedStorage, p map[string]map[string]string, _ *[]sharedfs.Member) {
			p["storage-2"] = at(20 * time.Minute)
		},
		"its database is fine": func(_ *store.SharedStorage, _ map[string]map[string]string, m *[]sharedfs.Member) {
			*m = append(*m, sharedfs.Member{Name: "storage-1", Role: "sync_standby", State: "streaming"})
		},
		"no primary": func(_ *store.SharedStorage, _ map[string]map[string]string, m *[]sharedfs.Member) {
			(*m)[0].Role = "replica"
		},
		"one's own machine": func(r *store.SharedStorage, _ map[string]map[string]string, _ *[]sharedfs.Member) {
			r.Hosts[0].Machine = nil
		},
		"just replaced": func(r *store.SharedStorage, _ map[string]map[string]string, _ *[]sharedfs.Member) {
			r.Replaced = &store.StorageReplaced{At: now.Add(-time.Minute)}
		},
		"a restore": func(r *store.SharedStorage, _ map[string]map[string]string, _ *[]sharedfs.Member) {
			r.Restore = &store.StorageRestore{Status: "running"}
		},
		"alone": func(r *store.SharedStorage, _ map[string]map[string]string, _ *[]sharedfs.Member) {
			r.Hosts = slices.Clone(r.Hosts[:1])
		},
	} {
		r, rep, mem := base()
		change(r, rep, &mem)
		if h := lostStorageServer(r, rep, mem, now); h != nil {
			t.Errorf("%s: %s would be replaced", what, h.Name)
		}
	}
}

// The new machine is made with the lost one's size; without the primary's word
// that it has all the data the lost one stays, and the record says so.
func TestReplaceStorageHost(t *testing.T) {
	f := newHetznerFake(t)
	s := storageCloudServer(t, "10.0.0.2", "10.0.0.3", "10.0.0.4")
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	rec, _, err := s.shared(true)
	if err != nil {
		t.Fatal(err)
	}
	next := *rec
	lost := store.StorageHost{Name: "storage-1", Address: "10.0.0.21", Machine: &store.StorageMachine{Cloud: "hz", Provider: "hetzner", ID: "41", Name: "old", Type: "cax21", Location: "nbg1"}}
	next.Replace, next.Hosts, next.Servers = true, []store.StorageHost{lost, {Name: "storage-2", Address: "10.0.0.22"}}, []string{"10.0.0.21", "10.0.0.22"}
	if err := s.store.PutSharedStorage(&next); err != nil {
		t.Fatal(err)
	}
	s.replaceStorageHost(t.Context(), lost, store.StorageReplaced{Name: "storage-1", At: time.Now()})
	rec, err = s.store.GetSharedStorage(nil)
	if err != nil {
		t.Fatal(err)
	}
	// storage-1 never reported here, so nothing holds it.
	if len(f.bodies) != 1 || f.bodies[0]["server_type"] != "cax21" || rec.Replaced == nil || rec.Replaced.Status != "succeeded" ||
		len(rec.Hosts) != 2 || rec.Hosts[1].Name != rec.Replaced.New || rec.Hosts[1].AddedBy != "shared-storage" {
		t.Fatalf("%v %+v %+v", f.bodies, rec.Replaced, rec.Hosts)
	}
	f.fail = "sold out"
	s.replaceStorageHost(t.Context(), rec.Hosts[1], store.StorageReplaced{Name: rec.Hosts[1].Name, At: time.Now()})
	if rec, _ = s.store.GetSharedStorage(nil); rec.Replaced.Status != "failed" || len(rec.Hosts) != 2 {
		t.Errorf("sold out: %+v", rec.Replaced)
	}
}
