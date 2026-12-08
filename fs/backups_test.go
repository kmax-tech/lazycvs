package fs

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
