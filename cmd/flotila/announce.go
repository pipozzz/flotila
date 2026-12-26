package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Announcements (#794): the banners admins publish
// (docs/guide/ui.md#announcements). Before a command the CLI asks for
// them at most once an hour per server and account and prints on stderr
// the ones it has not printed yet, or not for a day (a stamp file in the
// user's cache directory; FLOTILA_NO_ANNOUNCEMENTS=1 turns it off), and
// flotila announcements lists them.

type cliAnnouncement struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Level       string    `json:"level"`
	Starts      time.Time `json:"starts"`
	Ends        time.Time `json:"ends"`
	Projects    []string  `json:"projects"`
	Dismissible bool      `json:"dismissible"`
	Active      bool      `json:"active"`
	Dismissed   bool      `json:"dismissed"`
}

// announceSkip: commands that print no announcements (signing in and
// out, shell completion, help, the list itself).
var announceSkip = []string{"login", "logout", "completion", "__complete", "help", "announcements", "version", "link", "unlink", "seal"}

const (
	announceCheck = time.Hour      // how often the server is asked
	announceEvery = 24 * time.Hour // how often one already printed is printed again
)

// announceOn: false in tests (no stamp files in the user's cache).
var announceOn = true

// announceStamp: when the server was last asked and when each
// announcement was last printed.
type announceStamp struct {
	Checked time.Time            `json:"checked"`
	Shown   map[string]time.Time `json:"shown,omitempty"`
}

// maybeAnnounce prints new active announcements before a command runs;
// it never fails the command.
func maybeAnnounce(cmd string) {
	if !announceOn || slices.Contains(announceSkip, cmd) || os.Getenv("FLOTILA_NO_ANNOUNCEMENTS") != "" {
		return
	}
	cfg := loadConfig()
	base, token := os.Getenv("FLOTILA_URL"), os.Getenv("FLOTILA_TOKEN")
	if base == "" {
		base = cfg.URL
		if token == "" {
			token = cfg.Token
		}
	}
	if base == "" || token == "" {
		return // not signed in (or a CI token exchange: not worth one here)
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte(base + "\n" + token))
	path := filepath.Join(dir, "flotila", "announced-"+hex.EncodeToString(sum[:8]))
	var st announceStamp
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &st)
	}
	now := time.Now()
	if now.Sub(st.Checked) < announceCheck && !st.Checked.After(now) {
		return
	}
	st.Checked = now
	c := newClientFrom(base, token)
	c.http.Timeout = 3 * time.Second
	var list []cliAnnouncement
	// A failure (an older server, none reachable) is stamped too: the
	// next try is an hour later, the command says what is wrong itself.
	if c.getJSON("/api/announcements", &list) == nil {
		shown := map[string]time.Time{}
		var print []cliAnnouncement
		for _, a := range list {
			at, ok := st.Shown[a.ID]
			if !ok || now.Sub(at) >= announceEvery || at.After(now) {
				print, at = append(print, a), now
			}
			shown[a.ID] = at
		}
		st.Shown = shown
		printAnnouncements(os.Stderr, print)
	}
	if b, err := json.Marshal(st); err == nil && os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		os.WriteFile(path, b, 0o600)
	}
}

func printAnnouncements(w io.Writer, list []cliAnnouncement) {
	for _, a := range list {
		tag := ""
		switch {
		case a.Dismissed:
			tag = " (dismissed)"
		case !a.Active:
			tag = " (not shown now)"
		}
		fmt.Fprintf(w, "[%s] %s%s\n", strings.ToUpper(oneLine(a.Level)), oneLine(a.Title), tag)
		lines := strings.Split(strings.TrimSpace(a.Body), "\n")
		for i, l := range lines {
			if l = strings.TrimRight(oneLine(l), " "); l == "" && i == 0 {
				break
			}
			if i == 6 {
				fmt.Fprintln(w, "    …")
				break
			}
			fmt.Fprintln(w, "    "+l)
		}
		if !a.Ends.IsZero() {
			fmt.Fprintf(w, "    (until %s)\n", a.Ends.Local().Format("Mon 2006-01-02 15:04"))
		}
	}
	if len(list) > 0 {
		fmt.Fprintln(w)
	}
}

// oneLine drops control and invisible formatting characters (bidi
// overrides) a server could put into a terminal.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
}

// cmdAnnouncements: flotila announcements [-all] [-json].
func cmdAnnouncements(args []string) error {
	fs := flag.NewFlagSet("announcements", flag.ContinueOnError)
	all := fs.Bool("all", false, "also the dismissed ones (admins: every announcement, scheduled and ended too)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/announcements"
	if *all {
		path += "?all=true"
	}
	b, _, err := c.do("GET", path, nil)
	if err != nil {
		return err
	}
	if *asJSON {
		_, err := os.Stdout.Write(b)
		return err
	}
	var list []cliAnnouncement
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no announcements")
		return nil
	}
	printAnnouncements(os.Stdout, list)
	return nil
}
