package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	logKeep     = 5000    // lines kept, waiting and shown each
	logLineMax  = 4 << 10 // bytes of a line kept
	logInterval = 150 * time.Millisecond
)

// logQueue takes lines from the stream without ever waiting for the UI:
// the oldest go when it falls behind.
type logQueue struct {
	mu      sync.Mutex
	lines   []string
	skipped int
}

func (q *logQueue) push(line string) {
	if len(line) > logLineMax {
		line = strings.Clone(line[:logLineMax])
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lines = append(q.lines, line); len(q.lines) > logKeep {
		n := logKeep / 10
		q.lines = append([]string(nil), q.lines[n:]...)
		q.skipped += n
	}
}

func (q *logQueue) take() (lines []string, skipped int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	lines, skipped = q.lines, q.skipped
	q.lines, q.skipped = nil, 0
	return
}

type logLine struct {
	seq  int
	text string
}

// logView is the open log page.
type logView struct {
	id     int
	t      Target
	inst   string // "": all running instances
	queue  *logQueue
	cancel context.CancelFunc

	lines  []logLine // what is kept
	shown  []logLine // those matching the filter
	seq    int
	follow bool
	top    int // not following: the seq of the first line drawn
	x      int // cells scrolled to the right
	filter string
	typing bool
	ended  bool
	err    string
}

func (l *logView) match(s string) bool {
	return l.filter == "" || strings.Contains(strings.ToLower(s), strings.ToLower(l.filter))
}

// pull moves the waiting lines into the page.
func (l *logView) pull() {
	lines, skipped := l.queue.take()
	if len(lines) == 0 {
		return
	}
	if skipped > 0 {
		lines = append([]string{fmt.Sprintf("… %d lines skipped (more output than can be shown)", skipped)}, lines...)
	}
	for _, s := range lines {
		l.seq++
		l.lines = append(l.lines, logLine{l.seq, clean(s)})
	}
	if n := len(l.lines) - logKeep; n > 0 {
		l.lines = append([]logLine(nil), l.lines[n:]...)
	}
	l.search()
}

func (l *logView) search() {
	l.shown = l.shown[:0]
	for _, x := range l.lines {
		if l.match(x.text) {
			l.shown = append(l.shown, x)
		}
	}
}

// first is the index of the first line drawn on a page of h lines.
func (l *logView) first(h int) int {
	last := max(0, len(l.shown)-h)
	if l.follow {
		return last
	}
	i := 0
	for i < len(l.shown) && l.shown[i].seq < l.top {
		i++
	}
	return min(i, last)
}

// scroll moves by n lines; the end of the log follows again.
func (l *logView) scroll(n, h int) {
	i := max(0, l.first(h)+n)
	if i >= len(l.shown)-h {
		l.follow = true
		return
	}
	l.follow, l.top = false, l.shown[i].seq
}
