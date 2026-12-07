package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// A directory whose only changes are scheduled removals or additions
// must not look clean: R deletes on the server with the next commit.
func TestScheduledRemovalsAndAdditionsAreCounted(t *testing.T) {
	var c StatusCounts
	for i := 0; i < 9; i++ {
		addStatusToCount(&c, "R")
	}
	addStatusToCount(&c, "A")
	addStatusToCount(&c, "M")
	if c.IsZero() {
		t.Fatal("IsZero() = true for a directory with 9 R, 1 A, 1 M")
	}
	if got, want := c.String(), "1M 9R 1A"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if got := renderCounts(c); !strings.Contains(got, "9R") || !strings.Contains(got, "1A") {
		t.Errorf("renderCounts = %q, want it to name 9R and 1A", got)
	}
}

// P is how cvs prints a patched file; it counts as U.
func TestPatchedCountsAsUpdate(t *testing.T) {
	var c StatusCounts
	addStatusToCount(&c, "P")
	addStatusToCount(&c, "U")
	if got, want := c.String(), "2U"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// Signs that are shown but never summed into a directory's counters.
func TestUncountedSignsLeaveCountsZero(t *testing.T) {
	var c StatusCounts
	for _, sign := range []string{"", "I", "!", "+", fetchedMark, "no such sign"} {
		addStatusToCount(&c, sign)
	}
	if !c.IsZero() {
		t.Errorf("counts = %q, want none", c.String())
	}
}

func TestStatusSignColours(t *testing.T) {
	cases := []struct {
		sign string
		want lipgloss.TerminalColor
	}{
		{"M", colorMod},
		{"C", colorConflict},
		{"R", colorConflict},
		{"A", colorUpdated},
		{"U", colorUpdated},
		{"P", colorUpdated},
		{"?", colorUntracked},
		{"I", colorIgnored},
		{"!", colorStale},
		{"+", colorUpdated},
		{fetchedMark, colorUpdated},
		{"", lipgloss.NoColor{}},
	}
	for _, c := range cases {
		if got := statusStyle(c.sign).GetForeground(); got != c.want {
			t.Errorf("colour of %q = %v, want %v", c.sign, got, c.want)
		}
	}
	// R is the one sign a commit turns into a deletion on the server:
	// it alone is bold, so it stands out from C, which shares its red.
	for _, s := range statusSigns {
		if got, want := statusStyle(s.sign).GetBold(), s.sign == "R"; got != want {
			t.Errorf("bold of %q = %v, want %v", s.sign, got, want)
		}
	}
}

// The help legend is written from the table, so every sign a list can
// show is explained there — including the three of the update view.
func TestHelpExplainsEverySign(t *testing.T) {
	help := buildHelpContent()
	for _, s := range statusSigns {
		if s.meaning == "" {
			t.Errorf("sign %q has no meaning", s.sign)
		}
		if line := "  " + s.sign + "   " + s.meaning; !strings.Contains(help, line) {
			t.Errorf("help lacks the line %q", line)
		}
	}
	for _, sign := range []string{"!", "+", fetchedMark, "A", "R"} {
		if _, ok := signFor(sign); !ok {
			t.Errorf("sign %q is not in the table", sign)
		}
	}
}

// Every code the update view puts on a row is a sign of the table.
func TestUpdateViewShowsOnlyKnownSigns(t *testing.T) {
	for _, phase := range []reviewPhase{reviewPreview, reviewResult} {
		r := updateReview{phase: phase}
		for _, code := range []string{"U", "M", "C", "!", "+"} {
			if _, ok := signFor(r.shownCode(code)); !ok {
				t.Errorf("phase %v shows %q for %q, which the table does not know", phase, r.shownCode(code), code)
			}
		}
	}
}
