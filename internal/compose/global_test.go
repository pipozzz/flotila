package compose

import (
	"testing"
)

func TestDeployModeGlobal(t *testing.T) {
	src := `services:
  agent:
    image: grafana/alloy:v1.5.0
    command: ["run", "/etc/alloy"]
    deploy:
      mode: global
  worker:
    image: grafana/alloy:v1.5.0
    command: ["run", "/etc/other"]
  cache:
    image: ghcr.io/acme/cache:1.0
    deploy:
      mode: global
    volumes: ["data:/data"]
volumes:
  data: {}
`
	pf, ws, err := Convert([]byte(src), "p", "production")
	if err != nil {
		t.Fatal(err)
	}
	apps := pf.Environments["production"].Apps
	// Same image and env, but another mode: never one app.
	agent, worker := apps["agent"], apps["worker"]
	if agent == nil || worker == nil {
		t.Fatalf("apps %v", apps)
	}
	if m := get(t, agent, "services", 0, "mode"); m != "global" {
		t.Errorf("agent mode %v", m)
	}
	if svcs := get(t, worker, "services").([]any); len(svcs) != 1 || svcs[0].(map[string]any)["mode"] != nil {
		t.Errorf("worker services %v", svcs)
	}
	if !hasWarning(ws, "deploy.mode global with volumes") {
		t.Errorf("no volume warning in %q", ws)
	}
}
