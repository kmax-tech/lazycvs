# 075 — Bulk ignore swallowed a failed .cvsignore write (2026-12-08)

## What the user would have seen

`i` with several untracked files marked, one of them in a directory whose `.cvsignore` cannot be written (read-only directory, full disk): nothing. No banner, no console line; the file stayed `?` and kept its mark, and the only hint was that the mark did not go away.

Not seen in use. Noted in `TODO.md` while reading `markedBulkIgnore` against the fail-loud rule.

## Cause

`markedBulkIgnore` (`tui/app_actions.go`) counted only the writes that worked (`if err := …; err == nil`) and dropped the error of the others.

## The fix

Each failed write is a console line of its own (`echo <name> >> <dir>/.cvsignore  # ignore bulk`, with the error), which also raises the unread-error counter. The banner reads `✗ Ignore failed for 1 of 2 files — <reason>`. A failed file keeps its mark, as before, so pressing `i` again retries exactly those.

## Checked

- `TestBulkIgnoreReportsAWriteFailure` (`tui/bulkignore_test.go`): two marked files, one in a read-only directory. Red before the fix (no banner, no console line, 0 unread errors).
- `make check-fast`, exit 0.
