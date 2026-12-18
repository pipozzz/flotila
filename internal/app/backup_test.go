package app

import (
	"strings"
	"testing"
)

func TestBackupRetention(t *testing.T) {
	b := &DBBackup{KeepDaily: 14}
	if r := b.Retention(); r != "--keep-daily 14" {
		t.Errorf("daily only: %q", r)
	}
	b.KeepWeekly, b.KeepMonthly = 8, 6
	if r := b.Retention(); r != "--keep-daily 14 --keep-weekly 8 --keep-monthly 6" {
		t.Errorf("all: %q", r)
	}
	for _, bad := range []DBBackup{{Schedule: "0 3 * * *", KeepDaily: 14, KeepWeekly: -1}, {Schedule: "0 3 * * *", KeepDaily: 14, KeepMonthly: 241}, {Schedule: "0 3 * * *", KeepDaily: 4000}} {
		d := &Database{ID: "p--e--db", Project: "p", Environment: "e", Name: "db", Kind: "postgres", Backup: &bad}
		d.Defaults()
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "keep_") {
			t.Errorf("accepted %+v: %v", bad, err)
		}
	}
}
