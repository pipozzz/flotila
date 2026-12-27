package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pipozzz/flotila/internal/seal"
)

// cmdSeal: flotila seal [-p PROJECT] [-key PUBKEY] KEY=VALUE... encrypts
// env values for flotila.yaml locally with the cluster's public key (from
// GET /api/seal/key unless -key gives it); the values never leave this
// machine in the clear. One value prints the sealed text alone, several
// print "KEY: sealed..." lines to paste into an env map.
func cmdSeal(args []string) error {
	fs := flag.NewFlagSet("seal", flag.ContinueOnError)
	project := fs.String("p", "", "bind the values to this project (they open only in its file)")
	key := fs.String("key", "", "the cluster's public key (base64; default: asked from the server)")
	printKey := fs.Bool("print-key", false, "print the cluster's public key and exit")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if !*printKey && len(pos) == 0 {
		return usagef("usage: flotila seal [-p PROJECT] [-key PUBKEY] KEY=VALUE... (KEY=- reads stdin) | -print-key")
	}
	pub := *key
	if pub == "" {
		c, err := newClient()
		if err != nil {
			return err
		}
		var k struct {
			ID     string `json:"key_id"`
			Public string `json:"public_key"`
		}
		if err := c.getJSON("/api/seal/key", &k); err != nil {
			return err
		}
		pub = k.Public
		if *printKey {
			if *asJSON {
				return c.printAnswer()
			}
			fmt.Println(pub)
			fmt.Fprintf(os.Stderr, "key %s\n", k.ID)
			return nil
		}
	} else if *printKey {
		if *asJSON {
			return printJSON(map[string]string{"public_key": pub})
		}
		fmt.Println(pub)
		return nil
	}
	stdinUsed := false
	var lines []string
	sealed := map[string]string{} // by key
	for _, a := range pos {
		name, val, ok := strings.Cut(a, "=")
		if !ok {
			return usagef("%q: give KEY=VALUE (or KEY=- for stdin)", a)
		}
		if val == "-" {
			if stdinUsed {
				return usagef("only one KEY=- (stdin) at a time")
			}
			stdinUsed = true
			b, err := io.ReadAll(io.LimitReader(os.Stdin, seal.MaxLen))
			if err != nil {
				return err
			}
			val = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
		}
		s, err := seal.Seal(pub, name, *project, val)
		if err != nil {
			return err
		}
		sealed[name] = s
		if len(pos) == 1 {
			lines = append(lines, s)
		} else {
			lines = append(lines, name+": "+s)
		}
	}
	if *asJSON {
		return printJSON(sealed)
	}
	fmt.Println(strings.Join(lines, "\n"))
	return nil
}
