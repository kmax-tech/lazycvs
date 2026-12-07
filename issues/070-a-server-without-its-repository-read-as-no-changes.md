# 070 — A server without its repository read as "no changes" (2026-12-07)

## What the user would have seen

With a working copy that reaches its repository through a cvs server, and the repository path not there on the server (moved, wrong root in `CVS/Root`): a status refresh said "Status: 0 files with changes", the status scan cleared every status, and a force update of a directory reported success. No error anywhere.

Found the first time the tests with a real repository ran through cvs's client/server protocol (`:fork:`, the server started on the same machine); three of them went red. Not seen against the real server.

## Cause

`cvs.Failure` recognised a run that stopped before doing its work by cvs's own line `cvs [<command> aborted]: …`. A server that does not find its repository answers differently, and the client passes it on without such a line (cvs 1.12.13, exit 1, for `-n update`, `status`, `status -l` and `update -C` alike):

```
Cannot access /…/repo/CVSROOT
No such file or directory
```

For exactly those commands the executor counts exit 1 as success (`isInformationalExit` — it is also what "there are differences" exits with), so nothing was left to call it a failure.

## The fix

`abortReason` in `cvs/executor.go` knows both forms: the `aborted]` line and the server's refusal (`serverRefusalRe`, a whole line `Cannot access …/CVSROOT`, with the reason from the line after it). `Failure` and `Aborted` read it. The error reads `cvs aborted: Cannot access /…/CVSROOT: No such file or directory`.

## Checked

- `make check`, exit 0. `TestFailure` (`cvs/executor_test.go`) got the case and was red first: `Failure = <nil>, want "cvs aborted: Cannot access /srv/cvsroot/CVSROOT: No such file or directory"`. A second case holds a file named like the refusal and must not match.
- Red before the fix, through `:fork:`: `TestStatusRefreshWithoutRepositoryIsAnError`, `TestUpdatePreviewAndUpdateAgainstRealCVS`, `TestRevertOneDirectoryReportsAbortedCvs` ("preview with the repository gone: no error").

## Not checked

Other wordings a server may use for other refusals (no permission, a lock it cannot take). The rule knows this one message; the general problem — exit 1 means both "differences" and "failed" — stays.
