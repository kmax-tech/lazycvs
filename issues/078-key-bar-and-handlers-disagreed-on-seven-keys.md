# 078 — Key bar and handlers disagreed on seven keys, and D ignored marks on a directory row (2026-12-08)

Items 4 and 14 of the keymap audit (`issues/025-keymap-audit-2026-11-11.md`).

## What the user saw

- With files marked and the tree cursor on a directory, the key bar offered `D:remove`; pressing it did nothing.
- Seven keys worked in tabs whose key bar did not show them: `s` and `x` in History, `s` in Marked, `I` and `a` and `D` in Favorites, `+` in Files, `a`, `D` and `U` in Marked.

## Cause

The key table (`keyRegistry`, `tui/keymap.go`) carries its own copy of each handler's conditions. The copies were narrower than the handlers in `tui/app_keys.go`. For `D` it was the other way round: the handler asked for a file under the cursor before it looked at the marks.

## The fix

- `D` acts when a file is under the cursor or files are marked (`delegateKey`, `tui/app_keys.go`).
- The table's tabs for the seven keys are those of the handlers. `a` and `D` have rows of their own for the Marked tab; the History bar has a `[CVS]` segment for `s`.
- An empty Marked tab now reads `[CVS] s:status` instead of "no actions for this row": `s` does act there.

The table is still a hand copy of the handlers' conditions. `TestKeyTableCoversTheTabsTheHandlersAccept` pins the seven keys per tab; it does not derive them from the handlers.

## Checked

- `TestRemoveWithMarksOnADirectoryRow` and `TestKeyTableCoversTheTabsTheHandlersAccept` (`tui/keymap_handlers_test.go`), both red before the fix.
- `tui/testdata/keybar.golden` rewritten and read line by line: the only changes are the added keys.
- One existing case changed on purpose: "empty marked tab advertises nothing" expected an empty row and now expects `s` alone (`tui/keymap_test.go`).
- `make check-fast`, exit 0. Not looked at on screen.
