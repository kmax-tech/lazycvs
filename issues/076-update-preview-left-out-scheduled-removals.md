# 076 — The update preview left out files scheduled for removal or addition (2026-12-08)

## What the user would have seen

`u` on a directory whose only pending change is a `cvs remove` (or a `cvs add`) not yet committed: "✓ … is up to date: nothing newer on the server, no local changes". With other files in the dry run the preview opened, but without the `R` and `A` files.

Noted after the first real use of the update review (issue 067).

## Cause

`ParseUpdate` (`cvs/parser.go`) kept the lines `U`, `P`, `M`, `C` and `?` of the update output and dropped `A` and `R`. The preview is built from the parsed result, so it never saw them.

## The fix

`UpdateResult` has `Added` and `Removed`; the review lists them with their letters. In the preview bar they are counted as `R` and `A`; in the result they are part of "kept", like a modified file, because an update leaves all three as they are. A scheduled removal makes "U: server wins" available (it undoes the removal, issue 067); an addition alone does not, because a force update leaves it alone. A removed file is gone from disk and is not labelled "(server)".

The status map is not fed from the two new lists (`dryRunCodes`): `A` and `R` reach it from `cvs status`, as before.

## Checked

- `TestReviewListsScheduledRemovalsAndAdditions` (`tui/updatereview_test.go`), red before the fix ("previewEntries = map[]"); `TestParseUpdateKeepsScheduledAdditionsAndRemovals` (`cvs/parser_test.go`).
- Real cvs 1.12.13 on the demo copy, `cvs -n -q update`: prints `A docs/TODO.md`, `R docs/old-spec.md`, `A src/feature.go`.
- Not checked: the preview on screen with such files, and against the remote server.
