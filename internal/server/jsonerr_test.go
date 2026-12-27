package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestReadableError(t *testing.T) {
	for body, want := range map[string]string{
		`{"services":[{"name":"web","command":"npm start"}]}`: `app production/web: services[0].command: want a list like ["npm", "start"], got text`,
		`{"services":[{"name":"web","port":"80"}]}`:           `app production/web: services[0].port: want a whole number, got text`,
		`{"services":{"web":{}}}`:                             `app production/web: services: want a list, got a mapping`,
		`{"image":["a"]}`:                                     `app production/web: image: want text, got a list`,
		`[]`:                                                  `app production/web: the value: want a mapping, got a list`,
	} {
		err := json.Unmarshal([]byte(body), &app.App{})
		if err == nil {
			t.Fatalf("%s: no error", body)
		}
		if got := readableError(fmt.Errorf("app production/web: %w", err)); got != want {
			t.Errorf("%s\n got %s\nwant %s", body, got, want)
		}
	}
	if got := readableError(errors.New("other")); got != "other" {
		t.Error(got)
	}
}
