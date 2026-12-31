package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The plan page sends the file with the values of its ${NAME}; a plain file
// is taken as it is.
func TestReadDocVars(t *testing.T) {
	file := "project: shop # ${COMMENT}\nenvironments:\n  production:\n    apps:\n      web:\n        env: {PW: '${PW}', RAW: '$${PW}', REF: '${{db.URL}}'}\n"
	read := func(vars map[string]string) (map[string]any, error) {
		b, _ := json.Marshal(map[string]any{"file": file, "vars": vars})
		d, err := readDoc(httptest.NewRequest("POST", "/api/plan", strings.NewReader(string(b))), httptest.NewRecorder())
		if err != nil {
			return nil, err
		}
		return d.Environments["production"].Apps["web"]["env"].(map[string]any), nil
	}
	env, err := read(map[string]string{"PW": "a: \"b\"\n#c"})
	if err != nil || env["PW"] != "a: \"b\"\n#c" || env["RAW"] != "${PW}" || env["REF"] != "${{db.URL}}" {
		t.Errorf("filled in: %v, %v", env, err)
	}
	if _, err := read(nil); err == nil || err.Error() != "the file asks for values: PW" {
		t.Errorf("without the value: %v", err)
	}
	d, err := readDoc(httptest.NewRequest("POST", "/api/plan", strings.NewReader(file)), httptest.NewRecorder())
	if err != nil || d.Environments["production"].Apps["web"]["env"].(map[string]any)["PW"] != "${PW}" {
		t.Errorf("a plain file: %v", err)
	}
}
