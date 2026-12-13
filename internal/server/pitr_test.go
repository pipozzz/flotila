package server

import "testing"

func TestReplaceRef(t *testing.T) {
	for in, want := range map[string]string{
		"${{main.URL}}":                      "${{main-t.URL}}",
		"${{ main.HOST }}:${{main.PORT}}":    "${{ main-t.HOST }}:${{main-t.PORT}}",
		"${{mainx.URL}} ${{api.main}}":       "${{mainx.URL}} ${{api.main}}",
		"postgres://${{main.USER}}@x/main":   "postgres://${{main-t.USER}}@x/main",
		"no references here, main.URL as is": "no references here, main.URL as is",
	} {
		if got := replaceRef(in, "main", "main-t"); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
