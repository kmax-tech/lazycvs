package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// statusSign is one sign of the status column: the character a row
// carries, how it is drawn, what the help says it means, and whether
// directories sum it into their counters.
type statusSign struct {
	sign    string
	color   lipgloss.TerminalColor
	bold    bool
	meaning string
	// counted signs appear in a directory's counters ("1M 9R"), in the
	// tree, the file list's directory rows and the favorites.
	counted bool
}

// statusSigns is the one table of the status column's signs. The
// lists read their colours from it (statusStyle), the directory
// counters their members and order (StatusCounts), and the help its
// legend (statusLegend). The order is the order of the counters and of
// the legend: local work first, then what the server has, then the
// signs only the update view shows.
var statusSigns = []statusSign{
	{sign: "M", color: colorMod, counted: true,
		meaning: "Locally Modified — you changed this file"},
	{sign: "C", color: colorConflict, counted: true,
		meaning: "Conflict — both you and server changed it"},
	// R shares its red with C and is the only bold sign: it is the one
	// a commit turns into a deletion on the server.
	{sign: "R", color: colorConflict, bold: true, counted: true,
		meaning: "Removed — scheduled; a commit deletes it on the server"},
	{sign: "A", color: colorUpdated, counted: true,
		meaning: "Added — scheduled; a commit creates it on the server"},
	{sign: "U", color: colorUpdated, counted: true,
		meaning: "Update available — newer revision on server"},
	{sign: "?", color: colorUntracked, counted: true,
		meaning: "Untracked — not in CVS"},
	{sign: "I", color: colorIgnored,
		meaning: "Ignored — matched by .cvsignore"},
	// Yellow like the tree's "! stale" badge and the [ENC] tag: not an
	// error, but something an update leaves for you to sort out.
	{sign: "!", color: colorStale,
		meaning: "Blocked (update view) — a local file not in CVS is in the way"},
	{sign: "+", color: colorUpdated,
		meaning: "New directory (update view) — on the server, content not previewed"},
	{sign: fetchedMark, color: colorUpdated,
		meaning: "Fetched (update result) — the server's version is now here"},
}

// signFor looks a status up in statusSigns. P, which cvs prints for a
// patched file, is the sign U. ok is false for a clean row ("") and
// for a status the table does not hold.
func signFor(status string) (s statusSign, ok bool) {
	if status == "P" {
		status = "U"
	}
	for _, s := range statusSigns {
		if s.sign == status {
			return s, true
		}
	}
	return statusSign{}, false
}

// statusStyle is the colour and weight a status sign is drawn in; the
// plain style for a status that is not in statusSigns.
func statusStyle(status string) lipgloss.Style {
	s, ok := signFor(status)
	if !ok {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(s.color).Bold(s.bold)
}

// statusLegend is the help's legend of the status column, one line per
// sign of statusSigns.
func statusLegend() string {
	var b strings.Builder
	for _, s := range statusSigns {
		b.WriteString("  " + statusStyle(s.sign).Render(s.sign) + "   " + s.meaning + "\n")
	}
	return b.String()
}

// StatusCounts is how many files below a directory carry each counted
// sign of statusSigns, keyed by the sign. It is a map: an assignment
// shares the counters, it does not copy them. Whoever counts starts
// from a fresh StatusCounts{} (or a nil one) and sums with add; the
// file list's directory rows only read the tree node's counters they
// were handed.
type StatusCounts map[string]int

// String renders the non-zero counters in table order, "1M 9R".
func (c StatusCounts) String() string {
	return c.join(func(s statusSign, text string) string { return text })
}

// renderCounts is String with each counter in its sign's colour.
func renderCounts(c StatusCounts) string {
	return c.join(func(s statusSign, text string) string {
		return statusStyle(s.sign).Render(text)
	})
}

func (c StatusCounts) join(draw func(s statusSign, text string) string) string {
	var parts []string
	for _, s := range statusSigns {
		if n := c[s.sign]; n > 0 {
			parts = append(parts, draw(s, fmt.Sprintf("%d%s", n, s.sign)))
		}
	}
	return strings.Join(parts, " ")
}

// IsZero reports whether no counter is set.
func (c StatusCounts) IsZero() bool {
	for _, n := range c {
		if n > 0 {
			return false
		}
	}
	return true
}

// add sums other into c. Side effects: allocates *c when it is nil.
func (c *StatusCounts) add(other StatusCounts) {
	for sign, n := range other {
		c.increase(sign, n)
	}
}

func (c *StatusCounts) increase(sign string, n int) {
	if *c == nil {
		*c = StatusCounts{}
	}
	(*c)[sign] += n
}

// addStatusToCount counts one file with the given status. A status
// whose sign is not counted (clean, ignored, the update view's signs)
// changes nothing. Side effects: allocates *c when it is nil.
func addStatusToCount(c *StatusCounts, status string) {
	if s, ok := signFor(status); ok && s.counted {
		c.increase(s.sign, 1)
	}
}
