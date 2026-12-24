package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/dockerrun"
)

// importDockerRun: flotila import docker-run [-project P] [-env E] [-o FILE]
// 'docker run …' | -- docker run … | - (stdin). Offline, like compose;
// --env-file files are read from the working directory.
func importDockerRun(args []string) error {
	fs := flag.NewFlagSet("import docker-run", flag.ContinueOnError)
	project := fs.String("project", "", "flotila project (default: the container's name)")
	env := fs.String("env", "production", "environment")
	out := fs.String("o", "", "output file (default stdout)")
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	cmd, err := dockerRunArg(fs.Args(), os.Stdin)
	if err != nil {
		return err
	}
	res, err := dockerrun.Convert(cmd)
	if err != nil {
		return err
	}
	doc, warnings, err := convertCompose("docker-run", res.Compose, *project, *env)
	if err != nil {
		return err
	}
	b, err := compose.YAML(doc)
	if err != nil {
		return err
	}
	for _, w := range append(res.Warnings, warnings...) {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if *out == "" {
		_, err = os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s; next: flotila plan -f %s\n", *out, *out)
	return nil
}

// dockerRunArg is the command line: one argument as written, several
// (after --) re-quoted for the shell splitter, or stdin for "-" / none.
func dockerRunArg(args []string, stdin io.Reader) (string, error) {
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "-":
		b, err := io.ReadAll(io.LimitReader(stdin, dockerrun.MaxBytes+1))
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(b)) == "" {
			return "", errors.New("usage: flotila import docker-run 'docker run …' (or the command on stdin)")
		}
		return string(b), nil
	case len(args) == 1:
		return args[0], nil
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " "), nil
}
