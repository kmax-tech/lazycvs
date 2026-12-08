# 073 — A force update cut short by the server read as done (2026-12-07)

## What the user would have seen

A force update of a directory (U, "server wins") against a server that gives up part-way ended as a success. The review listed the files replaced until then; the files the server had not reached kept their local changes, and nothing said so.

Not seen in use. Found by reading `isInformationalExit` after issue 072: the rule for a server that gives up covered `status` and the dry run only.

## Cause

`cvs update -C` exits with 1 when it leaves a conflicted file in place (`C <file>`), so the executor counts its exit 1 as success. A server that sends an error of its own and ends the answer exits 1 as well, with no `aborted]` line. `cvs.Failure` had nothing to tell the two apart.

## The fix

A force update is read and judged like a dry run (`isLenientUpdate` in `cvs/executor.go`: an update whose exit 1 counts as success, which is `-n` or `-C`): stdout and stderr apart, stdout must end with a newline, and at exit 1 the last lines of stderr must be cvs's own voice or the merge program's warning (`unexplainedExit`, issues 071 and 072). The error reads `cvs update failed: stopped after a partial answer: Fatal server error: disk full`.

A failure here does not mean nothing changed. `revertDir` (`tui/app_actions.go`) now fills its outcome with the files cvs reported as fetched before the error; the review of a failed force update lists them next to the error (that path existed, `finishForceUpdate`), and the status of the directory is read again.

Recorded, force update of a directory with the streams to two files (cvs 1.12.13): stdout holds `(Locally modified f.txt moved to .#f.txt.1.1.1.1)` and the file lines; stderr holds only lines starting `cvs update:`. Through `:fork:` a file with conflict markers ends it with exit 1 (`C a/clash.txt`, "move away … it is in the way"), by path with exit 0.

## Checked

- `make check`, exit 0.
- `TestForceUpdateAgainstAServerThatGivesUp` (`tui/status_failure_test.go`), three cuts of the server's answer: between two directories, between the pieces of a file's line, before the first file. Each asserts the error, the files the outcome names, the content of all three files afterwards, and what the user is shown (the review with the replaced file and the error, or the failure banner when nothing was replaced) (replaced where the server got to, local changes kept elsewhere). All three were red against the commit before ("force update returned no error").
- Between the pieces of a file's line a force update differs from a dry run: the server brackets the pieces of the line (`MT +updated` … `MT -updated`) and cvs prints nothing of a line that is not closed, so the failure reads "stopped after a partial answer", not "in the middle of a line".
- The tests of the force update that existed (`TestRevertOneDirectoryReplacesConflictedFiles` and the others in `tui/revert_test.go`) pass in both access modes with the streams apart.

## Looked at afterwards: two cuts that were open

Both behave correctly; neither needed a change. They are cases of `TestForceUpdateAgainstAServerThatGivesUp` now.

- Between a file's line and its content (the server has sent `MT -updated`, then `Update-existing b/`, and gives up before the content). cvs itself gives up: `cvs [update aborted]: bad entries line `error  ' from server`, exit 1, which `Failure` has always read as a failure. cvs had not printed `U b/f.txt`: it prints a file's line when the file has arrived. So the outcome names `a/f.txt` only, and `b/f.txt` keeps the local change. Red against the commit before this fix, where a failed run reported no files at all. The error shows cvs's sentence, not the server's "Fatal server error: disk full".
- One file (`cvs update -C b/f.txt`). Cut between the pieces of its line: stdout holds `(Locally modified f.txt moved to .#f.txt.1.1.1.1)`, stderr the server's error, exit 1, the file unchanged; reported as "stopped after a partial answer". Red against the commit before this fix. Cut between its line and its content: cvs aborts as above; that case passed before the fix as well.

In every one of these runs cvs had already written its own copy `.#f.txt.<rev>` of the local file ("Locally modified f.txt moved to …") although the file was not replaced. The local file is still there with its changes; the copy is a leftover.

Restoring a revision (`cvs update -C -r <rev> <file>`, `doRestoreRev` in `tui/dialog.go`) was tried the same way: `TestRestoreRevisionAgainstAServerThatGivesUp`. A cut between the pieces of the file's line is reported as "stopped after a partial answer" (red against the commit before this fix: "restore returned no error"); a cut between the line and the content makes cvs abort, as above. In both the file keeps its local change and the banner names the error. A third case runs the same call against a server that works.

## Not checked

- A plain `cvs update` (without `-C`) is not read this way: the executor does not count its exit 1 as success, so every exit other than 0 is already a failure.
- The real remote server.
