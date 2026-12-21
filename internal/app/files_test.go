package app

import (
	"strings"
	"testing"
)

func TestValidateFiles(t *testing.T) {
	ok := Service{Name: "web", Volumes: []Volume{{Name: "data", Path: "/data"}}, Files: []File{
		{Path: "/etc/nginx/nginx.conf", Content: "events {}\n", Mode: "0644"},
		{Path: "/app/config.yaml", Content: "a: ${{db.URL}}", Mode: "600", Secret: true},
	}}
	if errs := ok.validateFiles("service web: "); len(errs) != 0 {
		t.Fatalf("valid files: %v", errs)
	}
	big := strings.Repeat("x", MaxFileBytes+1)
	for name, f := range map[string][]File{
		"relative":   {{Path: "etc/x"}},
		"dotdot":     {{Path: "/etc/../x"}},
		"colon":      {{Path: "/etc/a:b"}},
		"reserved":   {{Path: "/secrets/x"}},
		"proc":       {{Path: "/proc/x"}},
		"mode":       {{Path: "/etc/x", Mode: "0999"}},
		"too big":    {{Path: "/etc/x", Content: big}},
		"binary":     {{Path: "/etc/x", Content: "a\x00b"}},
		"duplicate":  {{Path: "/etc/x"}, {Path: "/etc/x"}},
		"nested":     {{Path: "/etc/x"}, {Path: "/etc/x/y"}},
		"in volume":  {{Path: "/data/x.conf"}},
		"volume dir": {{Path: "/data"}},
		"total":      {{Path: "/a", Content: big[:MaxFileBytes]}, {Path: "/b", Content: big[:MaxFileBytes]}},
	} {
		sv := Service{Name: "web", Volumes: ok.Volumes, Files: f}
		if errs := sv.validateFiles("service web: "); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	many := Service{Name: "web"}
	for i := range MaxFiles + 1 {
		many.Files = append(many.Files, File{Path: "/etc/f" + strings.Repeat("x", i)})
	}
	if errs := many.validateFiles(""); len(errs) == 0 {
		t.Error("too many files accepted")
	}
}

func TestKeepFiles(t *testing.T) {
	prev := &Service{Name: "web", Files: []File{{Path: "/s", Content: "secret", Secret: true}}}
	sv := Service{Name: "web", Files: []File{{Path: "/s", Secret: true}, {Path: "/p", Content: "plain", Hash: "sha256:bogus"}}}
	if err := sv.KeepFiles(prev); err != nil {
		t.Fatal(err)
	}
	if sv.Files[0].Content != "secret" || sv.Files[0].Hash != ContentHash("secret") || sv.Files[1].Hash != ContentHash("plain") {
		t.Fatalf("files %+v", sv.Files)
	}
	if err := (&Service{Name: "web", Files: []File{{Path: "/new", Secret: true}}}).KeepFiles(prev); err == nil {
		t.Error("a new secret file without content accepted")
	}
	a := &App{Services: []Service{sv}}
	a.HideSecretFiles()
	if a.Services[0].Files[0].Content != "" || a.Services[0].Files[1].Content != "plain" || sv.Files[0].Content != "secret" {
		t.Fatalf("hide: %+v (original %+v)", a.Services[0].Files, sv.Files)
	}
}

func TestResolvedFileItem(t *testing.T) {
	f := ResolvedFile{Segments: []string{"<a href=\"x\">"}}
	if f.Item() != `<a href="x">` {
		t.Fatalf("plain item %q", f.Item())
	}
	f = ResolvedFile{Segments: []string{"url=<", ">"}, DBs: []FileDBRef{{}}}
	if f.Item() != `["url=<",">"]` {
		t.Fatalf("segments item %q", f.Item())
	}
	if FileKey("/a") == FileKey("/b") || !strings.HasPrefix(FileKey("/a"), "_file_") {
		t.Fatal("file keys")
	}
	if (&File{Mode: "600"}).FileMode() != "0600" || (&File{}).FileMode() != "0644" {
		t.Fatal("modes")
	}
}
