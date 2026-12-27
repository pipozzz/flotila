package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"
)

const apiUsage = `usage: flotila api [METHOD] /api/PATH [-d JSON|@FILE|-] [-H "Name: value"]... [-i]
       flotila api -list [TEXT]`

// cmdAPI: flotila api calls any route of the API with the CLI's server
// and token, or lists the routes from the server's OpenAPI description.
func cmdAPI(args []string) error {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	data := fs.String("d", "", "request body: JSON, @FILE, or - for stdin (the method defaults to POST)")
	include := fs.Bool("i", false, "print the answer's status and headers too")
	list := fs.Bool("list", false, "list the API's routes (those containing TEXT)")
	hdr := http.Header{}
	fs.Func("H", `request header "Name: value" (repeatable)`, func(s string) error {
		name, value, ok := strings.Cut(s, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return usagef(`want "Name: value"`)
		}
		if strings.EqualFold(name, "Authorization") {
			return usagef("the CLI's own token is sent; choose another with FLOTILA_TOKEN")
		}
		hdr.Add(name, strings.TrimSpace(value))
		return nil
	})
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if *list {
		c, err := newClient()
		if err != nil {
			return err
		}
		return apiList(c, strings.Join(pos, " "))
	}
	hasBody := flagSet(fs, "d")
	method := http.MethodGet
	if hasBody {
		method = http.MethodPost
	}
	switch len(pos) {
	case 1:
	case 2:
		method, pos = strings.ToUpper(pos[0]), pos[1:]
	default:
		return usagef(apiUsage)
	}
	p := pos[0]
	if err := checkAPIPath(p); err != nil {
		return err
	}
	var body []byte
	if hasBody {
		if body, err = apiBody(*data); err != nil {
			return err
		}
		if hdr.Get("Content-Type") == "" {
			hdr.Set("Content-Type", "application/json")
		}
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	resp, err := c.raw(method, p, body, hdr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if *include {
		fmt.Println(resp.Proto, resp.Status)
		resp.Header.Write(os.Stdout)
		fmt.Println()
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if err := writeAPIBody(os.Stderr, resp); err != nil {
			return err
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			return fmt.Errorf("HTTP %s: redirect to %q not followed", resp.Status, loc)
		}
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	if resp.StatusCode != http.StatusAccepted {
		return writeAPIBody(os.Stdout, resp)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	if err := writeAPIBody(os.Stdout, resp); err != nil {
		return err
	}
	if _, held := heldAnswer(b); held {
		return exitCode(exitApproval)
	}
	return nil
}

// checkAPIPath accepts only paths of the configured server's API: the
// token must not go anywhere else.
func checkAPIPath(p string) error {
	u, err := url.Parse(p)
	if err != nil {
		return usagef("bad path %q", p)
	}
	// u.Path is decoded, so %2e%2e counts as "..".
	if u.IsAbs() || u.Host != "" || !strings.HasPrefix(p, "/api/") || !strings.HasPrefix(path.Clean(u.Path), "/api/") {
		return usagef("want a path of the server's API, /api/..., not %q", p)
	}
	if strings.Contains(p, "#") {
		return usagef("%s", "the path contains #; write it as %23")
	}
	return nil
}

func apiBody(d string) ([]byte, error) {
	if d == "-" {
		return io.ReadAll(os.Stdin)
	}
	if name, ok := strings.CutPrefix(d, "@"); ok {
		return os.ReadFile(name)
	}
	return []byte(d), nil
}

// raw sends a request and returns whatever the server answers. It never
// follows a redirect (the token and the body would go along) and has no
// overall timeout: some routes stream.
func (c *client) raw(method, path string, body []byte, hdr http.Header) (*http.Response, error) {
	req, err := http.NewRequest(method, c.base+overrideFreeze(method, path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	authorize(req.Header, c.token)
	return (&http.Client{Transport: c.http.Transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}).Do(req)
}

// writeAPIBody copies the answer's body as it is; JSON is indented when
// f is a terminal.
func writeAPIBody(f *os.File, resp *http.Response) error {
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt != "application/json" || !term.IsTerminal(int(f.Fd())) {
		_, err := io.Copy(f, resp.Body)
		return err
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	_, err = f.Write(indentJSON(b))
	return err
}

// indentJSON indents b and ends it with a newline; what is not JSON
// stays as it is.
func indentJSON(b []byte) []byte {
	var out bytes.Buffer
	if json.Indent(&out, bytes.TrimSpace(b), "", "  ") != nil {
		return b
	}
	out.WriteByte('\n')
	return out.Bytes()
}

// apiList prints method, path and summary of the routes containing text,
// from the server's own OpenAPI description.
func apiList(c *client, text string) error {
	resp, err := c.raw("GET", "/api/openapi.json", nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s (HTTP %d)", apiError(b), resp.StatusCode)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Summary     string `json:"summary"`
			Description string `json:"description"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return err
	}
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		if strings.HasPrefix(p, "/api/") { // the others are not for flotila api
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	text = strings.ToLower(text)
	found := false
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, p := range paths {
		for _, m := range []string{"get", "post", "put", "patch", "delete"} {
			op, ok := doc.Paths[p][m]
			if !ok {
				continue
			}
			sum := op.Summary
			if sum == "" {
				sum = op.Description
			}
			m = strings.ToUpper(m)
			if !strings.Contains(strings.ToLower(m+" "+p+" "+sum), text) {
				continue
			}
			found = true
			fmt.Fprintf(tw, "%s\t%s\t%s\n", m, p, sum)
		}
	}
	if !found {
		return fmt.Errorf("no route contains %q", text)
	}
	return tw.Flush()
}
