package server

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

func managedRecord(t *testing.T, now time.Time) *store.SharedStorage {
	t.Helper()
	b := &sharedStorageBody{Managed: true, Backup: &storageBackupBody{Bucket: "backups", AccessKey: "AK", SecretKey: "s/+k"}}
	r := &store.SharedStorage{Bucket: "volumes", SharedStorageSecrets: store.SharedStorageSecrets{AccessKey: "a", SecretKey: "b"}}
	if err := manageStorage(r, nil, b, now); err != nil {
		t.Fatal(err)
	}
	if err := checkSharedStorage(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestManageStorage(t *testing.T) {
	now := time.Now()
	old := managedRecord(t, now)
	if old.User != "postgres" || old.Password == "" || old.ReplPassword == "" || old.BackupCipher == "" || old.Backup.Region != "us-east-1" {
		t.Fatalf("%+v", old)
	}
	old.Hosts = []store.StorageHost{{Name: "storage-1", Address: "10.0.0.8"}}
	old.Servers = []string{"10.0.0.8"}

	// Saved again without secrets: everything made before stays.
	next := &store.SharedStorage{Bucket: "volumes", SharedStorageSecrets: store.SharedStorageSecrets{Password: old.Password}}
	if err := manageStorage(next, old, &sharedStorageBody{Managed: true, Backup: &storageBackupBody{Bucket: "backups"}}, now); err != nil {
		t.Fatal(err)
	}
	if next.CA != old.CA || next.CAKey != old.CAKey || next.ReplPassword != old.ReplPassword || next.BackupCipher != old.BackupCipher ||
		next.BackupSecretKey != "s/+k" || len(next.Hosts) != 1 || len(next.Servers) != 1 {
		t.Errorf("not kept: %+v", next)
	}

	for want, b := range map[string]*sharedStorageBody{
		"remove shared storage first": {Servers: []string{"10.0.0.1"}},
		"flotila's own":               {Managed: true, Password: "x"},
		"another bucket":              {Managed: true, Backup: &storageBackupBody{Bucket: "volumes"}},
		"must be https":               {Managed: true, Backup: &storageBackupBody{Bucket: "backups", Endpoint: "http://10.0.0.9:9000"}},
		"path":                        {Managed: true, Backup: &storageBackupBody{Bucket: "backups", Path: "a b"}},
		"letters, digits":             {Managed: true, Backup: &storageBackupBody{Bucket: "backups", SecretKey: "x\ny"}},
	} {
		if err := manageStorage(&store.SharedStorage{Bucket: "volumes"}, old, b, now); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestStorageServerDoc(t *testing.T) {
	now := time.Now()
	rec := managedRecord(t, now)
	h := store.StorageHost{Name: "storage-1", Address: "10.0.0.8"}
	d, err := storageServerDoc(rec, h, []string{"10.0.0.1"}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if d["backup_endpoint"] != "https://s3.us-east-1.amazonaws.com" || !storageCertGood(rec.CA, d["cert"], h.Address, now) {
		t.Fatalf("%v", d)
	}
	if again, _ := storageServerDoc(rec, h, []string{"10.0.0.1"}, d, now); !maps.Equal(again, d) {
		t.Error("a good certificate was replaced")
	}
	if later, _ := storageServerDoc(rec, h, []string{"10.0.0.1"}, d, now.Add(storageCertFor-storageCertRenew+time.Hour)); later["cert"] == d["cert"] {
		t.Error("not renewed a year before its end")
	}
	if storageCertGood(rec.CA, d["cert"], "10.0.0.9", now) {
		t.Error("good for another address")
	}
	b, _ := pem.Decode([]byte(d["cert"]))
	c, _ := x509.ParseCertificate(b.Bytes)
	if len(c.ExtKeyUsage) != 2 {
		t.Error("Patroni needs it as a client, too")
	}

	// The script takes what flotila writes, and nothing that could break out
	// of a configuration file.
	src, err := os.ReadFile("../../deploy/storage-server.sh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	s := string(src)
	i := strings.Index(s, "valid_doc() {")
	fn := s[i : i+strings.Index(s[i:], "\n}\n")+3]
	valid := func(d map[string]string) bool {
		f := filepath.Join(t.TempDir(), "doc")
		os.WriteFile(f, []byte(mustJSON(d)), 0o600)
		return exec.Command("sh", "-c", fn+`valid_doc "$1"`, "sh", f).Run() == nil
	}
	maps.Copy(d, map[string]string{"consul_key": "q83vEjRWeJq83vEjRWeJq83vEjRWeJq83vEjRWeJq80=", "consul_version": "2.1.1", "consul_ca": rec.CA, "nomad_ca": rec.CA,
		"consul_agent_token": "11111111-2222-3333-4444-555555555555", "consul_token": "11111111-2222-3333-4444-555555555555", "nomad_token": "11111111-2222-3333-4444-555555555555"})
	if !valid(d) {
		t.Fatal("the script refuses flotila's document")
	}
	for k, v := range map[string]string{"address": "10.0.0.8\"", "name": "storage-1;x", "password": "a\nb", "backup_secret_key": "a\nb=c", "cluster_servers": "10.0.0.1 $(x)", "version": "1.2", "removed": ""} {
		bad := maps.Clone(d)
		if bad[k] = v; k == "removed" {
			bad = map[string]string{"name": "storage-1", "removed": "true"}
		}
		if valid(bad) {
			t.Errorf("the script takes %s %q", k, v)
		}
	}
}

func TestStorageHosts(t *testing.T) {
	now := time.Now().UTC()
	rec := managedRecord(t, now)
	run := func(reports map[string]map[string]string) string {
		var out []string
		add := func(l string) func(string, ...any) {
			return func(f string, a ...any) { out = append(out, l+fmt.Sprintf(f, a...)) }
		}
		storageHosts(rec, reports, now, add("fail "), add("warn "))
		return strings.Join(out, "\n")
	}
	if s := run(nil); !strings.Contains(s, "fail no database server yet") {
		t.Error(s)
	}
	rec.Hosts = []store.StorageHost{{Name: "storage-1", Address: "10.0.0.8"}, {Name: "storage-2", Address: "10.0.0.9"}}
	good := func(state string) map[string]string {
		return map[string]string{"state": state, "time": now.Format(time.RFC3339), "backup": fmt.Sprint(now.Add(-time.Hour).Unix()), "disk_free": "50", "disk_size": "100"}
	}
	if s := run(map[string]map[string]string{"storage-1": good("running"), "storage-2": good("streaming")}); s != "" {
		t.Error(s)
	}
	old := good("streaming")
	old["time"] = now.Add(-time.Hour).Format(time.RFC3339)
	full := good("running")
	full["disk_free"], full["backup"] = "5", fmt.Sprint(now.Add(-30*time.Hour).Unix())
	old["backup"] = ""
	s := run(map[string]map[string]string{"storage-1": full, "storage-2": old})
	for _, want := range []string{"fail database server storage-1 has 5%", "storage-2 has not reported", "last backup of the metadata"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	if s := run(map[string]map[string]string{"storage-1": good("running")}); !strings.Contains(s, "storage-2 (10.0.0.9) is not installed yet") {
		t.Error(s)
	}
	if n := nextStorageName([]string{"storage-2", "storage-10", "x"}); n != "storage-11" {
		t.Error(n)
	}
}
