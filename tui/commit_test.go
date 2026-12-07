package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kmax-tech/lazycvs/cvs"
)

// A commit cvs rejects must come back as an error. Here the server
// holds a newer revision than the working copy, so cvs answers
// "Up-to-date check failed" and exits 1; lazycvs used to report
// "✓ Committed" (audit 2026-12-07, B1).
func TestCommitRejectedByCvsIsAnError(t *testing.T) {
	inBothAccessModes(t, func(t *testing.T, access string) {
		cvsBin, _, root, run, write := cvsSandbox(t, access)
		run(root, "init")
		imp := filepath.Join(root, "imp")
		if err := os.Mkdir(imp, 0755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(imp, "f.txt"), "one\n")
		run(imp, "import", "-m", "init", "mod", "vendor", "start")
		run(root, "checkout", "-d", "wc", "mod")
		run(root, "checkout", "-d", "other", "mod")
		write(filepath.Join(root, "other", "f.txt"), "one\nserver\n")
		run(filepath.Join(root, "other"), "commit", "-m", "second", "f.txt")
		wc := filepath.Join(root, "wc")
		write(filepath.Join(wc, "f.txt"), "one\nlocal\n")

		ex := cvs.NewCVSExecutor(wc, cvsBin, 30*time.Second, cvs.NewCommandLog(50))
		msg := doCommit(ex, "mine", nil, []string{"f.txt"})().(commitDoneMsg)
		if msg.err == nil {
			t.Error("doCommit reported no error for a commit cvs rejected")
		}
	})
}
