package k8simport

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// FuzzKubernetes: any manifests convert or fail cleanly, and converted
// ones render as a flotila.yaml that reads back.
func FuzzKubernetes(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.yaml")
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	for _, s := range []string{
		"kind: Deployment\nmetadata: {name: a}\nspec: {template: {spec: {containers: [{name: a, image: x, resources: {requests: {cpu: 1e400, memory: 9Ei}}}]}}}\n",
		"kind: List\nitems: [{kind: Service, metadata: {name: s}, spec: {selector: {a: b}, ports: [{port: x, targetPort: y}]}}]\n",
		"kind: CronJob\nmetadata: {name: c, namespace: n}\nspec: {schedule: '@reboot', jobTemplate: {spec: {template: {spec: {containers: [{image: x, args: [a]}]}}}}}\n",
		"kind: Ingress\nmetadata: {name: i}\nspec: {rules: [{host: '*', http: {paths: [{path: '/(.*)', backend: {serviceName: s, servicePort: 80}}]}}]}\n",
		"kind: Secret\nmetadata: {name: s}\ndata: {a: '!!'}\n---\nkind: Pod\nmetadata: {name: p}\nspec: {containers: [{name: p, image: x, envFrom: [{secretRef: {name: s}}], env: [{name: B, value: '$(a)${C}$$'}]}]}\n",
		"[1, 2]",
		"---\n- a\n---\nkind: 5\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		for _, o := range []Options{{}, {Project: "shop", Environment: "production"}} {
			pf, _, err := Convert(data, o)
			if err != nil {
				continue
			}
			out, err := YAML(pf)
			if err != nil {
				t.Fatalf("YAML: %v", err)
			}
			if _, err := yamlx.ToJSON(out); err != nil {
				t.Fatalf("flotila.yaml does not read back: %v\n%s", err, out)
			}
		}
	})
}
