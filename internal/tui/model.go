package tui

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	refreshEvery = 3 * time.Second
	refreshIdle  = 15 * time.Second // no key for idleAfter, or reading logs
	refreshMax   = 30 * time.Second // backing off from a server that does not answer
	idleAfter    = 2 * time.Minute
	alertsEvery  = 15 * time.Second
	projectEvery = 30 * time.Second
	loadTimeout  = 20 * time.Second
)

type scope struct{ project, env string }

func (s scope) covers(o scope) bool {
	return s.project == "" || s.project == o.project && (s.env == "" || s.env == o.env)
}

func (s scope) String() string {
	switch {
	case s.project == "":
		return "All projects"
	case s.env == "":
		return clean(s.project)
	}
	return clean(s.project) + " / " + clean(s.env)
}

type sideItem struct {
	scope
	count int
}

type screen int

const (
	screenList screen = iota
	screenDetail
	screenLogs
)

// question waits for the user; its target was fixed when the key was
// pressed, whatever the table shows by now.
type question struct {
	id    int
	text  string
	ready bool // false: still asking the server what the question is
	input bool // a reason is typed instead of y
	value string
	yes   func(reason string) tea.Cmd
}

type noteKind int

const (
	noteInfo noteKind = iota
	noteOK
	noteErr
)

type note struct {
	kind noteKind
	text string
}

// Model is the UI's state; Update and View run on one goroutine.
type Model struct {
	ctx    context.Context
	c      Client
	server string
	now    func() time.Time
	busy   atomic.Int64 // commands running
	shells atomic.Int64 // sessions that have the terminal

	w, h   int
	view   screen
	help   bool
	firing bool // the list of firing alerts is shown

	user       User
	projects   []Project
	projectsAt time.Time
	projectErr string
	alerts     []Alert
	alertsAt   time.Time
	alertsErr  string
	alertsNo   bool // only cluster admins see them

	scope     scope
	side      []sideItem
	sideCur   int
	onSide    bool
	rows      []row
	rowsScope scope
	have      bool // rows were loaded
	metrics   string
	loadedAt  time.Time
	loadErr   string // the last refresh of the list failed
	detailErr string // that of the details
	fails     int
	sel       string // ID of the selected row
	cur       int
	gone      bool // the selected row went away with a refresh
	filter    string
	typing    bool

	detail Target
	info   *Detail
	inst   string // ID of the selected instance ("": none, the app as a whole)
	page   int    // lines scrolled by hand

	logs *logView
	ask  *question
	note note
	seq  int // of questions, log pages and operations
	ops  map[string]int

	gen     int // of refreshes
	pending int
	stop    context.CancelFunc
	lastKey time.Time
}

func newModel(ctx context.Context, c Client, server, project, env string) *Model {
	m := &Model{ctx: ctx, c: c, server: clean(server), now: time.Now, scope: scope{project, env}, ops: map[string]int{}}
	m.lastKey = m.now()
	m.buildSide()
	return m
}

// do runs f outside the UI's goroutine.
func (m *Model) do(ctx context.Context, f func(context.Context) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		m.busy.Add(1)
		defer m.busy.Add(-1)
		return f(ctx)
	}
}

func (m *Model) after(d time.Duration, msg tea.Msg) tea.Cmd {
	return m.do(m.ctx, func(ctx context.Context) tea.Msg {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			return msg
		}
	})
}

type (
	tickMsg  struct{ gen int }
	usageMsg struct {
		gen   int
		scope scope
		usage Usage
		err   error
	}
	detailMsg struct {
		gen    int
		t      Target
		detail Detail
		err    error
	}
	userMsg struct {
		gen  int
		user User
		err  error
	}
	projectsMsg struct {
		gen  int
		list []Project
		err  error
	}
	alertsMsg struct {
		gen  int
		list []Alert
		err  error
	}
	// askMsg makes a question ready (or ends it with err).
	askMsg struct {
		id    int
		text  string
		input bool
		yes   func(string) tea.Cmd
		now   bool // no question: yes at once
		err   error
	}
	opMsg struct {
		id    int
		t     Target
		text  string
		done  bool
		err   error
		next  chan opMsg
		retry func(reason string) tea.Cmd
	}
	shellMsg struct {
		t    Target
		inst string
		err  error
	}
	logTickMsg struct{ id int }
	logEndMsg  struct {
		id  int
		err error
	}
)

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.refresh(), m.do(m.ctx, func(ctx context.Context) tea.Msg {
		<-ctx.Done() // a signal (run.go)
		return tea.QuitMsg{}
	}))
}

// refresh loads what the page shows and what is due, in place of a
// refresh still running; the next one is set once all of it answered.
func (m *Model) refresh() tea.Cmd {
	if m.stop != nil {
		m.stop()
	}
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	m.stop = cancel
	m.gen++
	gen, now := m.gen, m.now()
	var cmds []tea.Cmd
	load := func(f func(context.Context) tea.Msg) { cmds = append(cmds, m.do(ctx, f)) }
	sc := m.scope
	load(func(ctx context.Context) tea.Msg {
		u, err := m.c.Usage(ctx, sc.project, sc.env)
		return usageMsg{gen, sc, u, err}
	})
	if t := m.detail; t.ID != "" {
		load(func(ctx context.Context) tea.Msg {
			d, err := m.c.Detail(ctx, t)
			return detailMsg{gen, t, d, err}
		})
	}
	if m.user.Name == "" {
		load(func(ctx context.Context) tea.Msg {
			u, err := m.c.Me(ctx)
			return userMsg{gen, u, err}
		})
	}
	if now.Sub(m.projectsAt) >= projectEvery {
		load(func(ctx context.Context) tea.Msg {
			l, err := m.c.Projects(ctx)
			return projectsMsg{gen, l, err}
		})
	}
	if !m.alertsNo && now.Sub(m.alertsAt) >= alertsEvery {
		load(func(ctx context.Context) tea.Msg {
			l, err := m.c.Alerts(ctx)
			return alertsMsg{gen, l, err}
		})
	}
	m.pending = len(cmds)
	return tea.Batch(cmds...)
}

// loaded counts a refresh's answers; after the last one it sets the next.
func (m *Model) loaded() tea.Cmd {
	if m.pending--; m.pending > 0 {
		return nil
	}
	m.stop()
	return m.after(m.interval(), tickMsg{m.gen})
}

func (m *Model) interval() time.Duration {
	switch {
	case m.fails > 0:
		return min(refreshEvery<<min(m.fails, 5), refreshMax)
	case m.view == screenLogs || m.now().Sub(m.lastKey) > idleAfter:
		return refreshIdle
	}
	return refreshEvery
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) { return m, m.update(msg) }

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tea.KeyPressMsg:
		idle := m.now().Sub(m.lastKey) > idleAfter
		m.lastKey = m.now()
		cmd := m.key(msg)
		if idle && m.pending == 0 && m.fails == 0 && m.ctx.Err() == nil {
			return tea.Batch(cmd, m.refresh())
		}
		return cmd
	case tea.PasteMsg:
		m.typed(clean(msg.Content))
	case tickMsg:
		if msg.gen == m.gen && m.pending == 0 {
			return m.refresh()
		}
	case usageMsg:
		if msg.gen != m.gen {
			return nil
		}
		// The list is what is fresh or stale; the rest has its own marks.
		if msg.err != nil {
			m.loadErr = msg.err.Error()
			m.fails++
		} else {
			m.loadErr, m.fails, m.loadedAt = "", 0, m.now()
			m.rows, m.rowsScope, m.have, m.metrics = makeRows(msg.usage.Rows), msg.scope, true, clean(msg.usage.MetricsError)
			m.keepRow(true)
		}
		return m.loaded()
	case detailMsg:
		if msg.gen != m.gen {
			return nil
		}
		switch {
		case msg.t != m.detail:
		case msg.err != nil:
			m.detailErr = msg.err.Error()
		default:
			m.detailErr = ""
			m.info = &msg.detail
			if m.instance() < 0 {
				m.inst = "" // gone: not another one in its place
			}
		}
		return m.loaded()
	case userMsg:
		if msg.gen != m.gen {
			return nil
		}
		if msg.err == nil {
			m.user = User{clean(msg.user.Name), clean(msg.user.Role)}
		}
		return m.loaded()
	case projectsMsg:
		if msg.gen != m.gen {
			return nil
		}
		if msg.err != nil {
			m.projectErr = msg.err.Error()
		} else {
			m.projects, m.projectsAt, m.projectErr = msg.list, m.now(), ""
			m.buildSide()
		}
		return m.loaded()
	case alertsMsg:
		if msg.gen != m.gen {
			return nil
		}
		var e *Error
		switch {
		case msg.err == nil:
			m.alerts, m.alertsAt, m.alertsErr = msg.list, m.now(), ""
		case errors.As(msg.err, &e) && e.Code == 403:
			m.alertsNo = true
		default:
			m.alertsErr = msg.err.Error()
		}
		return m.loaded()
	case askMsg:
		return m.answer(msg)
	case opMsg:
		return m.progress(msg)
	case shellMsg:
		if msg.err != nil {
			if cmd, ok := m.needsReason(msg.err, "A shell in "+msg.t.Name, func(reason string) tea.Cmd { return m.shell(msg.t, msg.inst, reason) }); ok {
				return cmd
			}
			m.fail(msg.t, msg.err)
		}
		return m.refresh()
	case logTickMsg:
		if l := m.logs; l != nil && l.id == msg.id {
			l.pull()
			if !l.ended {
				return m.after(logInterval, msg)
			}
		}
	case logEndMsg:
		if l := m.logs; l != nil && l.id == msg.id {
			l.pull()
			l.ended = true
			if msg.err != nil {
				l.err = msg.err.Error()
			}
		}
	}
	return nil
}

// ---------- lists ----------

// buildSide lists the projects and environments, keeping the cursor.
func (m *Model) buildSide() {
	at := m.scope
	if len(m.side) > 1 { // projects were loaded
		at = m.side[m.sideCur].scope
	}
	total := 0
	items := []sideItem{{}}
	ps := slices.Clone(m.projects)
	slices.SortFunc(ps, func(a, b Project) int { return strings.Compare(a.Name, b.Name) })
	for _, p := range ps {
		i := len(items)
		items = append(items, sideItem{scope: scope{p.Name, ""}})
		for _, e := range p.Environments {
			items = append(items, sideItem{scope{p.Name, e}, p.Count[e]})
			items[i].count += p.Count[e]
		}
		total += items[i].count
	}
	items[0].count = total
	m.side = items
	m.sideCur = max(0, slices.IndexFunc(items, func(i sideItem) bool { return i.scope == at }))
}

// visible are the rows of the scope that match the filter.
func (m *Model) visible() []row {
	var out []row
	for _, r := range m.rows {
		if m.scope.covers(scope{r.project, r.env}) && r.matches(m.filter) {
			out = append(out, r)
		}
	}
	return out
}

// keepRow keeps the selected record selected. When a refresh took it away
// nothing is selected until the user moves: a key just pressed must not
// hit the record that is in its place now.
func (m *Model) keepRow(refreshed bool) {
	v := m.visible()
	if i := slices.IndexFunc(v, func(r row) bool { return r.ID == m.sel }); i >= 0 {
		m.cur, m.gone = i, false
		return
	}
	m.cur = max(0, min(m.cur, len(v)-1))
	m.gone = refreshed && (m.gone || m.sel != "")
	if m.sel = ""; !m.gone && len(v) > 0 {
		m.sel = v[m.cur].ID
	}
}

func (m *Model) moveRow(n int) {
	v := m.visible()
	if len(v) == 0 {
		return
	}
	if m.sel == "" {
		n = 0
	}
	m.gone = false
	m.cur = max(0, min(m.cur+n, len(v)-1))
	m.sel = v[m.cur].ID
}

func (m *Model) setFilter(s string) {
	m.filter = s
	m.keepRow(false)
}

// instance is the position of the selected instance, -1 without one.
func (m *Model) instance() int {
	if m.info == nil || m.inst == "" {
		return -1
	}
	return slices.IndexFunc(m.info.Instances, func(x Instance) bool { return x.ID == m.inst })
}

func (m *Model) moveInstance(n int) {
	if m.info == nil {
		return
	}
	i := min(m.instance()+n, len(m.info.Instances)-1)
	if m.inst = ""; i >= 0 {
		m.inst = m.info.Instances[i].ID
	}
}

func (m *Model) rowOf(id string) *row {
	for i := range m.rows {
		if m.rows[i].ID == id {
			return &m.rows[i]
		}
	}
	return nil
}

// ---------- keys ----------

// typed adds text to the input that is open.
func (m *Model) typed(s string) {
	switch {
	case m.ask != nil:
		if m.ask.input && m.ask.ready && len(m.ask.value)+len(s) <= 500 {
			m.ask.value += s
		}
	case m.view == screenLogs && m.logs.typing:
		m.logs.filter += s
		m.logs.search()
	case m.view == screenList && m.typing:
		m.setFilter(m.filter + s)
	}
}

func chop(s string) string {
	r := []rune(s)
	return string(r[:max(0, len(r)-1)])
}

func (m *Model) key(k tea.KeyPressMsg) tea.Cmd {
	s := k.String()
	if s == "ctrl+c" {
		return tea.Quit
	}
	if m.w < minWidth || m.h < minHeight { // nothing is drawn: no blind actions
		if s == "q" {
			return tea.Quit
		}
		return nil
	}
	if m.ask != nil {
		return m.askKey(k, s)
	}
	if m.help {
		if s == "q" || s == "esc" || s == "?" || s == "enter" {
			m.help = false
		}
		return nil
	}
	if m.firing {
		if s == "q" || s == "esc" || s == "a" || s == "enter" {
			m.firing = false
		}
		return nil
	}
	switch m.view {
	case screenLogs:
		return m.logKey(k, s)
	case screenDetail:
		return m.detailKey(s)
	}
	return m.listKey(k, s)
}

func (m *Model) listKey(k tea.KeyPressMsg, s string) tea.Cmd {
	if m.typing {
		switch s {
		case "enter":
			m.typing = false
		case "esc":
			m.typing = false
			m.setFilter("")
		case "backspace":
			m.setFilter(chop(m.filter))
		case "ctrl+u":
			m.setFilter("")
		case "up":
			m.moveRow(-1)
		case "down":
			m.moveRow(1)
		default:
			m.typed(clean(k.Text))
		}
		return nil
	}
	page := max(1, m.h-7)
	move := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -page, "pgdown": page, "home": -1 << 30, "g": -1 << 30, "end": 1 << 30, "G": 1 << 30}
	if n, ok := move[s]; ok {
		if m.onSide {
			m.sideCur = max(0, min(m.sideCur+n, len(m.side)-1))
		} else {
			m.moveRow(n)
		}
		return nil
	}
	switch s {
	case "q":
		return tea.Quit
	case "?":
		m.help = true
		return nil
	case "a":
		m.firing = true
		return nil
	case "tab":
		m.onSide = !m.onSide
		return nil
	case "left":
		m.onSide = true
		return nil
	case "right":
		m.onSide = false
		return nil
	case "/":
		m.typing, m.onSide = true, false
		return nil
	case "esc":
		m.note = note{}
		m.setFilter("")
		return nil
	}
	if m.onSide {
		if s == "enter" && m.sideCur < len(m.side) {
			return m.setScope(m.side[m.sideCur].scope)
		}
		return nil // no action on a row while the other list has the keys
	}
	r := m.rowOf(m.sel)
	if r == nil || len(m.visible()) == 0 {
		return nil
	}
	if s == "enter" {
		m.view, m.detail, m.info, m.detailErr, m.inst, m.page, m.note = screenDetail, r.Target, nil, "", "", 0, note{}
		return m.refresh()
	}
	return m.action(s, r.Target, "")
}

func (m *Model) setScope(sc scope) tea.Cmd {
	m.onSide, m.note = false, note{}
	if sc == m.scope {
		return nil
	}
	m.have = m.have && m.rowsScope.covers(sc)
	if m.scope = sc; !m.have {
		m.rows = nil
	}
	m.sel, m.cur, m.fails, m.loadErr = "", 0, 0, ""
	m.keepRow(false)
	return m.refresh()
}

func (m *Model) detailKey(s string) tea.Cmd {
	switch s {
	case "q", "esc", "left", "backspace":
		m.view, m.detail, m.info, m.note = screenList, Target{}, nil, note{}
	case "?":
		m.help = true
	case "a":
		m.firing = true
	case "up", "k":
		m.page = 0
		m.moveInstance(-1)
	case "down", "j":
		m.page = 0
		m.moveInstance(1)
	case "pgup":
		m.page -= 5
	case "pgdown":
		m.page += 5
	default:
		return m.action(s, m.detail, m.inst)
	}
	return nil
}

func (m *Model) logKey(k tea.KeyPressMsg, s string) tea.Cmd {
	l := m.logs
	h := m.logHeight()
	if l.typing {
		switch s {
		case "enter":
			l.typing = false
		case "esc":
			l.typing, l.filter = false, ""
		case "backspace":
			l.filter = chop(l.filter)
		case "ctrl+u":
			l.filter = ""
		default:
			m.typed(clean(k.Text))
		}
		l.search()
		return nil
	}
	switch s {
	case "q", "esc":
		if s == "esc" && l.filter != "" {
			l.filter = ""
			l.search()
			return nil
		}
		m.closeLogs()
		m.view = screenList
		if m.detail.ID != "" {
			m.view = screenDetail
		}
		if m.pending == 0 {
			return m.refresh() // it was slower meanwhile
		}
	case "?":
		m.help = true
	case "/":
		l.typing = true
	case "up", "k":
		l.scroll(-1, h)
	case "down", "j":
		l.scroll(1, h)
	case "pgup":
		l.scroll(-h, h)
	case "pgdown", "space":
		l.scroll(h, h)
	case "home", "g":
		l.scroll(-logKeep, h)
	case "end", "G":
		l.scroll(logKeep, h)
	case "left":
		l.x = max(0, l.x-20)
	case "right":
		l.x += 20
	case "l":
		if l.ended {
			return m.openLogs(l.t, l.inst)
		}
	}
	return nil
}

func (m *Model) askKey(k tea.KeyPressMsg, s string) tea.Cmd {
	q := m.ask
	if s == "esc" || !q.input && (s == "n" || s == "q") {
		m.ask = nil
		return nil
	}
	if !q.ready {
		return nil // a key typed ahead answers nothing
	}
	if !q.input {
		if s != "y" {
			return nil
		}
		m.ask = nil
		return q.yes("")
	}
	switch s {
	case "enter":
		if v := strings.TrimSpace(q.value); v != "" {
			m.ask = nil
			return q.yes(v)
		}
	case "backspace":
		q.value = chop(q.value)
	case "ctrl+u":
		q.value = ""
	default:
		m.typed(clean(k.Text))
	}
	return nil
}

// ---------- actions ----------

// action runs a key on t, the record selected now.
func (m *Model) action(s string, t Target, inst string) tea.Cmd {
	switch s {
	case "l":
		return m.openLogs(t, inst)
	case "s":
		return m.askShell(t, inst)
	case "o":
		if u, err := m.c.Open(t); err != nil {
			m.note = note{noteErr, strings.TrimSpace(err.Error() + "\n" + u)}
		} else {
			m.note = note{noteInfo, "Opened " + u}
		}
	case "d", "r":
		if t.Kind != KindApp {
			m.note = note{noteInfo, "Only apps are deployed and rolled back; o opens the add-on in the browser."}
			return nil
		}
		if s == "d" {
			return m.askDeploy(t)
		}
		return m.askRollback(t)
	}
	return nil
}

func (m *Model) fail(t Target, err error) {
	kind := noteErr
	var e *Error
	if errors.As(err, &e) && e.Code == 202 {
		kind = noteInfo
	}
	m.note = note{kind, t.Name + ": " + err.Error()}
}

// asking opens a question that find makes ready.
func (m *Model) asking(t Target, text string, find func(context.Context) askMsg) tea.Cmd {
	m.seq++
	id := m.seq
	m.note = note{}
	m.ask = &question{id: id, text: text}
	return m.do(m.ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, loadTimeout)
		defer cancel()
		q := find(ctx)
		q.id = id
		if q.err != nil {
			q.text = t.Name
		}
		return q
	})
}

func (m *Model) answer(a askMsg) tea.Cmd {
	if m.ask == nil || m.ask.id != a.id {
		return nil // cancelled
	}
	switch {
	case a.err != nil:
		m.ask = nil
		m.note = note{noteErr, a.text + ": " + a.err.Error()}
	case a.now:
		m.ask = nil
		return a.yes("")
	default:
		*m.ask = question{id: a.id, text: a.text, input: a.input, yes: a.yes, ready: true}
	}
	return nil
}

// needsReason: the server wants to know why; ask and try again.
func (m *Model) needsReason(err error, what string, again func(string) tea.Cmd) (tea.Cmd, bool) {
	var e *Error
	if !errors.As(err, &e) || e.Code != 428 || m.ask != nil {
		return nil, false
	}
	m.seq++
	m.ask = &question{id: m.seq, text: what + ": " + e.Msg, input: true, ready: true, yes: again}
	return nil, true
}

func (m *Model) askDeploy(t Target) tea.Cmd {
	return m.asking(t, "Deploy "+t.Name+": checking…", func(ctx context.Context) askMsg {
		a, err := m.c.App(ctx, t.ID)
		switch {
		case err != nil:
			return askMsg{err: err}
		case a.Paused:
			return askMsg{err: errors.New("the app is paused; resume it first (flotila apps resume " + t.Name + ")")}
		}
		text := "Redeploy " + t.Name + "? Every instance is replaced; the image stays " + a.Image + "."
		if a.Build {
			text = "Deploy " + t.Name + "? It builds " + cmp.Or(a.Repo, "its source")
			if a.Ref != "" {
				text += " (" + a.Ref + ")"
			}
			text += " and deploys the result."
		}
		return askMsg{text: text, yes: func(string) tea.Cmd {
			return m.start(t, "deploying", func(ctx context.Context, reason string, say func(string)) (string, error) {
				return m.c.Deploy(ctx, t.ID, a.Build, reason, say)
			}, "")
		}}
	})
}

func (m *Model) askRollback(t Target) tea.Cmd {
	return m.asking(t, "Roll back "+t.Name+": looking for the previous version…", func(ctx context.Context) askMsg {
		to, err := m.c.RollbackTarget(ctx, t.ID)
		if err != nil {
			return askMsg{err: err}
		}
		return askMsg{text: "Roll back " + t.Name + " to " + to.String() + "? Other settings stay.", yes: func(string) tea.Cmd {
			return m.start(t, "rolling back", func(ctx context.Context, reason string, say func(string)) (string, error) {
				return m.c.Rollback(ctx, t.ID, to, reason, say)
			}, "")
		}}
	})
}

type operation func(ctx context.Context, reason string, say func(string)) (string, error)

// start runs a deploy or rollback and shows where it is; the server
// finishes it also when the UI quits.
func (m *Model) start(t Target, what string, run operation, reason string) tea.Cmd {
	m.seq++
	id := m.seq
	m.ops[t.ID] = id
	m.note = note{noteInfo, t.Name + ": " + what}
	ch := make(chan opMsg)
	msg := opMsg{id: id, t: t, next: ch}
	send := func(ctx context.Context, o opMsg) {
		select {
		case ch <- o:
		case <-ctx.Done():
		}
	}
	work := m.do(m.ctx, func(ctx context.Context) tea.Msg {
		last := ""
		text, err := run(ctx, reason, func(s string) {
			if s != last {
				last = s
				o := msg
				o.text = s
				send(ctx, o)
			}
		})
		o := msg
		o.text, o.err, o.done = text, err, true
		o.retry = func(reason string) tea.Cmd { return m.start(t, what, run, reason) }
		send(ctx, o)
		return nil
	})
	return tea.Batch(work, m.wait(ch), m.refresh())
}

func (m *Model) wait(ch chan opMsg) tea.Cmd {
	return m.do(m.ctx, func(ctx context.Context) tea.Msg {
		select {
		case o := <-ch:
			return o
		case <-ctx.Done():
			return nil
		}
	})
}

func (m *Model) progress(o opMsg) tea.Cmd {
	latest := m.ops[o.t.ID] == o.id
	if !o.done {
		if latest {
			m.note = note{noteInfo, o.t.Name + ": " + o.text}
		}
		return m.wait(o.next)
	}
	if latest {
		delete(m.ops, o.t.ID)
	}
	if o.err != nil {
		if cmd, ok := m.needsReason(o.err, o.t.Name, o.retry); ok {
			return cmd
		}
		m.fail(o.t, o.err)
	} else {
		m.note = note{noteOK, o.t.Name + ": " + o.text}
	}
	return m.refresh()
}

func (m *Model) askShell(t Target, inst string) tea.Cmd {
	return m.asking(t, "Shell in "+t.Name+": connecting…", func(ctx context.Context) askMsg {
		need, err := m.c.ShellNeedsReason(ctx, t)
		return askMsg{err: err, text: "Why do you need a shell in " + t.Name + "? The reason is recorded.", input: true, now: !need,
			yes: func(reason string) tea.Cmd { return m.shell(t, inst, reason) }}
	})
}

// shell gives the terminal to the session and takes it back afterwards.
func (m *Model) shell(t Target, inst, reason string) tea.Cmd {
	return tea.Exec(shellCommand(func() error {
		m.shells.Add(1)
		defer m.shells.Add(-1)
		return m.c.Shell(m.ctx, t, inst, reason)
	}), func(err error) tea.Msg {
		return shellMsg{t, inst, err}
	})
}

type shellCommand func() error

func (f shellCommand) Run() error        { return f() }
func (shellCommand) SetStdin(io.Reader)  {}
func (shellCommand) SetStdout(io.Writer) {}
func (shellCommand) SetStderr(io.Writer) {}

func (m *Model) openLogs(t Target, inst string) tea.Cmd {
	m.closeLogs()
	m.seq++
	id := m.seq
	ctx, cancel := context.WithCancel(m.ctx)
	q := &logQueue{}
	m.logs = &logView{id: id, t: t, inst: inst, queue: q, cancel: cancel, follow: true}
	m.view, m.note = screenLogs, note{}
	return tea.Batch(m.do(ctx, func(ctx context.Context) tea.Msg {
		return logEndMsg{id, m.c.Logs(ctx, t, inst, q.push)}
	}), m.after(logInterval, logTickMsg{id}))
}

func (m *Model) closeLogs() {
	if m.logs != nil {
		m.logs.cancel()
		m.logs = nil
	}
}
