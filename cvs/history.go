package cvs

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// HistoryEvent is one commit to one file — who did what to which file,
// when. Code is "A" (first revision on its line), "M" (committed) or
// "R" (removed). The `H` view builds these from `cvs rlog` (ParseRlog).
type HistoryEvent struct {
	Code    string // "A" added, "M" committed, "R" removed
	Time    time.Time
	User    string
	Rev     string
	File    string
	RepoDir string // repository dir relative to CVSROOT (no trailing /)
}

// CVSRootDir returns the repository directory of a CVSROOT string —
// the prefix every "RCS file:" path in rlog output starts with.
// ":ext:user@host:/srv/cvsroot" → "/srv/cvsroot"; a pserver port
// glued to the path (":pserver:u@h:2401/var/cvs") is dropped.
func CVSRootDir(cvsroot string) string {
	dir := cvsroot
	if i := strings.LastIndex(dir, ":"); i >= 0 {
		dir = dir[i+1:]
	}
	dir = strings.TrimLeft(dir, "0123456789")
	return strings.TrimSuffix(dir, "/")
}

// ParseRlog turns `cvs rlog -N [-S] [-d …]` output into events, one per
// listed revision. rootDir is the repository directory (CVSRootDir);
// RepoDir comes out relative to it, with a trailing "Attic" dropped so
// a removed file sits in the directory it was removed from.
//
// Codes: state "dead" → R; a revision whose last component is 1 (1.1,
// 7.1) → A; everything else → M. rlog has no add record, so A means
// "first revision on this line" — a `commit -r 7` bump also yields x.1.
//
// A revision line is only recognised directly after a separator, so a
// log message line starting with "revision" cannot open a record. An
// RCS path outside rootDir or an unreadable date is an error: either
// means the events would be silently wrong.
func ParseRlog(output, rootDir string) ([]HistoryEvent, error) {
	const (
		separator    = "----------------------------"
		endSeparator = "============================================================================="
	)
	rootDir = strings.TrimSuffix(rootDir, "/")
	var (
		events             []HistoryEvent
		repoDir, file, rev string
		afterSeparator     bool
		expectDate         bool
	)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "RCS file: "):
			rcs := strings.TrimSuffix(strings.TrimPrefix(line, "RCS file: "), ",v")
			if !strings.HasPrefix(rcs, rootDir+"/") {
				return nil, fmt.Errorf("rlog: RCS file %q is not below repository root %q", rcs, rootDir)
			}
			rel := strings.TrimPrefix(rcs, rootDir+"/")
			dir, base := path.Split(rel)
			dir = strings.TrimSuffix(dir, "/")
			if path.Base(dir) == "Attic" {
				dir = path.Dir(dir)
			}
			repoDir, file = dir, base
			afterSeparator, expectDate = false, false
			continue
		case line == separator:
			afterSeparator, expectDate = true, false
			continue
		case line == endSeparator:
			afterSeparator, expectDate = false, false
			continue
		}
		if afterSeparator {
			afterSeparator = false
			if m := revisionRe.FindStringSubmatch(line); m != nil && file != "" {
				rev, expectDate = m[1], true
			}
			continue
		}
		if expectDate {
			expectDate = false
			m := dateLineRe.FindStringSubmatch(line)
			if m == nil {
				return nil, fmt.Errorf("rlog: %s/%s %s: no date line after revision, got %q", repoDir, file, rev, line)
			}
			ts := parseCVSDate(strings.TrimSpace(m[1]))
			if ts.IsZero() {
				return nil, fmt.Errorf("rlog: %s/%s %s: unreadable date %q", repoDir, file, rev, m[1])
			}
			code := "M"
			if strings.TrimSpace(m[3]) == "dead" {
				code = "R"
			} else if strings.HasSuffix(rev, ".1") && strings.Count(rev, ".") == 1 {
				code = "A"
			}
			events = append(events, HistoryEvent{
				Code: code, Time: ts.UTC(), User: strings.TrimSpace(m[2]),
				Rev: rev, File: file, RepoDir: repoDir,
			})
		}
	}
	return events, nil
}

// maxStoredHistoryEvents caps the persistent store. Events are ~100
// bytes each, so the cap bounds the file at a few MB while keeping
// years of activity for any realistic repository.
const maxStoredHistoryEvents = 50000

// RecentScope records one fetched directory: since when its events
// are complete in the store (CoverageStart) and up to when
// (LastFetch). A scope covers its directory and everything below it.
type RecentScope struct {
	LastFetch     time.Time `json:"last_fetch"`
	CoverageStart time.Time `json:"coverage_start"`
}

// HistoryStore is the on-disk cache of repository events that survives
// restarts. Events are shared across directories (deduplicated by
// MergeHistory); Scopes says which directories have been fetched and
// how far back, keyed by repository dir relative to CVSROOT. A query
// tops a covering scope up with only the events since its LastFetch.
type HistoryStore struct {
	CVSRoot string                 `json:"cvsroot"`
	Scopes  map[string]RecentScope `json:"scopes"`
	Events  []HistoryEvent         `json:"events"` // newest-first
}

// BestScope finds the fetched scope that answers a query for repoDir
// over a window starting at windowStart: repoDir itself or one of its
// ancestors, whose coverage reaches back to windowStart. Among several
// it returns the most recently fetched. ok is false when none covers
// the query and the caller must fetch the full window.
func BestScope(scopes map[string]RecentScope, repoDir string, windowStart time.Time) (best RecentScope, ok bool) {
	for dir := path.Clean(repoDir); ; dir = path.Dir(dir) {
		if sc, found := scopes[dir]; found && !sc.CoverageStart.IsZero() && !windowStart.Before(sc.CoverageStart) {
			if !ok || sc.LastFetch.After(best.LastFetch) {
				best, ok = sc, true
			}
		}
		if dir == "." || dir == "/" {
			return best, ok
		}
	}
}

// LoadHistoryStore reads a persisted store. Callers should verify
// CVSRoot matches their repository before trusting Events.
func LoadHistoryStore(path string) (*HistoryStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s HistoryStore
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Save writes the store atomically (tmp + rename) so a crash mid-write
// can't leave a truncated JSON behind. Applies the event cap, dropping
// the oldest entries (Events are newest-first).
func (s *HistoryStore) Save(path string) error {
	if len(s.Events) > maxStoredHistoryEvents {
		s.Events = s.Events[:maxStoredHistoryEvents]
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// MergeHistory folds a fresh (possibly overlapping) batch of events
// into an existing list: duplicates are dropped, events older than
// cutoff fall out, and the result comes back newest-first. This is
// what makes incremental refreshes work — `cvs rlog -d ">last
// fetch - overlap>` ships only the new events, the overlap absorbs
// client/server clock skew, and the dedup here makes the overlap
// harmless. Pass old == nil for a full (initial) fetch.
func MergeHistory(old, fresh []HistoryEvent, cutoff time.Time) []HistoryEvent {
	// A revision number is unique per file, so RepoDir/File@Rev:Code
	// identifies an event without relying on timestamps.
	key := func(e HistoryEvent) string {
		return e.RepoDir + "/" + e.File + "@" + e.Rev + ":" + e.Code
	}
	seen := make(map[string]bool, len(old)+len(fresh))
	out := make([]HistoryEvent, 0, len(old)+len(fresh))
	for _, e := range append(append([]HistoryEvent{}, fresh...), old...) {
		if e.Time.Before(cutoff) || seen[key(e)] {
			continue
		}
		seen[key(e)] = true
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

// FilterHistoryByRepoPrefix keeps events whose repo dir is prefix
// itself or lives below it. The history database is server-global —
// this is what scopes it to the directory the user selected.
func FilterHistoryByRepoPrefix(events []HistoryEvent, prefix string) []HistoryEvent {
	prefix = strings.TrimSuffix(prefix, "/")
	var out []HistoryEvent
	for _, e := range events {
		if e.RepoDir == prefix || strings.HasPrefix(e.RepoDir, prefix+"/") {
			out = append(out, e)
		}
	}
	return out
}
