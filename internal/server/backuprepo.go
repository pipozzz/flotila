package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// The primary backup repository: the restic settings every backup,
// restore, check and Raft snapshot job reads from nomad/jobs of the
// system namespace (install.sh writes them from bootstrap.sh's
// --backup-repo flags; GET/PUT /api/backups/repository reads and changes
// them). The password and the S3 secret key are write-only: never
// returned, kept by a PUT that omits them. A PUT changes only the items
// it owns (other jobs' settings, like REGISTRY_AUTH, stay) and starts a
// test: a one-shot restic job that opens the repository and, with init,
// creates one when there is none at the address.

const (
	primaryVar  = "nomad/jobs"
	repoTestMax = 15 * time.Minute // a test that never finishes is failed
)

// primaryItems maps the API's fields to the variable's items.
var primaryItems = []struct{ field, item string }{
	{"repository", "RESTIC_REPOSITORY"},
	{"password", "RESTIC_PASSWORD"},
	{"access_key_id", "AWS_ACCESS_KEY_ID"},
	{"secret_access_key", "AWS_SECRET_ACCESS_KEY"},
	{"region", "AWS_DEFAULT_REGION"},
}

// backupRepoView is GET /api/backups/repository; secrets are never
// returned, only whether they are set.
type backupRepoView struct {
	Configured   bool   `json:"configured"`
	Repository   string `json:"repository,omitempty"` // credentials in the URL masked
	AccessKeyID  string `json:"access_key_id,omitempty"`
	Region       string `json:"region,omitempty"`
	PasswordSet  bool   `json:"password_set"`
	SecretKeySet bool   `json:"secret_access_key_set"`
	// Snapshots: the hourly Raft snapshot job (all of flotila's state) is
	// installed; it needs a management token only bootstrap.sh/install.sh
	// writes.
	Snapshots bool `json:"snapshots"`
	// SnapshotsEncrypted: the snapshot job encrypts to an operator's key.
	SnapshotsEncrypted bool `json:"snapshots_encrypted"`
	// Backups: databases and apps with scheduled backups (they fail while
	// no repository is configured).
	Backups int             `json:"backups"`
	Test    *store.RepoTest `json:"test,omitempty"`
}

// backupRepoSaved is PUT /api/backups/repository's answer: the view,
// the generated password (once) and warnings.
type backupRepoSaved struct {
	backupRepoView
	Password string   `json:"password,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// backupRepoReq is PUT /api/backups/repository. Omitted (or empty)
// password and secret_access_key keep the stored ones; an empty
// repository removes the configuration.
type backupRepoReq struct {
	Repository       string  `json:"repository"`
	Password         *string `json:"password"`
	GeneratePassword bool    `json:"generate_password"`
	AccessKeyID      string  `json:"access_key_id"`
	SecretAccessKey  *string `json:"secret_access_key"`
	Region           string  `json:"region"`
	// Init: the test creates a repository when there is none at the
	// address. Test: run the test after saving (default true).
	Init bool  `json:"init"`
	Test *bool `json:"test"`
}

var (
	// The password runs to the last @ before the path (as net/url reads
	// it), so one with an @ in it is masked whole.
	repoUserinfo    = regexp.MustCompile(`(?i)^([a-z0-9]+:[a-z]+://[^/@:]*):[^/]*@`)
	repoURLPassword = regexp.MustCompile(`(?i)^[a-z0-9]+:[a-z]+://[^/@:]*:([^/]*)@`)
	accessKeyRe     = regexp.MustCompile(`^[A-Za-z0-9+/=._-]{1,256}$`)
	regionRe        = regexp.MustCompile(`^[a-z0-9-]{0,64}$`)
)

// redactRepo masks a password in the repository's URL
// (rest:https://user:pass@host/ → rest:https://user:***@host/).
func redactRepo(repo string) string {
	return repoUserinfo.ReplaceAllString(repo, "$1:***@")
}

var errNoBucket = errors.New("repository: the bucket's name is missing: add it after the address, s3:https://host/bucket or s3:https://host/bucket/path")

// s3HasBucket: an s3: address names a bucket after its host (providers show
// the endpoint without one). True for other kinds.
func s3HasBucket(repo string) bool {
	rest, ok := strings.CutPrefix(repo, "s3:")
	if !ok {
		return true
	}
	if _, after, ok := strings.Cut(rest, "://"); ok {
		rest = after
	}
	_, bucket, _ := strings.Cut(strings.TrimPrefix(rest, "//"), "/")
	return strings.Trim(bucket, "/") != ""
}

// validRepo checks a new primary repository address: S3 (AWS, B2, R2,
// MinIO, ...) or restic's REST server; the backup jobs run in containers
// on any node, so a local path would hold each node's own backups.
func validRepo(repo string) error {
	const want = "repository: s3:https://host/bucket/path (S3, Backblaze B2, Cloudflare R2, MinIO) or rest:https://host/path (restic's REST server)"
	if len(repo) > 500 || strings.ContainsAny(repo, " \t\r\n\"'`$\\") {
		return errors.New(want)
	}
	if strings.HasPrefix(repo, "/") || strings.HasPrefix(repo, "local:") {
		return errors.New(want + "; a local path is on one node only, and the backup jobs run on any node")
	}
	rest, ok := strings.CutPrefix(repo, "s3:")
	if !ok {
		rest, ok = strings.CutPrefix(repo, "rest:")
	}
	if !ok || len(rest) < 3 {
		return errors.New(want)
	}
	if !s3HasBucket(repo) {
		return errNoBucket
	}
	if strings.Contains(repo, "***") {
		return errors.New("repository: the address has the masked password (***) in it: enter the password itself when the address changes")
	}
	return nil
}

// validSecret: a password or key that goes into an environment file.
func validSecret(field, v string, min int) error {
	if len(v) < min || len(v) > 512 || strings.ContainsFunc(v, unicode.IsControl) {
		return fmt.Errorf("%s: %d to 512 characters without line breaks", field, min)
	}
	return nil
}

// planPrimaryRepo works out a PUT against the stored items: the items to
// set and to remove, and the generated password ("" when given or kept).
// An empty repository removes every item.
func planPrimaryRepo(req backupRepoReq, old map[string]string) (set map[string]string, drop []string, generated string, err error) {
	all := make([]string, 0, len(primaryItems))
	for _, p := range primaryItems {
		all = append(all, p.item)
	}
	repo := strings.TrimSpace(req.Repository)
	if repo != "" && old["RESTIC_REPOSITORY"] != "" && repo == redactRepo(old["RESTIC_REPOSITORY"]) {
		repo = old["RESTIC_REPOSITORY"] // the masked address GET returned
	}
	if repo == "" {
		return nil, all, "", nil
	}
	var errs []string
	if repo != old["RESTIC_REPOSITORY"] {
		if err := validRepo(repo); err != nil {
			errs = append(errs, err.Error())
		}
	}
	v := map[string]string{"RESTIC_REPOSITORY": repo, "RESTIC_PASSWORD": old["RESTIC_PASSWORD"],
		"AWS_ACCESS_KEY_ID": strings.TrimSpace(req.AccessKeyID), "AWS_SECRET_ACCESS_KEY": old["AWS_SECRET_ACCESS_KEY"],
		"AWS_DEFAULT_REGION": strings.TrimSpace(req.Region)}
	given := req.Password != nil && *req.Password != ""
	switch {
	case req.GeneratePassword && given:
		errs = append(errs, "password: give one or set generate_password, not both")
	case req.GeneratePassword && repo == old["RESTIC_REPOSITORY"] && old["RESTIC_PASSWORD"] != "":
		errs = append(errs, "generate_password: only for a new repository; to change this one's password, rotate its key (POST /api/backups/repositories/primary/rotate-key)")
	case req.GeneratePassword:
		generated = store.NewPassword() + store.NewPassword()
		v["RESTIC_PASSWORD"] = generated
	case given:
		if err := validSecret("password", *req.Password, 8); err != nil {
			errs = append(errs, err.Error())
		}
		v["RESTIC_PASSWORD"] = *req.Password
	}
	if v["RESTIC_PASSWORD"] == "" {
		errs = append(errs, "password: the repository's encryption password (or generate_password)")
	}
	if req.SecretAccessKey != nil && *req.SecretAccessKey != "" {
		if err := validSecret("secret_access_key", *req.SecretAccessKey, 1); err != nil {
			errs = append(errs, err.Error())
		}
		v["AWS_SECRET_ACCESS_KEY"] = *req.SecretAccessKey
	}
	if v["AWS_ACCESS_KEY_ID"] == "" {
		v["AWS_SECRET_ACCESS_KEY"] = ""
	} else if !accessKeyRe.MatchString(v["AWS_ACCESS_KEY_ID"]) {
		errs = append(errs, "access_key_id: letters, digits and + / = . _ -, at most 256")
	} else if v["AWS_SECRET_ACCESS_KEY"] == "" {
		errs = append(errs, "secret_access_key: needed with access_key_id")
	}
	if !regionRe.MatchString(v["AWS_DEFAULT_REGION"]) {
		errs = append(errs, "region: lowercase letters, digits and dashes, like eu-central-1")
	}
	if len(errs) > 0 {
		return nil, nil, "", errors.New(strings.Join(errs, "; "))
	}
	set = map[string]string{}
	for k, x := range v {
		if x == "" {
			drop = append(drop, k)
		} else {
			set[k] = x
		}
	}
	slices.Sort(drop)
	return set, drop, generated, nil
}

// scheduledBackups lists the databases and apps with scheduled backups
// (apps as "app <id>").
func (s *Server) scheduledBackups() ([]string, error) {
	var out []string
	names, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		if d, err := s.store.GetDB(n); err == nil && dbBacksUp(d) {
			out = append(out, d.ID)
		}
	}
	apps, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, n := range apps {
		if a, err := s.store.Get(n); err == nil && a.Backup != nil && a.Backup.Schedule != "" {
			out = append(out, "app "+a.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

// dbBacksUp: a database with scheduled backups of a kind that has them.
func dbBacksUp(d *app.Database) bool {
	if k, ok := app.Kinds[d.Kind]; ok && k.NoBackup {
		return false
	}
	return d.Backup != nil && d.Backup.Schedule != ""
}

// backupRepoWarning is the save warning of something with scheduled
// backups while no primary repository is configured ("" otherwise).
func (s *Server) backupRepoWarning() string {
	if cfg, err := s.repoConfig(render.RepoPrimary); err != nil || cfg.repository != "" {
		return ""
	}
	return "backups: no backup repository is configured, so the scheduled backups fail until an admin sets one (System page, PUT /api/backups/repository)"
}

func (s *Server) backupRepoView() (backupRepoView, error) {
	v, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		return backupRepoView{}, err
	}
	out := backupRepoView{Configured: v["RESTIC_REPOSITORY"] != "", Repository: redactRepo(v["RESTIC_REPOSITORY"]),
		AccessKeyID: v["AWS_ACCESS_KEY_ID"], Region: v["AWS_DEFAULT_REGION"],
		PasswordSet: v["RESTIC_PASSWORD"] != "", SecretKeySet: v["AWS_SECRET_ACCESS_KEY"] != ""}
	if j, _, err := s.snapshotJob(); err == nil && (j.Stop == nil || !*j.Stop) {
		out.Snapshots = true
		enc, _ := snapshotEncryption(j)
		out.SnapshotsEncrypted = enc == "age"
	}
	if b, err := s.scheduledBackups(); err == nil {
		out.Backups = len(b)
	}
	out.Test = s.repoTestNow()
	return out, nil
}

// getBackupRepo: GET /api/backups/repository (admin).
func (s *Server) getBackupRepo(w http.ResponseWriter, r *http.Request) {
	v, err := s.backupRepoView()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// putBackupRepo: PUT /api/backups/repository (admin).
func (s *Server) putBackupRepo(w http.ResponseWriter, r *http.Request) {
	var req backupRepoReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	old, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	set, drop, generated, err := planPrimaryRepo(req, old)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if set["RESTIC_REPOSITORY"] != old["RESTIC_REPOSITORY"] || set["RESTIC_PASSWORD"] != old["RESTIC_PASSWORD"] {
		if k, err := s.store.GetKeyRotation(render.RepoPrimary); err != nil {
			httpErr(w, 500, err)
			return
		} else if k.Active() {
			httpErr(w, 409, errors.New("the repository's key is being rotated: wait until it is done"))
			return
		}
	}
	by := who(r).Name
	now := time.Now().UTC()
	var warnings []string
	if set == nil { // remove
		if old["RESTIC_REPOSITORY"] != "" {
			if b, err := s.scheduledBackups(); err != nil {
				httpErr(w, 500, err)
				return
			} else if len(b) > 0 {
				httpErr(w, 409, fmt.Errorf("%d database(s) and app(s) back up to it (%s); turn their backups off first, or set another repository", len(b), strings.Join(firstN(b, 5), ", ")))
				return
			}
		}
		if err := s.store.PatchVarItems(render.SystemNamespace, primaryVar, nil, drop, false); err != nil {
			httpErr(w, 502, fmt.Errorf("cannot write nomad/jobs in %s (apply deploy/acl/flotila-cp.hcl again): %w", render.SystemNamespace, err))
			return
		}
		_ = s.store.PutRepoTest(nil)
		if old["RESTIC_REPOSITORY"] != "" {
			s.emit(store.Event{Time: now, Type: "backup_repository_changed", Name: render.RepoPrimary, User: by, Detail: "repository removed"})
		}
	} else {
		if err := s.store.PatchVarItems(render.SystemNamespace, primaryVar, set, drop, false); err != nil {
			httpErr(w, 502, fmt.Errorf("cannot write nomad/jobs in %s (apply deploy/acl/flotila-cp.hcl again): %w", render.SystemNamespace, err))
			return
		}
		changed := false
		for _, p := range primaryItems {
			changed = changed || set[p.item] != old[p.item]
		}
		if changed {
			detail := "repository settings changed"
			switch {
			case old["RESTIC_REPOSITORY"] == "":
				detail = "repository set to " + redactRepo(set["RESTIC_REPOSITORY"])
			case set["RESTIC_REPOSITORY"] != old["RESTIC_REPOSITORY"]:
				detail = "repository changed to " + redactRepo(set["RESTIC_REPOSITORY"])
				warnings = append(warnings, "the repository changed: backups made so far stay in "+redactRepo(old["RESTIC_REPOSITORY"])+", and restores read the new one")
			}
			s.emit(store.Event{Time: now, Type: "backup_repository_changed", Name: render.RepoPrimary, User: by, Detail: detail})
		}
		if req.Test == nil || *req.Test {
			if err := s.startRepoTest(req.Init, by); err != nil {
				warnings = append(warnings, "the test did not start: "+err.Error())
			}
		} else if changed {
			_ = s.store.PutRepoTest(nil) // a test of the old settings says nothing about these
		}
	}
	if warn, err := s.syncRegistryBucket(r.Context()); err != nil { // the loop tries again
		slog.Warn("backup repository: the registry in its bucket", "err", err)
	} else if warn != "" {
		warnings = append(warnings, warn)
	}
	if err := s.syncRepoCheck(render.RepoPrimary); err != nil { // the loop tries again
		slog.Warn("backup repository: check job", "err", err)
	}
	v, err := s.backupRepoView()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	// The generated password is returned once: keep it outside the cluster.
	writeJSON(w, backupRepoSaved{backupRepoView: v, Password: generated, Warnings: warnings})
}

// testBackupRepo: POST /api/backups/repository/test {"init"} (admin).
func (s *Server) testBackupRepo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Init bool `json:"init"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	if cfg, err := s.repoConfig(render.RepoPrimary); err != nil {
		httpErr(w, 500, err)
		return
	} else if cfg.repository == "" {
		httpErr(w, 409, errors.New("no backup repository is configured (PUT /api/backups/repository)"))
		return
	}
	if err := s.startRepoTest(req.Init, who(r).Name); err != nil {
		httpErr(w, 502, err)
		return
	}
	t, err := s.store.GetRepoTest()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(202)
	writeJSON(w, map[string]any{"test": t})
}

// startRepoTest registers a new version of the test job and records it.
func (s *Server) startRepoTest(init bool, by string) error {
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.RepoTestJob(req, init), sysW); err != nil {
		return err
	}
	return s.store.PutRepoTest(&store.RepoTest{Req: req, Status: "running", Init: init, By: by, Started: time.Now().UTC()})
}

// repoTestNow is the latest test, its outcome read from its job when it
// has finished (any replica: the result is the same).
func (s *Server) repoTestNow() *store.RepoTest {
	t, err := s.store.GetRepoTest()
	if err != nil || t == nil || t.Status != "running" {
		return t
	}
	al, gone, err := s.oneShotResult(render.RepoTestJobID, t.Req)
	if err != nil {
		return t
	}
	switch {
	case al != nil:
		t.Finished = time.Unix(0, al.ModifyTime).UTC()
		out, _ := s.allocLogs(al, "restic", "stdout")
		if al.ClientStatus == "complete" && !failed(al) {
			t.Status = repoTestStatus(out)
		} else {
			t.Status, t.Error = "failed", s.scrubRepoSecrets(s.taskError(al, "restic", "the test did not finish"))
		}
	case gone:
		t.Status, t.Finished, t.Error = "failed", time.Now().UTC(), "the test job is gone (replaced by a newer test, or purged)"
	case time.Since(t.Started) > repoTestMax:
		t.Status, t.Finished, t.Error = "failed", time.Now().UTC(), "the test did not finish in 15 minutes (no node placed it, or the repository does not answer)"
	default:
		return t
	}
	// Only over the same test: a newer one started meanwhile (by another
	// replica or request) is not overwritten with this one's outcome.
	cur, written, err := s.store.FinishRepoTest(t)
	if err != nil {
		slog.Warn("backup repository: record the test", "err", err)
		return t
	}
	if !written {
		return cur
	}
	return t
}

// repoTestStatus reads the result line a successful test printed.
func repoTestStatus(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(l), render.RepoTestResult); ok && r == "initialized" {
			return "initialized"
		}
	}
	return "ok"
}

// scrubRepoSecrets masks the primary repository's secrets in a job's
// output (an address with a password, the password, the S3 secret key).
func (s *Server) scrubRepoSecrets(out string) string {
	v, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		return "the test failed (its output is not shown: the repository's settings could not be read to mask them)"
	}
	if r := v["RESTIC_REPOSITORY"]; r != "" {
		out = strings.ReplaceAll(out, r, redactRepo(r))
		if m := repoURLPassword.FindStringSubmatch(r); m != nil && len(m[1]) >= 4 {
			out = strings.ReplaceAll(out, m[1], "***")
		}
	}
	for _, k := range []string{"RESTIC_PASSWORD", "AWS_SECRET_ACCESS_KEY"} {
		if x := v[k]; len(x) >= 4 {
			out = strings.ReplaceAll(out, x, "***")
		}
	}
	return out
}
