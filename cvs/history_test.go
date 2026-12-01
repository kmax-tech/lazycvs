package cvs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFilterHistoryByRepoPrefix(t *testing.T) {
	events := []HistoryEvent{
		{File: "a", RepoDir: "webis"},
		{File: "b", RepoDir: "webis/sub"},
		{File: "c", RepoDir: "webis/sub/deep"},
		{File: "d", RepoDir: "webis-other"}, // sibling with common string prefix
	}

	got := FilterHistoryByRepoPrefix(events, "webis/sub")
	if len(got) != 2 || got[0].File != "b" || got[1].File != "c" {
		t.Errorf("prefix webis/sub: got %+v, want b and c", got)
	}

	got = FilterHistoryByRepoPrefix(events, "webis")
	if len(got) != 3 {
		t.Errorf("prefix webis must NOT match webis-other: got %+v", got)
	}
}

func TestMergeHistory(t *testing.T) {
	now := time.Now()
	ev := func(file, rev string, age time.Duration) HistoryEvent {
		return HistoryEvent{Code: "M", File: file, Rev: rev, RepoDir: "mod", Time: now.Add(-age)}
	}
	old := []HistoryEvent{
		ev("a.txt", "1.2", 2*time.Hour),
		ev("stale.txt", "1.1", 200*time.Hour), // beyond cutoff
	}
	fresh := []HistoryEvent{
		ev("b.txt", "1.5", 10*time.Minute),
		ev("a.txt", "1.2", 2*time.Hour), // overlap duplicate
	}

	got := MergeHistory(old, fresh, now.Add(-168*time.Hour))
	if len(got) != 2 {
		t.Fatalf("merged %d events, want 2 (dedup + cutoff): %+v", len(got), got)
	}
	if got[0].File != "b.txt" || got[1].File != "a.txt" {
		t.Errorf("not sorted newest-first: %+v", got)
	}

	// Full fetch: old == nil behaves as plain sort+cutoff.
	got = MergeHistory(nil, fresh, now.Add(-168*time.Hour))
	if len(got) != 2 {
		t.Errorf("nil-old merge: %d events, want 2", len(got))
	}
}

func TestHistoryStoreRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	now := time.Now().Round(time.Second)
	s := &HistoryStore{
		CVSRoot: ":ext:user@host:/srv/cvsroot",
		Scopes: map[string]RecentScope{
			"mod/sub": {LastFetch: now, CoverageStart: now.AddDate(0, 0, -7)},
		},
		Events: []HistoryEvent{
			{Code: "M", Time: now, User: "anna", Rev: "1.2", File: "f.txt", RepoDir: "mod"},
		},
	}
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}

	got, err := LoadHistoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	sc := got.Scopes["mod/sub"]
	if got.CVSRoot != s.CVSRoot || !sc.LastFetch.Equal(now) ||
		!sc.CoverageStart.Equal(now.AddDate(0, 0, -7)) || len(got.Events) != 1 {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
	if got.Events[0].File != "f.txt" || got.Events[0].Code != "M" {
		t.Errorf("event mangled: %+v", got.Events[0])
	}

	// No half-written tmp file may survive the atomic save.
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("tmp file left behind by Save")
	}
}

// A fetch of a directory covers everything below it; a sibling, or a
// window reaching back further than the fetch, is not covered. Among
// several covering scopes the most recently fetched one wins, so the
// next delta query is as small as possible.
func TestBestScope(t *testing.T) {
	now := time.Now()
	week := now.AddDate(0, 0, -7)
	scopes := map[string]RecentScope{
		"mod":         {LastFetch: now.Add(-time.Hour), CoverageStart: week},
		"mod/sub":     {LastFetch: now.Add(-time.Minute), CoverageStart: week},
		"mod/shallow": {LastFetch: now, CoverageStart: now.AddDate(0, 0, -1)},
		"modx":        {LastFetch: now, CoverageStart: week},
	}
	cases := []struct {
		dir      string
		window   time.Time
		ok       bool
		wantLast time.Time
	}{
		{"mod/sub/deep", week, true, now.Add(-time.Minute)}, // child of two scopes: newer wins
		{"mod/other", week, true, now.Add(-time.Hour)},      // only the ancestor covers it
		{"mod/shallow", week, true, now.Add(-time.Hour)},    // own scope too shallow, ancestor deep enough
		{"other", week, false, time.Time{}},                 // nothing covers it
		{"mod", now.AddDate(0, 0, -30), false, time.Time{}}, // window wider than any coverage
	}
	for _, c := range cases {
		got, ok := BestScope(scopes, c.dir, c.window)
		if ok != c.ok || (ok && !got.LastFetch.Equal(c.wantLast)) {
			t.Errorf("BestScope(%q) = (%v, %v), want ok=%v last=%v", c.dir, got.LastFetch, ok, c.ok, c.wantLast)
		}
	}
}

// rlogSample is real `cvs -q rlog -S -N -d ">…"` output from CVS
// 1.12.13 (webis, 2026-12-01), plus a removed file in the Attic and a
// 1.11-style date line, trimmed to what the parser reads.
const rlogSample = `
RCS file: /srv/cvsroot/lecturenotes/databases/part-relational-design/slides-de/unit-de-relational-design1.tex,v
head: 7.70
branch:
locks: strict
access list:
keyword substitution: kv
total revisions: 72;	selected revisions: 2
description:
----------------------------
revision 7.70
date: 2026-12-01 08:54:41 +0100;  author: bmst2305;  state: Exp;  lines: +2 -2;  commitid: 1006B0E7D4172873334;
*** empty log message ***
----------------------------
revision 7.69
date: 2026-11-26 20:27:44 +0100;  author: bmst2305;  state: Exp;  lines: +1 -1;  commitid: 1006B0E7D41728733A1;
fix: revision 7.12 in a message line must not start a record
=============================================================================

RCS file: /srv/cvsroot/lecturenotes/databases/figures/Attic/old.ai,v
head: 1.3
branch:
locks: strict
access list:
keyword substitution: b
total revisions: 3;	selected revisions: 1
description:
----------------------------
revision 1.3
date: 2026/11/30 09:00:00;  author: anna;  state: dead;  lines: +0 -0;
removed
=============================================================================

RCS file: /srv/cvsroot/lecturenotes/databases/figures/new.ai,v
head: 7.1
branch:
locks: strict
access list:
keyword substitution: b
total revisions: 1;	selected revisions: 1
description:
----------------------------
revision 7.1
date: 2026-11-24 23:37:54 +0100;  author: bmst2305;  state: Exp;  commitid: 1006B0611C2E0E26A08;
*** empty log message ***
=============================================================================
`

func TestParseRlog(t *testing.T) {
	events, err := ParseRlog(rlogSample, "/srv/cvsroot")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4: %+v", len(events), events)
	}
	want := []HistoryEvent{
		{Code: "M", User: "bmst2305", Rev: "7.70", File: "unit-de-relational-design1.tex", RepoDir: "lecturenotes/databases/part-relational-design/slides-de",
			Time: time.Date(2026, 12, 1, 7, 54, 41, 0, time.UTC)},
		{Code: "M", User: "bmst2305", Rev: "7.69", File: "unit-de-relational-design1.tex", RepoDir: "lecturenotes/databases/part-relational-design/slides-de",
			Time: time.Date(2026, 11, 26, 19, 27, 44, 0, time.UTC)},
		{Code: "R", User: "anna", Rev: "1.3", File: "old.ai", RepoDir: "lecturenotes/databases/figures",
			Time: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)},
		{Code: "A", User: "bmst2305", Rev: "7.1", File: "new.ai", RepoDir: "lecturenotes/databases/figures",
			Time: time.Date(2026, 11, 24, 22, 37, 54, 0, time.UTC)},
	}
	for i, w := range want {
		g := events[i]
		if g.Code != w.Code || g.User != w.User || g.Rev != w.Rev || g.File != w.File || g.RepoDir != w.RepoDir || !g.Time.Equal(w.Time) {
			t.Errorf("event %d:\n got  %+v\n want %+v", i, g, w)
		}
	}
}

// An RCS path outside the given repository root means the root was
// derived wrongly — every RepoDir would be garbage, so the parser must
// say so instead of returning plausible-looking events.
func TestParseRlogRejectsForeignRoot(t *testing.T) {
	if _, err := ParseRlog(rlogSample, "/other/root"); err == nil {
		t.Fatal("RCS path outside the repository root parsed without error")
	}
}

func TestParseRlogRejectsUnreadableDate(t *testing.T) {
	bad := "RCS file: /r/m/f.txt,v\n----------------------------\nrevision 1.2\ndate: yesterday;  author: x;  state: Exp;\nmsg\n" +
		"=============================================================================\n"
	if _, err := ParseRlog(bad, "/r"); err == nil {
		t.Fatal("unparseable date line accepted")
	}
}

func TestCVSRootDir(t *testing.T) {
	cases := map[string]string{
		":ext:user@webis.uni-weimar.de:/srv/cvsroot": "/srv/cvsroot",
		":pserver:anon@host:2401/var/cvs":            "/var/cvs",
		"/local/cvsroot":                             "/local/cvsroot",
		":local:/local/cvsroot/":                     "/local/cvsroot",
	}
	for in, want := range cases {
		if got := CVSRootDir(in); got != want {
			t.Errorf("CVSRootDir(%q) = %q, want %q", in, got, want)
		}
	}
}
