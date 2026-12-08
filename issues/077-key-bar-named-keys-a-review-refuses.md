# 077 — The key bar named keys a review refuses (2026-12-08)

## What the user saw

During an update review or a backup review the first line of the key bar kept reading `1:files │ 2:fav │ 3:marked │ 4:history`, and in the backup review also `/:search`. Pressing one of them gave "Answer the update first …".

## Cause

`renderKeybar` (`tui/app_layout.go`) replaced only the second line with the review's own text. The first line came from the key table as always, which does not know that a review is open.

## The fix

While a review is open, the first line keeps only the entries whose key the review lets through (`updateReviewAllows`, `backupReviewAllows`) and `esc`, which every review answers itself (`reviewAllows`, `entriesAmong` in `tui/app_layout.go`). The allow lists stay the one place that says what a review lets through; the bar reads them.

## Checked

- `TestKeybarNavRowDuringAReview` (`tui/reviewkeybar_test.go`), red before the fix (the row named `1:files` … `4:history`).
- Not looked at on screen.
