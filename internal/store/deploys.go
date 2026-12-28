package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Deploys: what each deploy of an app deployed, one variable per deploy
// (flotila/deploys/<app>/<seq>), so the UI can show what changed
// between two deploys. Env values are kept only as hashes (changed or
// not), never as values.

const (
	deployPrefix  = "flotila/deploys/"
	commitsPrefix = "flotila/deploy-commits/"
	DeploysKeep   = 30
)

// Deploy is one deploy of an app.
type Deploy struct {
	Seq        int       `json:"seq"`
	Time       time.Time `json:"time"`
	JobVersion uint64    `json:"job_version"`
	Image      string    `json:"image"`
	Build      string    `json:"build,omitempty"`
	Commit     string    `json:"commit,omitempty"` // the git commit the image was built from
	// By: who saved the change that deployed it (empty: a build, a
	// schedule or other background work).
	By string `json:"by,omitempty"`
	// Spec is the app record as deployed, env values replaced by hashes
	// (server side only).
	Spec json.RawMessage `json:"-"`
}

func deployPath(app string, seq int) string {
	return fmt.Sprintf("%s%s/%06d", deployPrefix, app, seq)
}

// Deploys lists an app's deploys, oldest first.
func (s *Store) Deploys(app string) ([]*Deploy, error) {
	metas, _, err := s.c.Variables().PrefixList(deployPrefix+app+"/", &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Deploy{}
	for _, m := range metas {
		if _, err := strconv.Atoi(strings.TrimPrefix(m.Path, deployPrefix+app+"/")); err != nil {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var r Deploy
		if json.Unmarshal([]byte(v.Items["deploy"]), &r) != nil {
			continue
		}
		r.Spec = json.RawMessage(v.Items["spec"])
		if s.image != nil {
			r.Image = s.image(r.Image)
		}
		out = append(out, &r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// AddDeploy stores r as the next deploy (its Seq is set) and drops the
// oldest beyond DeploysKeep.
func (s *Store) AddDeploy(app string, r *Deploy) error {
	rs, err := s.Deploys(app)
	if err != nil {
		return err
	}
	next := 1
	if len(rs) > 0 {
		next = rs[len(rs)-1].Seq + 1
	}
	for try := range 3 {
		r.Seq = next + try
		b, _ := json.Marshal(r)
		err = s.checkedPut(&api.Variable{Path: deployPath(app, r.Seq), Items: api.VariableItems{"deploy": string(b), "spec": string(r.Spec)}})
		if err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	for i := 0; i < len(rs)+1-DeploysKeep; i++ {
		s.c.Variables().Delete(deployPath(app, rs[i].Seq), nil)
		s.DeleteComments(CommentPath("deploy", app, strconv.Itoa(rs[i].Seq))) // its comment thread (comments.go)
		s.c.Variables().Delete(releaseNotePath(app, rs[i].Seq), nil)
	}
	return nil
}

// DeleteDeploys removes an app's deploy records (the app is deleted).
func (s *Store) DeleteDeploys(app string) {
	if rs, err := s.Deploys(app); err == nil {
		for _, r := range rs {
			s.c.Variables().Delete(deployPath(app, r.Seq), nil)
			s.c.Variables().Delete(releaseNotePath(app, r.Seq), nil)
		}
	}
	s.c.Variables().Delete(commitsPrefix+app, nil)
	s.deleteAppComments(app) // comments on its deploys and builds (comments.go)
	// Release notes of deploys no longer listed (a write that raced a prune).
	if metas, _, err := s.c.Variables().PrefixList(releaseNotesPrefix+app+"/", nil); err == nil {
		for _, m := range metas {
			s.c.Variables().Delete(m.Path, nil)
		}
	}
}

// NoteImageCommit remembers the commit an image was built from (the
// build log's "flotila: commit <sha>"), for the deploy record.
func (s *Store) NoteImageCommit(app, image, sha string, now time.Time) error {
	path := commitsPrefix + app
	items, err := s.GetVar("default", path)
	if err != nil {
		return err
	}
	if items == nil {
		items = map[string]string{}
	}
	items[image] = sha + " " + strconv.FormatInt(now.Unix(), 10)
	for len(items) > DeploysKeep {
		oldest, ot := "", int64(1<<62)
		for k, v := range items {
			_, t, _ := strings.Cut(v, " ")
			if n, _ := strconv.ParseInt(t, 10, 64); n < ot {
				oldest, ot = k, n
			}
		}
		delete(items, oldest)
	}
	return s.PutVar("default", path, items)
}

// ImageCommit is the commit NoteImageCommit recorded for image ("").
func (s *Store) ImageCommit(app, image string) string {
	items, err := s.GetVar("default", commitsPrefix+app)
	if err != nil || items == nil {
		return ""
	}
	if s.image != nil && items[image] == "" { // noted under the registry's earlier host
		for k, v := range items {
			if s.image(k) == image {
				items[image] = v
			}
		}
	}
	sha, _, _ := strings.Cut(items[image], " ")
	return sha
}
