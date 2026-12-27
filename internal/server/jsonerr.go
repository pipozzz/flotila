package server

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
)

// readableError is err's text with Go's words about a JSON value of the
// wrong type ("json: cannot unmarshal string into Go struct field
// plain.services.0.command of type []string") said for the author of the
// file: services[0].command: want a list like ["npm", "start"], got text.
func readableError(err error) string {
	msg := err.Error()
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) || te.Type == nil {
		return msg
	}
	var path strings.Builder
	for _, p := range strings.Split(te.Field, ".") {
		if _, err := strconv.Atoi(p); err == nil && path.Len() > 0 {
			path.WriteString("[" + p + "]")
			continue
		}
		if path.Len() > 0 {
			path.WriteByte('.')
		}
		path.WriteString(p)
	}
	at := path.String()
	if at == "" {
		at = "the value"
	}
	got := map[string]string{"string": "text", "bool": "true or false", "array": "a list"}[strings.Fields(te.Value + " ")[0]]
	if got == "" {
		got = "a " + te.Value
		if te.Value == "object" {
			got = "a mapping"
		}
	}
	return strings.Replace(msg, te.Error(), at+": want "+wanted(te.Type)+", got "+got, 1)
}

func wanted(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.String {
			return `a list like ["npm", "start"]`
		}
		return "a list"
	case reflect.Struct, reflect.Map:
		return "a mapping"
	case reflect.Float32, reflect.Float64:
		return "a number"
	default:
		return "a whole number"
	}
}
