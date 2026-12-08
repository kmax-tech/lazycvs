package cvs

import (
	"bytes"
	"os"
)

// HasConflictMarkers reads the file at absPath and reports whether it still
// contains any of CVS's three-way merge conflict markers (<<<<<<<, =======,
// >>>>>>>). Used to pre-validate a commit: `cvs commit` rejects files with
// these markers, so the TUI can block the dispatch and show a clearer hint
// ("press M to resolve") instead of letting CVS error out into the console.
//
// On read error the function returns false — the caller can let cvs report
// the actual problem in that case.
func HasConflictMarkers(absPath string) bool {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return false
	}
	// Both opening and closing markers should be present in a real conflict;
	// either alone could be a coincidence in unrelated content (e.g. some
	// templating language). Require at least one of each plus the divider.
	hasOpen := bytes.Contains(data, []byte("\n<<<<<<<")) || bytes.HasPrefix(data, []byte("<<<<<<<"))
	hasDiv := bytes.Contains(data, []byte("\n=======\n"))
	hasClose := bytes.Contains(data, []byte("\n>>>>>>>"))
	return hasOpen && hasDiv && hasClose
}
