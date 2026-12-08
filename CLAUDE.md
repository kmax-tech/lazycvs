# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

**lazycvs** is a lightweight, cross-platform CVS client written in Go with a lazygit-inspired terminal UI. It wraps the `cvs` CLI for daily workflow: status dashboard, diffs, commits, conflict resolution, history viewing, and stale directory cleanup. All planning docs are in German.

## Build & Run Commands

```bash
make build                       # Build binary
make release                     # Cross-compile for linux/mac/windows
make demo                        # Build + create demo working copy + launch
go run . [path]                  # Open TUI on path (default: cwd)
go run . -cvs /path/to/cvs       # Override CVS binary
go run . -config /path/cfg.toml  # Override config path
go test ./...                    # Run all tests
go test ./cvs/...                # Run CVS parser tests only
go test -run TestParseDiff ./cvs/  # Run a single test
```

## Architecture

The app follows a strict **data/rendering separation**: the CVS layer produces Go structs, never strings. The TUI is the only renderer; it owns layout/style and reads the parsed structs read-only.

### Key Layers

- **`main.go`** — CLI flags, working-copy resolution (cwd → `default_path` fallback), CVS binary lookup, TUI launch
- **`cvs/`** — CVS data layer (pure functions: string in, struct out)
  - `executor.go` — Runs cvs commands via `os/exec` with mutex serialization and timeout
  - `parser.go` — Parses `cvs update` output into `UpdateResult` structs
  - `diff.go` — Unified diff parser, side-by-side builder
  - `conflict.go` — `HasConflictMarkers`, the check for conflict markers (`<<<<<<<` / `=======` / `>>>>>>>`) before a commit
  - `log.go` / `status.go` — parsers for `cvs log`, `cvs status` (`cvs annotate` output is shown as cvs prints it)
  - `commandlog.go` — Ring buffer with unread-error counter
- **`tui/`** — Bubble Tea TUI (lazygit-style panels). See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the file split, message flow, and central commit/remove/update pattern.
- **`fs/`** — filesystem helpers (binary detection, `.cvsignore` writing, finding and comparing backup copies)
- **`config/`** — TOML config via `BurntSushi/toml` (with `sahilm/fuzzy` the only external dependencies outside charmbracelet/*)
- **`scripts/demo.py`** — generates a self-contained CVS working copy with history + a real merge conflict for end-to-end testing

### CVS Executor

All CVS commands go through a single `CVSExecutor` with an RWMutex (one exception: the History tab streams `cvs log` with its own `exec.Command` in `tui/history.go`, so revisions appear while cvs is still printing): write commands (`add`/`commit`/`remove`) take the exclusive `Lock` via `Run`; read-only commands (`status`/`diff`/`log`/`-n update`) take the shared `RLock` via `RunReadOnly` and can run concurrently. Any new read path that wants to parallelize with another (e.g. the dual fan-out in `refreshStatusUser`) must use `RunReadOnly` or the parallelism is silently defeated by the exclusive lock. Configurable timeout (default 60s) and automatic logging to the `CommandLog` ring buffer that feeds the TUI's Console panel.

The user-initiated status refresh (`s`) fans out the dry-run update and the per-partition `cvs status` worker pool in parallel and merges both results into one `statusRefreshedMsg` (see `refreshStatusUser` in `tui/app_core.go` and `runPartitionScan` in `tui/app_status.go`). The two data sources are complementary: dry-run sees stale dirs + server-side `U` pending; partition scan sees per-file `WorkingRev` (sticky-tag aware, needed for the History `(working)` badge). A partition that fails is asked again directory by directory; directories that still give no answer travel as `unanswered` and keep the status they had, and only a scan in which nothing answered is an error (`partitionScan` in `tui/app_status.go`, issue 069).

## Tech Stack

- Go 1.24+, stdlib for filesystem and process plumbing (`os/exec`, `path/filepath`)
- [`charmbracelet/bubbletea`](https://github.com/charmbracelet/bubbletea) — TUI runtime
- [`charmbracelet/bubbles`](https://github.com/charmbracelet/bubbles) — viewport, textinput, key bindings
- [`charmbracelet/lipgloss`](https://github.com/charmbracelet/lipgloss) + `x/ansi` — styling, ANSI-aware truncation
- [`sahilm/fuzzy`](https://github.com/sahilm/fuzzy) — fuzzy file search
- [`BurntSushi/toml`](https://github.com/BurntSushi/toml) — config parsing
- The system `cvs` binary (1.11+) — invoked via `os/exec`

## Testing

CVS parsers are pure functions (string → struct) and should have table-driven unit tests. End-to-end testing uses `scripts/demo.py` (run via `make demo`), which creates a self-contained local CVS repository with every status the TUI cares about plus a real merge conflict — no server required. `TestDemoCopyStatus` (`tui/demo_test.go`) builds that copy and compares the status after a refresh with `tui/testdata/demo-status.golden`; after a deliberate change to the demo, rewrite it with `go test ./tui/ -run TestDemoCopyStatus -update`. Tests that need a real repository get it from `cvsSandbox` (`tui/revert_test.go`) and run through `inBothAccessModes`: once reaching the repository by its path, once through cvs's client/server protocol (`:fork:`). Both kinds skip under `-short`.

## Language

Planning docs are in German, but all code, comments, commit messages, and identifiers must be in English.

## Path Validation

All handlers accepting file paths must call `ValidatePath()` which checks for path traversal and symlink escapes before any CVS operation.

## Issue Notes

When a bug is discovered and fixed during implementation, create a short technical note in `issues/` (e.g. `issues/002-short-name.md`). Document: what the problem was, what caused it, and how it was fixed. Use the next sequential number. This happens automatically as part of the fix — no separate request needed.
