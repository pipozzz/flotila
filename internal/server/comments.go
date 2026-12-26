package server

// Comments (store/comments.go): a thread of Markdown comments on a deploy
// record, an approval request, a build or an incident, so why something
// was deployed or rejected stays next to it. Who may see the target's
// project reads and writes the thread (need() resolves the project from
// the target, targetProject); authors edit and delete their own, the
// project's admins delete any. @user and @team mentions notify the named
// users who may see the project, through their personal notification
// preferences (event comment_mention, by email unless they subscribe to
// it with other contact methods); every comment is a comment_added event.
//
// Incidents keep their timeline notes (POST .../incidents/{id}/notes):
// an incident's thread lists them as read-only entries (source
// "timeline") beside the comments, so the incident page shows one thread.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	commentMaxBytes = 2 << 10
	// commentMentionsMax: names one comment may mention; commentNotifyMax:
	// users told about one comment (teams expanded).
	commentMentionsMax = 20
	commentNotifyMax   = 100
	commentSnippet     = 300
)

// mentionRe: @name after the start, a space or punctuation (not inside
// an email address or a path); names as users and teams have them.
var mentionRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_@./-])@([a-z][a-z0-9-]{1,30})`)

// commentMentions: the distinct names text mentions, in order.
func commentMentions(text string) []string {
	var out []string
	for _, m := range mentionRe.FindAllStringSubmatch(text, -1) {
		n := strings.TrimRight(m[1], "-")
		if len(n) >= 2 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// validComment normalizes a comment's text (CRLF to LF, outer space
// trimmed) and checks it: UTF-8, no control characters but newlines and
// tabs, 1 byte to 2 KiB, at most commentMentionsMax mentions.
func validComment(text string) (string, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if !utf8.ValidString(text) {
		return "", errors.New("text: not valid UTF-8")
	}
	if text == "" {
		return "", errors.New("text: empty")
	}
	if len(text) > commentMaxBytes {
		return "", fmt.Errorf("text: at most %d KiB (%d bytes)", commentMaxBytes>>10, len(text))
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", fmt.Errorf("text: control character %U", r)
		}
	}
	if len(commentMentions(text)) > commentMentionsMax {
		return "", fmt.Errorf("text: at most %d mentions", commentMentionsMax)
	}
	return text, nil
}

// commentTarget is what a thread is about.
type commentTarget struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"` // deploy: <app>:<seq>, build: <app>:<build>
	Project string `json:"project"`
	Label   string `json:"label"` // "deploy #12 of shop/prod/web"
	Link    string `json:"link"`  // the UI page (#/...)
	App     string `json:"app,omitempty"`
	path    string
}

var errNoTarget = errors.New("no such target")

// parseCommentTarget checks kind and id and gives the thread's path.
func parseCommentTarget(kind, id string) (*commentTarget, error) {
	t := &commentTarget{Kind: kind, ID: id}
	switch kind {
	case "deploy", "build":
		a, rest, ok := strings.Cut(id, ":")
		if !ok {
			return nil, fmt.Errorf("id: <app>:<%s>", map[string]string{"deploy": "seq", "build": "build"}[kind])
		}
		if kind == "deploy" {
			if n, err := strconv.Atoi(rest); err != nil || n < 1 || strconv.Itoa(n) != rest {
				return nil, errors.New("id: <app>:<seq>, seq a deploy's number")
			}
		}
		t.App, t.path = a, store.CommentPath(kind, a, rest)
	case "approval", "incident":
		t.path = store.CommentPath(kind, id)
	default:
		return nil, fmt.Errorf("kind: one of %s", strings.Join(store.CommentKinds, ", "))
	}
	if t.path == "" {
		return nil, errors.New("id: letters, digits, - and _ only, not too long")
	}
	return t, nil
}

// resolveCommentTarget fills the target's project, label and link from
// its record (errNoTarget: none). exists: the deploy record or build must
// exist too (new comments), else the app is enough (a thread outlives a
// pruned record until the app goes).
func (s *Server) resolveCommentTarget(t *commentTarget, exists bool) error {
	switch t.Kind {
	case "deploy", "build":
		a, err := s.store.Get(t.App)
		if errors.Is(err, store.ErrNotFound) {
			return errNoTarget
		} else if err != nil {
			return err
		}
		_, rest, _ := strings.Cut(t.ID, ":")
		if src := a.FollowsApp(); t.Kind == "build" && src != "" {
			// A follower deploys its source's builds: one thread, the source's.
			if p := store.CommentPath("build", src, rest); p != "" {
				if sa, err := s.store.Get(src); err == nil {
					t.App, t.ID, t.path, a = src, src+":"+rest, p, sa
				}
			}
		}
		name := strings.ReplaceAll(t.App, app.Sep, "/")
		t.Project = a.Project
		if t.Kind == "deploy" {
			t.Label, t.Link = "deploy #"+rest+" of "+name, "#/apps/"+t.App+"/deploys"
			if exists {
				rs, err := s.store.Deploys(t.App)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(rs, func(r *store.Deploy) bool { return strconv.Itoa(r.Seq) == rest }) {
					return errNoTarget
				}
			}
		} else {
			t.Label, t.Link = "build "+rest+" of "+name, "#/apps/"+t.App+"/builds"
			if exists {
				bs, err := s.builds(t.App)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(bs, func(b buildView) bool { return b.ID == rest }) {
					return errNoTarget
				}
			}
		}
	case "approval":
		a, _, err := s.store.GetApproval(t.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errNoTarget
		} else if err != nil {
			return err
		}
		t.Project, t.Link = a.Project, "#/approvals"
		t.Label = "approval " + t.ID + " (" + cmpOr(a.Summary, a.Action+" "+a.Target) + ")"
	case "incident":
		in, err := s.store.GetOncallIncident(t.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errNoTarget
		} else if err != nil {
			return err
		}
		t.Project, t.Link = in.Project, "#/incidents/"+t.ID
		t.Label = "incident " + t.ID
		if in.Name != "" {
			t.Label += " (" + strings.ReplaceAll(in.Name, app.Sep, "/") + ")"
		}
	}
	return nil
}

// commentProject is need()'s project of a comments route (targetProject).
// A target that cannot be read counts as the project its ID names
// (<project>--…), so a missing one is refused like an existing one and the
// project's lockdown and archive still apply.
func (s *Server) commentProject(r *http.Request) (string, bool) {
	t, err := parseCommentTarget(r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		return "", false
	}
	if s.resolveCommentTarget(t, false) == nil {
		return t.Project, true
	}
	id := t.App
	if id == "" && t.Kind == "incident" {
		id = t.ID
	}
	if p, _, ok := strings.Cut(id, app.Sep); ok && p != "" {
		return p, true
	}
	return "", false
}

// loadCommentTarget reads the route's target and checks the caller sees
// its project (404 otherwise, as for a missing one).
func (s *Server) loadCommentTarget(w http.ResponseWriter, r *http.Request, exists bool) (*commentTarget, bool) {
	t, err := parseCommentTarget(r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		httpErr(w, 422, err)
		return nil, false
	}
	err = s.resolveCommentTarget(t, exists)
	id := who(r)
	if errors.Is(err, errNoTarget) || err == nil && (!id.sees(t.Project) || t.Project == "" && !id.clusterAdmin()) {
		httpErr(w, 404, fmt.Errorf("no %s %s", t.Kind, t.ID))
		return nil, false
	} else if err != nil {
		httpErr(w, 502, err)
		return nil, false
	}
	return t, true
}

// commentView is a comment as the API shows it.
type commentView struct {
	store.Comment
	// Source "timeline": an incident's timeline note (read-only).
	Source    string `json:"source,omitempty"`
	CanEdit   bool   `json:"can_edit,omitempty"`
	CanDelete bool   `json:"can_delete,omitempty"`
}

type threadView struct {
	commentTarget
	Comments []commentView `json:"comments"`
	Count    int           `json:"count"` // comments written (deleted ones count)
	Max      int           `json:"max"`
}

func canDeleteComment(id identity, project string, c store.Comment) bool {
	return !c.Deleted && (c.By == id.Name || id.roleIn(project).Allows(auth.Admin))
}

func (s *Server) threadOf(r *http.Request, t *commentTarget) (*threadView, error) {
	cs, err := s.store.Comments(t.path)
	if err != nil {
		return nil, err
	}
	id := who(r)
	v := &threadView{commentTarget: *t, Comments: []commentView{}, Max: store.CommentsMax}
	for _, c := range cs {
		v.Count = max(v.Count, c.ID)
		c.Notified = nil // who was told: kept for edits, not shown
		v.Comments = append(v.Comments, commentView{Comment: c, CanEdit: !c.Deleted && c.By == id.Name, CanDelete: canDeleteComment(id, t.Project, c)})
	}
	if t.Kind == "incident" {
		if in, err := s.store.GetOncallIncident(t.ID); err == nil {
			n := 0
			for _, e := range in.Log {
				if e.Kind == "note" {
					n++
					v.Comments = append(v.Comments, commentView{Comment: store.Comment{ID: -n, By: e.By, Time: e.Time, Text: e.Text}, Source: "timeline"})
				}
			}
		}
		slices.SortStableFunc(v.Comments, func(a, b commentView) int { return a.Time.Compare(b.Time) })
	}
	return v, nil
}

// GET /api/comments/{kind}/{id}: the thread, oldest first.
func (s *Server) listComments(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadCommentTarget(w, r, false)
	if !ok {
		return
	}
	v, err := s.threadOf(r, t)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

func readCommentBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	var b struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return "", false
	}
	text, err := validComment(b.Text)
	if err != nil {
		httpErr(w, 422, err)
		return "", false
	}
	return text, true
}

// commentAuthor: the caller's name for a comment ("" for identities that
// are no user: deploy hooks, pipelines).
func commentAuthor(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := who(r)
	via, _, _ := strings.Cut(id.Via, "+")
	if id.Name == "" || (via != "session" && via != "token" && via != "ci" && via != "root" && via != "open") {
		httpErr(w, 422, errors.New("comments are written by users"))
		return "", false
	}
	return id.Name, true
}

// POST /api/comments/{kind}/{id} {"text"}: a new comment (201).
func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadCommentTarget(w, r, true)
	if !ok {
		return
	}
	by, ok := commentAuthor(w, r)
	if !ok {
		return
	}
	text, ok := readCommentBody(w, r)
	if !ok {
		return
	}
	var c store.Comment
	for try := 0; ; try++ {
		last, cs, err := s.store.LastComments(t.path)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		next := 1
		if len(cs) > 0 {
			next = slices.MaxFunc(cs, func(a, b store.Comment) int { return a.ID - b.ID }).ID + 1
		} else if last >= 0 {
			next = (last+1)*store.CommentsPerPage + 1 // an empty page (not written by flotila)
		}
		if next > store.CommentsMax {
			httpErr(w, 409, fmt.Errorf("this thread is full (%d comments)", store.CommentsMax))
			return
		}
		c = store.Comment{ID: next, By: by, Time: time.Now().UTC(), Text: text, Mentions: commentMentions(text)}
		err = s.store.UpdateCommentPage(t.path, store.CommentPageOf(next), func(page []store.Comment) ([]store.Comment, error) {
			if slices.ContainsFunc(page, func(x store.Comment) bool { return x.ID >= next }) {
				return nil, store.ErrChanged
			}
			return append(page, c), nil
		})
		if err == nil {
			break
		}
		if !errors.Is(err, store.ErrChanged) {
			httpErr(w, 502, err)
			return
		}
		if try == 4 {
			httpErr(w, 409, errors.New("the thread keeps changing; try again"))
			return
		}
	}
	addAuditNote(r, fmt.Sprintf("comment %d on %s %s", c.ID, t.Kind, t.ID))
	s.emit(store.Event{Time: c.Time, Type: "comment_added", Project: t.Project, Name: t.Kind + "/" + t.ID, User: by,
		Detail: fmt.Sprintf("%s commented on %s: %s", by, t.Label, truncate(oneLine(text), commentSnippet))})
	if told := s.notifyMentions(t, c, nil); len(told) > 0 {
		s.noteNotified(t, c.ID, told)
	}
	writeJSONCode(w, http.StatusCreated, commentView{Comment: c, CanEdit: true, CanDelete: true})
}

// changeComment applies fn to comment {comment} of the route's thread.
func (s *Server) changeComment(w http.ResponseWriter, r *http.Request, fn func(id identity, t *commentTarget, c *store.Comment) (int, error)) (*commentTarget, *store.Comment, bool) {
	t, ok := s.loadCommentTarget(w, r, false)
	if !ok {
		return nil, nil, false
	}
	cid, err := strconv.Atoi(r.PathValue("comment"))
	if err != nil || cid < 1 || cid > store.CommentsMax {
		httpErr(w, 404, errors.New("no such comment"))
		return nil, nil, false
	}
	id := who(r)
	var out store.Comment
	for try := 0; ; try++ {
		code := 0
		err := s.store.UpdateCommentPage(t.path, store.CommentPageOf(cid), func(page []store.Comment) ([]store.Comment, error) {
			i := slices.IndexFunc(page, func(x store.Comment) bool { return x.ID == cid })
			if i < 0 || page[i].Deleted {
				code = 404
				return nil, errors.New("no such comment")
			}
			c, ferr := fn(id, t, &page[i])
			if ferr != nil {
				code = c
				return nil, ferr
			}
			out = page[i]
			return page, nil
		})
		if err == nil {
			break
		}
		if code == 0 && errors.Is(err, store.ErrChanged) && try < 4 {
			continue
		}
		httpErr(w, cmp.Or(code, 409), err)
		return nil, nil, false
	}
	return t, &out, true
}

// PATCH /api/comments/{kind}/{id}/{comment} {"text"}: the author edits
// their comment; mentions it adds are notified.
func (s *Server) editComment(w http.ResponseWriter, r *http.Request) {
	text, ok := readCommentBody(w, r)
	if !ok {
		return
	}
	var before []string
	t, c, ok := s.changeComment(w, r, func(id identity, _ *commentTarget, c *store.Comment) (int, error) {
		if c.By != id.Name {
			return 403, errors.New("only its author edits a comment")
		}
		before = append(slices.Clone(c.Mentions), c.Notified...)
		c.Text, c.Mentions, c.Edited = text, commentMentions(text), time.Now().UTC()
		return 0, nil
	})
	if !ok {
		return
	}
	addAuditNote(r, fmt.Sprintf("comment %d on %s %s edited", c.ID, t.Kind, t.ID))
	if told := s.notifyMentions(t, *c, before); len(told) > 0 {
		s.noteNotified(t, c.ID, told)
	}
	writeJSON(w, commentView{Comment: *c, CanEdit: true, CanDelete: true})
}

// DELETE /api/comments/{kind}/{id}/{comment}: its author or an admin of
// the project; a stub stays in its place.
func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	t, c, ok := s.changeComment(w, r, func(id identity, t *commentTarget, c *store.Comment) (int, error) {
		if !canDeleteComment(id, t.Project, *c) {
			return 403, errors.New("only its author or an admin of the project deletes a comment")
		}
		*c = store.Comment{ID: c.ID, By: c.By, Time: c.Time, Deleted: true, DeletedBy: id.Name}
		return 0, nil
	})
	if !ok {
		return
	}
	addAuditNote(r, fmt.Sprintf("comment %d on %s %s deleted", c.ID, t.Kind, t.ID))
	writeJSON(w, commentView{Comment: *c})
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// mentionedUsers: the enabled users c's mentions name (users, and the
// members of teams) who may see project, but the author and those in
// skip (mentioned before an edit).
func (s *Server) mentionedUsers(project string, c store.Comment, skip []string) []string {
	var names []string
	var teams []auth.Team
	teamsRead := false
	for _, m := range c.Mentions {
		if slices.Contains(skip, m) {
			continue
		}
		if _, err := s.store.GetUser(m); err == nil {
			names = append(names, m)
		}
		if !teamsRead {
			teams, _ = s.store.ListTeams()
			teamsRead = true
		}
		if i := slices.IndexFunc(teams, func(t auth.Team) bool { return t.Name == m }); i >= 0 {
			names = append(names, teams[i].Members...)
		}
	}
	var out []string
	for _, n := range names {
		if n == c.By || slices.Contains(out, n) || slices.Contains(skip, n) {
			continue
		}
		u, err := s.store.GetUser(n)
		if err != nil || u.Disabled || !s.identityFor(u, "notify", nil).sees(project) {
			continue // never tell someone who cannot see the project
		}
		if out = append(out, n); len(out) >= commentNotifyMax {
			break
		}
	}
	return out
}

// noteNotified adds users to the comment's Notified (best effort).
func (s *Server) noteNotified(t *commentTarget, id int, users []string) {
	for range 5 {
		err := s.store.UpdateCommentPage(t.path, store.CommentPageOf(id), func(page []store.Comment) ([]store.Comment, error) {
			if i := slices.IndexFunc(page, func(x store.Comment) bool { return x.ID == id }); i >= 0 {
				for _, u := range users {
					if !slices.Contains(page[i].Notified, u) {
						page[i].Notified = append(page[i].Notified, u)
					}
				}
			}
			return page, nil
		})
		if !errors.Is(err, store.ErrChanged) {
			return
		}
	}
}

// notifyMentions tells the users c mentions (but those in skip, names
// of users or teams) through their personal notification preferences and
// records a comment_mention event for each (their inbox); it returns who
// was told.
func (s *Server) notifyMentions(t *commentTarget, c store.Comment, skip []string) []string {
	users := s.mentionedUsers(t.Project, c, skip)
	if len(users) == 0 {
		return nil
	}
	now := time.Now().UTC()
	detail := fmt.Sprintf("%s mentioned you on %s: %s", c.By, t.Label, truncate(oneLine(c.Text), commentSnippet))
	var evs []event
	for _, u := range users {
		s.emit(store.Event{Time: now, Type: "comment_mention", Project: t.Project, Name: t.Kind + "/" + t.ID, User: u, Detail: detail})
		evs = append(evs, event{Key: fmt.Sprintf("comment/%s/%s/%d/%s", t.Kind, t.ID, c.ID, u), Event: "comment_mention",
			Name: t.Label, Project: t.Project, Detail: detail, Time: now, owner: u, link: t.Link})
	}
	go func() {
		chans, err := s.store.ListChannels()
		if err != nil {
			slog.Warn("comments: channels for mentions", "err", err)
			return
		}
		pr := &prefRun{s: s, now: now, chans: chans, deployBy: map[string]string{}}
		for _, e := range evs {
			s.notifyUser(pr, e.owner, []event{e})
		}
	}()
	return users
}

// commentLink is the UI page of a comment event's target (Name
// <kind>/<id>).
func commentLink(name string) string {
	kind, id, _ := strings.Cut(name, "/")
	t, err := parseCommentTarget(kind, id)
	if err != nil {
		return ""
	}
	switch kind {
	case "deploy":
		return "#/apps/" + t.App + "/deploys"
	case "build":
		return "#/apps/" + t.App + "/builds"
	case "approval":
		return "#/approvals"
	}
	return "#/incidents/" + id
}
