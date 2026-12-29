package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

func TestRedactRepo(t *testing.T) {
	for in, want := range map[string]string{
		"rest:https://user:secret@backup.example.com/flotila": "rest:https://user:***@backup.example.com/flotila",
		"rest:https://backup.example.com/flotila":             "rest:https://backup.example.com/flotila",
		"s3:https://s3.example.com/bucket/flotila":            "s3:https://s3.example.com/bucket/flotila",
		"rest:http://u:p@10.0.0.5:8000/":                      "rest:http://u:***@10.0.0.5:8000/",
		"rest:https://u:p@ss@host/r":                          "rest:https://u:***@host/r",
		"rest:HTTPS://u:secret@host/r":                        "rest:HTTPS://u:***@host/r",
		"":                                                    "",
	} {
		if got := redactRepo(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestValidRepo(t *testing.T) {
	for _, ok := range []string{"s3:https://s3.eu-central-003.backblazeb2.com/flotila", "s3:s3.amazonaws.com/bucket/x", "rest:https://u:p@host:8000/repo", "rest:http://10.0.0.5:8000/"} {
		if err := validRepo(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/srv/backups", "local:/srv", "b2:bucket:path", "s3:", "s3:https://account.r2.cloudflarestorage.com", "s3:https://account.r2.cloudflarestorage.com/", "s3:s3.amazonaws.com", "s3:https://x/$(id)", "s3:https://x/ y", "rest:https://u:***@host/", "sftp:user@host:/srv", "s3:" + strings.Repeat("a", 600)} {
		if err := validRepo(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPlanPrimaryRepo(t *testing.T) {
	// A new repository with a generated password and S3 keys.
	set, drop, gen, err := planPrimaryRepo(backupRepoReq{Repository: " s3:https://s3.example.com/b/flotila ", GeneratePassword: true, AccessKeyID: "AKIA123", SecretAccessKey: strp("sekret"), Region: "eu-central-1"}, nil)
	if err != nil || len(gen) < 40 || set["RESTIC_PASSWORD"] != gen || set["RESTIC_REPOSITORY"] != "s3:https://s3.example.com/b/flotila" ||
		set["AWS_SECRET_ACCESS_KEY"] != "sekret" || set["AWS_DEFAULT_REGION"] != "eu-central-1" || len(drop) != 0 {
		t.Fatalf("new: %v %v %q %v", set, drop, gen, err)
	}
	old := set
	// Omitted secrets are kept; the masked address GET returned keeps the stored one.
	set, _, gen, err = planPrimaryRepo(backupRepoReq{Repository: "s3:https://s3.example.com/b/flotila", AccessKeyID: "AKIA123", Region: "eu-central-1"}, old)
	if err != nil || gen != "" || !reflect.DeepEqual(set, old) {
		t.Fatalf("kept: %v %q %v", set, gen, err)
	}
	withPw := map[string]string{"RESTIC_REPOSITORY": "rest:https://u:pw@host/r", "RESTIC_PASSWORD": "longenough"}
	set, _, _, err = planPrimaryRepo(backupRepoReq{Repository: "rest:https://u:***@host/r", Password: strp("")}, withPw)
	if err != nil || set["RESTIC_REPOSITORY"] != "rest:https://u:pw@host/r" || set["RESTIC_PASSWORD"] != "longenough" {
		t.Fatalf("masked: %v %v", set, err)
	}
	// An existing address of another kind (install.sh) is not checked again.
	if _, _, _, err := planPrimaryRepo(backupRepoReq{Repository: "b2:bucket:path"}, map[string]string{"RESTIC_REPOSITORY": "b2:bucket:path", "RESTIC_PASSWORD": "x"}); err != nil {
		t.Fatalf("stored kind: %v", err)
	}
	// A new password for the same repository would lock its backups out.
	if _, _, _, err := planPrimaryRepo(backupRepoReq{Repository: "s3:https://s3.example.com/b/flotila", GeneratePassword: true}, old); err == nil || !strings.Contains(err.Error(), "rotate") {
		t.Fatalf("generate for the same repository: %v", err)
	}
	// Dropping the S3 keys removes the secret and the region items.
	_, drop, _, err = planPrimaryRepo(backupRepoReq{Repository: "s3:https://s3.example.com/b/flotila"}, old)
	if err != nil || strings.Join(drop, ",") != "AWS_ACCESS_KEY_ID,AWS_DEFAULT_REGION,AWS_SECRET_ACCESS_KEY" {
		t.Fatalf("drop keys: %v %v", drop, err)
	}
	// Removal: every item.
	set, drop, _, err = planPrimaryRepo(backupRepoReq{}, old)
	if err != nil || set != nil || len(drop) != len(primaryItems) {
		t.Fatalf("remove: %v %v %v", set, drop, err)
	}
	for name, req := range map[string]backupRepoReq{
		"no password":        {Repository: "s3:https://h/b"},
		"short password":     {Repository: "s3:https://h/b", Password: strp("short")},
		"newline password":   {Repository: "s3:https://h/b", Password: strp("long enough\npassword")},
		"both":               {Repository: "s3:https://h/b", Password: strp("long enough"), GeneratePassword: true},
		"local path":         {Repository: "/srv/backup", GeneratePassword: true},
		"key without secret": {Repository: "s3:https://h/b", GeneratePassword: true, AccessKeyID: "AKIA"},
		"bad key":            {Repository: "s3:https://h/b", GeneratePassword: true, AccessKeyID: "AK IA", SecretAccessKey: strp("x")},
		"bad region":         {Repository: "s3:https://h/b", GeneratePassword: true, Region: "EU Central"},
		"shell":              {Repository: "s3:https://h/b;rm -rf /", GeneratePassword: true},
	} {
		if _, _, _, err := planPrimaryRepo(req, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestBackupRepoViewHidesSecrets(t *testing.T) {
	b, _ := json.Marshal(backupRepoSaved{backupRepoView: backupRepoView{Configured: true, Repository: redactRepo("rest:https://u:hunter22@h/r"), PasswordSet: true, SecretKeySet: true}})
	for _, leak := range []string{"hunter22", "RESTIC_PASSWORD", "secret_access_key\":\"", "\"password\""} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("view leaks %q: %s", leak, b)
		}
	}
}

func TestRepoTestStatus(t *testing.T) {
	if s := repoTestStatus("created restic repository 1234\n" + render.RepoTestResult + "initialized\n"); s != "initialized" {
		t.Fatal(s)
	}
	if s := repoTestStatus(render.RepoTestResult + "ok\n"); s != "ok" {
		t.Fatal(s)
	}
}

func TestDBBacksUp(t *testing.T) {
	if dbBacksUp(&app.Database{Kind: "postgres"}) || !dbBacksUp(&app.Database{Kind: "postgres", Backup: &app.DBBackup{Schedule: "0 3 * * *"}}) {
		t.Fatal("postgres")
	}
	for kind, k := range app.Kinds {
		if k.NoBackup && dbBacksUp(&app.Database{Kind: kind, Backup: &app.DBBackup{Schedule: "0 3 * * *"}}) {
			t.Fatalf("%s has no backups", kind)
		}
	}
}
