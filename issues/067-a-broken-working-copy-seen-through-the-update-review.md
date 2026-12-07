# 067 — A broken working copy, seen through the update review (2026-12-07)

The first real use of the update review (issue 066) was a checkout whose cvs bookkeeping was damaged: `~/cvsrepo/bibliographies` against a remote server. It showed seven things lazycvs did badly; each is fixed. The cvs side of the story, for people rather than for this code, is the note `~/work/resources/dev-tooling/cvs-arbeitskopie-reparieren-dateien-im.md`.

## The state of the checkout

- Two subdirectories carried their own `CVS/` but had no `D/<name>////` line in the parent's `CVS/Entries`. cvs took them for directories to create.
- The dry run therefore said `New directory `x' -- ignored` and listed nothing below them; every real `update -d` reported all 68 files below one of them as "in the way".
- Nine files in the other were "Locally Removed" (`-1.1` in Entries) with the working file still present; the server held all nine.

## What went wrong in lazycvs, and the fix

| What the user saw                                                                           | Cause                                                                                                  | Commit               |
|---------------------------------------------------------------------------------------------|--------------------------------------------------------------------------------------------------------|----------------------|
| "Files in the way" listed 68 files; the keys m/d/k were below the edge of the screen        | the dialog printed every file                                                                          | `2fcb5cc`            |
| "Update of X failed: cvs update exited 1 — 5 fetched"                                       | exit 1 for files in the way was treated as a failed update; outside a review the question never opened | `2fcb5cc`            |
| the preview said "2 U · 1 M", the update then hit 68 blocked files                          | the dry run's "New directory … ignored" lines were not read                                            | `747910a`            |
| "server wins" on the directory seemed hung for a minute                                     | one `cvs update` per file (about 1 s each against the server), no running indication                   | `0e2b422`            |
| the 68 files were in the way again on the next update                                       | fetching the files does not register the directory in its parent                                       | `cc740da`            |
| the result list looked like files still waiting                                             | same title and the same `U` as the preview                                                             | `27f8e6d`, `85c1fe0` |
| r on a file scheduled for removal, and "server wins" on its directory, failed or skipped it | `cvs add` lifts a removal only while the working file is gone                                          | `10158e3`            |

Also: `U` in a preview without local changes showed its hint in the error style (`a8d4492`).

## What was confirmed on that checkout

Read from its `CVS/Entries` and the session log after the runs: the two `D` lines were added at 12:51:23 and the following `cvs update -d -P .` ran without a blocked file; the nine removal marks were lifted at 12:59 (each: backup, rm, `cvs add`, `update -C`, all ok) and the entries read `1.1` again.

## Not solved

- How the bookkeeping got into that state is unknown.
- A local repository does not reproduce "New directory … ignored" for an existing directory: there the dry run descends. The tests for `lostSubdir`/`registerSubdir` work on files, not against a server.
- The preview does not list files scheduled for removal (`R`): a dry run with only such files reports "up to date".
