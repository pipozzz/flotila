package main

// What every command shares about its output: -json prints one document on
// stdout, the API's answer as it is, and moves everything said to a person
// to stderr; errors carry the exit code (docs/guide/cli.md#scripts).

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// Exit codes. run, dev and exec pass their command's own status on, doctor
// has its own (0 ok, 1 warnings, 2 failures).
const (
	exitFailed   = 1
	exitUsage    = 2 // bad flags, missing arguments, an unknown command
	exitApproval = 3 // the server holds the change for an approval (202)
)

// exitCode ends the CLI with this status and no message (what there was
// to say is already printed).
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// usageError is a command called wrong: exit 2. usage is printed after it.
type usageError struct{ msg, usage string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{msg: fmt.Sprintf(format, args...)}
}

// errArgs: the usage printed with it says what is wanted.
var errArgs = usagef("wrong or missing arguments")

// approvalError is a change the server accepted (202) but holds until
// someone approves it: exit 3. body is the server's answer.
type approvalError struct {
	msg  string
	body []byte
}

func (e approvalError) Error() string { return e.msg }

// heldAnswer: whether a 202 answer means the change waits for an approval
// (a protected environment, or the two-person rule), not that something
// started in the background.
func heldAnswer(b []byte) (msg string, held bool) {
	var h struct {
		Message  string `json:"message"`
		Approval *struct {
			ID string `json:"id"`
		} `json:"approval"`
		AdminApproval json.RawMessage `json:"admin_approval"`
	}
	if json.Unmarshal(b, &h) != nil {
		return "", false
	}
	switch {
	case h.Approval != nil:
		return h.Message + "; it is applied when approved (flotila approvals)", true
	case len(h.AdminApproval) > 0:
		return h.Message, true
	}
	return "", false
}

// isHeld: err says that the change waits for an approval.
func isHeld(err error) bool {
	var ec exitCode
	var ae approvalError
	return errors.As(err, &ae) || errors.As(err, &ec) && ec == exitApproval
}

// exitStatus prints err and says what the CLI exits with.
func exitStatus(err error) int {
	var ec exitCode
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp): // cli printed the help
		return 0
	case errors.As(err, &ec):
		return int(ec)
	}
	fmt.Fprintln(os.Stderr, "flotila:", err)
	var ue usageError
	var ae approvalError
	switch {
	case errors.As(err, &ue):
		if ue.usage != "" {
			fmt.Fprintln(os.Stderr, ue.usage)
		}
		return exitUsage
	case errors.As(err, &ae):
		if jsonOut && ae.body != nil {
			printBody(ae.body)
		}
		return exitApproval
	}
	return exitFailed
}

// jsonOut: the running command got -json.
var jsonOut bool

// jsonFlag defines -json.
func jsonFlag(fs *flag.FlagSet) *bool {
	fs.BoolVar(&jsonOut, "json", false, "print the API's answer as JSON")
	return &jsonOut
}

// textOut is where text for a person goes: stdout, but stderr with -json.
func textOut() io.Writer {
	if jsonOut {
		return os.Stderr
	}
	return os.Stdout
}

func sayf(format string, args ...any) { fmt.Fprintf(textOut(), format, args...) }
func say(args ...any)                 { fmt.Fprintln(textOut(), args...) }

// printBody prints an API answer as one JSON document; an answer without
// a body is {"ok": true}.
func printBody(b []byte) error {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte(`{"ok":true}`)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(b), "", "  "); err != nil {
		return fmt.Errorf("the server's answer is no JSON: %w", err)
	}
	buf.WriteByte('\n')
	_, err := buf.WriteTo(os.Stdout)
	return err
}

// printAnswer prints the last answer the client got.
func (c *client) printAnswer() error { return printBody(c.last) }

// printFiltered prints an answer with only the entries of its list the
// command shows.
func printFiltered(b []byte, list string, keep func(map[string]any) bool) error {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return err
	}
	all, _ := doc[list].([]any)
	out := []any{}
	for _, x := range all {
		if m, ok := x.(map[string]any); ok && keep(m) {
			out = append(out, x)
		}
	}
	doc[list] = out
	return printJSON(doc)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// parseFlags parses a command's flags; a mistake is a usage error, -h a
// helpError. cli prints both.
func parseFlags(fs *flag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return helpError{fs}
	case err != nil:
		return usagef("%s", err)
	}
	return nil
}

// parseInterleaved lets flags follow positional arguments (env set -a X K=V).
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := parseFlags(fs, args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
