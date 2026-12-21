package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const testDigest = "sha256:" + "ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12"

func TestParseRegistryPush(t *testing.T) {
	gh := func(ev string) http.Header { return http.Header{"X-Github-Event": {ev}} }
	cases := []struct {
		name    string
		header  http.Header
		body    string
		want    *registryPush
		wantErr string
	}{
		{name: "empty", body: ""},
		{name: "plain tag", body: `{"tag":"v1"}`},
		{name: "plain ref", body: `{"ref":"main"}`},
		{name: "not json", body: `tag=v1`},

		// Docker Hub
		{name: "dockerhub", body: `{"callback_url":"https://registry.hub.docker.com/u/acme/web/hook/x/",
			"push_data":{"pushed_at":1700000000,"pusher":"acme","tag":"1.4.2"},
			"repository":{"name":"web","namespace":"acme","repo_name":"acme/web","status":"Active"}}`,
			want: &registryPush{Source: "dockerhub", Repo: "docker.io/acme/web", Tags: []string{"1.4.2"}}},
		{name: "dockerhub namespace+name", body: `{"push_data":{"tag":"2"},"repository":{"name":"web","namespace":"acme"}}`,
			want: &registryPush{Source: "dockerhub", Repo: "docker.io/acme/web", Tags: []string{"2"}}},
		{name: "dockerhub without tag", body: `{"push_data":{},"repository":{"repo_name":"acme/web"}}`, wantErr: "push_data.tag"},

		// GitHub package events (GHCR)
		{name: "github ping", header: gh("ping"), body: `{"zen":"x"}`, want: &registryPush{Source: "github", Ignore: "ping"}},
		{name: "github push event stays plain", header: gh("push"), body: `{"ref":"refs/heads/main"}`},
		{name: "github package published", header: gh("package"), body: `{"action":"published",
			"package":{"name":"Web","namespace":"Acme","package_type":"CONTAINER","owner":{"login":"Acme"},
			"registry":{"url":"https://ghcr.io"},
			"package_version":{"version":"` + testDigest + `","package_url":"ghcr.io/acme/web:v1.4.2",
			"container_metadata":{"tag":{"name":"v1.4.2","digest":"` + testDigest + `"}}}}}`,
			want: &registryPush{Source: "github", Repo: "ghcr.io/acme/web", Tags: []string{"v1.4.2"}, Digest: testDigest}},
		{name: "github registry_package without url", header: gh("registry_package"), body: `{"action":"published",
			"registry_package":{"name":"Web","package_type":"container","owner":{"login":"Acme"},
			"package_version":{"name":"` + testDigest + `","container_metadata":{"tag":{"name":"latest"}}}}}`,
			want: &registryPush{Source: "github", Repo: "ghcr.io/acme/web", Tags: []string{"latest"}, Digest: testDigest}},
		{name: "github untagged push", header: gh("package"), body: `{"action":"published",
			"package":{"name":"web","package_type":"container","owner":{"login":"acme"},
			"package_version":{"version":"` + testDigest + `","container_metadata":{"tag":{"name":"","digest":""}}}}}`,
			want: &registryPush{Source: "github", Repo: "ghcr.io/acme/web", Digest: testDigest}},
		{name: "github updated", header: gh("package"), body: `{"action":"updated","package":{"name":"web","package_type":"container"}}`,
			want: &registryPush{Source: "github", Ignore: "package updated"}},
		{name: "github npm", header: gh("package"), body: `{"action":"published","package":{"name":"web","package_type":"npm"}}`,
			want: &registryPush{Source: "github", Ignore: "package type npm is not a container"}},
		{name: "github no package", header: gh("package"), body: `{"action":"published"}`, wantErr: "without a package"},
		{name: "github bad json", header: gh("package"), body: `{`, wantErr: "GitHub package event"},

		// Harbor
		{name: "harbor push", body: `{"type":"PUSH_ARTIFACT","occur_at":1700000000,"operator":"admin",
			"event_data":{"resources":[{"digest":"` + testDigest + `","tag":"v2","resource_url":"harbor.acme.io/shop/web:v2"}],
			"repository":{"date_created":1700000000,"name":"web","namespace":"shop","repo_full_name":"shop/web","repo_type":"private"}}}`,
			want: &registryPush{Source: "harbor", Repo: "harbor.acme.io/shop/web", Tags: []string{"v2"}, Digest: testDigest}},
		{name: "harbor without resource url", body: `{"type":"PUSH_ARTIFACT","event_data":{"resources":[{"tag":"v2"}],
			"repository":{"repo_full_name":"shop/web"}}}`,
			want: &registryPush{Source: "harbor", Repo: "shop/web", PathOnly: true, Tags: []string{"v2"}}},
		{name: "harbor pull", body: `{"type":"PULL_ARTIFACT","event_data":{"resources":[]}}`,
			want: &registryPush{Source: "harbor", Ignore: "Harbor event PULL_ARTIFACT is not a push"}},
		{name: "harbor empty", body: `{"type":"PUSH_ARTIFACT","event_data":{}}`, wantErr: "Harbor payload"},

		// Quay
		{name: "quay", body: `{"repository":"acme/web","namespace":"acme","name":"web","docker_url":"quay.io/acme/web",
			"homepage":"https://quay.io/repository/acme/web","updated_tags":["v3","latest"]}`,
			want: &registryPush{Source: "quay", Repo: "quay.io/acme/web", Tags: []string{"v3", "latest"}}},
		{name: "quay without docker_url", body: `{"repository":"acme/web","updated_tags":["v3"]}`,
			want: &registryPush{Source: "quay", Repo: "quay.io/acme/web", Tags: []string{"v3"}}},
		{name: "quay no tags", body: `{"repository":"acme/web","updated_tags":[]}`, wantErr: "updated_tags"},

		// Generic
		{name: "generic", body: `{"image":"registry.acme.io/web","tag":"v4"}`,
			want: &registryPush{Source: "generic", Repo: "registry.acme.io/web", Tags: []string{"v4"}}},
		{name: "generic tag in image", body: `{"image":"registry.acme.io:5000/web:v4"}`,
			want: &registryPush{Source: "generic", Repo: "registry.acme.io:5000/web", Tags: []string{"v4"}}},
		{name: "generic digest", body: `{"image":"ghcr.io/acme/web@` + testDigest + `"}`,
			want: &registryPush{Source: "generic", Repo: "ghcr.io/acme/web", Digest: testDigest}},
		{name: "generic no tag", body: `{"image":"ghcr.io/acme/web"}`, wantErr: "tag:"},
		{name: "generic no repo", body: `{"image":"","tag":"v1"}`, wantErr: "image:"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseRegistryPush(c.header, []byte(c.body))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q (got %+v)", err, c.wantErr, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestRegistryPushMatches(t *testing.T) {
	cases := []struct {
		push  registryPush
		image string
		want  bool
	}{
		{registryPush{Repo: "docker.io/acme/web"}, "acme/web:1.0", true},
		{registryPush{Repo: "docker.io/acme/web"}, "docker.io/acme/web", true},
		{registryPush{Repo: "docker.io/acme/web"}, "index.docker.io/acme/web@" + testDigest, true},
		{registryPush{Repo: "docker.io/library/nginx"}, "nginx:1.27", true},
		{registryPush{Repo: "docker.io/acme/web"}, "acme/api:1.0", false},
		{registryPush{Repo: "ghcr.io/acme/web"}, "ghcr.io/Acme/Web:v1", true},
		{registryPush{Repo: "ghcr.io/acme/web"}, "docker.io/acme/web", false},
		{registryPush{Repo: "registry.acme.io:5000/web"}, "registry.acme.io:5000/web:v1", true},
		{registryPush{Repo: "registry.acme.io/web"}, "registry.acme.io:5000/web:v1", false},
		{registryPush{Repo: "shop/web", PathOnly: true}, "harbor.acme.io/shop/web:v1", true},
		{registryPush{Repo: "shop/web", PathOnly: true}, "harbor.acme.io/shop/api:v1", false},
		{registryPush{Repo: "localhost:5000/web"}, "localhost:5000/web:dev", true},
	}
	for _, c := range cases {
		if got := c.push.matches(c.image); got != c.want {
			t.Errorf("%+v matches %s = %v, want %v", c.push, c.image, got, c.want)
		}
	}
}

func TestRegistryPushPick(t *testing.T) {
	cases := []struct {
		push    registryPush
		filters []string
		want    string
		reason  string
	}{
		{registryPush{Tags: []string{"v1"}}, nil, "v1", ""},
		{registryPush{Tags: []string{"latest", "v3"}}, []string{"v*"}, "v3", ""},
		{registryPush{Tags: []string{"v1-rc1"}}, []string{"v[0-9]", "v[0-9].*"}, "", "does not match"},
		{registryPush{Tags: []string{"1.2.3"}}, []string{"1.*.*"}, "1.2.3", ""},
		{registryPush{Digest: testDigest}, nil, testDigest, ""},
		{registryPush{Digest: testDigest}, []string{"v*"}, "", "without a tag"},
		{registryPush{Tags: []string{"v1"}, Digest: testDigest}, nil, "v1", ""},
	}
	for _, c := range cases {
		got, reason := c.push.pick(c.filters)
		if got != c.want || (c.reason == "") != (reason == "") || !strings.Contains(reason, c.reason) {
			t.Errorf("%+v pick %v = %q %q, want %q %q", c.push, c.filters, got, reason, c.want, c.reason)
		}
	}
}

func TestHookSigned(t *testing.T) {
	body := []byte(`{"action":"published"}`)
	secret := "0123456789abcdef"
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	sig := "sha256=" + hex.EncodeToString(m.Sum(nil))
	cases := []struct {
		name   string
		header http.Header
		want   bool
	}{
		{"github signature", http.Header{"X-Hub-Signature-256": {sig}}, true},
		{"wrong signature", http.Header{"X-Hub-Signature-256": {"sha256=" + strings.Repeat("0", 64)}}, false},
		{"bad hex", http.Header{"X-Hub-Signature-256": {"sha256=zz"}}, false},
		{"bearer", http.Header{"Authorization": {"Bearer " + secret}}, true},
		{"bare auth", http.Header{"Authorization": {secret}}, true},
		{"wrong auth", http.Header{"Authorization": {"Bearer nope"}}, false},
		{"none", http.Header{}, false},
	}
	for _, c := range cases {
		if got := hookSigned(c.header, body, secret); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestValidHookOptions(t *testing.T) {
	ok := []struct {
		tags   []string
		secret string
	}{{nil, ""}, {[]string{"v*", "1.*.*", "release-[0-9]*"}, "0123456789abcdef"}}
	for _, c := range ok {
		if err := validHookOptions(c.tags, c.secret); err != nil {
			t.Errorf("%v %q: %v", c.tags, c.secret, err)
		}
	}
	bad := []struct {
		tags   []string
		secret string
	}{{[]string{"v["}, ""}, {[]string{"a/b"}, ""}, {[]string{""}, ""}, {nil, "short"}, {nil, "has a space in it ok"},
		{[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"}, ""}}
	for _, c := range bad {
		if err := validHookOptions(c.tags, c.secret); err == nil {
			t.Errorf("%v %q: no error", c.tags, c.secret)
		}
	}
}
