package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	minWidth  = 60
	minHeight = 12
	noteMax   = 6 // lines of a message or question
)

func (m *Model) View() tea.View {
	v := tea.NewView(m.frame())
	v.AltScreen = true
	return v
}

// frame draws exactly m.h lines of at most m.w cells.
func (m *Model) frame() string {
	if m.w < 1 || m.h < 1 {
		return ""
	}
	if m.w < minWidth || m.h < minHeight {
		return cut(fmt.Sprintf("Terminal too small (%dx%d, needs %dx%d); q quits", m.w, m.h, minWidth, minHeight), m.w)
	}
	rule := faint.Styled(strings.Repeat("─", m.w))
	lines := append(m.header(), rule)
	low := append(append([]string{rule}, m.message()...), m.footer())
	h := m.h - len(lines) - len(low)
	var body []string
	switch {
	case m.help:
		body = m.helpBody()
	case m.firing:
		body = m.alertsBody(h)
	case m.view == screenLogs:
		body = m.logBody(h)
	case m.view == screenDetail:
		body = m.detailBody(h)
	default:
		body = m.listBody(h)
	}
	body = append(body[:min(len(body), h):min(len(body), h)], make([]string, max(0, h-len(body)))...)
	lines = append(append(lines, body...), low...)
	for i, l := range lines {
		lines[i] = cut(l, m.w)
	}
	return strings.Join(lines, "\n")
}

// ends puts right at the right edge; left gives way when both do not fit.
func ends(left, right string, w int) string {
	right = cut(right, w*2/3)
	return pad(left, w-width(right)-1) + " " + right
}

func (m *Model) header() []string {
	who := m.user.Name
	if m.user.Role != "" {
		who += " (" + m.user.Role + ")"
	}
	n := 0
	for _, a := range m.alerts {
		if !a.Silenced {
			n++
		}
	}
	var alerts string
	switch {
	case m.alertsNo:
		alerts = faint.Styled("alerts: admins only")
	case m.alertsErr != "":
		alerts = yellow.Styled("? alerts unknown")
	case m.alertsAt.IsZero():
		alerts = faint.Styled("alerts …")
	case n == 1:
		alerts = red.Styled("! 1 alert firing")
	case n > 1:
		alerts = red.Styled(fmt.Sprintf("! %d alerts firing", n))
	default:
		alerts = green.Styled("✓ no alerts firing")
	}
	where := m.scope.String()
	switch {
	case m.view == screenLogs:
		where = "Logs of " + m.logs.t.Name
		if m.logs.inst != "" {
			where += " " + clean(m.logs.inst)
		}
	case m.view == screenDetail:
		where = m.detail.Name
	}
	var fresh string
	switch {
	case m.loadErr != "" && m.have:
		fresh = yellow.Styled("! stale since " + m.loadedAt.Format("15:04:05") + ": " + clean(m.loadErr))
	case m.loadErr != "":
		fresh = red.Styled("✗ no answer, trying again")
	case !m.loadedAt.IsZero():
		fresh = faint.Styled("updated " + m.loadedAt.Format("15:04:05"))
	}
	return []string{
		ends(" "+bold.Styled("flotila")+"  "+m.server+"  "+who, alerts+" ", m.w),
		ends(" "+bold.Styled(where), fresh+" ", m.w),
	}
}

// message is the open question, or what the last action answered.
func (m *Model) message() []string {
	text, mark, style := m.note.text, "·", cyan.Styled
	switch {
	case m.ask != nil:
		text, mark, style = m.ask.text, "?", yellow.Styled
	case text == "":
		return nil
	case m.note.kind == noteOK:
		mark, style = "✓", green.Styled
	case m.note.kind == noteErr:
		mark, style = "✗", red.Styled
	}
	limit := noteMax
	if m.ask != nil && m.ask.input {
		limit--
	}
	out := wrap(text, m.w-4, limit)
	if limit < noteMax { // the end of what is typed stays in sight
		out = append(out, "> "+cutLeft(m.ask.value, m.w-8)+"▏")
	}
	for i, l := range out {
		if i > 0 {
			mark = " "
		}
		out[i] = " " + style(mark) + " " + l
	}
	return out
}

// footer lists the keys that work now.
func (m *Model) footer() string {
	var keys [][2]string
	switch {
	case m.ask != nil && m.ask.input:
		keys = [][2]string{{"enter", "go on"}, {"esc", "cancel"}}
	case m.ask != nil && !m.ask.ready:
		keys = [][2]string{{"esc", "cancel"}}
	case m.ask != nil:
		keys = [][2]string{{"y", "yes"}, {"n", "no"}}
	case m.help, m.firing:
		keys = [][2]string{{"q", "close"}}
	case m.view == screenLogs && m.logs.typing, m.view == screenList && m.typing:
		keys = [][2]string{{"enter", "keep"}, {"esc", "clear"}}
	case m.view == screenLogs:
		keys = [][2]string{{"↑↓", "scroll"}, {"←→", "sideways"}, {"/", "search"}, {"G", "follow"}}
		if m.logs.ended {
			keys = append(keys, [2]string{"l", "open again"})
		}
		keys = append(keys, [2]string{"?", "help"}, [2]string{"q", "back"})
	case m.view == screenDetail:
		keys = append([][2]string{{"↑↓", "instance"}}, actionKeys(m.detail)...)
		keys = append(keys, [2]string{"?", "help"}, [2]string{"q", "back"})
	case m.onSide:
		keys = [][2]string{{"↑↓", "move"}, {"enter", "show"}, {"tab", "apps"}, {"/", "find"}, {"?", "help"}, {"q", "quit"}}
	default:
		if r := m.rowOf(m.sel); r != nil {
			keys = append([][2]string{{"↵", "show"}}, actionKeys(r.Target)...)
		}
		keys = append(keys, [2]string{"/", "find"}, [2]string{"?", "help"}, [2]string{"q", "quit"})
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(" " + bold.Styled(k[0]) + " " + faint.Styled(k[1]) + " ")
	}
	return strings.TrimSuffix(b.String(), " ")
}

func actionKeys(t Target) [][2]string {
	keys := [][2]string{{"l", "logs"}, {"s", "shell"}}
	if t.Kind == KindApp {
		keys = append(keys, [2]string{"d", "deploy"}, [2]string{"r", "rollback"})
	}
	return append(keys, [2]string{"o", "open"})
}

func (m *Model) helpBody() []string {
	var out []string
	for _, k := range [][2]string{
		{"", "Everywhere"},
		{"↑ ↓  k j", "move or scroll (also PgUp, PgDn, Home, End)"},
		{"q  esc", "back; q quits from the list, Ctrl-C from anywhere"},
		{"a", "the alerts that fire now"},
		{"", "The list"},
		{"tab  ← →", "switch between projects and apps"},
		{"enter", "show the project or environment, or the app's details"},
		{"/", "filter by name, kind or state; esc clears it"},
		{"", "On the selected app or add-on"},
		{"l", "logs of the running instances, or of the selected one"},
		{"s", "a shell in it; the list is back when it ends"},
		{"d", "deploy: build a git app, redeploy any other (asks first)"},
		{"r", "roll back to the previous build or image (asks first)"},
		{"o", "open it in the browser"},
		{"", "Logs"},
		{"/", "show only lines with a text; G or End follows again"},
	} {
		if k[0] == "" {
			out = append(out, " "+bold.Styled(k[1]))
			continue
		}
		out = append(out, "   "+pad(k[0], 11)+k[1])
	}
	return out
}

// alertsBody lists every firing alert, the newest first, two lines each.
func (m *Model) alertsBody(h int) []string {
	switch {
	case m.alertsNo:
		return []string{"", faint.Styled("  Firing alerts are shown to cluster admins.")}
	case len(m.alerts) == 0:
		return []string{"", "  No alerts are firing."}
	}
	as := slices.Clone(m.alerts)
	slices.SortStableFunc(as, func(a, b Alert) int { return b.Since.Compare(a.Since) })
	var out []string
	for i, a := range as {
		if len(out)+3 > h && i < len(as)-1 {
			return append(out, faint.Styled(fmt.Sprintf("  … %d more: flotila alerts", len(as)-i)))
		}
		head := red.Styled("! " + clean(a.Rule))
		if a.Silenced {
			head = faint.Styled("! " + clean(a.Rule) + " (silenced)")
		}
		out = append(out, "  "+head+"  "+bold.Styled(clean(a.Name))+"  "+faint.Styled(ago(a.Since, m.now())), "    "+clean(a.Detail))
	}
	return out
}

// window is the first of n lines to draw on h with line cur visible.
func window(cur, n, h int) int { return max(0, min(cur-h/2, n-h)) }

// line draws a line of a list: the marker and, on the selected one of
// the list that has the keys, reversed (without colours of its own).
func line(plain, styled string, selected, keys bool, w int) string {
	switch {
	case selected && keys:
		return invert.Styled(pad("▸ "+plain, w))
	case selected:
		return bold.Styled(pad("▸ "+plain, w))
	}
	return pad("  "+styled, w)
}

func (m *Model) listBody(h int) []string {
	sw := 18
	if m.w >= 110 {
		sw = 28
	}
	side := m.sideLines(sw, h)
	table := m.tableLines(m.w-sw-2, h)
	out := make([]string, h)
	for i := range out {
		l, r := "", ""
		if i < len(side) {
			l = side[i]
		}
		if i < len(table) {
			r = table[i]
		}
		out[i] = pad(l, sw) + faint.Styled("│") + r
	}
	return out
}

func (m *Model) sideLines(w, h int) []string {
	out := []string{faint.Styled("  PROJECTS")}
	h--
	first := window(m.sideCur, len(m.side), h)
	for i := first; i < min(first+h, len(m.side)); i++ {
		it := m.side[i]
		name := "All projects"
		switch {
		case it.env != "":
			name = "  " + clean(it.env)
		case it.project != "":
			name = clean(it.project)
		}
		count := ""
		if m.projects != nil {
			count = fmt.Sprint(it.count)
		}
		text := pad(name, w-3-width(count)) + " " + count
		if m.onSide {
			out = append(out, line(text, text, i == m.sideCur, true, w))
		} else {
			out = append(out, line(text, text, it.scope == m.scope, false, w))
		}
	}
	if m.projects == nil && m.projectErr != "" {
		out = append(out, red.Styled("  ✗ not loaded"))
	}
	return out
}

func (m *Model) tableLines(w, h int) []string {
	wide := w >= 90
	nameW := w - 2 - 12 - 6 - 11 - 10
	if wide {
		nameW -= 6 + 6 + 10
	}
	cells := func(name, state, inst, cpu, cpuP, mem, memP, restarts string) string {
		s := name + " " + state + " " + padLeft(inst, 5) + " " + padLeft(cpu, 10)
		if wide {
			s += " " + padLeft(cpuP, 5)
		}
		s += " " + padLeft(mem, 9)
		if wide {
			s += " " + padLeft(memP, 5) + " " + padLeft(restarts, 9)
		}
		return s
	}
	out := []string{faint.Styled("  " + cells(pad("NAME", nameW), pad("STATE", 11), "INST", "CPU MHz", "CPU%", "MEM MB", "MEM%", "RESTARTS"))}
	rows := m.visible()
	if m.typing || m.filter != "" {
		f := " " + bold.Styled("/") + " " + m.filter
		if m.typing {
			f += "▏"
		}
		out = append(out, ends(f, faint.Styled(fmt.Sprintf("%d shown ", len(rows))), w))
	}
	h -= len(out)
	if m.metrics != "" && m.have {
		h--
	}
	text := func(s ...string) []string { return append(out, append([]string{""}, s...)...) }
	switch {
	case !m.have && m.loadErr != "":
		ls := wrap(m.loadErr, w-4, 5)
		for i := range ls {
			ls[i] = "  " + ls[i]
		}
		return text(append([]string{"  " + red.Styled("✗ Could not load the apps") + "; trying again."}, ls...)...)
	case !m.have:
		return text("  Loading…")
	case len(rows) == 0 && m.filter != "":
		return text("  Nothing matches the filter; esc clears it.")
	case len(rows) == 0:
		return text("  No apps or add-ons here yet.", faint.Styled("  Create one in the browser, or with flotila init."))
	}
	first := window(m.cur, len(rows), h)
	for i := first; i < min(first+h, len(rows)); i++ {
		r := rows[i]
		name := r.name
		if m.scope.env == "" {
			name = r.env + "/" + name
		}
		if m.scope.project == "" {
			name = r.project + "/" + name
		}
		name = cutLeft(name, nameW)
		kind := ""
		if room := nameW - width(name); r.addonKind != "" && room > 2 {
			kind = cut(" "+r.addonKind, room)
		}
		fill := strings.Repeat(" ", max(0, nameW-width(name)-width(kind)))
		st := r.state
		if m.ops[r.ID] != 0 {
			st = state{"deploying", "◌", cyan.Styled, 0}
		}
		rest := func(name, state string) string {
			return cells(name, state, fmt.Sprintf("%d/%d", r.sum.Running, r.sum.Desired), used(r.sum.CPU, r.sum.CPUReserved), percent(r.sum.CPU, r.sum.CPUReserved),
				used(r.sum.MemoryMB, r.sum.MemoryReservedMB), percent(r.sum.MemoryMB, r.sum.MemoryReservedMB), fmt.Sprint(r.sum.Restarts))
		}
		word := pad(st.text(), 11)
		out = append(out, line(rest(name+kind+fill, word), rest(name+faint.Styled(kind)+fill, st.style(word)), r.ID == m.sel, !m.onSide, w))
	}
	if m.metrics != "" {
		out = append(out, faint.Styled("  No CPU and memory use: "+m.metrics))
	}
	return out
}

func (m *Model) detailBody(h int) []string {
	w := m.w - 2
	r := m.rowOf(m.detail.ID)
	var out []string
	title := func(s string) { out = append(out, "", faint.Styled("  "+s)) }
	switch {
	case r == nil && m.info == nil && m.loadErr != "":
		out = append(out, "", "  "+red.Styled("✗ Could not load it")+"; trying again.")
		for _, l := range wrap(m.loadErr, w-4, 5) {
			out = append(out, "  "+l)
		}
		return out
	case r == nil && m.have:
		out = append(out, "  "+yellow.Styled("! It is not in the list any more (deleted, or renamed)."))
	case r != nil:
		first := "  " + r.state.style(r.state.text())
		if r.addonKind != "" {
			first += "  " + r.addonKind
		}
		if m.info != nil {
			if d := m.info.App.Domain; d != "" {
				first += "  " + clean(d)
			}
			if i := m.info.App.Image; i != "" {
				first += "  " + cutLeft(clean(i), max(20, w-width(first)-2))
			}
		}
		out = append(out, first)
	}
	if m.alertsNo {
		out = append(out, faint.Styled("  Firing alerts are shown to cluster admins."))
	} else if as := alertsOf(m.alerts, m.detail.ID); len(as) > 0 {
		title("FIRING ALERTS")
		for _, a := range as {
			name := clean(a.Rule)
			if a.Silenced {
				name += " (silenced)"
			}
			out = append(out, "  "+red.Styled("! "+name)+"  "+ago(a.Since, m.now())+"  "+clean(a.Detail))
		}
	}
	if r != nil && r.Kind == KindApp {
		title(pad("SERVICE", 18) + " " + pad("STATE", 11) + " " + padLeft("INST", 5) + " " + padLeft("CPU MHz", 10) + " " + padLeft("MEM MB", 9) + " " + padLeft("RESTARTS", 9))
		for _, s := range r.services {
			st := stateOf(s)
			out = append(out, "  "+pad(clean(s.Service), 18)+" "+st.style(pad(st.text(), 11))+" "+padLeft(fmt.Sprintf("%d/%d", s.Running, s.Desired), 5)+" "+
				padLeft(used(s.CPU, s.CPUReserved), 10)+" "+padLeft(used(s.MemoryMB, s.MemoryReservedMB), 9)+" "+padLeft(fmt.Sprint(s.Restarts), 9))
		}
	}
	sel := 0
	if m.detailErr != "" {
		out = append(out, "", "  "+yellow.Styled("! Not refreshed: ")+clean(m.detailErr))
	}
	if m.info == nil {
		if m.detailErr == "" {
			out = append(out, "", "  Loading…")
		}
	} else {
		if m.detail.Kind == KindApp {
			title("LAST DEPLOYS")
			for i, d := range m.info.Deploys {
				if i == 5 {
					break
				}
				mark := "  "
				if d.Current {
					mark = "● "
				}
				l := "  " + mark + pad(fmt.Sprintf("#%d", d.Seq), 6) + padLeft(ago(d.Time, m.now())+" ago", 8) + "  " + pad(clean(d.By), 16) + " "
				if d.Commit != "" {
					l += pad(ansi.TruncateWc(clean(d.Commit), 7, ""), 7) + "  "
				}
				out = append(out, l+cutLeft(clean(d.Image), w-width(l)))
			}
			if len(m.info.Deploys) == 0 {
				out = append(out, "  none recorded")
			}
		}
		title(pad("INSTANCE", 10) + " " + pad("SERVICE", 14) + " " + pad("STATE", 9) + " " + pad("HEALTH", 9) + " " + padLeft("VERSION", 7) + "  NODE")
		for _, in := range m.info.Instances {
			if in.ID == m.inst {
				sel = len(out)
			}
			l := pad(clean(in.ID), 10) + " " + pad(clean(in.Service), 14) + " " + pad(clean(in.Status), 9) + " " + pad(cmp.Or(clean(in.Health), "-"), 9) + " " +
				padLeft(fmt.Sprint(in.Version), 7) + "  " + clean(in.Node)
			out = append(out, line(l, l, in.ID == m.inst, true, w))
		}
		if len(m.info.Instances) == 0 {
			out = append(out, "  no instances")
		}
	}
	most := max(0, len(out)-h)
	first := max(0, min(sel-h+2, most))
	m.page = max(-first, min(m.page, most-first))
	return out[first+m.page:]
}

func (m *Model) logHeight() int {
	return m.h - 5 - len(m.message()) - 1
}

func (m *Model) logBody(h int) []string {
	l := m.logs
	status := green.Styled("● following")
	switch {
	case l.err != "":
		status = red.Styled("✗ " + clean(l.err))
	case l.ended:
		status = yellow.Styled("○ the output ended")
	case !l.follow:
		status = yellow.Styled("‖ paused; G follows")
	}
	left := "  " + status
	if l.typing || l.filter != "" {
		left += "  " + bold.Styled("/") + " " + l.filter
		if l.typing {
			left += "▏"
		}
	}
	out := []string{ends(left, faint.Styled(fmt.Sprintf("%d lines ", len(l.shown))), m.w)}
	h--
	if len(l.shown) == 0 && !l.ended {
		what := "  Waiting for output…"
		if l.filter != "" && len(l.lines) > 0 {
			what = "  No line has this text."
		}
		return append(out, "", what)
	}
	first := l.first(h)
	for _, x := range l.shown[first:min(first+h, len(l.shown))] {
		out = append(out, " "+shift(x.text, l.x))
	}
	return out
}
