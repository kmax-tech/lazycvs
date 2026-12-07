package tui

import (
	"os"
	"path/filepath"
	"strings"
)

// A checked-out subdirectory is known to cvs in two places: its own
// CVS/ directory, and a line "D/<name>////" in the parent's
// CVS/Entries. When that line is missing — the directory was copied in,
// or the parent's Entries was rewritten — cvs treats the directory as
// one the server has and the working copy lacks: a dry run answers
// "New directory `x' -- ignored", and every real `update -d` tries to
// check its files out anew and finds the local ones "in the way",
// however often they are fetched. The repair is the line cvs itself
// writes when it creates a subdirectory.

// lostSubdir reports whether dir (relative to workDir) is such a
// directory: it carries its own CVS/Repository, that repository path
// is the parent's plus the directory's name, and the parent's
// CVS/Entries has no line for it. Side effects: reads the filesystem.
func lostSubdir(workDir, dir string) bool {
	if dir == "." || dir == "" {
		return false
	}
	abs := filepath.Join(workDir, dir)
	own, err := readTrimmed(filepath.Join(abs, "CVS", "Repository"))
	if err != nil {
		return false // no checkout of its own (or not on disk)
	}
	parent, err := readTrimmed(filepath.Join(filepath.Dir(abs), "CVS", "Repository"))
	if err != nil || own != parent+"/"+filepath.Base(abs) {
		return false // not this parent's subdirectory in the repository
	}
	entries, err := os.ReadFile(filepath.Join(filepath.Dir(abs), "CVS", "Entries"))
	if err != nil {
		return false
	}
	return !strings.Contains("\n"+string(entries), "\n"+subdirEntry(abs))
}

// subdirEntry is the start of the Entries line for the directory abs:
// "D/<name>/". cvs writes the full line as "D/<name>////".
func subdirEntry(abs string) string {
	return "D/" + filepath.Base(abs) + "/"
}

// readTrimmed returns a file's content without surrounding whitespace.
func readTrimmed(path string) (string, error) {
	data, err := os.ReadFile(path)
	return strings.TrimSpace(string(data)), err
}

// registerSubdir adds the line "D/<name>////" for dir to its parent's
// CVS/Entries, keeping the file's other lines as they are. The file is
// replaced in one step, and the previous content stays next to it as
// Entries.lazycvs-backup. Side effects: writes two files in the
// parent's CVS/ directory.
func registerSubdir(workDir, dir string) error {
	if !lostSubdir(workDir, dir) {
		return nil
	}
	abs := filepath.Join(workDir, dir)
	entriesPath := filepath.Join(filepath.Dir(abs), "CVS", "Entries")
	before, err := os.ReadFile(entriesPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(entriesPath+backupSuffix, before, 0644); err != nil {
		return err
	}
	after := string(before)
	if after != "" && !strings.HasSuffix(after, "\n") {
		after += "\n"
	}
	after += subdirEntry(abs) + "///\n"
	tmp := entriesPath + ".lazycvs-new"
	if err := os.WriteFile(tmp, []byte(after), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, entriesPath)
}
