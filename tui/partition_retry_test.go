package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
)

// retryScanCopy is a working copy of the root and five subdirectories,
// small enough to be one recursive partition, with a stand-in for cvs
// that writes each call's arguments to a file and fails every status
// call except the ones whose arguments end in one of answers.
func retryScanCopy(t *testing.T, answers ...string) (executor *cvs.CVSExecutor, calls func() []string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{".", "a", "b", "c", "d", "e"} {
		if err := os.MkdirAll(filepath.Join(root, d, "CVS"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, d, "f.txt"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	argsFile := filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\necho \"$*\" >> '" + argsFile + "'\ncase \"$*\" in\n"
	for _, a := range answers {
		script += "*'" + a + "') exit 0 ;;\n"
	}
	script += "esac\necho 'cvs [status aborted]: connect to server failed' >&2\nexit 1\n"
	fake := filepath.Join(t.TempDir(), "cvs")
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	executor = &cvs.CVSExecutor{WorkDir: root, CVSBin: fake, Timeout: 10 * time.Second, Log: cvs.NewCommandLog(50)}
	calls = func() []string {
		data, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	return executor, calls
}

// A partition that fails is asked again directory by directory. When
// none of the first retryGiveUpAfter directories answers, the retry
// stops: the rest are not asked and carry the same reason.
func TestPartitionRetryGivesUpWhenNoDirectoryAnswers(t *testing.T) {
	executor, calls := retryScanCopy(t)

	scan := runPartitionScan(executor, "")

	// One recursive call, then the root, a and b.
	if got := calls(); len(got) != 1+retryGiveUpAfter {
		t.Errorf("cvs was called %d times, want %d: %q", len(got), 1+retryGiveUpAfter, got)
	}
	if scan.answeredCalls != 0 {
		t.Errorf("answered calls = %d, want 0", scan.answeredCalls)
	}
	for _, dir := range []string{".", "a", "b", "c", "d", "e"} {
		if err := scan.unanswered[dir]; err == nil || !strings.Contains(err.Error(), "connect to server failed") {
			t.Errorf("unanswered[%s] = %v, want the server's reason", dir, err)
		}
	}
	if scan.failure() == nil {
		t.Error("a scan in which nothing answered is not a failure")
	}
}

// Once one of the first directories has answered, the retry asks every
// directory, however many of the others fail.
func TestPartitionRetryAsksEveryDirectoryOnceOneAnswered(t *testing.T) {
	executor, calls := retryScanCopy(t, "status -l a")

	scan := runPartitionScan(executor, "")

	if got := calls(); len(got) != 1+6 {
		t.Errorf("cvs was called %d times, want the recursive call and one per directory: %q", len(got), got)
	}
	if scan.answeredCalls != 1 {
		t.Errorf("answered calls = %d, want 1", scan.answeredCalls)
	}
	if _, listed := scan.unanswered["a"]; listed || len(scan.unanswered) != 5 {
		t.Errorf("unanswered = %v, want the five directories other than a", scan.unanswered)
	}
	if err := scan.failure(); err != nil {
		t.Errorf("failure = %v, want none: one directory answered", err)
	}
}
