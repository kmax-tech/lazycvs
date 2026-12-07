# 065 — Force update of a directory left conflicted files as they were

## Problem

`U` on a directory promises "the server version wins". A file below it
that an earlier update had left with conflict markers kept the markers
and its `C`; the action reported success. Directories that exist only on
the server did not arrive either.

## Cause

For a directory `revertOne` ran `cvs update -C <dir>`. cvs does not
overwrite an already conflicted file with `-C`: it prints `C <file>`
again, leaves the file and exits 1. The executor counts exit 1 of
`update -C` as informational, so nothing was reported. The per-file
conflict sequence (`rm` + `cvs update`) only ran when the reverted path
itself had status `C`, never for files inside a reverted directory. The
command also lacked `-d -P`.

Checked on a throwaway repository, 2026-12-06:

```
$ cvs -q update -C -d -P sub
C sub/f.txt
C sub/g.txt
$ echo $?
1
```

## Fix

`revertDir` (`tui/app_actions.go`): `cvs update -C -d -P <dir>`, then
every file cvs answered `C` gets `<file>.lazycvs-backup` and the conflict
sequence of `revertOne`. Because exit 1 no longer tells failure from
conflict, an aborted cvs is recognised by its message
(`cvsAbortedMarker`) and returned as an error.

Tests against a real local repository:
`TestRevertOneDirectoryReplacesConflictedFiles`,
`TestRevertOneDirectoryReportsAbortedCvs` (`tui/revert_test.go`).

## Follow-up, 2026-12-07

A force update of a directory now ends with a notice naming the files it
replaced: the ones cvs fetched and the conflicted ones that got a
`.lazycvs-backup`. `revertOne` returns them as a `revertOutcome`; a
directory that already matched the server gets a banner instead.
