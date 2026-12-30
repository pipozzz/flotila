package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
)

func TestBackupBucket(t *testing.T) {
	keys := func(repo, region string) map[string]string {
		return map[string]string{"RESTIC_REPOSITORY": repo, "AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": "sk", "AWS_DEFAULT_REGION": region}
	}
	for _, c := range []struct {
		repo, region             string
		endpoint, bucket, wantRe string
	}{
		{"s3:https://acc.r2.cloudflarestorage.com/backups", "", "https://acc.r2.cloudflarestorage.com", "backups", "auto"},
		{"s3:https://acc.r2.cloudflarestorage.com/one/flotila/", "auto", "https://acc.r2.cloudflarestorage.com", "one", "auto"},
		{"s3:s3.amazonaws.com/one", "eu-west-1", "", "one", "eu-west-1"},
		{"s3:https://s3.eu-central-1.amazonaws.com/one/x", "", "", "one", "eu-central-1"},
		{"s3:https://s3.eu-central-003.backblazeb2.com/one", "", "https://s3.eu-central-003.backblazeb2.com", "one", "eu-central-003"},
		{"s3:https://minio.example.com:9000/one", "", "https://minio.example.com:9000", "one", ""},
	} {
		got, err := backupBucket(keys(c.repo, c.region))
		if err != nil || got != (s3check.Config{Endpoint: c.endpoint, Bucket: c.bucket, Region: c.wantRe, AccessKey: "ak", SecretKey: "sk"}) {
			t.Errorf("%s: %+v %v", c.repo, got, err)
		}
	}
	for _, repo := range []string{"", "rest:https://host/x", "s3:http://minio:9000/one", "s3:https://host/", "s3:https://host/one/zot", "s3:https://host/one/zot/x"} {
		if got, err := backupBucket(keys(repo, "")); err == nil {
			t.Errorf("%q: %+v, want an error", repo, got)
		}
	}
	if _, err := backupBucket(map[string]string{"RESTIC_REPOSITORY": "s3:https://host/one"}); err == nil {
		t.Error("no keys: want an error")
	}
}

func TestRegistryInBackupBucket(t *testing.T) {
	_, s := floatServer(t)
	put := func(h http.HandlerFunc, body string) (int, string) {
		w := httptest.NewRecorder()
		h(w, withAuditNote(httptest.NewRequest("PUT", "/x", strings.NewReader(body))))
		return w.Code, w.Body.String()
	}
	const share = `{"domain":"registry.example.com","backup_bucket":true}`
	if code, out := put(s.putManagedRegistry, share); code != 422 || !strings.Contains(out, "no backup repository") {
		t.Fatalf("without backups: %d %s", code, out)
	}
	primary := func(bucket, secret string) {
		t.Helper()
		if err := s.store.PutVar(render.SystemNamespace, primaryVar, map[string]string{"RESTIC_REPOSITORY": "s3:https://acc.r2.cloudflarestorage.com/" + bucket,
			"RESTIC_PASSWORD": "p", "AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": secret}); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() s3check.Config {
		t.Helper()
		items, err := s.registryItems()
		if err != nil {
			t.Fatal(err)
		}
		if items["HTPASSWD"] == "" {
			t.Fatal("the registry's logins are gone")
		}
		return registryStorage(items)
	}
	primary("one", "s1")
	s.bucketProbe = func(s3check.Config) error { return nil }
	code, out := put(s.putManagedRegistry, share)
	if code != 200 || !strings.Contains(out, `"backup_bucket":true`) || !strings.Contains(out, `"backup_bucket_name":"one"`) || strings.Contains(out, "s1") {
		t.Fatalf("share: %d %s", code, out)
	}
	if c := stored(); c.Bucket != "one" || c.SecretKey != "s1" || c.Region != "auto" {
		t.Fatalf("stored %+v", c)
	}

	// The to-do list asks for a second copy once something is backed up.
	if it := s.sharedBucketTodo(); it != nil {
		t.Fatalf("no backups yet: %+v", it)
	}
	if err := s.store.PutDB(&app.Database{ID: "shop--prod--pg", Project: "shop", Environment: "prod", Name: "pg", Kind: "postgres", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}); err != nil {
		t.Fatal(err)
	}
	if len(s.sharedBucketTodo()) != 1 {
		t.Fatal("no to-do item for the second copy")
	}
	if err := s.store.PutVar("default", backupCopyPath, map[string]string{"repository": "s3:https://b2/two", "password": "p"}); err != nil {
		t.Fatal(err)
	}
	if s.sharedBucketTodo() != nil {
		t.Fatal("asked for a second copy that exists")
	}

	// Keys that do not work are not passed on; ones that do are.
	primary("one", "s2")
	s.bucketProbe = func(s3check.Config) error { return errors.New("403") }
	if warn, err := s.syncRegistryBucket(context.Background()); err != nil || warn == "" || stored().SecretKey != "s1" {
		t.Fatalf("bad keys: %q %v", warn, err)
	}
	s.bucketProbe = func(s3check.Config) error { return nil }
	if warn, err := s.syncRegistryBucket(context.Background()); err != nil || warn != "" || stored().SecretKey != "s2" {
		t.Fatalf("new keys: %q %v", warn, err)
	}

	// The backups move: the images stay where they are.
	primary("two", "s3")
	if warn, err := s.syncRegistryBucket(context.Background()); err != nil || !strings.Contains(warn, "one") {
		t.Fatalf("moved: %q %v", warn, err)
	}
	if c := stored(); c.Bucket != "one" || c.SecretKey != "s2" || record(t, s).BackupBucket {
		t.Fatalf("moved: %+v", c)
	}
}
