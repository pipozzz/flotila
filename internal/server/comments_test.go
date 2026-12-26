package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCommentMentions(t *testing.T) {
	got := commentMentions("@ann see a@b.com, path/@x and (@ops-team) @ann again @bob- @z\n@carl")
	if fmt.Sprint(got) != "[ann ops-team bob carl]" {
		t.Fatal(got)
	}
	if _, err := validComment("  \r\n "); err == nil {
		t.Fatal("empty accepted")
	}
	if s, err := validComment(" **ok**\r\nline "); err != nil || s != "**ok**\nline" {
		t.Fatalf("%q %v", s, err)
	}
	for _, bad := range []string{strings.Repeat("x", 2<<10+1), "a\x00b", string([]byte{0xff}), strings.Repeat("@user-a ", 1) + func() string {
		var b strings.Builder
		for i := range 21 {
			fmt.Fprintf(&b, " @u%c%c", 'a'+i%26, 'a'+i/26)
		}
		return b.String()
	}()} {
		if _, err := validComment(bad); err == nil {
			t.Errorf("%.30q accepted", bad)
		}
	}
}

func TestParseCommentTarget(t *testing.T) {
	ok := map[string]string{
		"deploy shop--prod--web:12": "flotila/comments/deploy/shop--prod--web/12",
		"build shop--prod--web:b1":  "flotila/comments/build/shop--prod--web/b1",
		"incident shop--inc-1":      "flotila/comments/incident/shop--inc-1",
		"approval ap-1":             "flotila/comments/approval/ap-1",
	}
	for in, want := range ok {
		k, id, _ := strings.Cut(in, " ")
		tg, err := parseCommentTarget(k, id)
		if err != nil || tg.path != want {
			t.Errorf("%s: %v %v", in, tg, err)
		}
	}
	for _, in := range []string{"deploy web", "deploy web:0", "deploy web:01", "deploy a.b:1", "build web:a.b", "incident ../x", "note x", "approval " + strings.Repeat("a", 120)} {
		k, id, _ := strings.Cut(in, " ")
		if _, err := parseCommentTarget(k, id); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
	if commentLink("deploy/shop--prod--web:3") != "#/apps/shop--prod--web/deploys" || commentLink("incident/shop--i") != "#/incidents/shop--i" || commentLink("x/y") != "" {
		t.Fatal("links")
	}
}

func commentCall(s *Server, h http.HandlerFunc, id identity, method, kind, tid, cid, body string) *httptest.ResponseRecorder {
	target := "/api/comments/" + kind + "/" + tid
	if cid != "" {
		target += "/" + cid
	}
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetPathValue("kind", kind)
	r.SetPathValue("id", tid)
	r.SetPathValue("comment", cid)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestCommentThreads(t *testing.T) {
	s, vars := setupNomad(t)
	st := s.store
	if err := st.Put(&app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "nginx"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddDeploy("shop--prod--web", &store.Deploy{Time: time.Now(), Image: "nginx"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.PutOncallIncident(&store.OncallIncident{ID: "shop--inc-1", Project: "shop", Started: now.Add(-time.Hour),
		Log: []store.OncallNote{{Time: now.Add(-30 * time.Minute), Kind: "note", By: "bob", Text: "looking"}, {Time: now, Kind: "ack", By: "bob"}}}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]identity{}
	for _, u := range []*auth.User{
		{Name: "ann", Role: auth.Viewer, Projects: []string{"shop"}},
		{Name: "bob", Role: auth.Deployer, Projects: []string{"shop"}},
		{Name: "eve", Role: auth.Viewer, Projects: []string{"blog"}},
		{Name: "adm", Role: auth.Admin},
	} {
		u.Created = now
		if err := st.PutUser(u); err != nil {
			t.Fatal(err)
		}
		ids[u.Name] = s.identityFor(u, "session", nil)
	}
	if err := st.UpdateTeams(func(m map[string]auth.Team) error {
		m["ops"] = auth.Team{Name: "ops", Members: []string{"bob", "eve"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dep := "shop--prod--web:1"

	w := commentCall(s, s.addComment, ids["ann"], "POST", "deploy", dep, "", `{"text":"why this? @bob @eve @ops @ann"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var c commentView
	json.Unmarshal(w.Body.Bytes(), &c)
	if c.ID != 1 || c.By != "ann" || fmt.Sprint(c.Mentions) != "[bob eve ops ann]" {
		t.Fatalf("%+v", c)
	}
	// Only bob is told: eve does not see shop, ann wrote it.
	if got := s.mentionedUsers("shop", c.Comment, nil); fmt.Sprint(got) != "[bob]" {
		t.Fatal(got)
	}
	if got := s.mentionedUsers("shop", c.Comment, []string{"bob", "ops"}); len(got) != 0 {
		t.Fatal(got)
	}
	// Who was told is kept: an edit that drops and re-adds a mention
	// tells nobody twice.
	if cs, _ := st.Comments("flotila/comments/deploy/shop--prod--web/1"); len(cs) != 1 || fmt.Sprint(cs[0].Notified) != "[bob]" {
		t.Fatalf("notified: %+v", cs)
	}
	commentCall(s, s.editComment, ids["ann"], "PATCH", "deploy", dep, "1", `{"text":"no one"}`)
	commentCall(s, s.editComment, ids["ann"], "PATCH", "deploy", dep, "1", `{"text":"again @ops"}`)
	if cs, _ := st.Comments("flotila/comments/deploy/shop--prod--web/1"); fmt.Sprint(cs[0].Notified) != "[bob]" || fmt.Sprint(cs[0].Mentions) != "[ops]" {
		t.Fatalf("re-notified: %+v", cs)
	}
	if got := s.mentionedUsers("shop", store.Comment{By: "ann", Mentions: []string{"ops"}}, []string{"bob"}); len(got) != 0 {
		t.Fatal(got)
	}
	// A record that does not exist, a project not seen.
	if w := commentCall(s, s.addComment, ids["ann"], "POST", "deploy", "shop--prod--web:9", "", `{"text":"x"}`); w.Code != 404 {
		t.Fatalf("missing deploy: %d", w.Code)
	}
	if w := commentCall(s, s.listComments, ids["eve"], "GET", "deploy", dep, "", ""); w.Code != 404 {
		t.Fatalf("other project: %d", w.Code)
	}
	if w := commentCall(s, s.addComment, ids["ann"], "POST", "deploy", dep, "", `{"text":"`+strings.Repeat("x", 2049)+`"}`); w.Code != 422 {
		t.Fatalf("too long: %d", w.Code)
	}
	// Edits are the author's; deletes the author's or an admin's.
	if w := commentCall(s, s.editComment, ids["bob"], "PATCH", "deploy", dep, "1", `{"text":"mine now"}`); w.Code != 403 {
		t.Fatalf("edit by another: %d", w.Code)
	}
	if w := commentCall(s, s.editComment, ids["ann"], "PATCH", "deploy", dep, "1", `{"text":"edited"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"edited":"`) {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
	if w := commentCall(s, s.deleteComment, ids["bob"], "DELETE", "deploy", dep, "1", ""); w.Code != 403 {
		t.Fatalf("delete by another: %d", w.Code)
	}
	if w := commentCall(s, s.deleteComment, ids["adm"], "DELETE", "deploy", dep, "1", ""); w.Code != 200 {
		t.Fatalf("admin delete: %d %s", w.Code, w.Body)
	}
	if w := commentCall(s, s.editComment, ids["ann"], "PATCH", "deploy", dep, "1", `{"text":"back"}`); w.Code != 404 {
		t.Fatalf("edit deleted: %d", w.Code)
	}
	// Pages of ten: comments 2..12 spill onto the second page.
	for i := 2; i <= 12; i++ {
		if w := commentCall(s, s.addComment, ids["bob"], "POST", "deploy", dep, "", fmt.Sprintf(`{"text":"n%d"}`, i)); w.Code != 201 {
			t.Fatalf("%d: %d %s", i, w.Code, w.Body)
		}
	}
	if vars["flotila/comments/deploy/shop--prod--web/1/p2"] == nil {
		t.Fatal("second page missing")
	}
	w = commentCall(s, s.listComments, ids["ann"], "GET", "deploy", dep, "", "")
	var th threadView
	json.Unmarshal(w.Body.Bytes(), &th)
	if th.Count != 12 || len(th.Comments) != 12 || !th.Comments[0].Deleted || th.Comments[0].Text != "" || th.Comments[11].Text != "n12" ||
		th.Comments[11].CanEdit || th.Project != "shop" || th.Link != "#/apps/shop--prod--web/deploys" {
		t.Fatalf("%+v", th)
	}
	// An incident's thread shows its timeline notes.
	if w := commentCall(s, s.addComment, ids["bob"], "POST", "incident", "shop--inc-1", "", `{"text":"fixed by rollback"}`); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = commentCall(s, s.listComments, ids["ann"], "GET", "incident", "shop--inc-1", "", "")
	th = threadView{}
	json.Unmarshal(w.Body.Bytes(), &th)
	if len(th.Comments) != 2 || th.Comments[0].Source != "timeline" || th.Comments[0].Text != "looking" || th.Comments[1].Text != "fixed by rollback" {
		t.Fatalf("%+v", th.Comments)
	}
	// Threads go with their targets.
	st.DeleteOncallIncident("shop--inc-1")
	st.DeleteDeploys("shop--prod--web")
	for p := range vars {
		if strings.HasPrefix(p, "flotila/comments/") {
			t.Errorf("left: %s", p)
		}
	}
}

func TestCommentThreadFull(t *testing.T) {
	s, _ := setupNomad(t)
	if err := s.store.PutApproval(&store.Approval{ID: "ap-1", Project: "shop", Status: store.ApprovalPending}); err != nil {
		t.Fatal(err)
	}
	tg, _ := parseCommentTarget("approval", "ap-1")
	for page := range store.CommentsMax / store.CommentsPerPage {
		s.store.UpdateCommentPage(tg.path, page, func([]store.Comment) ([]store.Comment, error) {
			var cs []store.Comment
			for i := range store.CommentsPerPage {
				cs = append(cs, store.Comment{ID: page*store.CommentsPerPage + i + 1, By: "x"})
			}
			return cs, nil
		})
	}
	w := commentCall(s, s.addComment, rootID, "POST", "approval", "ap-1", "", `{"text":"one more"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "full") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cs, _ := s.store.Comments(tg.path)
	if len(cs) != store.CommentsMax || !slices.IsSortedFunc(cs, func(a, b store.Comment) int { return a.ID - b.ID }) {
		t.Fatal(len(cs))
	}
}

// TestCommentPageSize: a page of the longest comments that escape the
// worst stays well under Nomad's 64 KiB for a variable.
func TestCommentPageSize(t *testing.T) {
	s, vars := setupNomad(t)
	worst := strings.Repeat("<", commentMaxBytes-20*33)
	for i := range 20 {
		worst += fmt.Sprintf(" @user-%024d", i)
	}
	text, err := validComment(worst)
	if err != nil {
		t.Fatal(err)
	}
	tg, _ := parseCommentTarget("incident", strings.Repeat("p", 90))
	s.store.UpdateCommentPage(tg.path, 0, func([]store.Comment) ([]store.Comment, error) {
		var cs []store.Comment
		for i := range store.CommentsPerPage {
			cs = append(cs, store.Comment{ID: i + 1, By: strings.Repeat("u", 31), Time: time.Now(), Edited: time.Now(), Text: text, Mentions: commentMentions(text)})
		}
		return cs, nil
	})
	b, _ := json.Marshal(vars[tg.path+"/p0"].Items)
	if len(b) > 56<<10 {
		t.Fatalf("%d bytes", len(b))
	}
}
