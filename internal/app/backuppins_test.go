package app

import (
	"strings"
	"testing"
)

func TestBackupPinPolicy(t *testing.T) {
	var p *Project
	if p.MaxPinned() != DefaultMaxPinned {
		t.Fatal("nil project")
	}
	p = &Project{Name: "shop", Environments: []string{"prod"}, Backups: &BackupPolicy{MaxPinned: 3}}
	if p.MaxPinned() != 3 || p.Validate() != nil {
		t.Fatal("limit 3")
	}
	p.Backups.MaxPinned = MaxPinnedLimit + 1
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "max_pinned") {
		t.Fatalf("over the limit: %v", err)
	}
	if n, err := CleanPinNote("  before the v2 migration\n"); err != nil || n != "before the v2 migration" {
		t.Fatalf("note: %q %v", n, err)
	}
	if _, err := CleanPinNote("bad\x1b[31m"); err == nil {
		t.Fatal("control character")
	}
	if _, err := CleanPinNote(strings.Repeat("x", MaxPinNote+1)); err == nil {
		t.Fatal("too long")
	}
}
