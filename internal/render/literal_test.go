package render

import "testing"

func TestLiteral(t *testing.T) {
	const in = `curl -w '%{http_code}' ${URL:-x} $HOME 100%`
	if got, want := literal(in), `curl -w '%%{http_code}' $${URL:-x} $HOME 100%`; got != want {
		t.Errorf("literal: %s", got)
	}
	if got, want := literalEnv(in), `curl -w '%{http_code}' $${URL:-x} $HOME 100%`; got != want {
		t.Errorf("literalEnv: %s", got)
	}
	if bad := badTemplate(literal(in)); bad != "" {
		t.Errorf("escaped, still refused: %s", bad)
	}
	for _, s := range []string{`%{http_code}`, `a ${URL:-x}`} {
		if badTemplate(s) == "" {
			t.Errorf("%s: not found", s)
		}
	}
}
