package render

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestImportJob(t *testing.T) {
	for _, kind := range app.ImportKinds {
		d := &app.Database{ID: "shop--staging--main", Name: "main", Kind: kind, MemoryMB: 1024}
		j, err := ImportJob(d, "i1", "")
		if err != nil {
			t.Fatal(kind, err)
		}
		if *j.ID != "flotila-import-shop--staging--main" || j.Meta["flotila.import"] != "i1" || *j.Namespace != SystemNamespace {
			t.Fatalf("%s: %v", kind, j.Meta)
		}
		tg := j.TaskGroups[0]
		if len(tg.Tasks) != 2 || tg.Tasks[0].Name != "fetch" || tg.Tasks[0].Lifecycle == nil || tg.Tasks[1].Name != "restore" {
			t.Fatalf("%s: tasks", kind)
		}
		// Nothing secret is in the spec: the variable has it.
		b, _ := json.Marshal(j)
		if strings.Contains(string(b), "SRC_PASSWORD=") {
			t.Fatalf("%s: a password in the spec", kind)
		}
		for _, task := range tg.Tasks {
			if task.Config["image"] != d.Image() {
				t.Fatalf("%s: image %v", kind, task.Config["image"])
			}
			if !strings.Contains(*task.Templates[0].EmbeddedTmpl, `nomadVar "nomad/jobs/flotila-import-shop--staging--main"`) {
				t.Fatalf("%s: template", kind)
			}
			script := strings.ReplaceAll(task.Config["args"].([]string)[0], "$"+"${", "${")
			if sh, err := exec.LookPath("sh"); err == nil {
				if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
					t.Fatalf("%s %s: %v %s\n%s", kind, task.Name, err, out, script)
				}
			}
		}
		fetch := tg.Tasks[0].Config["args"].([]string)[0]
		load := tg.Tasks[1].Config["args"].([]string)[0]
		sql := kind == "postgres" || kind == "mysql" || kind == "mariadb"
		if sql != strings.Contains(fetch, "srccount") || sql != strings.Contains(load, "table ") {
			t.Fatalf("%s: counts\n%s\n%s", kind, fetch, load)
		}
		if !strings.Contains(fetch, "/alloc/data/"+DumpFile[kind]) {
			t.Fatalf("%s: fetch writes no %s", kind, DumpFile[kind])
		}
		if app.RedisLike(kind) && (len(tg.Networks) != 1 || !strings.Contains(fetch, "--rdb") || !strings.Contains(fetch, "RESTORE") ||
			tg.Tasks[0].Config["memory_hard_limit"] != 1280 || !strings.Contains(fetch, app.RedisCLI(kind))) {
			t.Fatalf("%s: redis %s", kind, fetch)
		}
	}
	j, err := ImportJob(&app.Database{ID: "shop--staging--main", Name: "main", Kind: "postgres"}, "i2", "blog")
	if err != nil {
		t.Fatal(err)
	}
	if load := j.TaskGroups[0].Tasks[1].Config["args"].([]string)[0]; !strings.Contains(load, "-d blog --clean") || strings.Contains(load, "-d main ") {
		t.Fatalf("into an inner database: %s", load)
	}
	if _, err := ImportJob(&app.Database{ID: "x", Kind: "clickhouse"}, "i", ""); err == nil {
		t.Fatal("clickhouse imported")
	}
}

// The key copy's RESP for redis-cli --pipe: one EVAL per key from the
// dump script's lines (key, payload, TTL).
func TestImportRESP(t *testing.T) {
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Skip("no awk")
	}
	f := importFetch("redis")
	i := strings.Index(f, "awk -v lua=")
	j := strings.Index(f[i:], "' > ")
	prog := f[i+len(`awk -v lua="$LOAD" '`) : i+j]
	cmd := exec.Command(awk, "-v", "lua=LUA", prog)
	cmd.Stdin = strings.NewReader("6b31\n00ff\n0\n6b32\n\n1500\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "*6\r\n$4\r\nEVAL\r\n$3\r\nLUA\r\n$1\r\n0\r\n$4\r\n6b31\r\n$4\r\n00ff\r\n$1\r\n0\r\n" +
		"*6\r\n$4\r\nEVAL\r\n$3\r\nLUA\r\n$1\r\n0\r\n$4\r\n6b32\r\n$0\r\n\r\n$4\r\n1500\r\n"
	if string(out) != want {
		t.Fatalf("%q", out)
	}
}
