package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/store"
)

// JSON assertions of HTTP checks: a path into the response body (keys and
// array indices separated by dots) and equals, not_equals or exists. The
// control plane evaluates them; the edge probe (curl) cannot, so a check
// with assertions runs from the control plane only.

const (
	jsonAssertMax   = 5
	jsonPathMax     = 200
	jsonValueMaxLen = 500
)

var jsonPathRe = regexp.MustCompile(`^[^.\s]+(\.[^.\s]+)*$`)

// validJSONAssertions checks and normalises an http check's json.
func validJSONAssertions(as []store.JSONAssertion) error {
	if len(as) > jsonAssertMax {
		return fmt.Errorf("json: at most %d assertions", jsonAssertMax)
	}
	for i := range as {
		a := &as[i]
		a.Path = strings.TrimSpace(a.Path)
		if len(a.Path) > jsonPathMax || !jsonPathRe.MatchString(a.Path) {
			return fmt.Errorf("json[%d].path: keys and array indices separated by dots, e.g. data.status or items.0.ok", i)
		}
		if a.Op == "" {
			a.Op = "equals"
		}
		switch a.Op {
		case "exists":
			if a.Value != nil {
				return fmt.Errorf("json[%d]: exists takes no value", i)
			}
		case "equals", "not_equals":
			if a.Value == nil {
				return fmt.Errorf("json[%d].value: what %s compares with", i, a.Op)
			}
			b, _ := json.Marshal(a.Value)
			if len(b) > jsonValueMaxLen {
				return fmt.Errorf("json[%d].value: at most %d characters", i, jsonValueMaxLen)
			}
		default:
			return fmt.Errorf("json[%d].op: equals, not_equals or exists", i)
		}
	}
	return nil
}

// jsonPath finds the value at path in doc: a key of an object or an index
// of an array per segment.
func jsonPath(doc any, path string) (any, bool) {
	cur := doc
	for seg := range strings.SplitSeq(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			x, ok := v[seg]
			if !ok {
				return nil, false
			}
			cur = x
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(v) || strconv.Itoa(i) != seg {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// jsonEqual compares a value of the body with an assertion's value; a
// string value also matches a number or boolean written the same way
// ("200" = 200, "true" = true), as a form sends text.
func jsonEqual(got, want any) bool {
	if reflect.DeepEqual(got, want) {
		return true
	}
	ws, ok := want.(string)
	if !ok {
		return false
	}
	switch g := got.(type) {
	case float64:
		f, err := strconv.ParseFloat(ws, 64)
		return err == nil && f == g
	case bool:
		return ws == strconv.FormatBool(g)
	case nil:
		return ws == "null"
	}
	return false
}

func jsonShow(v any) string {
	b, _ := json.Marshal(v)
	return truncate(string(b), 60)
}

// judgeJSON runs the assertions on the body: "" when all pass, else why
// the first one failed. not_equals passes when the path is missing.
func judgeJSON(as []store.JSONAssertion, body []byte) string {
	if len(as) == 0 {
		return ""
	}
	var doc any
	if json.Unmarshal(body, &doc) != nil {
		return "response is not JSON"
	}
	for _, a := range as {
		got, ok := jsonPath(doc, a.Path)
		switch a.Op {
		case "exists":
			if !ok {
				return fmt.Sprintf("json %s: missing", a.Path)
			}
		case "not_equals":
			if ok && jsonEqual(got, a.Value) {
				return fmt.Sprintf("json %s: %s, expected not %s", a.Path, jsonShow(got), jsonShow(a.Value))
			}
		default: // equals
			if !ok {
				return fmt.Sprintf("json %s: missing, expected %s", a.Path, jsonShow(a.Value))
			}
			if !jsonEqual(got, a.Value) {
				return fmt.Sprintf("json %s: %s, expected %s", a.Path, jsonShow(got), jsonShow(a.Value))
			}
		}
	}
	return ""
}
