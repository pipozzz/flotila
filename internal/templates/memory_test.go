package templates

import "testing"

func TestReservedMB(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"two instances by default": {`
name: a
params: [{name: domain, required: true}]
apps: {"${name}": {image: x, services: [{name: web, port: 80, memory_mb: 100, domains: ["${domain}"]}]}}`, 200},
		"one with a volume, its sidecar, an add-on with its replica": {`
name: a
addons: {"${name}-db": {kind: postgres, memory_mb: 300, replicas: 1}}
apps:
  "${name}":
    image: x
    services:
      - {name: web, port: 80, memory_mb: 100, volumes: [{name: d, path: /d}], sidecars: [{name: s, image: y, memory_mb: 50}]}
      - {name: worker, count: 3, memory_mb: 10}`, 780},
		"an optional app is off": {`
name: a
params: [{name: ml, options: ["false", "true"]}]
apps:
  "${name}": {image: x, services: [{name: web, port: 80, count: 1, memory_mb: 100}]}
  "${name}-ml": {when: "${ml}", image: x, services: [{name: web, port: 80, count: 1, memory_mb: 1000}]}`, 100},
	} {
		tp, err := Parse([]byte(c.src))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := tp.ReservedMB(); got != c.want {
			t.Errorf("%s: %d MB, want %d", name, got, c.want)
		}
	}
	for _, tp := range Builtin() {
		if tp.ReservedMB() == 0 {
			t.Errorf("%s: memory not worked out", tp.Name)
		}
	}
}

func BenchmarkReservedMB(b *testing.B) {
	ts := Builtin()
	for b.Loop() {
		for _, tp := range ts {
			tp.ReservedMB()
		}
	}
}
