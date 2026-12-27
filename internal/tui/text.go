package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// clean makes text from the server safe to draw on one line: escape
// sequences are removed whole, then control characters, invisible
// formatting (text direction, joiners) and what terminals disagree about
// the width of (variation selectors, skin tones).
func clean(s string) string {
	plain := true
	for i := 0; i < len(s) && plain; i++ {
		plain = s[i] >= 0x20 && s[i] < 0x7f
	}
	if plain {
		return s
	}
	s = strings.ToValidUTF8(s, "�")
	s = strings.NewReplacer("\t", "    ", "\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) || r >= 0x1F3FB && r <= 0x1F3FF:
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func width(s string) int { return ansi.StringWidthWc(s) }

// cut shortens s to n cells.
func cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	return ansi.TruncateWc(s, n, "…")
}

// cutLeft keeps the end of s.
func cutLeft(s string, n int) string {
	w := width(s)
	if w <= n {
		return s
	}
	if n <= 1 {
		return cut(s, n)
	}
	return cut(ansi.TruncateLeftWc(s, w-n+1, "…"), n)
}

// pad cuts s to exactly n cells, or fills it up.
func pad(s string, n int) string {
	s = cut(s, n)
	return s + strings.Repeat(" ", max(0, n-width(s)))
}

func padLeft(s string, n int) string {
	s = cut(s, n)
	return strings.Repeat(" ", max(0, n-width(s))) + s
}

// wrap breaks a message (its own line breaks kept) into at most limit
// lines of n cells.
func wrap(s string, n, limit int) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(clean(l), " "); l != "" {
			out = append(out, strings.Split(ansi.WrapWc(l, max(n, 1), ""), "\n")...)
		}
	}
	if len(out) > limit {
		out = append(out[:limit-1], fmt.Sprintf("… %d more lines", len(out)-limit+1))
	}
	return out
}

// Colours are the terminal's own 16, which fit light and dark ones; every
// state also has a word and a symbol.
var (
	bold   = ansi.NewStyle().Bold()
	faint  = ansi.NewStyle().Faint()
	invert = ansi.NewStyle().Reverse(true)
	red    = ansi.NewStyle().ForegroundColor(ansi.Red)
	green  = ansi.NewStyle().ForegroundColor(ansi.Green)
	yellow = ansi.NewStyle().ForegroundColor(ansi.Yellow)
	cyan   = ansi.NewStyle().ForegroundColor(ansi.Cyan)
)

// ago is a short age: 40s, 12m, 5h, 3d.
func ago(t, now time.Time) string {
	d := max(now.Sub(t), 0)
	switch {
	case t.IsZero():
		return "-"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// shift scrolls a line n cells to the left.
func shift(s string, n int) string {
	if n == 0 {
		return s
	}
	return ansi.TruncateLeftWc(s, n, "")
}
