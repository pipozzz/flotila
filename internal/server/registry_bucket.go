package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
)

// The registry in the backups' bucket (backup_bucket): an admin enters one
// bucket, for the backups, and the registry keeps its images there under
// zot/ with the same keys. The settings are copied into the registry's
// variable, where its job reads them; when the backups' keys change, the
// copy follows (on the save, and in the managed-registry loop for changes
// made elsewhere). When the backups move to another bucket the registry
// stays where its images are, with the keys it has, on its own from then.

// awsHostRe: AWS's own endpoints (the registry wants none for them).
var awsHostRe = regexp.MustCompile(`^s3[.-](?:dualstack\.)?(?:([a-z0-9-]+)\.)?amazonaws\.com$`)

// s3HostRegionRe: the region in an endpoint's name (s3.eu-central-003.backblazeb2.com).
var s3HostRegionRe = regexp.MustCompile(`^s3\.([a-z]+-[a-z0-9-]*[0-9])\.`)

// backupBucket is the bucket of the primary backup repository as the
// registry takes it.
func backupBucket(items map[string]string) (s3check.Config, error) {
	repo := items["RESTIC_REPOSITORY"]
	if repo == "" {
		return s3check.Config{}, errors.New("backup_bucket: no backup repository is set up (System page)")
	}
	rest, ok := strings.CutPrefix(repo, "s3:")
	if !ok || !s3HasBucket(repo) {
		return s3check.Config{}, errors.New("backup_bucket: the backups are not in an S3 bucket")
	}
	if !strings.Contains(rest, "://") {
		rest = "https://" + strings.TrimPrefix(rest, "//")
	}
	u, err := url.Parse(rest)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return s3check.Config{}, errors.New("backup_bucket: the backups' bucket is not reached over https")
	}
	bucket, path, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
	if path == "zot" || strings.HasPrefix(path, "zot/") {
		return s3check.Config{}, errors.New("backup_bucket: the backups are under zot/ in their bucket, where the registry would keep its images")
	}
	c := s3check.Config{Endpoint: "https://" + u.Host, Bucket: bucket, Region: items["AWS_DEFAULT_REGION"],
		AccessKey: items["AWS_ACCESS_KEY_ID"], SecretKey: items["AWS_SECRET_ACCESS_KEY"]}
	host := strings.ToLower(u.Host)
	if m := awsHostRe.FindStringSubmatch(host); m != nil {
		c.Endpoint = ""
		if c.Region == "" {
			c.Region = m[1]
		}
	} else if c.Region == "" {
		if m := s3HostRegionRe.FindStringSubmatch(host); m != nil {
			c.Region = m[1]
		} else if strings.HasSuffix(host, ".r2.cloudflarestorage.com") {
			c.Region = "auto"
		}
	}
	if c.AccessKey == "" || c.SecretKey == "" {
		return s3check.Config{}, errors.New("backup_bucket: the backup repository has no S3 keys")
	}
	if err := validStorage(c); err != nil {
		return s3check.Config{}, fmt.Errorf("backup_bucket: %w", err)
	}
	return c, nil
}

func (s *Server) backupBucket() (s3check.Config, error) {
	items, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		return s3check.Config{}, err
	}
	return backupBucket(items)
}

// registryStorage are the registry's stored S3 settings.
func registryStorage(items map[string]string) s3check.Config {
	return s3check.Config{Endpoint: items["REGISTRY_STORAGE_S3_REGIONENDPOINT"], Region: items["REGISTRY_STORAGE_S3_REGION"], Bucket: items["REGISTRY_STORAGE_S3_BUCKET"],
		AccessKey: items["REGISTRY_STORAGE_S3_ACCESSKEY"], SecretKey: items["REGISTRY_STORAGE_S3_SECRETKEY"]}
}

func registryStorageItems(c s3check.Config) map[string]string {
	return map[string]string{
		"REGISTRY_STORAGE_S3_BUCKET": c.Bucket, "REGISTRY_STORAGE_S3_REGION": c.Region,
		"REGISTRY_STORAGE_S3_REGIONENDPOINT": c.Endpoint, "REGISTRY_STORAGE_S3_ACCESSKEY": c.AccessKey,
		"REGISTRY_STORAGE_S3_SECRETKEY": c.SecretKey,
	}
}

// syncRegistryBucket gives the registry the keys the backups have now. The
// warning says what an admin should know (""). Writing the variable
// restarts the registry (restart.env in its job), so only changes are
// written, and only keys that work.
func (s *Server) syncRegistryBucket(ctx context.Context) (warning string, err error) {
	m, err := s.managedRegistry()
	if err != nil || m == nil || !m.BackupBucket {
		return "", err
	}
	items, err := s.registryItems()
	if err != nil {
		return "", err
	}
	vars, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		return "", err
	}
	have := registryStorage(items)
	want, berr := backupBucket(vars)
	if berr != nil || want.Bucket != have.Bucket || want.Endpoint != have.Endpoint {
		cur, err := s.managedRegistry()
		if err != nil || cur == nil {
			return "", err
		}
		cur.BackupBucket = false
		if err := s.putManagedRecord(cur); err != nil {
			return "", err
		}
		slog.Warn("registry: the backups left the bucket they shared; it keeps its images there", "bucket", have.Bucket)
		return "the build registry keeps its images in the bucket " + have.Bucket + " with the keys it has; change that in its settings (Components page)", nil
	}
	if want == have {
		return "", nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.checkBucket(cctx, want); err != nil {
		return "the build registry shares this bucket and keeps its old keys: with the new ones it cannot write there (" + err.Error() + "); flotila tries again every minute", nil
	}
	set, drop := registryStorageItems(want), []string{}
	for k, v := range set {
		if v == "" {
			delete(set, k)
			drop = append(drop, k)
		}
	}
	if err := s.store.PatchVarItems("default", registryVarPath, set, drop, false); err != nil {
		return "", err
	}
	slog.Info("registry: follows the backups' new S3 keys", "bucket", want.Bucket)
	return "", nil
}

// checkBucket: the registry's part of the bucket takes writes.
func (s *Server) checkBucket(ctx context.Context, c s3check.Config) error {
	if s.bucketProbe != nil { // tests
		return s.bucketProbe(c)
	}
	return s3check.Check(ctx, c, "zot/", nil)
}

// sharedBucketTodo: images and backups in one bucket with one key, and no
// second copy of the backups anywhere.
func (s *Server) sharedBucketTodo() []todoItem {
	m, err := s.managedRegistry()
	if err != nil || m == nil || !m.BackupBucket {
		return nil
	}
	if keys, err := s.copyKeys(); err != nil || keys != nil {
		return nil
	}
	if b, err := s.scheduledBackups(); err != nil || len(b) == 0 {
		return nil
	}
	return []todoItem{{ID: "health/shared_bucket", Kind: "health", Level: "info", Title: "Keep a second copy of the backups in another bucket",
		Detail: "Backups and build images share one bucket and its key; a copy elsewhere survives losing it.",
		Link:   "#/system", Button: "Set up", Docs: "/guide/database-backups#backup-retention-and-a-second-repository"}}
}
