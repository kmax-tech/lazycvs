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

`unexplainedExit` in `cvs/executor.go`, read by `Failure`: a `status` or `-n update` that ends with exit 1 is a failure unless at least one line of its output is cvs reporting on its work (`workLineRe`: a line with cvs's prefix `cvs update:`, `cvs status:`, `cvs server:`; an update line such as `M a.txt`; a `File:` line of a status block). The error carries what was said: `cvs update failed: Fatal server error: disk full`. Exit 1 without any output is a failure too.

The rule asks for one such line, not for every line to be one. The stricter form would have raised a false alarm on every run against the real server, where the `? file` lines arrive on the error stream, and on a server that prints a greeting.

## Checked

- `make check`, exit 0.
- `TestFailure` (`cvs/executor_test.go`): six cases, two of them red with the rule switched off (`Failure = <nil>, want "cvs update failed: Fatal server error: disk full"`); four hold what must not be a failure (a warning in cvs's own voice, an unknown line among ordinary ones, unknown words at exit 0, `diff`).
- `TestStatusRefreshAgainstARefusingServer` (`tui/status_failure_test.go`): four servers through `CVS_SERVER`. The server error was red with the rule switched off ("refresh returned no error"); the two dead connections (asserted on cvs's "end of file from server") and the greeting server passed before and after.

## Not checked

- A refusal that arrives among ordinary lines (the server answers for some directories, then fails) passes as before.
- `diff` and `log`, whose exit 1 is also counted as success: their output is file content and not judged.
- The real remote server. Its dry run was looked at once by hand (first 20 lines: one `cvs update:` line, the rest `? file`), which the rule accepts.
