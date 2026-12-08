package fs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A directory that cannot be read is named, not passed over: whoever
// lists the backups must be able to say that the list is incomplete.
func TestFindBackupCopiesNamesUnreadableDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"+BackupSuffix), "x")
	writeFile(t, filepath.Join(root, "locked", "b.txt"+BackupSuffix), "x")
	writeFile(t, filepath.Join(root, "open", "c.txt"+BackupSuffix), "x")
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	found, err := FindBackupCopies(root, false)
	if err != nil {
		t.Fatal(err)
	}
	wantCopies := []string{
		filepath.Join(root, "a.txt"+BackupSuffix),
		filepath.Join(root, "open", "c.txt"+BackupSuffix),
	}
	if !reflect.DeepEqual(found.Copies, wantCopies) {
		t.Errorf("copies = %v, want %v", found.Copies, wantCopies)
	}
	if !reflect.DeepEqual(found.Unreadable, []string{locked}) {
		t.Errorf("unreadable = %v, want [%s]", found.Unreadable, locked)
	}
}

// A root that is not there is an error, not an empty list.
func TestFindBackupCopiesFailsOnAMissingRoot(t *testing.T) {
	if _, err := FindBackupCopies(filepath.Join(t.TempDir(), "absent"), false); err == nil {
		t.Error("no error for a root that does not exist")
	}
}

// InspectBackup tells the four ways a backup can stand to its original.
// The cases of equal size are the ones that need the bytes read.
func TestInspectBackupComparesWithTheOriginal(t *testing.T) {
	big := strings.Repeat("x", 200*1024) // more than one read buffer
	for _, c := range []struct {
		name             string
		backup, original string // original "-" = no file
		want             BackupComparison
	}{
		{"same bytes", "hello", "hello", BackupIdentical},
		{"both empty", "", "", BackupIdentical},
		{"same size, other bytes", "hello", "hallo", BackupDiffers},
		{"other size", "hello", "hello!", BackupDiffers},
		{"large, same", big, big, BackupIdentical},
		{"large, last byte differs", big, big[:len(big)-1] + "y", BackupDiffers},
		{"no original", "hello", "-", BackupOriginalMissing},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			original := filepath.Join(dir, "f.txt")
			writeFile(t, original+BackupSuffix, c.backup)
			if c.original != "-" {
				writeFile(t, original, c.original)
			}
			got := InspectBackup(original + BackupSuffix)
			if got.Comparison != c.want || got.Err != nil {
				t.Errorf("comparison = %v (err %v), want %v", got.Comparison, got.Err, c.want)
			}
			if got.Size != int64(len(c.backup)) || got.ModTime.IsZero() {
				t.Errorf("size %d, mod time %v; want the backup's own (%d)", got.Size, got.ModTime, len(c.backup))
			}
		})
	}
}

// What cannot be compared is "not checked" with the reason, never
// "identical": a directory or a symbolic link in the original's place,
// a file that cannot be read, a backup that is gone.
func TestInspectBackupDoesNotGuess(t *testing.T) {
	dir := t.TempDir()

	overDir := filepath.Join(dir, "d.txt")
	writeFile(t, overDir+BackupSuffix, "x")
	if err := os.Mkdir(overDir, 0o755); err != nil {
		t.Fatal(err)
	}
	overLink := filepath.Join(dir, "l.txt")
	writeFile(t, overLink+BackupSuffix, "x")
	writeFile(t, filepath.Join(dir, "target"), "x")
	if err := os.Symlink("target", overLink); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone.txt"+BackupSuffix)

	cases := map[string]string{"a directory as original": overDir + BackupSuffix, "a link as original": overLink + BackupSuffix, "a backup that is gone": gone}
	if os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked.txt")
		writeFile(t, locked+BackupSuffix, "x")
		writeFile(t, locked, "x")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		cases["an original that cannot be read"] = locked + BackupSuffix
	}
	for name, path := range cases {
		got := InspectBackup(path)
		if got.Comparison != BackupNotCompared || got.Err == nil {
			t.Errorf("%s: comparison = %v, err = %v; want not checked, with a reason", name, got.Comparison, got.Err)
		}
	}
}

// SameAs is the check before deleting on an earlier look: a backup
// that was rewritten, or whose original changed, is not the same.
func TestBackupCopySameAs(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "f.txt")
	writeFile(t, original, "hello")
	writeFile(t, original+BackupSuffix, "hello")
	seen := InspectBackup(original + BackupSuffix)
	if !InspectBackup(original + BackupSuffix).SameAs(seen) {
		t.Fatal("an untouched backup is not the same as itself")
	}

	writeFile(t, original, "hallo") // the original changed: no longer identical
	if InspectBackup(original + BackupSuffix).SameAs(seen) {
		t.Error("the original changed, and the backup still counts as seen")
	}
	writeFile(t, original, "hello")

	later := seen.ModTime.Add(2 * time.Second) // the backup was rewritten with the same bytes
	if err := os.Chtimes(original+BackupSuffix, later, later); err != nil {
		t.Fatal(err)
	}
	if InspectBackup(original + BackupSuffix).SameAs(seen) {
		t.Error("the backup was rewritten, and still counts as seen")
	}
}
