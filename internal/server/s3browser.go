package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/s3client"
)

// S3 storage browser: the buckets and objects of an s3 service (Garage),
// read and written by the control plane with the service's own key at
// the primary's host port, the address `flotila proxy` dials. Listing,
// downloads, uploads and deletes need the deployer role; writes are in
// the audit log with the bucket and key.

const (
	s3UploadMax   = 5 << 30 // S3's limit for one PUT
	s3UsageMax    = 100_000 // objects summed by the usage endpoint
	s3DeleteMax   = 10_000  // objects removed by one prefix delete
	s3ListTimeout = 60 * time.Second
)

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// s3Target is the client for the s3 service {name} and the request's
// bucket (?bucket=, default the service's own bucket).
func (s *Server) s3Target(w http.ResponseWriter, r *http.Request) (*s3client.Client, string, bool) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return nil, "", false
	}
	if d.Kind != "s3" {
		httpErr(w, 422, fmt.Errorf("the storage browser is for s3 services, not %s", d.Kind))
		return nil, "", false
	}
	bucket := r.URL.Query().Get("bucket")
	if bucket == "" {
		bucket = d.Name
	}
	if !bucketName.MatchString(bucket) {
		httpErr(w, 422, fmt.Errorf("bucket %q: not a bucket name", bucket))
		return nil, "", false
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, errors.New("the storage is not running"))
		return nil, "", false
	}
	addr := portAddr(al, "db")
	if addr == "" {
		httpErr(w, 409, errors.New("the storage has no address yet"))
		return nil, "", false
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return nil, "", false
	}
	id, secret := app.S3Key(pw)
	return &s3client.Client{Endpoint: "http://" + addr, Region: app.S3Region, AccessKey: id, SecretKey: secret}, bucket, true
}

// s3Err answers an S3 error: missing keys and buckets as 404, the rest
// as 502 with the storage's message.
func s3Err(w http.ResponseWriter, err error) {
	var e *s3client.Error
	if errors.As(err, &e) && (e.Status == 404 || e.Code == "NoSuchKey" || e.Code == "NoSuchBucket") {
		httpErr(w, 404, err)
		return
	}
	httpErr(w, 502, err)
}

// objectKey is ?key=, which must be a usable S3 key.
func objectKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	k := r.URL.Query().Get("key")
	if k == "" || len(k) > 1024 || !utf8.ValidString(k) {
		httpErr(w, 422, errors.New("key: 1-1024 bytes of UTF-8"))
		return "", false
	}
	return k, true
}

func (s *Server) listBuckets(w http.ResponseWriter, r *http.Request) {
	c, own, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s3ListTimeout)
	defer cancel()
	bs, err := c.Buckets(ctx)
	if err != nil {
		s3Err(w, err)
		return
	}
	writeJSON(w, map[string]any{"buckets": bs, "default": own})
}

// listObjects is one level under ?prefix= (folders as prefixes), a page
// of up to 1000 objects; ?token= continues.
func (s *Server) listObjects(w http.ResponseWriter, r *http.Request) {
	c, bucket, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), s3ListTimeout)
	defer cancel()
	l, err := c.List(ctx, bucket, q.Get("prefix"), "/", q.Get("token"), 1000)
	if err != nil {
		s3Err(w, err)
		return
	}
	writeJSON(w, map[string]any{"bucket": bucket, "prefix": q.Get("prefix"), "prefixes": l.Prefixes,
		"objects": l.Objects, "next_token": l.NextToken})
}

// objectsUsage sums the objects under ?prefix= (every level), up to
// s3UsageMax objects.
func (s *Server) objectsUsage(w http.ResponseWriter, r *http.Request) {
	c, bucket, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	prefix := r.URL.Query().Get("prefix")
	ctx, cancel := context.WithTimeout(r.Context(), s3ListTimeout)
	defer cancel()
	var n, size int64
	token := ""
	for {
		l, err := c.List(ctx, bucket, prefix, "", token, 1000)
		if err != nil {
			s3Err(w, err)
			return
		}
		for _, o := range l.Objects {
			n++
			size += o.Size
		}
		token = l.NextToken
		if token == "" || n >= s3UsageMax {
			break
		}
	}
	writeJSON(w, map[string]any{"bucket": bucket, "prefix": prefix, "objects": n, "bytes": size, "complete": token == ""})
}

func (s *Server) getObject(w http.ResponseWriter, r *http.Request) {
	c, bucket, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	key, ok := objectKey(w, r)
	if !ok {
		return
	}
	res, err := c.Get(r.Context(), bucket, key)
	if err != nil {
		s3Err(w, err)
		return
	}
	defer res.Body.Close()
	ct := res.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	if res.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(w, res.Body)
}

// putObject streams the request body (Content-Length required, at most
// 5 GiB) into ?key=.
func (s *Server) putObject(w http.ResponseWriter, r *http.Request) {
	c, bucket, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	key, ok := objectKey(w, r)
	if !ok {
		return
	}
	if r.ContentLength < 0 {
		httpErr(w, 411, errors.New("an upload needs a Content-Length"))
		return
	}
	if r.ContentLength > s3UploadMax {
		httpErr(w, 413, errors.New("an upload is at most 5 GiB"))
		return
	}
	addAuditNote(r, fmt.Sprintf("upload %s/%s (%d bytes)", bucket, key, r.ContentLength))
	ct := r.Header.Get("Content-Type")
	if ct == "" || ct == "application/json" {
		ct = mime.TypeByExtension(path.Ext(key))
	}
	if err := c.Put(r.Context(), bucket, key, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength, ct); err != nil {
		s3Err(w, err)
		return
	}
	writeJSON(w, map[string]any{"bucket": bucket, "key": key, "size": r.ContentLength})
}

// deleteObject removes ?key=, or every object under ?prefix= (a folder,
// at most s3DeleteMax per request: "more" says to call again).
func (s *Server) deleteObject(w http.ResponseWriter, r *http.Request) {
	c, bucket, ok := s.s3Target(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if prefix := q.Get("prefix"); prefix != "" && q.Get("key") == "" {
		addAuditNote(r, fmt.Sprintf("delete %s/%s*", bucket, prefix))
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		n := 0
		for n < s3DeleteMax {
			l, err := c.List(ctx, bucket, prefix, "", "", 1000)
			if err != nil {
				s3Err(w, err)
				return
			}
			if len(l.Objects) == 0 {
				break
			}
			for _, o := range l.Objects {
				if err := c.Delete(ctx, bucket, o.Key); err != nil {
					s3Err(w, err)
					return
				}
				n++
			}
		}
		writeJSON(w, map[string]any{"deleted": n, "more": n >= s3DeleteMax})
		return
	}
	key, ok := objectKey(w, r)
	if !ok {
		return
	}
	addAuditNote(r, fmt.Sprintf("delete %s/%s", bucket, key))
	if err := c.Delete(r.Context(), bucket, key); err != nil {
		s3Err(w, err)
		return
	}
	writeJSON(w, map[string]any{"deleted": 1})
}
