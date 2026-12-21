package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func TestFindSnapshotAndPins(t *testing.T) {
	snaps := []snapshot{
		{ID: "aaaaaaaa11111111", ShortID: "aaaaaaaa", Time: time.Now()},
		{ID: "bbbbbbbb22222222", ShortID: "bbbbbbbb", Original: "cccccccc33333333", Pinned: true},
	}
	for id, want := range map[string]string{"aaaaaaaa": "aaaaaaaa11111111", "aaaaaaaa1111": "aaaaaaaa11111111", "cccccccc33333333": "bbbbbbbb22222222", "bbbbbbbb22222222": "bbbbbbbb22222222"} {
		if sn, ok := findSnapshot(snaps, id); !ok || sn.ID != want {
			t.Errorf("%s: %v %v", id, sn.ID, ok)
		}
	}
	if _, ok := findSnapshot(snaps, "aaaa"); ok {
		t.Error("a prefix shorter than 8 matched")
	}
	if snapKey(snaps[1]) != "cccccccc33333333" || snapKey(snaps[0]) != "aaaaaaaa11111111" {
		t.Error("snapKey")
	}
	rec := &store.BackupPins{Pins: []store.BackupPin{
		{Snapshot: "cccccccc33333333", Note: "before the migration", By: "ana"},
		{Snapshot: "aaaaaaaa11111111", Repo: "copy", Note: "copy"},
	}}
	out := annotatePins(snaps, rec, "")
	if out[0].Pin != nil || out[1].Pin == nil || out[1].Pin.Note != "before the migration" {
		t.Fatalf("first repository: %+v", out)
	}
	out = annotatePins([]snapshot{{ID: "aaaaaaaa11111111"}}, rec, "copy")
	if out[0].Pin == nil || out[0].Pin.Note != "copy" {
		t.Fatalf("copy: %+v", out)
	}
}
