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

// BackupCopies lists the backup copies below root, in the order of the
// walk (lexical); see IsBackupCopy for what counts, and cvsCopies
// includes cvs's own. The paths start with root. CVS/ administrative
// directories are never entered, and a subtree that cannot be read is
// passed over. It only reads the directory tree.
func BackupCopies(root string, cvsCopies bool) ([]string, error) {
	var found []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // tolerate unreadable subtrees
		}
		if info.IsDir() && info.Name() == "CVS" {
			return filepath.SkipDir
		}
		if IsBackupCopy(info, cvsCopies) {
			found = append(found, path)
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
