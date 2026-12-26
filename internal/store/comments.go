package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Comments: a thread of Markdown comments on a deploy record, an approval
// request, a build or an incident (server/comments.go). A thread is
// flotila/comments/<kind>/<target>/p<n>: pages of CommentsPerPage comments
// each (comment n lives on page (n-1)/CommentsPerPage), so 200 comments of
// 2 KiB never share one variable (64 KiB): a text byte takes at most 6
// once the page's JSON (HTML not escaped) is encoded again as the
// variable's item (`<` as \u003c), 4 × 12 KiB and the rest stay under it. The target of a deploy is
// <app>/<seq>, of a build <app>/<build>, so an app's threads go with it
// (DeleteDeploys). A deleted comment stays as a stub: IDs never repeat
// and the 200 a thread holds count every comment written.

const (
	commentsPrefix = "flotila/comments/"
	// CommentsPerPage: comments in one variable.
	CommentsPerPage = 4
	// CommentsMax: comments a thread holds (deleted ones count).
	CommentsMax = 200
)

// CommentKinds are what a thread may be about.
var CommentKinds = []string{"deploy", "approval", "build", "incident"}

// commentPartRe: one part of a target (Nomad variable paths allow
// [a-zA-Z0-9-_~/], no dots).
var commentPartRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// Comment is one comment of a thread.
type Comment struct {
	ID       int       `json:"id"`
	By       string    `json:"by"`
	Time     time.Time `json:"time"`
	Edited   time.Time `json:"edited,omitzero"`
	Text     string    `json:"text"`
	Mentions []string  `json:"mentions,omitempty"` // users and teams named with @
	// Notified: every user told about it so far (an edit tells no one twice).
	Notified []string `json:"notified,omitempty"`
	// Deleted: removed by its author or an admin (text and mentions gone).
	Deleted   bool   `json:"deleted,omitempty"`
	DeletedBy string `json:"deleted_by,omitempty"`
}

// CommentPath is the thread's path for kind and the target's parts
// (deploy and build: app and seq/build), or "" when a part is not safe
// in a variable path or the path would be too long.
func CommentPath(kind string, parts ...string) string {
	if !slices.Contains(CommentKinds, kind) || len(parts) == 0 {
		return ""
	}
	for _, p := range parts {
		if !commentPartRe.MatchString(p) {
			return ""
		}
	}
	path := commentsPrefix + kind + "/" + strings.Join(parts, "/")
	// Room for "/p49" within Nomad's 128 characters.
	if len(path)+4 > 128 {
		return ""
	}
	return path
}

func commentPage(thread string, page int) string {
	return thread + "/p" + strconv.Itoa(page)
}

// CommentPageOf is the page comment id lives on.
func CommentPageOf(id int) int { return (id - 1) / CommentsPerPage }

// Comments reads a thread from the leader, oldest first (none: empty).
func (s *Store) Comments(thread string) ([]Comment, error) {
	metas, _, err := s.c.Variables().PrefixList(thread+"/", nil)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, m := range metas {
		rest := strings.TrimPrefix(m.Path, thread+"/p")
		if _, err := strconv.Atoi(rest); err == nil && rest != m.Path {
			paths = append(paths, m.Path)
		}
	}
	// Pages read eight at a time.
	pages := make([][]Comment, len(paths))
	errs := make([]error, len(paths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, p := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pages[i], _, errs[i] = s.commentPage(p)
		}()
	}
	wg.Wait()
	out := []Comment{}
	for i := range paths {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, pages[i]...)
	}
	slices.SortFunc(out, func(a, b Comment) int { return a.ID - b.ID })
	return out, nil
}

// LastComments reads the thread's last page from the leader: its number
// and comments (-1: no page yet).
func (s *Store) LastComments(thread string) (int, []Comment, error) {
	metas, _, err := s.c.Variables().PrefixList(thread+"/", nil)
	if err != nil {
		return 0, nil, err
	}
	last := -1
	for _, m := range metas {
		if n, err := strconv.Atoi(strings.TrimPrefix(m.Path, thread+"/p")); err == nil && strings.HasPrefix(m.Path, thread+"/p") && n > last {
			last = n
		}
	}
	if last < 0 {
		return -1, nil, nil
	}
	cs, _, err := s.commentPage(commentPage(thread, last))
	return last, cs, err
}

func (s *Store) commentPage(path string) ([]Comment, uint64, error) {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil || v == nil {
		return nil, 0, err
	}
	var cs []Comment
	if err := json.Unmarshal([]byte(v.Items["comments"]), &cs); err != nil {
		return nil, 0, err
	}
	return cs, v.ModifyIndex, nil
}

// UpdateCommentPage applies fn to one page of a thread and writes it
// check-and-set (ErrChanged: written meanwhile, read it again).
func (s *Store) UpdateCommentPage(thread string, page int, fn func([]Comment) ([]Comment, error)) error {
	path := commentPage(thread, page)
	cs, idx, err := s.commentPage(path)
	if err != nil {
		return err
	}
	cs, err = fn(cs)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // the item is escaped again by Nomad's encoding
	if err := enc.Encode(cs); err != nil {
		return err
	}
	err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"comments": strings.TrimSpace(buf.String())}})
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrChanged
	}
	return err
}

// DeleteComments removes every thread under prefix (a thread, or all of
// an app's deploys or builds: flotila/comments/deploy/<app>).
func (s *Store) DeleteComments(prefix string) {
	if prefix == "" {
		return
	}
	metas, _, err := s.c.Variables().PrefixList(prefix+"/", nil)
	if err != nil {
		return
	}
	for _, m := range metas {
		s.c.Variables().Delete(m.Path, nil)
	}
}

// deleteAppComments removes the threads on an app's deploys and builds.
func (s *Store) deleteAppComments(app string) {
	for _, kind := range []string{"deploy", "build"} {
		if commentPartRe.MatchString(app) {
			s.DeleteComments(commentsPrefix + kind + "/" + app)
		}
	}
}
