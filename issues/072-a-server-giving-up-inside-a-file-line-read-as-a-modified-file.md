# 072 — A server giving up inside a file line read as a modified file (2026-12-07)

## What the user would have seen

A status refresh against a server that gives up in the middle of a file's line succeeded. The list showed a modified file named after the error — `Fatal server error: disk full`, or `a/f.txtFatal server error: disk full` — and every file the server had not reached lost its status.

Not seen in use. Found while writing the test for issue 071, when the server script cut the answer at a file's name. The server must fail between two pieces of one line, which makes it rare.

## Cause

A cvs server sends a file's line of an update in pieces (cvs 1.12.13):

```
MT text M 
MT fname b/f.txt
MT newline
```

The client prints each piece to stdout as it arrives and the server's error to stderr. The executor read both streams through one pipe, so a server giving up after the first piece left `M ` followed by the error on the same line: `M Fatal server error: disk full`. That is the shape of a file line, and the rule of issue 071, which judges the last line, accepted it.

Recorded with the streams apart: stdout ends in `M ` (cut before the name) or in `M a/f.txt` (cut before the newline), in both cases without a newline; stderr holds `Fatal server error: disk full` alone.

## The fix

The executor reads a dry-run update with stdout and stderr apart (`splitStreams` in `cvs/executor.go`; `CommandResult.Split`). `unexplainedExit` judges such a result by stream:

- stdout that does not end with a newline is a failure: `cvs update failed: stopped in the middle of a line: Fatal server error: disk full`;
- at exit 1 the last lines of stderr must be cvs's own voice or the merge program's warning (`updateStderrRe`). The file lines and the other lines of a merge are on stdout and no longer take part.

`cvs status` keeps the one pipe: its parser needs the `Examining <dir>` lines of stderr between the blocks of stdout. Its blocks are not sent in pieces that could be mistaken for one another in the same way; a status cut short is caught by its last line (issue 071).

The Console panel shows a dry run from a third buffer that takes the pieces of both streams as they arrive. That is the order the two pipes were read in, not always the order cvs wrote in.

## Checked

- `make check`, exit 0.
- That the streams are apart at the cvs process was looked at first, by redirecting them to two files, for three cut points and an uncut run.
- `TestStatusRefreshAgainstARefusingServer` (`tui/status_failure_test.go`): the two cuts inside a line, red against the commit before ("refresh returned no error", with `Path:a/f.txtFatal server error: disk full` in the result). The case of a working server asserts the file cvs does not know (`? a/new.txt`) and that the Console lines of the dry run hold lines of both streams; that last assertion was red with the command log reading stdout alone.
- `TestFailure` (`cvs/executor_test.go`): the dry-run cases are split results now; three new ones for stdout ending inside a line.
- `TestDemoCopyStatus` unchanged: the demo copy parses to the same status with the streams apart.
- The real server's dry run, streams to two files (2026-12-07): 224 lines on stdout (`?`, `A`, `M`, `U`), 117 on stderr, every one starting with `cvs update:`; exit 0.

## Not checked

- A real update (`cvs update` without `-n`) still goes through one pipe; its failure is told by the exit status, which the executor does not count as success there.
- The order of the Console lines of a dry run against the order cvs wrote them in.
