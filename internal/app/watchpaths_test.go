package app

import "testing"

func TestWatchMatch(t *testing.T) {
	cases := []struct {
		patterns, files []string
		want            bool
		first           string
	}{
		{[]string{"services/api/**"}, []string{"services/web/main.go"}, false, ""},
		{[]string{"services/api/**"}, []string{"README.md", "services/api/main.go"}, true, "services/api/main.go"},
		{[]string{"services/api"}, []string{"services/api/cmd/main.go"}, true, "services/api/cmd/main.go"},
		{[]string{"services/api/"}, []string{"services/api/x"}, true, "services/api/x"},
		{[]string{"/services/api/**"}, []string{"services/api/x"}, true, "services/api/x"},
		{[]string{"services/api/**", "!**/*.md"}, []string{"services/api/README.md"}, false, ""},
		{[]string{"services/api/**", "!**/*.md"}, []string{"services/api/README.md", "services/api/go.mod"}, true, "services/api/go.mod"},
		{[]string{"!**/*.md"}, []string{"docs/intro.md", "README.md"}, false, ""},
		{[]string{"!**/*.md"}, []string{"docs/intro.md", "main.go"}, true, "main.go"},
		{[]string{"!docs"}, []string{"docs/a/b.txt"}, false, ""},
		{[]string{"*.go"}, []string{"cmd/main.go"}, false, ""},
		{[]string{"*.go"}, []string{"main.go"}, true, "main.go"},
		{[]string{"**/*.go"}, []string{"main.go"}, true, "main.go"},
		{[]string{"**/*.go"}, []string{"a/b/c/main.go"}, true, "a/b/c/main.go"},
		{[]string{"libs/**/proto/*.proto"}, []string{"libs/proto/x.proto"}, true, "libs/proto/x.proto"},
		{[]string{"libs/**/proto/*.proto"}, []string{"libs/a/b/proto/x.proto"}, true, "libs/a/b/proto/x.proto"},
		{[]string{"libs/**/proto/*.proto"}, []string{"libs/a/b/proto/x.txt"}, false, ""},
		{[]string{"Dockerfile?"}, []string{"Dockerfile2"}, true, "Dockerfile2"},
		{[]string{"[ab]/x"}, []string{"c/x"}, false, ""},
		{[]string{"**"}, nil, false, ""},
	}
	for _, c := range cases {
		f, ok := WatchMatch(c.patterns, c.files)
		if ok != c.want || f != c.first {
			t.Errorf("WatchMatch(%q, %q) = %q, %v; want %q, %v", c.patterns, c.files, f, ok, c.first, c.want)
		}
	}
}

func TestValidateWatchPaths(t *testing.T) {
	for _, ok := range []string{"services/api/**", "!**/*.md", "a/[bc]/*.go", "/x", "dir/"} {
		if errs := validateWatchPaths([]string{ok}); len(errs) > 0 {
			t.Errorf("%q: %v", ok, errs)
		}
	}
	for _, bad := range []string{"", "!", "a//b", "../x", "a/./b", "a**/b", "[", "a\\b"} {
		if errs := validateWatchPaths([]string{bad}); len(errs) == 0 {
			t.Errorf("%q: accepted", bad)
		}
	}
	many := make([]string, MaxWatchPaths+1)
	for i := range many {
		many[i] = "x"
	}
	if errs := validateWatchPaths(many); len(errs) == 0 {
		t.Error("too many patterns accepted")
	}
	a := &App{Name: "web", Source: &GitSource{Upload: true, WatchPaths: []string{"x"}}, Services: []Service{{Name: "web"}}}
	a.Normalize()
	if err := a.Validate(); err == nil {
		t.Error("watch_paths with upload accepted")
	}
}
