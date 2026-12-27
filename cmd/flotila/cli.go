package main

// Client commands: flotila export | plan | apply, against FLOTILA_URL, and
// flotila import compose (offline; heroku, render and kubernetes in paasimport.go). The developer commands are in devcli.go.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/templates"
	"github.com/pipozzz/flotila/internal/yamlx"
)

const cliUsage = `usage:
  flotila export <project> [-o flotila.yaml]   write the project as a file
  flotila plan  [-f flotila.yaml] [-prune]      show what apply would change
  flotila apply [-f flotila.yaml] [-prune] [-yes]
  flotila import compose [-f docker-compose.yml] -project P [-env production] [-o flotila.yaml]
                                               convert a compose file (offline;
                                               reads its env_file and config/secret
                                               files next to it; warnings on stderr)
  flotila import docker-run [-project P] [-env production] [-o flotila.yaml] 'docker run …'|-
                                               convert a docker run command (offline,
                                               like compose; - or nothing: stdin)
  flotila import heroku [DIR] [-project P] [-env E] [-repo URL] [-branch B] [-o flotila.yaml]
                                               convert DIR's Procfile and app.json
  flotila import render [render.yaml] [-project P] [-env E] [-repo URL] [-o flotila.yaml]
                                               convert a Render Blueprint
  flotila import kubernetes [-f FILE|DIR|-]... [-project P] [-env E] [-o flotila.yaml]
                                               convert Kubernetes manifests (helm
                                               template output too; - is stdin)
  flotila templates index [-dir .] [-key FILE]  write index.json (and index.json.sig
                                               with -key) for a template registry
  flotila templates keygen [-o FILE]            new signing key; prints the public key
  flotila templates save APP [-name N] [-values] [-replace] [-o FILE]
                                               save an app (project/env/name) as a
                                               custom template; -o writes the file instead

FLOTILA_URL (https://admin.example.com) and FLOTILA_TOKEN (an API token)
select the server (or what flotila login stored); FLOTILA_INSECURE=true
skips TLS verification (tests).
In the file, ${NAME} is replaced by the environment variable NAME (missing
ones are an error); write $${ for a literal ${.
-json prints the API's answer as one JSON document on stdout.
Exit codes: 0 done, 1 failed, 2 wrong usage, 3 waiting for an approval.
`

func isCLI(args []string) bool {
	if len(args) < 2 {
		return false
	}
	// The server takes flags only: a word is a command (an unknown one is
	// cli's to refuse).
	return args[1] != "" && !strings.HasPrefix(args[1], "-")
}

// cliCommands: the commands cli handles itself (the rest are devCommands).
var cliCommands = []string{"export", "plan", "apply", "import", "templates", "help"}

func runCLI(args []string) int {
	return exitStatus(cli(args))
}

func cli(args []string) error {
	cmd := args[1]
	maybeAnnounce(cmd)
	maybeUpdateNotice(cmd)
	if f, ok := devCommands[cmd]; ok {
		return f(args[2:])
	}
	if cmd == "import" {
		return importCmd(args[2:])
	}
	if cmd == "templates" {
		return templatesCmd(args[2:])
	}
	if !slices.Contains(cliCommands, cmd) {
		return usagef("unknown command %q (flotila help lists them)", cmd)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	file := fs.String("f", "flotila.yaml", "project file")
	out := fs.String("o", "", "output file (export; default stdout)")
	prune := fs.Bool("prune", false, "delete apps and databases the file does not name")
	yes := fs.Bool("yes", false, "apply without asking")
	asJSON := jsonFlag(fs)
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage+devUsage) }
	rest := args[2:]
	var project string
	if cmd == "export" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		project, rest = rest[0], rest[1:]
	}
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	if cmd == "export" && project == "" && fs.NArg() > 0 {
		project = fs.Arg(0)
	}
	if cmd == "help" {
		fmt.Fprint(os.Stderr, cliUsage+devUsage)
		return nil
	}
	if cmd == "export" && project == "" {
		return usagef("usage: flotila export PROJECT [-o FILE] [-json]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if cmd == "export" {
		path := "/api/projects/" + url.PathEscape(project) + "/export"
		if *asJSON {
			path += "?format=json"
		}
		b, _, err := c.do("GET", path, nil)
		if err != nil {
			return err
		}
		if *out == "" {
			_, err = os.Stdout.Write(b)
			return err
		}
		return os.WriteFile(*out, b, 0o644)
	}

	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	doc, err := interpolate(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", *file, err)
	}
	q := url.Values{}
	if *prune {
		q.Set("prune", "true")
	}
	b, _, err := c.do("POST", "/api/plan?"+q.Encode(), doc)
	if err != nil {
		return err
	}
	var pl cliPlan
	if err := json.Unmarshal(b, &pl); err != nil {
		return err
	}
	printPlan(pl)
	if cmd == "plan" || len(pl.Changes) == 0 {
		if *asJSON {
			return c.printAnswer()
		}
		return nil
	}
	if !*yes {
		sayf("\nApply these changes? Only 'yes' is accepted: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return errors.New("not applied")
		}
	}
	q.Set("plan", pl.ID)
	// If-Match: the records the plan changes must still be as planned
	// (also in fields the file does not set).
	var hdr map[string]string
	if pl.ETag != "" {
		hdr = map[string]string{"If-Match": pl.ETag}
	}
	b, code, err := c.doHeader("POST", "/api/apply?"+q.Encode(), doc, hdr)
	if err != nil && code != http.StatusUnprocessableEntity {
		return err
	}
	var res cliPlan
	json.Unmarshal(b, &res)
	if *asJSON {
		if err := printBody(b); err != nil {
			return err
		}
	}
	say()
	held := 0
	for _, ch := range res.Changes {
		switch {
		case ch.Approval != "":
			held++
			sayf("  waits   %s %s (%s): approval %s\n", ch.Kind, ch.ID, ch.Action, ch.Approval)
		case ch.Done:
			sayf("  done    %s %s (%s)\n", ch.Kind, ch.ID, ch.Action)
		case ch.Error != "":
			sayf("  FAILED  %s %s: %s\n", ch.Kind, ch.ID, ch.Error)
		default:
			sayf("  skipped %s %s\n", ch.Kind, ch.ID)
		}
	}
	if code != http.StatusOK {
		return errors.New("apply stopped at the first failure")
	}
	if held > 0 {
		sayf("\n%d change(s) in protected environments wait for an approval (Approvals page, or flotila approvals).\n", held)
		return exitCode(exitApproval)
	}
	say("\nApplied. Deployments roll out in Nomad now; follow them in the UI.")
	return nil
}

// importCompose: flotila import compose. Needs no server.
func importCompose(args []string) error {
	if len(args) == 0 || args[0] != "compose" {
		fmt.Fprint(os.Stderr, cliUsage)
		return usagef("import: compose, docker-run, heroku or render")
	}
	fs := flag.NewFlagSet("import compose", flag.ContinueOnError)
	file := fs.String("f", "", "compose file (default compose.yaml, compose.yml, docker-compose.yml or docker-compose.yaml)")
	project := fs.String("project", "", "flotila project (default: the compose file's name)")
	env := fs.String("env", "production", "environment")
	out := fs.String("o", "", "output file (default stdout)")
	sizes := fs.Bool("size-presets", false, "round CPU and memory up to the nearest default size preset (xs-xl)")
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *file == "" {
		for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
			if _, err := os.Stat(f); err == nil {
				*file = f
				break
			}
		}
		if *file == "" {
			return usagef("no compose.yaml or docker-compose.yml here; give one with -f")
		}
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	doc, warnings, err := convertCompose(*file, raw, *project, *env)
	if err != nil {
		return fmt.Errorf("%s: %w", *file, err)
	}
	if *sizes {
		warnings = append(warnings, app.SnapToPresets(doc, app.DefaultSizePresets())...)
	}
	b, err := compose.YAML(doc)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if *out == "" {
		_, err = os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d warnings); next: flotila plan -f %s\n", *out, len(warnings), *out)
	return nil
}

// templatesCmd: tools for maintainers of a template registry. Offline.
func templatesCmd(args []string) error {
	if len(args) > 0 && args[0] == "save" {
		return templatesSave(args[1:])
	}
	if len(args) == 0 || (args[0] != "index" && args[0] != "keygen") {
		fmt.Fprint(os.Stderr, cliUsage)
		return usagef("templates: index, keygen or save")
	}
	fs := flag.NewFlagSet("templates "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", ".", "registry repository (templates/<name>/template.yaml)")
	key := fs.String("key", "", "private key file (from keygen) to sign index.json")
	out := fs.String("o", "flotila-templates.key", "keygen: private key file")
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if args[0] == "keygen" {
		priv, pub := templates.GenerateKey()
		f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(f, priv); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote the private key to %s (keep it secret, e.g. a CI secret)\npublic key for the registry in flotila:\n", *out)
		fmt.Println(pub)
		return nil
	}
	idx, err := templates.BuildIndex(*dir)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dir, "index.json"), idx, 0o644); err != nil {
		return err
	}
	if *key != "" {
		priv, err := os.ReadFile(*key)
		if err != nil {
			return err
		}
		sig, err := templates.Sign(string(priv), idx)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*dir, "index.json.sig"), sig, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintln(os.Stderr, "wrote", filepath.Join(*dir, "index.json"))
	return nil
}

// templatesSave: flotila templates save APP: the app as a template, saved
// on the server or (-o) written to a file.
func templatesSave(args []string) error {
	a := newAppFlags("templates save", false)
	name := a.fs.String("name", "", "template name (default: the app's name)")
	values := a.fs.Bool("values", false, "current env values as the inputs' defaults (project admin; never secret keys)")
	replace := a.fs.Bool("replace", false, "replace a custom template of that name")
	out := a.fs.String("o", "", "write the YAML to this file (- for stdout) instead of saving it")
	a.fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 {
		return usagef("templates save: one app")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var res struct {
		Name  string   `json:"name"`
		YAML  string   `json:"yaml"`
		Notes []string `json:"notes"`
		Saved bool     `json:"saved"`
	}
	body := map[string]any{"name": *name, "include_values": *values, "save": *out == "", "replace": *replace}
	if err := c.doJSON("POST", appPath(id, "/template"), body, &res); err != nil {
		return err
	}
	for _, n := range res.Notes {
		fmt.Fprintln(os.Stderr, "note:", n)
	}
	if *asJSON {
		return c.printAnswer()
	}
	switch {
	case *out == "-":
		_, err = os.Stdout.WriteString(res.YAML)
		return err
	case *out != "":
		if err := os.WriteFile(*out, []byte(res.YAML), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote %s; add it with PUT /api/templates/%s\n", *out, res.Name)
		return nil
	}
	fmt.Printf("saved the template %s; deploy it from the Templates page or POST /api/templates/%s/deploy\n", res.Name, res.Name)
	return nil
}

type cliPlan struct {
	ID      string `json:"plan_id"`
	ETag    string `json:"etag"`
	Changes []struct {
		Kind, ID, Action, Error, Approval, ETag string
		Fields                                  []string
		Done                                    bool
		Policy                                  *struct{ Deny, Warn []string }
	} `json:"changes"`
	Notes []string `json:"notes"`
}

func printPlan(pl cliPlan) {
	sym := map[string]string{"create": "+", "update": "~", "delete": "-"}
	n := map[string]int{}
	denied := 0
	for _, c := range pl.Changes {
		n[c.Action]++
		line := fmt.Sprintf("%s %-8s %s", sym[c.Action], c.Kind, c.ID)
		if len(c.Fields) > 0 {
			line += "  (" + strings.Join(c.Fields, ", ") + ")"
		}
		say(line)
		if c.Policy != nil {
			for _, m := range c.Policy.Deny {
				say("    policy (denied):", m)
				denied++
			}
			for _, m := range c.Policy.Warn {
				say("    policy (warning):", m)
			}
		}
	}
	for _, note := range pl.Notes {
		say("  note:", note)
	}
	if len(pl.Changes) == 0 {
		say("No changes: the project matches the file.")
		return
	}
	sayf("\nPlan: %d to create, %d to change, %d to delete.\n", n["create"], n["update"], n["delete"])
	if denied > 0 {
		sayf("%d policy violation(s) deny changes: apply stops at the first one.\n", denied)
	}
}

var varRe = regexp.MustCompile(`\$\$\{|\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// interpolate parses the file and replaces ${NAME} in its string values
// with environment variables, so a secret never has to be YAML-escaped.
// It returns JSON.
func interpolate(b []byte) ([]byte, error) {
	js, err := yamlx.ToJSON(b)
	if err != nil {
		return nil, err
	}
	var doc any
	if err := json.Unmarshal(js, &doc); err != nil {
		return nil, err
	}
	var missing []string
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return varRe.ReplaceAllStringFunc(x, func(m string) string {
				if m == "$${" {
					return "${"
				}
				name := m[2 : len(m)-1]
				val, ok := os.LookupEnv(name)
				if !ok {
					missing = append(missing, name)
				}
				return val
			})
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return v
	}
	doc = walk(doc)
	if len(missing) > 0 {
		return nil, fmt.Errorf("environment variables not set: %s", strings.Join(missing, ", "))
	}
	return json.Marshal(doc)
}

type client struct {
	base, token string
	http        *http.Client
	stream      func(ctx context.Context, path string) (io.ReadCloser, error)
	tls         *tls.Config
	last        []byte // the body of the last answer (printAnswer)
	// ctx ends the client's requests and waits (flotila ui; nil: never),
	// reason is a session's reason in place of FLOTILA_REASON.
	ctx    context.Context
	reason string
}

func (c *client) context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

// sleep waits for d, or less with the error of the client's context.
func (c *client) sleep(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-c.context().Done():
		return c.context().Err()
	case <-t.C:
		return nil
	}
}

// authorize sets the client's credential and the reason it was given.
func (c *client) authorize(h http.Header) {
	authorize(h, c.token)
	if c.reason != "" {
		h.Set("X-Flotila-Reason", c.reason)
	}
}

// newClient: FLOTILA_URL and FLOTILA_TOKEN, else what login stored.
func newClient() (*client, error) {
	cfg := loadConfig()
	base, token := os.Getenv("FLOTILA_URL"), os.Getenv("FLOTILA_TOKEN")
	if base == "" {
		base = cfg.URL
		if token == "" {
			token = cfg.Token
		}
	}
	if base == "" {
		return nil, errors.New("no server: run flotila login, or set FLOTILA_URL and FLOTILA_TOKEN")
	}
	if token == "" && os.Getenv("FLOTILA_OIDC") == "true" {
		t, err := ciToken(base)
		if err != nil {
			return nil, fmt.Errorf("FLOTILA_OIDC: %w", err)
		}
		token = t
	}
	return newClientFrom(base, token), nil
}

// ciToken exchanges the CI job's OIDC ID token for a short-lived flotila
// token (a project's CI trust rule must match it): GitHub Actions asks
// the runner for one (permissions: id-token: write), elsewhere it is
// FLOTILA_ID_TOKEN (GitLab: id_tokens: FLOTILA_ID_TOKEN: aud: flotila).
func ciToken(base string) (string, error) {
	aud := os.Getenv("FLOTILA_OIDC_AUDIENCE")
	if aud == "" {
		aud = "flotila"
	}
	idt := os.Getenv("FLOTILA_ID_TOKEN")
	if u, rt := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN"); idt == "" && u != "" && rt != "" {
		req, err := http.NewRequest("GET", u+"&audience="+url.QueryEscape(aud), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+rt)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", fmt.Errorf("GitHub ID token: %w", err)
		}
		defer resp.Body.Close()
		var v struct {
			Value string `json:"value"`
		}
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&v) != nil || v.Value == "" {
			return "", fmt.Errorf("GitHub ID token: HTTP %d (does the job have permissions: id-token: write?)", resp.StatusCode)
		}
		idt = v.Value
	}
	if idt == "" {
		return "", errors.New("no ID token: run in GitHub Actions with permissions: id-token: write, or set FLOTILA_ID_TOKEN")
	}
	body, _ := json.Marshal(map[string]string{"token": idt, "project": os.Getenv("FLOTILA_PROJECT")})
	out, _, err := newClientFrom(base, "").do("POST", "/api/auth/ci-token", body)
	if err != nil {
		return "", err
	}
	var r struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.Token == "" {
		return "", errors.New("no token in the answer")
	}
	return r.Token, nil
}

func newClientFrom(base, token string) *client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	var tc *tls.Config
	if os.Getenv("FLOTILA_INSECURE") == "true" {
		tc = &tls.Config{InsecureSkipVerify: true}
		tr.TLSClientConfig = tc
	}
	c := &client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Transport: tr, Timeout: 10 * time.Minute}, tls: tc}
	streams := &http.Client{Transport: tr} // no timeout: logs -f runs until interrupted
	c.stream = func(ctx context.Context, path string) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
		if err != nil {
			return nil, err
		}
		authorize(req.Header, c.token)
		resp, err := streams.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			return nil, fmt.Errorf("%s (HTTP %d)", apiError(b), resp.StatusCode)
		}
		return resp.Body, nil
	}
	return c
}

// getJSON GETs path and decodes the answer into v.
func (c *client) getJSON(path string, v any) error {
	b, _, err := c.do("GET", path, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// apiError is the API's {"error": …} message, or the body itself.
func apiError(b []byte) string {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		if e.Code == "reauth_required" {
			// Step-up re-authentication applies to browser sessions only.
			return "reauth_required: this action needs a recent sign-in or confirmation of a browser session; confirm in the UI, or use an API token (flotila login), which is not affected"
		}
		return e.Error
	}
	return strings.TrimSpace(string(b))
}

// overrideFreeze: FLOTILA_OVERRIDE_FREEZE=true sends writes during a
// deploy freeze (admins of the project only; recorded in the audit log).
func overrideFreeze(method, path string) string {
	if method == http.MethodGet || os.Getenv("FLOTILA_OVERRIDE_FREEZE") != "true" {
		return path
	}
	if strings.Contains(path, "?") {
		return path + "&override_freeze=true"
	}
	return path + "?override_freeze=true"
}

func (c *client) do(method, path string, body []byte) ([]byte, int, error) {
	return c.doHeader(method, path, body, nil)
}

// doHeader is do with extra request headers (If-Match).
func (c *client) doHeader(method, path string, body []byte, hdr map[string]string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(c.context(), method, c.base+overrideFreeze(method, path), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	c.authorize(req.Header)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	c.last = b
	if resp.StatusCode == http.StatusPreconditionFailed {
		return b, resp.StatusCode, fmt.Errorf("%s (HTTP 412; nothing was changed: run the command again)", apiError(b))
	}
	if resp.StatusCode == http.StatusLocked {
		return b, resp.StatusCode, fmt.Errorf("%s (HTTP 423; an admin of the project overrides with FLOTILA_OVERRIDE_FREEZE=true)", apiError(b))
	}
	if resp.StatusCode >= 300 {
		return b, resp.StatusCode, fmt.Errorf("%s (HTTP %d)", apiError(b), resp.StatusCode)
	}
	if resp.StatusCode == http.StatusAccepted {
		// Held for an approval: nothing changed yet.
		if msg, held := heldAnswer(b); held {
			return b, resp.StatusCode, approvalError{msg, b}
		}
	}
	return b, resp.StatusCode, nil
}

// doJSON sends body (nil: none) as JSON and decodes the answer into v.
func (c *client) doJSON(method, path string, body, v any) error {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return err
		}
	}
	out, _, err := c.do(method, path, b)
	if err != nil {
		return err
	}
	if v == nil || len(out) == 0 { // e.g. a 204 of a DELETE
		return nil
	}
	return json.Unmarshal(out, v)
}

// authorize sets a request's credential: the token, and with
// FLOTILA_BREAK_GLASS the reason a root token restricted to break-glass
// use needs (docs/guide/hardening.md).
func authorize(h http.Header, token string) {
	if token == "" {
		return
	}
	h.Set("Authorization", "Bearer "+token)
	if v := strings.TrimSpace(os.Getenv("FLOTILA_BREAK_GLASS")); v != "" {
		h.Set("X-Flotila-Break-Glass", v)
	}
	// The reason of a session (exec, cp, proxy, console writes; session.go).
	if v := strings.TrimSpace(os.Getenv(reasonEnv)); v != "" {
		h.Set("X-Flotila-Reason", v)
	}
}
