package main

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/dockerrun"
)

func TestDockerRunArg(t *testing.T) {
	got, err := dockerRunArg([]string{"docker", "run", "-e", "A=it's", "nginx"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	words, _, err := dockerrun.Split(got)
	if err != nil || strings.Join(words, "|") != "docker|run|-e|A=it's|nginx" {
		t.Fatalf("%q -> %q %v", got, words, err)
	}
	if got, _ := dockerRunArg([]string{"docker run nginx"}, nil); got != "docker run nginx" {
		t.Fatal(got)
	}
	if got, _ := dockerRunArg([]string{"-"}, strings.NewReader("docker run x\n")); got != "docker run x\n" {
		t.Fatal(got)
	}
	if _, err := dockerRunArg(nil, strings.NewReader("  ")); err == nil {
		t.Fatal("empty stdin accepted")
	}
}
