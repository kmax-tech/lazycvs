# 068 — One table for the status signs (2026-12-07)

## What was wrong

The status column's signs were described in three places that did not agree.

| What the user saw                                                                 | Cause                                                                                         |
|-----------------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------|
| `A` and `R` were uncoloured in tree and file list, the help showed them green/red | `statusColor` (`tui/styles.go`) had no case for them; the help legend carried its own colours |
| a directory holding only files scheduled for removal looked clean                 | `StatusCounts` (`tui/tree.go`) had fields for `M`, `C`, `U`, `?` only                         |
| `!`, `+` and `✓` of the update view were explained nowhere                        | the legend in `buildHelpContent` was a hand-written list of seven signs                       |
| `+` was uncoloured, `I` was coloured at each call site                            | no single owner of sign → colour                                                              |

Seen on the checkout of issue 067: a directory with nine files scheduled for removal showed no counter, and `R` is the sign a commit turns into a deletion on the server.

## The fix

`statusSigns` in `tui/statussigns.go` is the one table: sign, colour, weight, help line, and whether directories count it. Three readers:

- `statusStyle(status)` — the lists (tree, file list, Marked tab, commit and revert dialogs). Replaces `statusColor`.
- `StatusCounts`, now a map keyed by sign, with `String`/`renderCounts` in table order — tree, file list directory rows, favorites, the directory summary in the diff pane. `A` and `R` are counted.
- `statusLegend()` — the help's "Status codes" section.

`R` is red like `C` and the only bold sign. `A` and `+` are green. `!` stays yellow, now by decision: like the tree's `! stale` badge and `[ENC]` it marks something an update leaves for the user to sort out, not an error. The counter order is the table's: `M C R A U ?`.

## Checked

- `make check`, exit 0. The new tests in `tui/statussigns_test.go` were red against the old behaviour first (through a shim giving the old `statusColor` and legend the new names): `String() = "1M", want "1M 9R 1A"`; colour of `R`, `A`, `I`, `+` empty; `!`, `+`, `✓` not in the table.
- The built binary in a pseudo-terminal on a `scripts/demo.py` working copy, after `s`: the tree read `wc/  7M 1C 1R 2A 1U 13?`, `docs/  5M 1C 1R 1A 1?`; the escape sequences on screen were `ESC[1;31m` before `R` and `1R`, `ESC[32m` before `A` and `2A`.

## Not solved

That run needed the demo copy's `legacy` directory taken out first. As generated, the copy lists `legacy` in `CVS/Entries` while the repository no longer has it; `cvs status` then exits 1, `refreshStatusUser` drops the whole scan, and no `A` or `R` is shown anywhere in the tree after `s`. Fixed in `issues/069-a-directory-gone-from-the-server-cost-the-whole-status-scan.md`.
