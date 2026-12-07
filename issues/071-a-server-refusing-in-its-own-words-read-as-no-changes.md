# 071 — A server refusing in its own words read as "no changes" (2026-12-07)

## What the user would have seen

A status refresh against a cvs server that answers with an error of its own — any wording other than the one of issue 070 — said "Status: 0 files with changes". No error anywhere.

Not seen in use. Found by replacing the server with a script: for `:fork:`, cvs starts the program named in `CVS_SERVER`, and a script there can answer whatever a server might.

## Cause

`cvs status` and `cvs -n update` exit with 1 both for "there is something to report" and for "failed", and the executor counts their exit 1 as success (`isInformationalExit`). `cvs.Failure` told the two apart by wording: cvs's line `cvs [<command> aborted]: …` and the one server message of issue 070. A server that sends an error line and ends the request gets neither (cvs 1.12.13, the script answering `E Fatal server error: disk full` and `error`):

```
Fatal server error: disk full          exit 1, nothing else
```

A connection that dies (no login, server program missing, server program ending without output) was already caught: the client adds `cvs [update aborted]: end of file from server`.

## The fix

`unexplainedExit` in `cvs/executor.go`, read by `Failure`: a `status` or `-n update` that ends with exit 1 is a failure unless its output ends with cvs reporting on its work. The server's error ends its answer, so its words are the last line, whether it gave up at once or after answering for part of the tree. What counts as cvs reporting: a line with its prefix (`cvs update:`, `cvs status:`, `cvs server:`), an update line such as `M a.txt`, and for `status` the lines of a status block (`updateLineRe`, `statusLineRe`). Exit 1 without any output is a failure too.

The error carries what was said: `cvs update failed: Fatal server error: disk full`, and `cvs update failed: stopped after a partial answer: Fatal server error: disk full` when ordinary lines came first.

What the app does with it:

- Dry run refused or cut short: the refresh is an error, the status on screen stays the one from before. The part the server did answer is not taken over.
- `cvs status` cut short: the failed call is asked again directory by directory (issue 069); directories that still give no answer keep the status they had and are named in the failure line, the rest is current.

A first version (commit 6fc0ea7) asked only for one line of cvs anywhere in the output. A server that answered for one directory and then gave up passed as a complete answer: the files of the other directories lost their status.

Judging every line instead of the end was rejected: against the real server the `? file` lines arrive on the error stream, and a line the rule does not know in the middle of an answer (a greeting, the messages of a merge) says nothing about whether the answer is complete.

## Checked

- `make check`, exit 0.
- `TestFailure` (`cvs/executor_test.go`): nine cases. Red with the rule switched off: the refusal alone and exit 1 without output. Red against the first version: the dry run and the status cut short after a partial answer. Five hold what must not be a failure (a warning in cvs's own voice, unknown lines before and between ordinary ones, a status at exit 1 that ends inside a block, unknown words at exit 0, `diff`).
- `TestStatusRefreshAgainstARefusingServer` (`tui/status_failure_test.go`): six servers through `CVS_SERVER`, the working copy with three directories. Red with the rule switched off: the server error. Red against the first version: the server giving up in the middle of the dry run ("refresh returned no error") and in the middle of `cvs status` (`unanswered = ""`, want `b`). The two dead connections and the greeting server passed before and after.
- A dry run with a conflict and a merge, recorded from cvs 1.12.13 (through `:fork:` and by path, six runs each, identical output, read through one pipe as the executor reads it): the lines of the merge (`RCS file:`, `retrieving revision`, `Merging differences`, `rcsmerge: warning`) are not in cvs's voice, and each file's own line (`C z/clash.txt`, `M z/clean.txt`) follows them, so the output ends in a line the rule knows. It is a case of `TestFailure`, with exit 1 set by hand (cvs ended this run with 0); a second case cuts it inside the merge and must fail. Both were red once: the first with `M` taken out of the rule, the second against the first version.

## One failure without an explanation

In one run of `TestStatusRefreshAgainstARefusingServer` against the first version, the case "the server greets, then works" failed. Its message was lost: the output was filtered for two other messages. It was not seen again: 75 further runs of the whole test against the first version, 48 of the whole test and 206 of the case alone against this one. The order of cvs's output, the first suspect, was the same in every recorded run. The test now prints every cvs call with its exit status and output when a case fails, so a next occurrence shows what cvs said.

## Not checked

- An error that arrives in the middle of a line. cvs sends a file's line in pieces (`MT text M `, `MT fname b/f.txt`); a server error between the pieces prints as `M Fatal server error: disk full`, which reads as an update line and passes. Seen when the test first cut at the file name.
- `diff` and `log`, whose exit 1 is also counted as success: their output is file content and not judged.
- The real remote server. Its dry run was looked at once by hand (first 20 lines: one `cvs update:` line, the rest `? file`), which the rule accepts. A dry run there that involves a merge was not seen; the recorded one is from cvs 1.12.13 on this machine.
