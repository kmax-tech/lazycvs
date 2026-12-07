# Drift audit — lazycvs at HEAD c4ff7d7

Read-only pass over the prose (README, CLAUDE.md, docs/, TODO.md, notes-design.md, comments, help texts, goldens, flag help, Makefile) against the code. 24 findings, ordered by how much they would mislead. "Known" marks a finding that `TODO.md` or `issues/025-keymap-audit-2026-11-11.md` already records as open; it is still false today.

The update review itself (keys `u` / `U` / `esc`, `-action`, force update of a directory) is described consistently in README, user guide, help and code. No remnant of `DialogUpdatePreview` or of the keys `y` / `r` / `n` for the update question was found outside `issues/`.

How negative searches were checked: the grep for callers of `OpenConflict` and `markedBulkAction("add"` was run with the same pattern that finds `OpenForceUpdate` (5 call sites) and `markedBulkAction("update"` (1 call site). The scan for identifiers named in comments but defined nowhere was checked against `revertDir`, which it correctly did not list.

## Findings

### A. A user following the docs gets a broken or different result

1. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:641` — the configuration example sets `timeout = "60s"` under `[cvs]` — the field is an integer of seconds (`/Users/max/projects/lazycvs/config/types.go:16`, used as `time.Duration(cfg.CVS.Timeout) * time.Second` in `/Users/max/projects/lazycvs/main.go:189`). Tested with the built binary: `Warning: cannot load config: toml: line 2 (last key "cvs.timeout"): incompatible types: TOML value has type string; destination has type integer (using defaults)`. The whole config file is then dropped, not only this key (`/Users/max/projects/lazycvs/main.go:149-152`).

2. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:696` — the example gives `[favorites] dirs = ["src/main", "docs", "tests/integration"]` — `Dirs` is a list of tables with `name`, `path`, `color` (`/Users/max/projects/lazycvs/config/types.go:57-66`). Tested: `type mismatch for config.FavoriteDir: expected table but found string (using defaults)`; again the whole config is dropped. The same guide says at `:301` that an entry can carry a display name, which contradicts its own example.

3. `/Users/max/projects/lazycvs/README.md:39`, `:45`, `:81` — "`lazycvs src/parser.go` — a file: opens its working copy, landing on the file", and "walks up to the `CVS/Root` marker and opens there, then selects what you named" — `resolvePath` replaces a file argument by its parent directory before anything else sees it (`/Users/max/projects/lazycvs/main.go:356-358`), and nothing else reads the positional argument (`/Users/max/projects/lazycvs/main.go:91-98`). A tracked directory has `CVS/Root` itself, so it becomes the root with `initialPath = ""` (`/Users/max/projects/lazycvs/main.go:104-107`): no file is selected, and a named subdirectory is the root, not a selection in the tree. The walk-up and selection happen only for a directory that is not yet in CVS. The comment `/Users/max/projects/lazycvs/tui/follow.go:123-124` ("the way a file argument on the command line does") rests on the same assumption. Not executed in the TUI; read from the code.

4. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:588-590` — "The 'Merge' dialog (also accessible via `M`) lets you pick local / remote / both for individual conflict regions" — nothing opens that dialog: `OpenConflict` (`/Users/max/projects/lazycvs/tui/dialog.go:245`) has no caller; `M` on a conflict goes straight to the external tool (`/Users/max/projects/lazycvs/tui/app_keys.go:372-376`). Known (TODO, guide points 5–10).

5. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:748-749` — "cursor on the new subfolder → `a` to add the directory", then "`A` (mark all) → `a` to add the files" — `a` needs a file under the cursor and adds only that one file (`/Users/max/projects/lazycvs/tui/app_keys.go:568-571`; a directory row leaves `selectedPath` empty, `:356-360`). The bulk add exists only as an unreachable branch: `markedBulkAction("add", …)` has no caller (`/Users/max/projects/lazycvs/tui/app_actions.go:195`). The same idea is repeated at `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:408-410` and in the help overlay (`/Users/max/projects/lazycvs/tui/dialog.go:1529`, `/Users/max/projects/lazycvs/tui/testdata/help.golden:13`: "`a` (add) keeps them for the follow-up commit"), which read as if `a` acted on the marked set. Partly known (TODO: "`a` als Sammel-Add").

6. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:450` and `:708` — "Open with `4` (or `d` on a file in another tab)" — `d` outside History opens the diff beside the file in the Files tab (`/Users/max/projects/lazycvs/tui/app_keys.go:364-369`); the same guide says so at `:252` and `:352`. Known.

7. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:727` — conflict workflow step "`c` then resolve conflict markers in `$EDITOR`, then `c` again" — the commit is refused while the file holds markers (`/Users/max/projects/lazycvs/tui/app_core.go:1190`, `/Users/max/projects/lazycvs/tui/app_actions.go:912-923`); `c` opens no editor. The guide's own `:591-593` describes the refusal. Known.

8. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:736-737` — bulk revert in the Marked tab: "No per-file confirmation prompt — the marked set IS the confirmation" — `r` opens a confirmation dialog first (`/Users/max/projects/lazycvs/tui/app_keys.go:680-695`), as the guide says at `:314` and `:397`. Known.

9. `/Users/max/projects/lazycvs/tui/dialog.go:1372` — the force-update question ends with "Local changes will be lost!" — the guide says "Nothing is lost" (`/Users/max/projects/lazycvs/docs/USER_GUIDE.md:56-58`), and the code agrees with the guide: cvs keeps `.#<file>.<rev>` for every file `-C` overwrites and conflicted files get `<file>.lazycvs-backup` (`/Users/max/projects/lazycvs/tui/app_actions.go:488-490`, `:513-515`). The two texts a user reads back to back contradict each other.

10. `/Users/max/projects/lazycvs/docs/USER_GUIDE.md:673` — `[editor] editor = "vim"  # also reads $EDITOR` — there is no such key (`/Users/max/projects/lazycvs/config/types.go:75-98`); the editor is `$EDITOR` alone, with `vim` as fallback (`/Users/max/projects/lazycvs/tui/dialog.go:620-623`, `:664`). The key is ignored without a message (tested: no warning).

### B. The next developer is sent to a place that does not exist or told something false

11. `/Users/max/projects/lazycvs/CLAUDE.md:37` — "See [tui_architecture.md](memory/tui_architecture.md) for the file split, message flow, and central commit/remove/update pattern" — no `memory/` directory in the repo, no file of that name tracked (`ls memory` fails; `git ls-files | grep -i tui_arch` empty). Confirmed.

12. `/Users/max/projects/lazycvs/CLAUDE.md:35` and `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:28` — `cvs/annotate.go` as the parser for `cvs annotate` — the file does not exist; blame output is shown as raw text from `RunReadOnly("annotate", path)` (`/Users/max/projects/lazycvs/tui/history.go:517-523`). `issues/004` already called the file unused.

13. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:84-85` ("This is the only path from lazycvs to the cvs binary. No code calls `exec.Command` directly for `cvs`") and `/Users/max/projects/lazycvs/CLAUDE.md:44` ("All CVS commands go through a single `CVSExecutor`") — the History tab starts `cvs log` itself: `exec.Command(executor.CVSBin, "-Q", "log", "-N", path)` (`/Users/max/projects/lazycvs/tui/history.go:257`), outside the lock and the executor's timeout. `lazycvs init` also runs cvs on its own, on purpose (`/Users/max/projects/lazycvs/cvs/bootstrap.go:14-19`, `:77`).

14. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:394-396` — "TUI has no automated tests; the demo + manual exploration is the current strategy" — `tui/` holds 19 test files, among them golden tests for key bar and help (`/Users/max/projects/lazycvs/tui/keybar_golden_test.go:151`, `:178`) and tests against a real cvs (`/Users/max/projects/lazycvs/tui/startaction_test.go:45`).

15. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:362-373` — key dispatch has "three layers", "each handled in `tui/app_keys.go`", with `[` `]` among the global keys, `h`/`l` global and `p` a file action — there are four steps, the update review sits between dialog/search and the global keys and lives in `updatereview.go` (`/Users/max/projects/lazycvs/tui/app_core.go:870-879`, `/Users/max/projects/lazycvs/tui/updatereview.go:444`); `[` and `]` are bound nowhere (`/Users/max/projects/lazycvs/tui/keys.go:79-160`), `h`/`l` are handled in `delegateKey`, `p` is the side-by-side toggle (`/Users/max/projects/lazycvs/tui/keys.go:146`). The key details are known (issue 025, item 33); the missing review step is new.

16. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:432` — "Add a new key binding → `tui/keys.go` + handler in `tui/app_keys.go`" — a binding without an entry in `keyRegistry` fails `TestEveryBindingIsAccountedFor` (`/Users/max/projects/lazycvs/tui/keymap_test.go:117`); `tui/keymap.go` is the third place. Known (issue 025, item 33).

17. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:177` and `:158` — `loadHistory` as the async command for the revision list — no such function; the list is streamed by `startHistoryStream` / `runHistoryStream` (`/Users/max/projects/lazycvs/tui/history.go:217`, `:254`). Two comments still name it: `/Users/max/projects/lazycvs/tui/history.go:787`, `/Users/max/projects/lazycvs/tui/app_history.go:75`.

18. Comments naming things that no longer exist (grep over all non-comment Go code finds no definition):
    - `/Users/max/projects/lazycvs/tui/follow.go:42` and `/Users/max/projects/lazycvs/tui/app_reroot.go:152` — "as in `followTarget`" — no such function; the one that exists is `rerootTarget` (`/Users/max/projects/lazycvs/tui/follow.go:44`).
    - `/Users/max/projects/lazycvs/tui/history.go:46` — "see `App.historyData`" — the fields are `histRevisions`, `histDiffs`, `histContents` (`/Users/max/projects/lazycvs/tui/app_core.go:558-560`).
    - `/Users/max/projects/lazycvs/tui/app_layout.go:145` — "(`renderDialog`)" — no such function.
    - `/Users/max/projects/lazycvs/tui/dialog.go:318` — the in-the-way dialog "or edits the first one in $EDITOR" — the dialog offers `m` / `d` / `k` / `esc` only (`/Users/max/projects/lazycvs/tui/dialog.go:1013-1040`); the comment three lines below says editing is not supported.
    - `/Users/max/projects/lazycvs/tui/app_actions.go:827` and `:969` — "runs `cvs update -d`" — the command is `update -d -P` (`/Users/max/projects/lazycvs/tui/app_actions.go:847`).
    - `/Users/max/projects/lazycvs/tui/dialog.go:82` — "when the underlying cvs history ran" — the view reads `cvs rlog` since 2026-12-01 (`/Users/max/projects/lazycvs/tui/app_actions.go:708`).

19. `/Users/max/projects/lazycvs/CLAUDE.md:50` and `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:400` — "Go 1.22+" — `go.mod` requires `go 1.24.6` (`/Users/max/projects/lazycvs/go.mod:3`); the README says 1.24+ (`/Users/max/projects/lazycvs/README.md:13`, `:188`).

20. `/Users/max/projects/lazycvs/CLAUDE.md:39` — `BurntSushi/toml` is "the only external dependency outside charmbracelet/*" — `sahilm/fuzzy` is a direct dependency (`/Users/max/projects/lazycvs/go.mod:10`), and the same file lists it at `:54`.

21. `/Users/max/projects/lazycvs/docs/ARCHITECTURE.md:406` — "`atotto/clipboard` — copy from console" — no Go file imports it (indirect in `/Users/max/projects/lazycvs/go.mod:14`); copying a path pipes into `pbcopy` / `xclip` / `xsel` (`/Users/max/projects/lazycvs/tui/external.go:800-823`), and the console has no copy key.

22. `/Users/max/projects/lazycvs/scripts/demo.py:11` — usage line says "default: ./lazycvs-demo" — the default is `./_lazycvs-demo` (`/Users/max/projects/lazycvs/scripts/demo.py:71`), the name the Makefile and `.gitignore` use.

23. `/Users/max/projects/lazycvs/tui/keys.go:81-83` — help strings "next tab", "prev tab" for Tab / Shift-Tab and "tree" for `1` — both keys cycle the panel focus (`/Users/max/projects/lazycvs/tui/app_keys.go:192-224`). Not shown to users: the registry overrides the text (`/Users/max/projects/lazycvs/tui/keymap.go:321-322`, `:343`). Known (issue 025, items 27–28).

### C. A file that is stale as a whole

24. `/Users/max/projects/lazycvs/notes-design.md:1-49` — a review that cites `tui/app.go` at about 20 line numbers, a `-web` flag at `main.go:29`, a `v` key, a `DialogPreview` on `p`, `countFilesQuick`, a hardcoded console height — none of this exists: no `tui/app.go`, the flags are `-cvs`, `-config`, `-version`, `-follow`, `-action` (`/Users/max/projects/lazycvs/main.go:67-71`), and grep finds none of `DialogPreview`, `TreeViewDetails`, `countFilesQuick`, `stagedStatusMsg`. The file is ignored by git as a personal note (`/Users/max/projects/lazycvs/.gitignore:37`), so only the local reader meets it; one line (`F` key, line 15) was updated in November, which makes it look maintained.

## Checked and found correct

- Update review: `u` on a directory starts a dry run and lists the files in the main view; `u` / `U` / `esc` answer it; `U` is refused without local changes; the tab keys `1`–`4`, marking, commit and remove are refused while it is open; the result stays until `esc` (`tui/updatereview.go:429-496`) — as in README `:85`, `:153`, guide `:60-84`, `:354-355`.
- `-action update|force-update`, exit status 2 for an unknown name (`main.go:71-83`, `tui/startaction.go:27-34`); flag help text; `-follow` needs a FIFO.
- Force update of a directory: `cvs update -C -d -P`, then conflicted files fetched anew with a `.lazycvs-backup`, result listed in the review (`tui/app_actions.go:494-527`, `tui/updatereview.go:407-423`).
- The three key rules: README `:157-159`, help golden `:1-9` and `keymapRules` agree; "eleven capitals" holds.
- Help overlay rows against handlers for `d`, `c`, `r`, `B`, `D`, `i`, `e`, `E`, `M`, `o`, `C-o`, `C-r`, `C-y`, `A`, `x`, `f`, `F`, `I`, `s`, `u`, `U`, `H` and the History and Console sections. The open points TODO lists for the help ("this list is all of them", `q` in dialogs) are unchanged.
- README: flags, `init`, `clean-backups -n`, config path, `[editor]` keys, diff and merge presets, demo targets, `make check`, `.git-blame-ignore-revs`.
- User guide: follow mode, `init` and the CVSROOT order, `ssh_key`, tab bar (`Marked(3)`, `no-commit`), `q` twice with unsaved work, search with `Ctrl-n` / `Ctrl-p`, `H` (`cvs rlog -S -N -d`, 5 min cache, 10 min limit, 7 days default), `cvs status -l` after actions, session log (1 MB, `.old`), temp file `rev-<n>-<name>`, `tree_width` 25–40, `console_height` 6, `expected_encoding`, `history_days`, the in-the-way suffix `.moved-by-lazycvs`.
- ARCHITECTURE: all other named functions, message types, constants and App fields exist where stated (`serveContent`, `serveDiff`, `serveBlame`, `applyStatuses`, `refreshStatusForPaths`, `pendingLog`…, `blameRev`, `workingRev`, `encCheckMaxBytes`, `mojibakeThreshold`, `cvsStatusCode`, `PanelDims`, the HistoryModel helpers).
- CLAUDE.md: `refreshStatusUser` in `tui/app_core.go:788`, `runPartitionScan` in `tui/app_status.go:295`, the RWMutex, the 60 s default, the path-validation rule (`validatePaths` is called by commit, revert, remove, add, update, restore).
- TODO.md: `TestReviewHoldsFollow`, `ToggleChangedOnly`, `globalIgnorePatterns` exist; `markedBulkIgnore` still drops a failed write silently (`tui/app_actions.go:813`).
- Makefile comments match the targets.
