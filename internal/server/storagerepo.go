package server

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// The backup of shared storage in the cluster's backup repository: beside
// restic's files in the same bucket, with the same keys. The record keeps
// copies of both, which the sync loop brings in line when an admin changes
// the repository.

// storageRepoView says whether the repository can hold the backup.
type storageRepoView struct {
	Endpoint string `json:"endpoint,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
	Reason   string `json:"reason,omitempty"` // why it cannot
}

// parseS3Repo splits restic's s3: address; without a scheme it is https.
func parseS3Repo(repo string) (endpoint, bucket string, ok bool) {
	rest, ok := strings.CutPrefix(repo, "s3:")
	if !ok {
		return "", "", false
	}
	scheme := "https"
	if a, b, has := strings.Cut(rest, "://"); has {
		scheme, rest = a, b
	}
	host, path, _ := strings.Cut(strings.TrimPrefix(rest, "//"), "/")
	bucket, _, _ = strings.Cut(strings.Trim(path, "/"), "/")
	return scheme + "://" + host, bucket, host != "" && bucket != ""
}

func (s *Server) storageRepository() (endpoint, region, bucket, access, secret string, err error) {
	v, err := s.store.GetVar(render.SystemNamespace, primaryVar)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("the backup repository: %w", err)
	}
	repo := v["RESTIC_REPOSITORY"]
	if repo == "" {
		return "", "", "", "", "", errors.New("the cluster has no backup repository yet (System page)")
	}
	endpoint, bucket, ok := parseS3Repo(repo)
	access, secret = v["AWS_ACCESS_KEY_ID"], v["AWS_SECRET_ACCESS_KEY"]
	switch {
	case !ok:
		err = errors.New("the cluster's backup repository is not an S3 bucket")
	case !strings.HasPrefix(endpoint, "https://"):
		err = errors.New("the cluster's backup repository is not on https")
	case access == "" || secret == "":
		err = errors.New("the cluster's backup repository has no S3 keys")
	}
	return endpoint, v["AWS_DEFAULT_REGION"], bucket, access, secret, err
}

func (s *Server) storageRepoView() *storageRepoView {
	endpoint, _, bucket, _, _, err := s.storageRepository()
	if err != nil {
		return &storageRepoView{Reason: err.Error()}
	}
	return &storageRepoView{Endpoint: endpoint, Bucket: bucket}
}

func (s *Server) fillStorageRepository(b *storageBackupBody) error {
	if b.Endpoint != "" || b.Region != "" || b.Bucket != "" || b.AccessKey != "" || b.SecretKey != "" {
		return errors.New("repository: the endpoint, region, bucket and keys are the backup repository's; leave them out")
	}
	var err error
	b.Endpoint, b.Region, b.Bucket, b.AccessKey, b.SecretKey, err = s.storageRepository()
	return err
}

// followStorageRepository takes over a changed address or key of the
// repository.
func (s *Server) followStorageRepository(rec *store.SharedStorage) (bool, error) {
	if rec.Backup == nil || !rec.Backup.Repository || rec.Restoring() {
		return false, nil
	}
	b := &storageBackupBody{Repository: true, Path: rec.Backup.Path}
	if err := s.fillStorageRepository(b); err != nil {
		return false, err
	}
	next := *rec
	if err := storageBackup(&next, rec, &sharedStorageBody{Backup: b}); err != nil {
		return false, err
	}
	if *next.Backup == *rec.Backup && next.SharedStorageSecrets == rec.SharedStorageSecrets {
		return false, nil
	}
	if err := s.store.PutSharedStorage(&next); err != nil {
		return false, fmt.Errorf("the backup repository's new settings: %w", err)
	}
	slog.Info("shared storage: the backup follows the cluster's backup repository", "bucket", next.Backup.Bucket)
	return true, nil
}
