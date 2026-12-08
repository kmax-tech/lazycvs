# lazycvs

A lazygit-inspired terminal UI for CVS, written in Go.

Wraps the `cvs` CLI so daily workflows — status, diff, commit, conflict resolution, history, blame — happen in a fast keyboard-driven dashboard instead of disjoint shell commands.

![lazycvs — Files tab on the demo working copy](docs/screenshot.png)

## Requirements

- The system `cvs` binary (1.11+) on `PATH` — lazycvs is a frontend, all repository access goes through it. Override with `-cvs /path/to/cvs` or `[cvs] binary` in the config.
- A terminal. That's it — no server component, no daemon.
- Go 1.24+ only if you build from source.

## Install

**With Go:**

```bash
go install github.com/kmax-tech/lazycvs@latest
```

The binary lands in `$(go env GOPATH)/bin` (usually `~/go/bin`) — make sure that's on your `PATH`.

**From source:**

```bash
git clone https://github.com/kmax-tech/lazycvs
cd lazycvs
make build          # builds ./lazycvs
make release        # or: cross-compile for linux/mac/windows under dist/
```

## Quick start

```bash
lazycvs                 # opens the TUI in the current working copy
lazycvs ~/work/repo     # or at an explicit path
lazycvs src/parser.go   # a file: opens its working copy, landing on the file
lazycvs init            # bootstrap: check out a fresh module into an empty dir
```

`lazycvs` looks at your current directory first; if it isn't a CVS working copy and you set `[cvs] default_path` in your config, it falls back there.

A path argument may point anywhere inside a checkout — lazycvs walks up to the `CVS/Root` marker and opens there, then selects what you named: a directory in the tree pane, a file in the file pane (ready for `d`, `c`, `e`). That is the same navigation the fuzzy finder performs, which makes `lazycvs <file>` the natural way to call it from an editor.

## Optional: shell function for the from-source workflow

If you run lazycvs from a clone (rather than an installed binary) and want to drop into it from any terminal, add this to `~/.zshrc` or `~/.bashrc`:

```bash
export LAZYCVS_REPO="$HOME/projects/lazycvs"   # adjust to your clone

lcvs() {
    local bin="$LAZYCVS_REPO/lazycvs"

    # `lcvs build` rebuilds from source.
    if [ "$1" = "build" ]; then
        ( cd "$LAZYCVS_REPO" && go build -o lazycvs . ) \
            && echo "lcvs: built $bin"
        return $?
    fi

    if [ ! -x "$bin" ]; then
        echo "lcvs: not built yet — run: lcvs build" >&2
        return 1
    fi

    # Run from the caller's cwd so [path] arg + working-copy detection work.
    "$bin" "$@"
}
```

Behavior:

| Invocation                       | What happens                              |
|----------------------------------|-------------------------------------------|
| `lcvs build`                     | `go build` in the repo, binary lands at `$LAZYCVS_REPO/lazycvs` |
| `lcvs`                           | TUI opens in the current working directory |
| `lcvs ~/work/repo`               | TUI opens at the explicit path             |
| `lcvs src/parser.go`             | TUI opens at its working copy, on that file |
| `lcvs -cvs /opt/cvs/bin/cvs`     | flags pass through to the binary           |
| `lcvs -config /tmp/cfg.toml`     | dito                                       |
| `lcvs -follow /tmp/nav.fifo`     | the root follows the directories written to the FIFO, re-rooting in place (see the user guide) |
| `lcvs -action update src`        | TUI opens on `src` with the update review: the files an update would change, in the main view; `u` updates, `U` lets the server win (see the user guide) |
| `lcvs -action force-update src`  | TUI opens on `src` with the force-update question (the `U` key)  |

Build is **explicit** — no surprise compilation when you just want the TUI. Daily use is just `cd` into a CVS checkout and type `lcvs`.

For zsh tab-completion on `lcvs build`:

```bash
compdef '_arguments "1:command:(build)"' lcvs
```

## Try it without a real repo

The repo ships a self-contained demo that creates a local CVS repository, populates it with revisions and a real merge conflict, and launches `lazycvs` against it — no server required.

```bash
make demo           # build + setup + launch
make demo-setup     # setup only (inspect with cvs CLI first)
make demo-clean     # tear down
```

The demo working copy ends up under `_lazycvs-demo/wc/` and includes one file in every status the TUI cares about: `M`, `?`, `A`, `C`, `R`, plus multi-revision history for the History tab.

## Configuration

Default path on macOS: `~/Library/Application Support/lazycvs/config.toml` (other platforms: `$XDG_CONFIG_HOME/lazycvs/config.toml`).

```toml
[cvs]
binary       = "cvs"
default_path = "~/work/my-cvs-checkout"   # used when cwd has no CVS metadata

[editor]
diff_tool  = "meld"   # 2-way diff for E key
merge_tool = "meld"   # 3-way merge for M key (conflicts, and revision pairs in History)
alt_open   = "code --goto $FILE"   # Ctrl-o: alternate opener (detached)
```

Built-in diff presets: `vscode`, `emacs`, `vimdiff`, `nvimdiff`, `meld`, `opendiff`, `kdiff3`, `diffuse`, `bcompare`. Merge presets: the same minus `emacs` and `diffuse` (no 3-way output file). Terminal tools (`vimdiff`, `nvimdiff`) suspend the TUI while open; GUI tools launch detached — inferred from the binary name, overridable with `diff_terminal` / `merge_terminal` (for wrapper scripts or tools the inference doesn't know). Or set `diff_command` / `merge_command` to a custom template using `$LEFT`/`$RIGHT` (diff) or `$BASE`/`$LOCAL`/`$REMOTE`/`$MERGED` (merge) placeholders.

## Tabs

| Key | Tab | Purpose |
|---|---|---|
| `1` | Files | Tree + file list, status markers, mark for commit |
| `2` | Favorites | Pinned directories with live status counts |
| `3` | Marked | The worklist `c`, `r`, `i` and `u` act on; `c` opens the commit input |
| `4` | History | Revisions + working copy as a synthetic top row |

The tab bar's right side carries the context: module, the sticky tag of the directory on screen (`MAIN` in grey on the trunk, the tag in yellow otherwise — CVS pins per directory, so a subdirectory can sit on a branch while the rest of the tree does not), and how long ago the tree was last checked.

## Key actions on a file

| Key | Action |
|---|---|
| `space` | mark / unmark for commit |
| `c` | commit (universal — `?` files get cvs-add first) |
| `r` | revert (`cvs update -C`, with backup) |
| `D` | remove (`cvs remove -f`) |
| `X` | list the `.lazycvs-backup` files below the directory with how each compares to its file; there `space` selects and `D` deletes the selected ones after a question |
| `e` / `Ctrl-e` | open in `$EDITOR` |
| `E` | open in configured external diff tool |
| `M` | open in configured external merge tool — conflict sides on a `C` file, or the selected revision pair in the History tab |
| `Ctrl-o` | open with the alternate opener (`[editor] alt_open`), detached |
| `o` / `Ctrl-o` in History | the selected revision, checked out to a temp file — how to look at an old PDF or image |
| `Ctrl-r` | reveal in the file manager |
| `Ctrl-y` | copy absolute path to clipboard |
| `i` | add to `.cvsignore` |
| `d` | show your changes to this file in the pane beside it (`d` again closes) |
| `u` | `cvs update`; on a directory it opens the update review first: the affected files in the main view, then `u` again to update |

The keybar's second line lists the keys that apply to the row under the cursor — `a`/`i` on an untracked file, `M` on a conflict, nothing that would be a no-op — and leads with `3 marked ▸` when a worklist exists. Keys that do not fit are counted (`+7 (?)`), never cut. `?` opens the help overlay — at the section for wherever you are, with `/` to filter it by key or description — carrying the full keymap and the three rules it follows:

1. Scope comes from the selection, not from the key. With files marked, an action applies to the marked set; otherwise to the row under the cursor. Actions on one file at a time (`a` add, `d` diff, the external tools) always take the row under the cursor.
2. Where an action has a stronger form, the stronger form is on Shift (`u` update → `U` force update). Every other capital is an action of its own.
3. External tools (`e`, `E`, `M`, `o`, `Ctrl-o`, `Ctrl-r`, `Ctrl-y`) are their own group, not Shift variants.

## Documentation

- [`docs/USER_GUIDE.md`](docs/USER_GUIDE.md) — full user guide: every key, every tab, the History compare semantics, common workflows, and troubleshooting.
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — technical guide for contributors: module layout, async caching pattern, status refresh flow, design choices, and a "where things live" cheat sheet.
- [`issues/`](issues/) — post-mortems for non-trivial bugs. Especially worth reading: 010 (History refactor) and 011 (Latin-1 encoding glitches).

## Project layout

- `main.go` — entry point + CLI args + working-copy resolution
- `cvs/` — pure CVS data layer (string in, struct out)
- `tui/` — Bubble Tea TUI (lazygit-style panels)
- `config/`, `fs/` — supporting packages
- `scripts/demo.py` — standalone CVS demo generator
- `docs/` — user and architecture guides
- `issues/` — bug post-mortems

## Build

```bash
make build              # local binary
make release            # cross-compile for linux/mac/windows under dist/
make clean              # remove ./lazycvs and dist/
make check              # gofmt-clean + go vet + go test — run before committing
```

Formatting is plain `gofmt`; `make check` fails on any drift. Pure-formatting commits are listed in `.git-blame-ignore-revs` (GitHub's blame view skips them automatically; locally: `git config blame.ignoreRevsFile .git-blame-ignore-revs`).

Go 1.24+ required. Stdlib + a small set of `charmbracelet` libraries for the TUI; CVS interaction goes through `os/exec` against the system `cvs` binary.

## License

[MIT](LICENSE)
