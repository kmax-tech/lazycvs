package fs

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// BackupSuffix is the extension of the safety copy lazycvs writes next
// to a file before it replaces it (revert, force update, merge tool):
// `<file>.lazycvs-backup`. The one definition — writers, the ignore
// pattern, restoring and deleting all derive from it.
const BackupSuffix = ".lazycvs-backup"

// BackupSearch is what a search for backup copies below a directory
// found, and what it could not look into.
type BackupSearch struct {
	// Copies are the backup copies, in the order of the walk (lexical).
	// The paths start with the root that was searched.
	Copies []string
	// Unreadable are the directories and entries below the root that
	// could not be read. While it is not empty, Copies is incomplete.
	Unreadable []string
}

// FindBackupCopies searches the backup copies below root; see
// IsBackupCopy for what counts, and cvsCopies includes cvs's own.
// CVS/ administrative directories are never entered. A directory below
// root that cannot be read is named in BackupSearch.Unreadable and the
// search goes on. It only reads the directory tree.
//
// Returns an error when root itself cannot be read.
func FindBackupCopies(root string, cvsCopies bool) (BackupSearch, error) {
	var found BackupSearch
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			found.Unreadable = append(found.Unreadable, path)
			if info != nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() && info.Name() == "CVS" {
			return filepath.SkipDir
		}
		if IsBackupCopy(info, cvsCopies) {
			found.Copies = append(found.Copies, path)
		}
		return nil
	})
	return found, err
}

// IsBackupCopy reports whether a directory entry is a backup copy:
//   - `<file>.lazycvs-backup`, written by lazycvs before it replaces a
//     file;
//   - with cvsCopies, `.#<file>.<rev>`, written by cvs before an update
//     overwrites a locally modified file ("Locally modified f.txt moved
//     to .#f.txt.1.4"). Only a regular file whose name ends in a
//     revision number counts: Emacs keeps its lock for a file being
//     edited as a symbolic link named `.#<file>`.
//
// Both are told by the name alone. A directory is never one.
func IsBackupCopy(info os.FileInfo, cvsCopies bool) bool {
	if info.IsDir() {
		return false
	}
	if strings.HasSuffix(info.Name(), BackupSuffix) {
		return true
	}
	return cvsCopies && info.Mode().IsRegular() && cvsCopyRe.MatchString(info.Name())
}

// cvsCopyRe matches the name cvs gives its copy of a file it is about
// to overwrite: ".#", the file's name, a dot, the revision the working
// file was based on (1.4, 1.1.1.1, 1.2.2.3). It goes by the shape of the
// name: a file of the user's called ".#report.2024.12" matches too.
var cvsCopyRe = regexp.MustCompile(`^\.#.+\.\d+(\.\d+)+$`)
