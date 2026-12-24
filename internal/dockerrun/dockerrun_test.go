package dockerrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/compose"
)

func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		rest bool
	}{
		{`docker run -e "A=b c" -e 'X=$Y' nginx`, []string{"docker", "run", "-e", "A=b c", "-e", "X=$Y", "nginx"}, false},
		{"docker run \\\n  -p 80:80 \\\r\n  nginx", []string{"docker", "run", "-p", "80:80", "nginx"}, false},
		{`docker run a\ b "q\"x" '' x # comment`, []string{"docker", "run", "a b", `q"x`, "", "x"}, false},
		{`docker run nginx && echo done`, []string{"docker", "run", "nginx"}, true},
		// linuxserver.io READMEs mark optional flags with `#optional`.
		{"docker run -p 80:80 `#optional` \\\n  -p 81:81 `#optional` nginx", []string{"docker", "run", "-p", "80:80", "-p", "81:81", "nginx"}, false},
	} {
		got, rest, err := Split(tc.in)
		if err != nil || !slices.Equal(got, tc.want) || rest != tc.rest {
			t.Errorf("%q: %q %v %v", tc.in, got, rest, err)
		}
	}
	if _, _, err := Split(`docker run "nginx`); err == nil {
		t.Error("unterminated quote accepted")
	}
}

func svcOf(t *testing.T, r *Result) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(r.Compose, &doc); err != nil {
		t.Fatal(err)
	}
	return doc["services"].(map[string]any)[r.Service].(map[string]any)
}

func TestConvert(t *testing.T) {
	r, err := Convert(`sudo docker run -d --name kuma --restart=unless-stopped -p 3001:3001 \
	  -v uptime-kuma:/app/data -v /var/run/docker.sock:/var/run/docker.sock:ro \
	  -e TZ=Europe/Bratislava -e HOME --env-file .env -u 1000:1000 -w /app --memory 512m --cpus 0.5 \
	  --health-cmd "curl -f http://localhost:3001/ || exit 1" --health-interval 30s \
	  --read-only --cap-drop ALL --security-opt no-new-privileges --tmpfs /run:size=16m --shm-size 64m \
	  --add-host db.local:10.0.0.5 --init -h kuma --privileged --network host --gpus all \
	  --mount type=volume,src=extra,dst=/extra,ro louislam/uptime-kuma:1 node server.js`)
	if err != nil {
		t.Fatal(err)
	}
	if r.Service != "kuma" {
		t.Fatal(r.Service)
	}
	s := svcOf(t, r)
	if s["image"] != "louislam/uptime-kuma:1" || s["restart"] != "unless-stopped" || s["user"] != "1000:1000" || s["working_dir"] != "/app" ||
		s["mem_limit"] != "512m" || s["cpus"] != "0.5" || s["read_only"] != true || s["init"] != true || s["hostname"] != "kuma" || s["shm_size"] != "64m" {
		t.Fatalf("%v", s)
	}
	if env := s["environment"].(map[string]any); env["TZ"] != "Europe/Bratislava" || env["HOME"] != "${HOME}" {
		t.Fatalf("env %v", env)
	}
	if b, _ := json.Marshal(s["command"]); string(b) != `["node","server.js"]` {
		t.Fatalf("command %s", b)
	}
	vols, _ := json.Marshal(s["volumes"])
	if !strings.Contains(string(vols), `"uptime-kuma:/app/data"`) || !strings.Contains(string(vols), `"target":"/extra"`) {
		t.Fatalf("volumes %s", vols)
	}
	w := strings.Join(r.Warnings, "\n")
	for _, want := range []string{"--privileged dropped", "--network dropped", "--gpus dropped", "env HOME"} {
		if !strings.Contains(w, want) {
			t.Errorf("no warning %q in\n%s", want, w)
		}
	}
	if strings.Contains(w, "--restart") || strings.Contains(w, "-d ") {
		t.Errorf("unexpected warnings:\n%s", w)
	}
}

func TestConvertShortAndErrors(t *testing.T) {
	r, err := Convert(`docker container run -dit -p8080:80 -eA=1 --rm ghcr.io/acme/web@sha256:` + strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	s := svcOf(t, r)
	if r.Service != "web" || s["ports"].([]any)[0] != "8080:80" || s["environment"].(map[string]any)["A"] != "1" || len(r.Warnings) != 0 {
		t.Fatalf("%s %v %v", r.Service, s, r.Warnings)
	}
	for _, bad := range []string{"docker ps", "docker run", "docker run -p", "docker run --name x", `docker run "x`} {
		if _, err := Convert(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if r, err := Convert("run nginx:1.27"); err != nil || r.Service != "nginx" {
		t.Errorf("bare run: %v %v", r, err)
	}
}

// The compose import takes the document: the same app as the compose file.
func TestConvertThroughCompose(t *testing.T) {
	r, err := Convert(`docker run -d -p 8080:2368 -v ghost:/var/lib/ghost/content -e url=https://blog.example.com --cap-drop ALL ghost:5`)
	if err != nil {
		t.Fatal(err)
	}
	doc, warnings, err := compose.Convert(r.Compose, "blog", "production")
	if err != nil {
		t.Fatal(err)
	}
	y, _ := compose.YAML(doc)
	for _, want := range []string{"image: ghost:5", "port: 2368", "path: /var/lib/ghost/content", "url: https://blog.example.com"} {
		if !strings.Contains(string(y), want) {
			t.Errorf("missing %q in\n%s\n%v", want, y, warnings)
		}
	}
}

func FuzzDockerRun(f *testing.F) {
	for _, s := range []string{`docker run -p 80:80 nginx`, `docker run -e "A=b" -v x:/y --mount type=tmpfs,dst=/t img cmd`, "docker run \\\n -dit x", `run 'a`, `-- x`} {
		f.Add(s)
	}
	corpus, _ := filepath.Glob("testdata/corpus/*.sh") // documented commands (TestCorpus)
	for _, p := range corpus {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(string(b))
		}
	}
	f.Fuzz(func(t *testing.T, s string) {
		r, err := Convert(s)
		if err != nil {
			return
		}
		if !json.Valid(r.Compose) {
			t.Fatalf("invalid JSON for %q", s)
		}
		_, _, _ = compose.Convert(r.Compose, "p", "e")
	})
}

func TestConvertEnvFile(t *testing.T) {
	r, err := Convert(`docker run --env-file app.env nginx:1.27`)
	if err != nil {
		t.Fatal(err)
	}
	doc, _, refs, err := compose.ConvertFiles(r.Compose, "p", "e", map[string][]byte{"app.env": []byte("GREETING=hello\n")})
	if err != nil || len(refs) != 1 || refs[0].Path != "app.env" {
		t.Fatalf("%v %v", refs, err)
	}
	if y, _ := compose.YAML(doc); !strings.Contains(string(y), "GREETING: hello") {
		t.Fatalf("%s", y)
	}
}
