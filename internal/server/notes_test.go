package server

import (
	"strings"
	"testing"
)

func TestValidNote(t *testing.T) {
	got, err := validNote("# Runbook\r\n\r\n- restart: `flotila deploy`\t\n\n  ")
	if err != nil || got != "# Runbook\n\n- restart: `flotila deploy`" {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := validNote("   \n"); err != nil || got != "" {
		t.Fatalf("empty: %q %v", got, err)
	}
	for _, bad := range []string{"a\x00b", "bell\x07", string([]byte{0xff, 0xfe}), strings.Repeat("x", 32<<10+1)} {
		if _, err := validNote(bad); err == nil {
			t.Errorf("%.20q accepted", bad)
		}
	}
	if _, err := validNote(strings.Repeat("x", 32<<10)); err != nil {
		t.Fatal(err)
	}
	if _, err := validNote(strings.Repeat(`"`, 30<<10)); err == nil {
		t.Fatal("escaped size not checked")
	}
}

func TestNoteSnippet(t *testing.T) {
	text := "Owners: the payments team.\n\nIf the queue backs up, restart the worker and page Ann."
	if s := noteSnippet(text, "queue", 30); !strings.Contains(s, "queue") || !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || strings.Contains(s, "\n") {
		t.Fatalf("%q", s)
	}
	if s := noteSnippet("short note", "zzz", 80); s != "short note" {
		t.Fatalf("%q", s)
	}
	if s := noteSnippet("ščťžý "+strings.Repeat("á", 50)+" hľadaj", "hľadaj", 20); !strings.Contains(s, "hľadaj") && !strings.HasPrefix(s, "ščť") {
		t.Fatalf("%q", s)
	}
}

func TestFileNotesTake(t *testing.T) {
	fn := fileNotes{}
	e := map[string]any{"image": "nginx", "notes": "# Hi\r\n"}
	if err := fn.take(e, "app", "p--e--web"); err != nil {
		t.Fatal(err)
	}
	if _, ok := e["notes"]; ok || fn["p--e--web"].text != "# Hi" || fn["p--e--web"].kind != "app" {
		t.Fatalf("%v %v", e, fn)
	}
	if err := fn.take(map[string]any{"notes": nil}, "database", "p--e--db"); err != nil || len(fn) != 1 {
		t.Fatalf("null keeps: %v %v", err, fn)
	}
	if err := fn.take(map[string]any{"notes": ""}, "database", "p--e--db"); err != nil || fn["p--e--db"].text != "" || len(fn) != 2 {
		t.Fatalf("empty clears: %v %v", err, fn)
	}
	if err := fn.take(map[string]any{"notes": 3}, "app", "x"); err == nil {
		t.Fatal("number accepted")
	}
}

func TestNoteSearchRank(t *testing.T) {
	if r := min(matchRank("restart", "restart"), rankWord); r != rankWord {
		t.Fatal(r)
	}
	ss := searchSet{}
	ss.add(min(matchRank("web", "the web worker"), rankWord), searchResult{Type: "note", ID: "a", Title: "api notes"})
	ss.add(matchRank("web", "web"), searchResult{Type: "app", ID: "b", Title: "web"})
	res, _ := ss.results(8, 20)
	if len(res) != 2 || res[0].Type != "app" || res[1].Match != "word" {
		t.Fatalf("%+v", res)
	}
}
