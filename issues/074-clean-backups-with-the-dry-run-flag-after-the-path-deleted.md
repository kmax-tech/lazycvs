# 074 — `clean-backups` with the dry-run flag after the path deleted (2026-12-08)

## What the user would have seen

`lazycvs clean-backups path/to -n` removed the backup files below `path/to` instead of listing them.

Not seen in use. Found by an uninvolved reader of the diff that gave the command a second flag.

## Cause

Go's `flag` package stops reading flags at the first argument that is not one. In `clean-backups path/to -n` the `-n` became a second positional argument, and `runCleanBackups` (`main.go`) read only the first.

## The fix

More than one positional argument is refused with exit status 2: "clean-backups takes one path, and flags go before it". Nothing is walked.

## Checked

By hand with the built binary, on a scratch working copy holding one copy of cvs's: `clean-backups <dir> -n` prints the error and the file is still there; `clean-backups -cvs-copies -n <dir>` lists it. No automated test: the check sits in the function that parses the command line and exits.
