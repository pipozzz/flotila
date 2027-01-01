package server

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestDropRequests(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	now := time.Now().UTC()
	for _, a := range []store.Approval{
		{ID: "ap-1", Project: "shop", Environment: "production", Status: store.ApprovalPending},
		{ID: "ap-2", Project: "shop", Environment: "staging", Status: store.ApprovalPending},
		{ID: "ap-3", Project: "shop", Environment: "staging", Status: store.ApprovalApproved},
		{ID: "ap-4", Project: "blog", Environment: "staging", Status: store.ApprovalPending},
	} {
		if err := s.store.PutApproval(&a); err != nil {
			t.Fatal(err)
		}
	}
	s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
		for _, r := range []store.AccessRequest{
			{ID: "ac-1", Project: "shop", Role: auth.Admin},
			{ID: "ac-2", Project: "shop", Kind: store.AccessSession, Environment: "staging"},
			{ID: "ac-3", Project: "blog", Role: auth.Admin},
		} {
			r.Status, r.Created, r.Until = store.AccessApproved, now, now.Add(time.Hour)
			all[r.ID] = &r
		}
		return nil
	})
	left := func(want ...string) {
		t.Helper()
		var got []string
		l, err := s.store.ListApprovals()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range l {
			got = append(got, a.ID)
		}
		acs, err := s.store.ListAccess()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range acs {
			got = append(got, a.ID)
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("left %v, want %v", got, want)
		}
	}
	s.dropRequests("shop", "staging")
	left("ac-1", "ac-3", "ap-1", "ap-3", "ap-4")
	s.dropRequests("shop", "")
	left("ac-3", "ap-3", "ap-4")
}
