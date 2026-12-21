package store

import "testing"

func TestBackupPinsCount(t *testing.T) {
	b := &BackupPins{
		Pins:    []BackupPin{{Snapshot: "a"}, {Snapshot: "b"}, {Snapshot: "a", Repo: "copy"}},
		Pending: []PendingPin{{Job: "j"}},
	}
	if b.Count("") != 3 || b.Count("copy") != 2 {
		t.Fatalf("count: %d %d", b.Count(""), b.Count("copy"))
	}
	if b.Find("", "b") != 1 || b.Find("copy", "a") != 2 || b.Find("copy", "b") != -1 {
		t.Fatal("find")
	}
}
