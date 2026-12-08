package fs

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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

// BackupComparison is how a backup stands to the file it was copied
// from, the file of the same name without BackupSuffix.
type BackupComparison int

const (
	// BackupNotCompared: the comparison could not be made (a file could
	// not be read, or one of the two is not a regular file). The zero
	// value, so that an unset comparison never reads as "identical".
	BackupNotCompared BackupComparison = iota
	// BackupIdentical: both files hold the same bytes; deleting the
	// backup loses nothing.
	BackupIdentical
	// BackupDiffers: the bytes differ; the backup is the only copy of
	// the earlier content.
	BackupDiffers
	// BackupOriginalMissing: there is no file of that name; the backup
	// is the only copy.
	BackupOriginalMissing
)

// String is the word the comparison is shown with.
func (c BackupComparison) String() string {
	switch c {
	case BackupIdentical:
		return "identical"
	case BackupDiffers:
		return "differs"
	case BackupOriginalMissing:
		return "no original"
	}
	return "not checked"
}

// BackupCopy is one backup as InspectBackup found it.
type BackupCopy struct {
	Path string
	// Size and ModTime are the backup's own; zero when it could not be
	// read at all.
	Size       int64
	ModTime    time.Time
	Comparison BackupComparison
	// Err says why Comparison is BackupNotCompared; nil otherwise.
	Err error
}

// SameAs reports whether b is what was seen: the same comparison with
// the original, and the same size and modification time of the backup.
// It is the check before a deletion that was decided on seen.
func (b BackupCopy) SameAs(seen BackupCopy) bool {
	return b.Comparison == seen.Comparison && b.Size == seen.Size && b.ModTime.Equal(seen.ModTime)
}

// InspectBackup reads the backup at path (a name ending in
// BackupSuffix) and compares it byte by byte with its original. A
// symbolic link or anything else that is not a regular file, on either
// side, is not compared. It only reads.
func InspectBackup(path string) BackupCopy {
	copy := BackupCopy{Path: path}
	info, err := os.Lstat(path)
	if err != nil {
		copy.Err = err
		return copy
	}
	copy.Size, copy.ModTime = info.Size(), info.ModTime()
	if !info.Mode().IsRegular() {
		copy.Err = fmt.Errorf("%s is not a regular file", path)
		return copy
	}
	original := strings.TrimSuffix(path, BackupSuffix)
	origInfo, err := os.Lstat(original)
	switch {
	case os.IsNotExist(err):
		copy.Comparison = BackupOriginalMissing
		return copy
	case err != nil:
		copy.Err = err
		return copy
	case !origInfo.Mode().IsRegular():
		copy.Err = fmt.Errorf("%s is not a regular file", original)
		return copy
	case origInfo.Size() != info.Size():
		copy.Comparison = BackupDiffers
		return copy
	}
	same, err := sameBytes(path, original)
	switch {
	case err != nil:
		copy.Err = err
	case same:
		copy.Comparison = BackupIdentical
	default:
		copy.Comparison = BackupDiffers
	}
	return copy
}

// sameBytes reports whether two files of equal size hold the same
// bytes. It reads both in step and stops at the first difference.
func sameBytes(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	bufA, bufB := make([]byte, 64*1024), make([]byte, 64*1024)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		switch {
		case errA != nil && !endA:
			return false, errA
		case errB != nil && !endB:
			return false, errB
		case endA && endB:
			return true, nil
		case endA != endB:
			return false, nil
		}
	}
}
