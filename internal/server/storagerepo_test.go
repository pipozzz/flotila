package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseS3Repo(t *testing.T) {
	for in, want := range map[string]string{
		"s3:https://s3.example.com/backups":        "https://s3.example.com backups",
		"s3:https://s3.example.com/backups/a/b/":   "https://s3.example.com backups",
		"s3:s3.eu-central-1.amazonaws.com/backups": "https://s3.eu-central-1.amazonaws.com backups",
		"s3:http://10.0.0.9:9000/b":                "http://10.0.0.9:9000 b",
		"s3:https://s3.example.com":                "",
		"rest:https://host/b":                      "",
	} {
		e, b, ok := parseS3Repo(in)
		if got := strings.TrimSpace(e + " " + b); ok != (want != "") || ok && got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
}

func TestStorageRepository(t *testing.T) {
	s := storageCloudServer(t, "10.0.0.2")
	if v := s.storageRepoView(); !strings.Contains(v.Reason, "no backup repository yet") {
		t.Fatalf("%+v", v)
	}
	repo := func(address, key string) {
		t.Helper()
		if err := s.store.PutVar(render.SystemNamespace, primaryVar, map[string]string{"RESTIC_REPOSITORY": address, "AWS_ACCESS_KEY_ID": key, "AWS_SECRET_ACCESS_KEY": "sec/" + key}); err != nil {
			t.Fatal(err)
		}
	}
	repo("s3:https://s3.example.com/cluster-backups/restic", "K1")
	if v := s.storageRepoView(); v.Reason != "" || v.Bucket != "cluster-backups" || v.Endpoint != "https://s3.example.com" {
		t.Fatalf("%+v", v)
	}
	b := &storageBackupBody{Repository: true}
	if err := s.fillStorageRepository(b); err != nil {
		t.Fatal(err)
	}
	if err := s.fillStorageRepository(b); err == nil {
		t.Error("a bucket given next to repository was accepted")
	}
	rec, err := s.store.GetSharedStorage(nil)
	if err != nil {
		t.Fatal(err)
	}
	next := *rec
	if err := manageStorage(&next, rec, &sharedStorageBody{Managed: true, Backup: b}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !next.Backup.Repository || next.Backup.Bucket != "cluster-backups" || next.BackupSecretKey != "sec/K1" || next.BackupCipher != rec.BackupCipher {
		t.Fatalf("%+v", next.Backup)
	}
	if err := s.store.PutSharedStorage(&next); err != nil {
		t.Fatal(err)
	}
	read := func() *store.SharedStorage {
		r, err := s.store.GetSharedStorage(nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if changed, err := s.followStorageRepository(read()); changed || err != nil {
		t.Fatalf("nothing changed: %v %v", changed, err)
	}
	// Another key and bucket: the record follows.
	repo("s3:https://s3.example.com/moved", "K2")
	if changed, err := s.followStorageRepository(read()); !changed || err != nil {
		t.Fatalf("%v %v", changed, err)
	}
	if r := read(); r.Backup.Bucket != "moved" || r.BackupAccessKey != "K2" || !r.Backup.Files || r.AccessKey != rec.AccessKey {
		t.Fatalf("%+v %+v", r.Backup, r.SharedStorageSecrets)
	}
	// Into the volumes' own bucket, or no S3: the old one stays.
	for _, bad := range []string{"rest:https://host/x", "s3:https://s3.us-east-1.amazonaws.com"} {
		repo(bad, "K3")
		if changed, err := s.followStorageRepository(read()); changed || err == nil {
			t.Errorf("%s: %v %v", bad, changed, err)
		}
	}
	// Another bucket of one's own does not inherit the repository's keys.
	own := *read()
	if err := storageBackup(&own, read(), &sharedStorageBody{Backup: &storageBackupBody{Bucket: "mine"}}); err == nil || !strings.Contains(err.Error(), "access_key") {
		t.Errorf("own bucket without keys: %v", err)
	}
}
