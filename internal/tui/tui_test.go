package tui

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var update = flag.Bool("update", false, "write the frames in testdata")

var t0 = time.Date(2026, 12, 27, 12, 3, 4, 0, time.UTC)

// fake is a server in memory.
type fake struct {
	mu        sync.Mutex
	usage     Usage
	usageErr  error
	alerts    []Alert
	alertsErr error
	app       App
	appErr    error
	appWait   chan struct{}
	detail    Detail
	detailErr error
	lines     []string
	logsEnded chan struct{}
	deployErr error
	needs     bool
	back      RollbackTo
	calls     []string
}

func (f *fake) call(format string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
}

func (f *fake) called(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == s {
			return true
		}
	}
	return false
}

func (f *fake) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fake) Me(context.Context) (User, error) { return User{"jana", "deployer"}, nil }
func (f *fake) Projects(context.Context) ([]Project, error) {
	return []Project{{"shop", []string{"production", "staging"}, map[string]int{"production": 3, "staging": 1}}, {"blog", []string{"production"}, map[string]int{"production": 1}}}, nil
}
func (f *fake) Usage(_ context.Context, p, e string) (Usage, error) {
	f.call("usage %s/%s", p, e)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.usage, f.usageErr
}
func (f *fake) Alerts(context.Context) ([]Alert, error) { return f.alerts, f.alertsErr }
func (f *fake) App(ctx context.Context, id string) (App, error) {
	if f.appWait != nil {
		select {
		case <-f.appWait:
		case <-ctx.Done():
			return App{}, ctx.Err()
		}
	}
	return f.app, f.appErr
}
func (f *fake) Detail(context.Context, Target) (Detail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.detail, f.detailErr
}
func (f *fake) Logs(ctx context.Context, t Target, inst string, each func(string)) error {
	f.call("logs %s %s", t.ID, inst)
	for _, l := range f.lines {
		each(l)
	}
	<-ctx.Done()
	close(f.logsEnded)
	return nil
}
func (f *fake) Deploy(_ context.Context, id string, build bool, reason string, say func(string)) (string, error) {
	f.call("deploy %s %v %q", id, build, reason)
	say("rolling out")
	f.mu.Lock()
	defer f.mu.Unlock()
	return "version 12 is live", f.deployErr
}
func (f *fake) RollbackTarget(context.Context, string) (RollbackTo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.back, nil
}
func (f *fake) Rollback(_ context.Context, id string, to RollbackTo, reason string, say func(string)) (string, error) {
	f.call("rollback %s %s", id, to)
	return "version 13 is live", nil
}
func (f *fake) ShellNeedsReason(context.Context, Target) (bool, error) { return f.needs, nil }
func (f *fake) Shell(_ context.Context, t Target, inst, reason string) error {
	f.call("shell %s %s %q", t.ID, inst, reason)
	return nil
}
func (f *fake) Open(t Target) (string, error) { return "https://admin.example.com/#/" + t.ID, nil }

func n(v int) *int { return &v }

func app(p, e, name, svc, status string, run, want, cpu, mem int) UsageRow {
	return UsageRow{Kind: KindApp, ID: p + "--" + e + "--" + name, Project: p, Environment: e, Name: name, Service: svc, Status: status,
		Running: run, Desired: want, CPU: n(cpu), CPUReserved: 200 * want, MemoryMB: n(mem), MemoryReservedMB: 256 * want}
}

func newFake() *fake {
	db := app("shop", "production", "main", "", "running", 1, 1, 40, 180)
	db.Kind, db.AddonKind = KindAddon, "postgres"
	worker := app("shop", "production", "web", "worker", "running", 1, 2, 15, 90)
	worker.Restarts = 4
	return &fake{
		back: RollbackTo{Build: "b41"},
		usage: Usage{Rows: []UsageRow{db, app("shop", "production", "web", "web", "running", 2, 2, 120, 300), worker,
			app("shop", "production", "api", "web", "running", 1, 1, 60, 128), app("shop", "staging", "web", "web", "paused", 0, 0, 0, 0),
			app("blog", "production", "ghost", "web", "running", 0, 1, 0, 0)}},
		alerts: []Alert{{Key: "crash_loop/shop--production--web/worker", Rule: "crash_loop", Name: "shop--production--web", Detail: "worker restarted 4 times in 10 min", Since: t0.Add(-12 * time.Minute)},
			{Key: "node_down/n1", Rule: "node_down", Silenced: true}},
		app: App{Image: "registry.example.com/shop--production--web:41", Repo: "https://git.example.com/shop/web", Ref: "main", Build: true, Domain: "https://shop.example.com"},
		detail: Detail{App: App{Image: "registry.example.com/shop--production--web:41", Domain: "https://shop.example.com"},
			Instances: []Instance{{ID: "1f2e3d4c", Service: "web", Status: "running", Health: "healthy", Node: "node-1", Version: 12},
				{ID: "5a6b7c8d", Service: "web", Status: "running", Health: "healthy", Node: "node-2", Version: 12},
				{ID: "9e8d7c6b", Service: "worker", Status: "running", Health: "unhealthy", Node: "node-1", Version: 12}},
			Deploys: []Deploy{{Seq: 12, Time: t0.Add(-2 * time.Hour), By: "jana", Image: "registry.example.com/shop--production--web:41", Commit: "4f2a9c1d77", Current: true},
				{Seq: 11, Time: t0.Add(-72 * time.Hour), By: "ci:shop/main", Image: "registry.example.com/shop--production--web:40", Commit: "a01b2c3d44"}}},
		lines:     []string{"web/1f2e3d4c | GET / 200 3ms", "web/1f2e3d4c | \x1b[31mERROR\x1b[0m payment failed", "worker/9e8d7c6b | job 17 done"},
		logsEnded: make(chan struct{}),
	}
}

// drive runs the model as Bubble Tea does: Update on one goroutine, the
// commands on others.
type drive struct {
	t      *testing.T
	m      *Model
	f      *fake
	ch     chan tea.Msg
	cancel context.CancelFunc
	quit   bool
	execs  int
}

func open(t *testing.T, f *fake, w, h int) *drive {
	ctx, cancel := context.WithCancel(context.Background())
	d := &drive{t: t, f: f, ch: make(chan tea.Msg, 1000), cancel: cancel}
	d.m = newModel(ctx, f, "admin.example.com", "", "")
	d.m.now = func() time.Time { return t0 }
	d.m.lastKey = t0
	d.m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	d.exec(d.m.Init())
	t.Cleanup(func() {
		cancel()
		for end := time.Now().Add(2 * time.Second); d.m.busy.Load() > 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("%d commands still run after the end", d.m.busy.Load())
				return
			}
		}
	})
	d.until("the first load", func() bool { return d.m.have && d.m.pending == 0 })
	return d
}

func (d *drive) exec(c tea.Cmd) {
	if c == nil {
		return
	}
	go func() {
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			for _, c := range msg {
				d.exec(c)
			}
		default:
			d.ch <- msg
		}
	}()
}

func (d *drive) send(msg tea.Msg) {
	switch {
	case msg == tea.Quit():
		d.quit = true
		return
	case fmt.Sprintf("%T", msg) == "tea.execMsg":
		d.execs++
		return
	}
	_, c := d.m.Update(msg)
	d.exec(c)
	d.frame() // every state must draw
}

func (d *drive) until(what string, ok func() bool) {
	d.t.Helper()
	end := time.After(5 * time.Second)
	for !ok() {
		select {
		case msg := <-d.ch:
			d.send(msg)
		case <-end:
			d.t.Fatalf("waited for %s; the screen is\n%s", what, d.frame())
		}
	}
}

func (d *drive) sees(s string) {
	d.t.Helper()
	d.until(fmt.Sprintf("%q", s), func() bool { return strings.Contains(d.frame(), s) })
}

// keys types them: names in <>, everything else by letter.
func (d *drive) keys(s string) {
	for s != "" {
		k := tea.KeyPressMsg{}
		if name, rest, ok := strings.Cut(strings.TrimPrefix(s, "<"), ">"); ok && s[0] == '<' {
			s = rest
			k.Code = map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp, "down": tea.KeyDown, "end": tea.KeyEnd,
				"home": tea.KeyHome, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "left": tea.KeyLeft, "right": tea.KeyRight, "backspace": tea.KeyBackspace, "ctrl+c": 'c'}[name]
			if name == "ctrl+c" {
				k.Mod = tea.ModCtrl
			}
		} else {
			r := []rune(s)[0]
			s = s[len(string(r)):]
			k.Code, k.Text = r, string(r)
		}
		d.send(k)
	}
}

// frame is the screen without its styles; it has the size of the
// terminal and nothing but text and colours.
func (d *drive) frame() string {
	d.t.Helper()
	raw := d.m.frame()
	lines := strings.Split(raw, "\n")
	if len(lines) != d.m.h && d.m.h >= minHeight && d.m.w >= minWidth {
		d.t.Fatalf("%d lines on a terminal of %d:\n%s", len(lines), d.m.h, raw)
	}
	if last := lines[len(lines)-1]; d.m.w >= 80 && strings.Contains(last, "…") {
		d.t.Fatalf("the keys do not fit: %q", last)
	}
	for i, l := range lines {
		if w := ansi.StringWidthWc(l); w > d.m.w {
			d.t.Fatalf("line %d has %d cells of %d: %q", i, w, d.m.w, l)
		}
		l = ansi.Strip(l)
		for _, r := range l {
			if r < 0x20 || r >= 0x7f && r < 0xa0 {
				d.t.Fatalf("a control character in %q", l)
			}
		}
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

func TestFrames(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {140, 40}} {
		check := func(d *drive, name string) {
			t.Helper()
			path := filepath.Join("testdata", fmt.Sprintf("%s_%dx%d.txt", name, size[0], size[1]))
			got := d.frame() + "\n"
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("%s changed (go test ./internal/tui -update):\n%s", path, got)
			}
		}
		d := open(t, newFake(), size[0], size[1])
		check(d, "list")
		d.keys("<tab><down><down><down><down><enter>")
		d.until("the environment", func() bool { return d.m.pending == 0 })
		check(d, "environment")
		d.keys("d")
		d.sees("It builds")
		check(d, "question")
		d.keys("n?")
		check(d, "help")
		d.keys("qa")
		check(d, "alerts")
		d.keys("q<down><enter>")
		d.sees("LAST DEPLOYS")
		d.sees("jana")
		d.keys("<down>")
		check(d, "detail")
		d.keys("<up>l")
		d.sees("job 17")
		check(d, "logs")
	}
}

func TestStates(t *testing.T) {
	f := newFake()
	f.usageErr = errors.New("connection refused")
	d := open2(t, f)
	d.sees("Could not load the apps")
	d.sees("connection refused")
	f.set(func() { f.usageErr = nil; f.usage = Usage{} })
	d.exec(d.m.refresh())
	d.sees("No apps or add-ons here yet")
	f.set(func() { f.usage = newFake().usage; f.usage.MetricsError = "no Prometheus" })
	d.exec(d.m.refresh())
	d.sees("No CPU and memory use: no Prometheus")

	// A failing refresh keeps the rows, says so and waits longer each time.
	f.set(func() { f.usageErr = &Error{502, "no leader"} })
	last := refreshEvery
	for i := 0; i < 5; i++ {
		d.exec(d.m.refresh())
		d.until("the refresh", func() bool { return d.m.pending == 0 })
		if every := d.m.interval(); every < last || every > refreshMax || i == 0 && every <= refreshEvery {
			t.Fatalf("after %d failures: every %s", i+1, every)
		} else {
			last = every
		}
	}
	if s := d.frame(); !strings.Contains(s, "stale since 12:03:04: no leader") || !strings.Contains(s, "ghost") {
		t.Fatalf("no stale mark or no rows:\n%s", s)
	}
}

// open2 opens without waiting for a good answer.
func open2(t *testing.T, f *fake) *drive {
	good := f.usageErr
	f.usageErr = nil
	d := open(t, f, 80, 24)
	d.m.have, d.m.rows = false, nil
	f.set(func() { f.usageErr = good })
	d.exec(d.m.refresh())
	return d
}

func TestAlertsForAdminsOnly(t *testing.T) {
	f := newFake()
	f.alertsErr = &Error{403, "admins only"}
	d := open(t, f, 80, 24)
	d.sees("alerts: admins only")
	if d.m.loadErr != "" || d.m.fails != 0 {
		t.Fatal("a role without alerts is no failure")
	}
}

func TestFilterAndScope(t *testing.T) {
	d := open(t, newFake(), 80, 24)
	d.keys("/POST")
	if s := d.frame(); !strings.Contains(s, "main") || strings.Contains(s, "ghost") || d.m.sel != "shop--production--main" {
		t.Fatalf("filter:\n%s", s)
	}
	d.keys("<enter>")
	d.keys("<esc>/zzz")
	d.sees("Nothing matches")
	d.keys("d<enter>")
	d.keys("d") // nothing is selected
	if d.m.ask != nil {
		t.Fatal("a question without a row")
	}
	d.keys("<esc><tab><home><down><enter>") // blog
	d.sees("production/ghost")
	d.until("the scope", func() bool { return d.f.called("usage blog/") })
	if strings.Contains(d.frame(), "worker") || d.m.sel != "blog--production--ghost" {
		t.Fatalf("scope:\n%s", d.frame())
	}
	// Keys of a row do nothing while the project list has the focus.
	d.keys("<tab>ds")
	if d.m.ask != nil {
		t.Fatal("an action on a row without the focus")
	}
	d.keys("q")
	d.until("quit", func() bool { return d.quit })
}

// An action is for the record selected when its key was pressed.
func TestActionKeepsItsTarget(t *testing.T) {
	f := newFake()
	f.appWait = make(chan struct{})
	d := open(t, f, 80, 24)
	d.keys("/shop/production/web<enter>")
	d.keys("dy") // typed ahead: no answer to a question not shown yet
	if !strings.Contains(d.frame(), "Deploy shop/production/web: checking") {
		t.Fatalf("no question:\n%s", d.frame())
	}
	// Meanwhile the app goes, and others take its place.
	f.set(func() { f.usage.Rows = []UsageRow{app("shop", "production", "webshop", "web", "running", 1, 1, 1, 1)} })
	d.m.setFilter("")
	d.exec(d.m.refresh())
	d.until("the refresh", func() bool { return d.m.pending == 0 })
	close(f.appWait)
	d.sees("Deploy shop/production/web? It builds")
	d.keys("y")
	d.sees("version 12 is live")
	if !f.called(`deploy shop--production--web true ""`) {
		t.Fatalf("calls %v", f.calls)
	}
	// The selected row is gone: no key hits the one in its place.
	if d.keys("sdl"); d.m.ask != nil || d.m.view != screenList {
		t.Fatalf("an action on a row nobody selected:\n%s", d.frame())
	}
	d.keys("<down>r")
	d.sees("Roll back shop/production/webshop to build b41? Other settings stay.")
	d.keys("n")
	d.keys("r")
	d.sees("to build b41? Other settings stay.")
	d.keys("y")
	d.sees("version 13 is live")
	if !f.called("rollback shop--production--webshop build b41") {
		t.Fatalf("calls %v", f.calls)
	}
	// An app that runs an image: the question names it.
	f.set(func() { f.back = RollbackTo{Image: "ghcr.io/acme/web:1.4", Deploy: 7} })
	d.keys("r")
	d.sees("Roll back shop/production/webshop to ghcr.io/acme/web:1.4 (deploy #7)?")
	d.keys("y")
	d.until("the rollback", func() bool { return f.called("rollback shop--production--webshop ghcr.io/acme/web:1.4 (deploy #7)") })
}

func TestRefusals(t *testing.T) {
	f := newFake()
	d := open(t, f, 80, 24)
	d.keys("/production/web<enter>")
	for _, c := range []struct {
		err  *Error
		mark string
	}{{&Error{202, "waits for an approval of environment production"}, "· "}, {&Error{423, "deploys are frozen until Monday"}, "✗ "}, {&Error{403, "needs the role deployer"}, "✗ "}} {
		f.set(func() { f.deployErr = c.err })
		d.keys("d")
		d.sees("It builds")
		d.keys("y")
		d.sees(c.mark + "shop/production/web: " + c.err.Msg)
	}
	// 428: the server asks why.
	f.set(func() { f.deployErr = &Error{428, "a reason is needed"} })
	d.keys("d")
	d.sees("It builds")
	d.keys("y")
	d.sees("a reason is needed")
	f.set(func() { f.deployErr = nil })
	d.keys("hot fix y<enter>")
	d.sees("version 12 is live")
	if !f.called(`deploy shop--production--web true "hot fix y"`) {
		t.Fatalf("calls %v", f.calls)
	}
	f.set(func() { f.app.Paused = true })
	d.keys("d")
	d.sees("the app is paused")
	d.keys("<esc>/postgres<enter>d")
	d.sees("Only apps are deployed")
}

func TestShell(t *testing.T) {
	f := newFake()
	d := open(t, f, 80, 24)
	d.keys("s")
	d.until("the shell", func() bool { return d.execs == 1 })
	f.needs = true
	d.keys("s")
	d.sees("Why do you need a shell in blog/production/ghost?")
	d.keys("<enter>") // a reason is needed
	if d.m.ask == nil {
		t.Fatal("went on without a reason")
	}
	d.keys("look<enter>")
	d.until("the shell", func() bool { return d.execs == 2 })
	// Refused in the end: ask, then try again.
	d.send(shellMsg{d.m.rows[0].Target, "", &Error{428, "locked down: say why"}})
	d.sees("locked down: say why")
	d.keys("incident<enter>")
	d.until("the shell", func() bool { return d.execs == 3 })
}

func TestLogs(t *testing.T) {
	f := newFake()
	f.lines = nil
	for i := range 3 * logKeep {
		f.lines = append(f.lines, fmt.Sprintf("line %d", i))
	}
	d := open(t, f, 80, 24)
	d.keys("l")
	last := fmt.Sprintf("line %d", 3*logKeep-1)
	d.sees(last)
	if len(d.m.logs.lines) > logKeep {
		t.Fatalf("%d lines kept", len(d.m.logs.lines))
	}
	d.keys("<up>")
	if s := d.frame(); strings.Contains(s, last) || !strings.Contains(s, "paused") {
		t.Fatalf("scrolled up:\n%s", s)
	}
	// New lines do not move a page scrolled up.
	before := d.frame()
	d.m.logs.queue.push("one more")
	d.m.logs.pull()
	if a, b := strings.Split(before, "\n"), strings.Split(d.frame(), "\n"); a[5] != b[5] {
		t.Fatalf("the page moved: %q, %q", a[5], b[5])
	}
	d.keys("G")
	d.sees("one more")
	d.keys("/14999<enter>")
	if s := d.frame(); !strings.Contains(s, last) || strings.Contains(s, "line 14998") || !strings.Contains(s, "1 lines") {
		t.Fatalf("search:\n%s", s)
	}
	d.keys("<esc>q")
	select {
	case <-f.logsEnded:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream runs on after leaving the page")
	}
	if d.m.view != screenList || d.m.logs != nil {
		t.Fatal("not back in the list")
	}
}

// What the server sends cannot reach the terminal as anything but text.
func TestHostileText(t *testing.T) {
	evil := "a👍🏽\x1b[2J\x1b]0;title\x07\x1bPq\x1b\\\u009b31m\u202e\u200b\r\n\tb\xff界"
	f := newFake()
	f.usage.Rows = []UsageRow{{Kind: KindApp, ID: "x--y--z", Project: evil, Environment: evil, Name: evil, Service: evil, Status: evil}}
	f.usage.MetricsError = evil
	f.alerts = []Alert{{Key: "k/x--y--z", Rule: evil, Detail: evil}}
	f.app = App{Image: evil, Repo: evil, Ref: evil, Build: true}
	f.deployErr = errors.New(evil)
	f.detail = Detail{App: App{Image: evil, Domain: evil}, Instances: []Instance{{ID: evil, Service: evil, Status: evil, Health: evil, Node: evil}}, Deploys: []Deploy{{By: evil, Image: evil, Commit: evil}}}
	f.lines = []string{evil, strings.Repeat("界", 5000)}
	d := open(t, f, 81, 24) // frame checks every state for control characters and width
	d.keys("d")
	d.sees("It builds")
	d.keys("y")
	d.until("the failure", func() bool { return d.m.note.kind == noteErr })
	d.keys("<enter>")
	d.sees("LAST DEPLOYS")
	d.until("the instance", func() bool { return d.m.info != nil })
	d.keys("<down>l")
	d.sees("界界")
	d.keys("<right><right><right>")
	if got := clean("\x1b[31mred\x1b[0m \x1b]8;;http://x\x07link"); got != "red link" {
		t.Fatalf("clean: %q", got)
	}
}

func TestSmallAndResize(t *testing.T) {
	d := open(t, newFake(), 80, 24)
	d.keys("<enter>")
	d.sees("jana")
	for w := 1; w < 200; w += 7 {
		for h := 1; h < 50; h += 3 {
			d.send(tea.WindowSizeMsg{Width: w, Height: h})
		}
	}
	d.send(tea.WindowSizeMsg{Width: 40, Height: 8})
	d.sees("too small")
	if d.keys("d"); d.m.ask != nil {
		t.Fatal("a key without a screen")
	}
	d.keys("<ctrl+c>")
	d.until("quit", func() bool { return d.quit })
}

func TestIdle(t *testing.T) {
	d := open(t, newFake(), 80, 24)
	if d.m.interval() != refreshEvery {
		t.Fatal(d.m.interval())
	}
	d.m.now = func() time.Time { return t0.Add(idleAfter + time.Second) }
	if d.m.interval() != refreshIdle {
		t.Fatal(d.m.interval())
	}
	gen := d.m.gen
	if d.keys("<down>"); d.m.gen == gen || d.m.interval() != refreshEvery {
		t.Fatal("a key does not wake the refresh")
	}
}

// Only the list decides whether the page is stale.
func TestDetailError(t *testing.T) {
	f := newFake()
	f.detailErr = &Error{404, "no such app"}
	d := open(t, f, 80, 24)
	d.keys("<enter>")
	d.sees("Not refreshed: no such app")
	if s := d.frame(); d.m.fails != 0 || strings.Contains(s, "stale") || strings.Contains(s, "Loading") {
		t.Fatalf("fails %d:\n%s", d.m.fails, s)
	}
	f.set(func() { f.detailErr = nil })
	d.exec(d.m.refresh())
	d.sees("LAST DEPLOYS")
	if d.sees("jana"); strings.Contains(d.frame(), "Not refreshed") {
		t.Fatal("the error stays")
	}
}

func TestStartScope(t *testing.T) {
	m := newModel(context.Background(), newFake(), "x", "shop", "production")
	m.projects, _ = newFake().Projects(context.Background())
	m.buildSide()
	if got := m.side[m.sideCur].scope; got != m.scope {
		t.Fatalf("the cursor is on %v", got)
	}
}

func TestLongReason(t *testing.T) {
	f := newFake()
	f.needs = true
	d := open(t, f, 80, 24)
	d.keys("s")
	d.sees("Why do you need")
	d.send(tea.PasteMsg{Content: strings.Repeat("because ", 60) + "end\n"})
	d.sees("because end ▏")
}
