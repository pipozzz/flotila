package store

import (
	"testing"
	"time"
)

func TestNoteNext(t *testing.T) {
	n := &Note{Kind: "app", ID: "p--e--web", History: []NoteVersion{}, Index: 7}
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 13; i++ {
		n = n.Next(string(rune('a'+i)), "ann", now.Add(time.Duration(i)*time.Minute))
	}
	if n.Version != 13 || n.Text != "n" || n.By != "ann" || n.Index != 7 {
		t.Fatalf("%+v", n)
	}
	if len(n.History) != NoteVersionsKept || n.History[0].Version != 12 || n.History[NoteVersionsKept-1].Version != 3 {
		t.Fatalf("history %+v", n.History)
	}
	if n.History[0].Bytes != 1 || n.History[0].Text != "" {
		t.Fatalf("meta %+v", n.History[0])
	}
	first := (&Note{ID: "x"}).Next("hi", "bob", now)
	if first.Version != 1 || len(first.History) != 0 || first.History == nil {
		t.Fatalf("%+v", first)
	}
	if noteVersionPath("p--e--web", 13) != "flotila/note-versions/p--e--web/3" {
		t.Fatal(noteVersionPath("p--e--web", 13))
	}
}
