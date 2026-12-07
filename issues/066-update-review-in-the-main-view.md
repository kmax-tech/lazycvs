# 066 — The update preview moved from a pop-up into the main view

## Problem

`u` on a directory and `-action update` listed what the update would change in a dialog of at most 80 × 30 characters. A large update was one long flat list: no count per directory, no way to open a file or its diff before deciding. The result after the update, and the result of a force update, were two more pop-ups built from their own text functions.

## Solution

One state in one module: `tui/updatereview.go`, type `updateReview`, held as `App.review`.

| Field        | Content                                                                       |
|--------------|-------------------------------------------------------------------------------|
| `phase`      | off, asking (dry run on its way), preview, running, result                    |
| `target`     | the directory, fixed for the whole review                                     |
| `entries`    | path → code: what this update does (preview) or did (result)                  |
| `err`        | why an update stopped early; `entries` then holds what it had already changed |
| `viewBefore` | the file pane's view mode, put back when the review closes                    |

Three places read it, none writes it except the module's own functions:

- The file pane: `updateFileListForDir` hands over to `setReviewFileList` while a review lists files. The review is the source of the rows, not a filter over a directory listing. A filter cannot work: the flat view leaves out clean files below subdirectories, and after the update the fetched files are clean.
- The key bar: `renderKeybar` shows `barText` instead of the action row.
- The keys: `handleReviewKey` sits in `handleKey` after dialog and search, before the general keys. `u` updates, `U` goes to the force-update question, `Esc` cancels or closes. `reviewAllows` lists the keys that only look; every other key is refused with a banner.

Two facts, two homes. `App.statusMap` says how the working copy stands now and feeds the tree's counts; the dry run is merged into it for the target's subtree (`applyDryRun`), keeping scheduled adds and removals and the working revisions. `updateReview.entries` says what this one update does or did.

What went away: `DialogUpdatePreview`, the text builders `updatePreviewText`, `updateReportText`, `forceUpdateReportText`, the two result notices, the `report` flag on `updateDoneMsg`. The yes/no question before a force update stays a dialog.

Along the way: after an update or force update of a directory the status was rescanned for the directory's parent only, one level, so the tree kept the old counts below it. `refreshStatusForTargets` rescans the subtree.

## Checked

- `go test ./...` exit 0. The app-level tests in `tui/updatereview_test.go` each failed with their mechanism removed (the hand-over in `updateFileListForDir`, `handleReviewKey` in the key chain, the follow guard, the code filter in `applyDryRun`, the blocked entries in `finishReviewedUpdate`).
- Driven in a pseudo terminal on a throwaway repository with 41 affected files in three directories, 2026-12-07: `u` on the root opens no dialog, the tree shows `1M 1C 39U` split per directory, the file pane lists the 41 files including one that exists only on the server, `d` shows a diff and `Esc` returns to the list, Space is refused, `u` updates and the view lists `39 fetched · 1 kept · 1 conflict`, `Esc` returns to the directory. `-action update`, then `U` and `y`: the view lists the four replaced files.

## Not checked

The keys in a real conspectus window, together with its follow channel.
