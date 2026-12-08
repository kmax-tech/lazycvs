package tui

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/x/ansi"
)

// bindingID identifies a binding by what it actually binds, so a
// registry entry and the keyMap field it came from compare equal
// without pointer identity.
//
// The description is part of the identity because two bindings can be
// otherwise identical: keys.Preview and keys.SideBySide are both "p"
// with help key "p", separated only by what they claim to do. That
// they are indistinguishable to the dispatcher is the ambiguity the
// preview modal's removal resolves.
func bindingID(b key.Binding) string {
	h := b.Help()
	return strings.Join(b.Keys(), ",") + "|" + h.Key + "|" + h.Desc
}

// Contexts the registry is exercised against. Not exhaustive — one per
// shape the keybar can take, which is what the collision rule needs.
func representativeContexts() []struct {
	name string
	ctx  keyContext
} {
	return []struct {
		name string
		ctx  keyContext
	}{
		{"files/clean", keyContext{tab: TabTree, focus: PanelLeft}},
		{"files/modified", keyContext{tab: TabTree, focus: PanelRight, status: "M"}},
		{"files/conflict", keyContext{tab: TabTree, focus: PanelRight, status: "C"}},
		{"files/untracked", keyContext{tab: TabTree, focus: PanelRight, status: "?"}},
		{"files/marked", keyContext{tab: TabTree, focus: PanelLeft, marked: 3}},
		{"files/console-focus", keyContext{tab: TabTree, focus: PanelConsole}},
		{"favorites", keyContext{tab: TabFavorites, focus: PanelLeft}},
		{"marked/actions", keyContext{tab: TabMarked, focus: PanelLeft}},
		{"marked/conflict", keyContext{tab: TabMarked, focus: PanelLeft, status: "C"}},
		{"history/plain", keyContext{tab: TabHistory, focus: PanelLeft, histMode: HistoryContent}},
		{"history/diff", keyContext{tab: TabHistory, focus: PanelLeft, histMode: HistoryDiff}},
		{"history/compare", keyContext{tab: TabHistory, focus: PanelLeft, histMode: HistoryDiff, compare: true}},
		{"history/compare-pair", keyContext{tab: TabHistory, focus: PanelLeft, histMode: HistoryDiff, compare: true, pairMergeable: true}},
	}
}

// Every entry must be placeable: a keybar entry needs a segment its tab
// actually renders, and a help entry needs a section the help prints.
// An entry that satisfies neither is invisible, which is how issue 021's
// dead keys survived for so long.
func TestKeymapEntriesAreWellFormed(t *testing.T) {
	sections := make(map[string]bool, len(helpSectionOrder))
	for _, s := range helpSectionOrder {
		sections[s] = true
	}

	for i, e := range keyRegistry {
		id := bindingID(e.binding)
		if e.bar != 0 {
			if e.barSegment == "" {
				t.Errorf("entry %d (%s): bar rank %d without a segment", i, id, e.bar)
				continue
			}
			placed := false
			for _, tab := range []Tab{TabTree, TabFavorites, TabMarked, TabHistory} {
				if !e.inTab(tab) {
					continue
				}
				for _, seg := range append(barSegmentOrder(tab), "nav") {
					if seg == e.barSegment {
						placed = true
					}
				}
			}
			if !placed {
				t.Errorf("entry %d (%s): segment %q is not rendered by any tab it applies to",
					i, id, e.barSegment)
			}
		}
		if e.section != "" && !sections[e.section] {
			t.Errorf("entry %d (%s): section %q is not in helpSectionOrder", i, id, e.section)
		}
	}
}

// Two different actions must never claim the same key in the same
// situation. This is the check that would have caught p being both the
// preview modal and the side-by-side toggle.
func TestKeymapHasNoCollisions(t *testing.T) {
	for _, tc := range representativeContexts() {
		seen := map[string]string{} // key press -> description already claiming it
		for _, e := range keyRegistry {
			if e.bar == 0 || !e.live(tc.ctx) {
				continue
			}
			k, d := e.barText()
			if prev, dup := seen[k]; dup && prev != d {
				t.Errorf("%s: key %q claimed twice — %q and %q", tc.name, k, prev, d)
			}
			seen[k] = d
		}
	}
}

// Every binding in keyMap must be accounted for exactly once: either it
// is a registered user action, or it is widget-local, or it is a known
// orphan awaiting removal. No fourth category — an unlisted binding is
// how a key ends up bound, handled, and advertised nowhere.
func TestEveryBindingIsAccountedFor(t *testing.T) {
	registered := map[string]bool{}
	for _, e := range keyRegistry {
		registered[bindingID(e.binding)] = true
	}
	local := map[string]bool{}
	for _, b := range localBindings {
		local[bindingID(b)] = true
	}
	pending := map[string]bool{}
	for _, b := range pendingRemoval {
		pending[bindingID(b)] = true
	}

	v := reflect.ValueOf(keys)
	bindingType := reflect.TypeOf(key.Binding{})
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Type() != bindingType {
			continue
		}
		name := v.Type().Field(i).Name
		b := v.Field(i).Interface().(key.Binding)
		id := bindingID(b)

		n := 0
		for _, in := range []bool{registered[id], local[id], pending[id]} {
			if in {
				n++
			}
		}
		switch n {
		case 1: // exactly right
		case 0:
			t.Errorf("keys.%s (%s) is in no list — add it to keyRegistry, "+
				"localBindings, or pendingRemoval", name, id)
		default:
			t.Errorf("keys.%s (%s) is listed %d times — it must be in exactly one list",
				name, id, n)
		}
	}
}

// The help modal is only a single source if it actually carries rows
// for every section it prints.
func TestHelpSectionsHaveRows(t *testing.T) {
	for _, section := range helpSectionOrder {
		rows := helpRows(section)
		if len(rows) == 0 {
			t.Errorf("help section %q has no rows", section)
		}
		for _, r := range rows {
			if r[0] == "" || r[1] == "" {
				t.Errorf("help section %q has an empty row: %q / %q", section, r[0], r[1])
			}
		}
	}
}

// The predicates are the part of the registry that carries logic, so
// they get exercised directly rather than only through a rendered row.
func TestKeymapPredicates(t *testing.T) {
	plain := keyContext{tab: TabHistory, histMode: HistoryContent}
	diff := keyContext{tab: TabHistory, histMode: HistoryDiff}
	compare := keyContext{tab: TabHistory, histMode: HistoryDiff, compare: true}
	pair := keyContext{tab: TabHistory, histMode: HistoryDiff, compare: true, pairMergeable: true}

	cases := []struct {
		name string
		got  bool
		want bool
	}{
		{"plain in content mode", historyPlain(plain), true},
		{"plain in diff mode", historyPlain(diff), false},
		{"plain while comparing", historyPlain(compare), false},
		{"side-by-side offered in diff mode", historyShowingDiff(diff), true},
		{"side-by-side offered while comparing", historyShowingDiff(compare), true},
		{"side-by-side not offered when browsing", historyShowingDiff(plain), false},
		{"single-file actions outside compare", outsideCompare(diff), true},
		{"single-file actions suppressed in compare", outsideCompare(compare), false},
		{"compare when comparing", historyCompare(compare), true},
		{"merge needs two real revisions", historyComparePair(compare), false},
		{"merge with a real pair", historyComparePair(pair), true},
		{"conflict predicate on C", onConflict(keyContext{status: "C"}), true},
		{"conflict predicate on M", onConflict(keyContext{status: "M"}), false},
		{"console predicate", inConsole(keyContext{focus: PanelConsole}), true},
		{"outside console", outsideConsole(keyContext{focus: PanelLeft}), true},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
		}
	}
}

// liveKeys is the set of keybar keys for a context, as the user would
// read them off the row.
func liveKeys(ctx keyContext) map[string]bool {
	out := map[string]bool{}
	for _, e := range liveActions(ctx) {
		k, _ := e.barText()
		out[k] = true
	}
	return out
}

// The keybar's promise is that what it shows, applies. These cases are
// the promise in both directions: the keys a status earns, and the keys
// it must not advertise.
func TestLiveActionsFollowTheCursorRow(t *testing.T) {
	files := func(status string) keyContext {
		return keyContext{tab: TabTree, focus: PanelRight, status: status, isFile: status != ""}
	}

	cases := []struct {
		name    string
		ctx     keyContext
		want    []string
		unwant  []string
		comment string
	}{
		{
			name: "untracked offers add and ignore", ctx: files("?"),
			want:   []string{"a", "i", "c"},
			unwant: []string{"r", "M"},
			// c is there on purpose: isCommittable accepts "?" — the
			// commit path adds the file first. The keybar mirrors the
			// gate rather than a tidier story.
		},
		{
			name: "modified offers commit, diff and revert", ctx: files("M"),
			want:   []string{"c", "d", "r"},
			unwant: []string{"a", "i", "M"},
		},
		{
			name: "conflict offers the merge tool", ctx: files("C"),
			want:   []string{"M", "d", "c", "r"},
			unwant: []string{"a", "i"},
		},
		{
			name: "scheduled removal can still be committed", ctx: files("R"),
			want:   []string{"c"},
			unwant: []string{"a", "i", "r"},
		},
		{
			name: "clean file has nothing to revert or commit", ctx: files(""),
			want:   []string{"A"},
			unwant: []string{"c", "r", "i", "a"},
		},
		{
			name: "directory row drops every file action",
			ctx:  keyContext{tab: TabTree, focus: PanelLeft},
			want: []string{"A", "s", "u", "H"}, unwant: []string{"d", "c", "e", "D"},
		},
		{
			name: "marks carry the scope even on a clean cursor row",
			ctx:  keyContext{tab: TabTree, focus: PanelRight, marked: 3, markedRevertable: 3},
			want: []string{"c", "r", "D", "x"}, unwant: []string{"a"},
		},
		{
			name: "marked untracked files earn the bulk ignore",
			ctx:  keyContext{tab: TabTree, focus: PanelRight, marked: 2, markedUntracked: 2},
			want: []string{"i", "c", "x"}, unwant: []string{"r"},
		},
		{
			// s refreshes the status from every tab (issue 025, item 14).
			name: "empty marked tab advertises nothing that needs a mark",
			ctx:  keyContext{tab: TabMarked, focus: PanelLeft},
			want: []string{"s"}, unwant: []string{"c", "u", "r", "x", "D", "a"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := liveKeys(tc.ctx)
			for _, k := range tc.want {
				if !got[k] {
					t.Errorf("key %q should be offered, row shows %v", k, keysOf(got))
				}
			}
			for _, k := range tc.unwant {
				if got[k] {
					t.Errorf("key %q must not be offered, row shows %v", k, keysOf(got))
				}
			}
			if len(tc.want) == 0 && len(got) != 0 {
				t.Errorf("expected an empty row, got %v", keysOf(got))
			}
		})
	}
}

func keysOf(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The help opens where the user is. A hundred lines that always start
// at "Navigation" answer a question nobody asked: pressing ? in the
// History tab means "what can I do *here*".
func TestHelpOpensOnTheRelevantSection(t *testing.T) {
	cases := []struct {
		name string
		ctx  keyContext
		want string
	}{
		{"files", keyContext{tab: TabTree, focus: PanelRight}, "File actions"},
		{"favorites", keyContext{tab: TabFavorites, focus: PanelLeft}, "File actions"},
		{"marked", keyContext{tab: TabMarked, focus: PanelLeft}, "File actions"},
		{"history", keyContext{tab: TabHistory, focus: PanelLeft}, "History tab"},
		{"console beats the tab", keyContext{tab: TabHistory, focus: PanelConsole}, "Console"},
	}
	for _, c := range cases {
		if got := helpSectionFor(c.ctx); got != c.want {
			t.Errorf("%s: help opens on %q, want %q", c.name, got, c.want)
		}
	}
}

// Filtering keeps the rows that match and drops the sections and prose
// that do not — when you are hunting one key, paragraphs are in the way.
func TestHelpFilter(t *testing.T) {
	body := buildHelpBody("merge", helpGoldenWidth)
	if !strings.Contains(body, "merge tool") {
		t.Errorf("filter dropped the rows it should keep:\n%s", body)
	}
	if strings.Contains(body, "fuzzy search files") {
		t.Errorf("filter kept a row that does not match:\n%s", body)
	}
	if strings.Contains(body, "Miller-column") || strings.Contains(body, "How the keys work") {
		t.Errorf("filter kept prose:\n%s", body)
	}

	// Matching on the key itself, not only the description.
	if body := buildHelpBody("C-y", helpGoldenWidth); !strings.Contains(body, "clipboard") {
		t.Errorf("filtering by key text found nothing:\n%s", body)
	}
	// An empty result says so rather than showing an empty frame.
	if body := buildHelpBody("zzzz", helpGoldenWidth); !strings.Contains(body, "no key matches") {
		t.Errorf("empty result is silent:\n%s", body)
	}
	// Unfiltered output is untouched — the goldens cover its exact text.
	if buildHelpBody("", helpGoldenWidth) != buildHelpContent() {
		t.Error("an empty filter must render the full help")
	}
}

// The help's own footer has to advertise the filter, or it is a
// feature only its author knows about.
func TestHelpFooterAdvertisesTheFilter(t *testing.T) {
	var d DialogModel
	d.SetSize(PanelDims{LeftW: 100, Height: 40})
	d.OpenHelp("File actions")

	idle := ansi.Strip(d.viewHelp())
	if !strings.Contains(idle, "/:filter") || !strings.Contains(idle, "esc:close") {
		t.Errorf("idle footer does not offer the filter:\n%s", lastLine(idle))
	}

	d.helpFiltering = true
	d.helpFilter = "mer"
	typing := ansi.Strip(d.viewHelp())
	if !strings.Contains(typing, "type to filter") || !strings.Contains(typing, "esc:clear") {
		t.Errorf("filtering footer does not say how to get out:\n%s", lastLine(typing))
	}
	if !strings.Contains(typing, "/mer") {
		t.Errorf("the title does not show what is being filtered:\n%s", typing[:60])
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return lines[len(lines)-1]
}

// The README quotes the three keymap rules for people who have not
// opened the help yet. It is prose, so it cannot be generated — this
// holds it to keymapRules instead (issue 025, item 30: three copies,
// no two alike). The README writes keys in backticks and spells Ctrl
// out; both are undone before comparing.
func TestReadmeQuotesKeymapRules(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	readme := strings.NewReplacer("`", "", "Ctrl-", "C-").Replace(string(raw))
	readme = strings.Join(strings.Fields(readme), " ")
	for i, rule := range keymapRules {
		if !strings.Contains(readme, rule) {
			t.Errorf("README does not quote rule %d as keymapRules words it:\n%s", i+1, rule)
		}
	}
}
