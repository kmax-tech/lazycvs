# 064 — `H` missed whole users' commits because it read `cvs history`

## Problem

`H` on `lecturenotes/databases` (webis, 2026-12-01) listed no commit by bmst2305, although bmst2305 had committed there seven times in the window, among them `unit-de-relational-design1.tex` 7.70, the fix someone was looking for. Commits by huvi7201 and fuce7538 in the same directory showed up.

## Cause

`H` read the server's history record (`cvs history -x AMR -a -D …`). That record holds only what the server chose to log: `cvs history -x AMR -u bmst2305` lists bmst2305's commits in other directories of the repository, but none under `lecturenotes/databases`, while `cvs rlog` on the same files lists all of them. Why the server skipped them is not visible from the client. The view had no way to notice the gap: an incomplete record looks the same as a quiet week.

## Fix

`H` now runs `cvs -q rlog -S -N -d ">since" <repo-dir>` and parses the revision logs (`cvs.ParseRlog`). They are the RCS files themselves, so no commit can be missing. Removed revisions (`state: dead`) become `R`, a first revision on its line (`1.1`, `7.1`) becomes `A`.

rlog is not repository-global and cheap like `cvs history`. It reads every RCS file below the directory, measured on webis: 3.4 s for `lecturenotes/databases`, 69 s for the whole `lecturenotes` module, against 18.6 s for `cvs history`. The cache is therefore per directory (`cvs.RecentScope`, `cvs.BestScope`): a directory once fetched answers for every directory below it, and later queries fetch only the delta since that fetch. The query has its own 10-minute limit (`CVSExecutor.RunReadOnlyTimeout`) because the module root outlasts the 60 s default. The store file changed its name (`history-*.json` → `recent-rlog-*.json`) so an incomplete history-based store cannot seed the new cache.

Checked against the real server: `H` on `databases` lists bmst2305's 7.70 and the new `algebra-view-rm.ai` as `A`; a second `H` on `databases/part-relational-design` is served as a delta in 137 ms.
