package server

import (
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
)

func TestParsePush(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name, body string
		files      []string
		complete   bool
	}{
		{"github", `{"before":"` + sha + `","after":"` + sha + `","commits":[{"added":["a/x.go"],"modified":["README.md"],"removed":[]},{"modified":["a/x.go"],"removed":["old.txt"]}]}`,
			[]string{"a/x.go", "README.md", "old.txt"}, true},
		{"no commits", `{"before":"` + sha + `","after":"` + sha + `","commits":[]}`, nil, false},
		{"no files", `{"commits":[{"added":[],"modified":[]}]}`, nil, false},
		{"gitlab truncated", `{"total_commits_count":25,"commits":[{"added":["a"]}]}`, []string{"a"}, false},
		{"gitlab whole", `{"total_commits_count":1,"commits":[{"added":["a"]}]}`, []string{"a"}, true},
		{"gitea truncated", `{"total_commits":6,"commits":[{"modified":["a"]}]}`, []string{"a"}, false},
		{"bad json", `{`, nil, false},
	}
	for _, c := range cases {
		ch := parsePush([]byte(c.body))
		if !slices.Equal(ch.files, c.files) || ch.complete != c.complete {
			t.Errorf("%s: files %q complete %v; want %q %v", c.name, ch.files, ch.complete, c.files, c.complete)
		}
	}
}

func TestWithSkipped(t *testing.T) {
	bs := []buildView{{ID: "20261221-120000-aaaaaa"}, {ID: "20261220-120000-bbbbbb"}}
	sk := []store.SkippedBuild{{ID: "20261222-000000-cccccc", Reason: "r"}, {ID: "20261221-000000-dddddd"}, {ID: "20261219-000000-eeeeee"}}
	got := withSkipped(bs, sk)
	var ids []string
	for _, b := range got {
		ids = append(ids, b.ID[:8]+":"+b.Status)
	}
	want := []string{"20261222:skipped", "20261221:", "20261221:skipped", "20261220:", "20261219:skipped"}
	if !slices.Equal(ids, want) {
		t.Errorf("got %v, want %v", ids, want)
	}
	if got[0].Reason != "r" {
		t.Errorf("reason lost: %+v", got[0])
	}
	if out := withSkipped(nil, nil); out != nil {
		t.Errorf("empty: %v", out)
	}
}
