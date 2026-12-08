# Plan: Die offenen Punkte aus TODO.md abarbeiten, die ohne Server und ohne Max am Gerät lösbar sind

**Stand:** 2026-12-08 · Schritt 7 von 8 · arbeitet

**Ziel.** Vier bekannte Fehler sind behoben, die Befunde der zwei Audits (Tasten vom 2026-11-11, Doppelungen vom 2026-12-07) sind abgearbeitet, und der Statusfilter lässt sich auf einen einzelnen Status stellen. Auftrag von Max am 2026-12-08.

**Fertig, wenn:** `make check` läuft mit Exit 0, jeder behobene Fehler hat einen Test, der einmal rot war, und in `TODO.md` stehen nur noch die Punkte, die den echten Server oder Max am Gerät brauchen.

## Schritte

1. ✓ Das Ignorieren mehrerer markierter Dateien meldet einen Schreibfehler der `.cvsignore` (`markedBulkIgnore`, `tui/app_actions.go`; `issues/075-bulk-ignore-swallowed-a-failed-cvsignore-write.md`).
2. ✓ Die Update-Vorschau listet auch Dateien, die zum Löschen oder Hinzufügen vorgemerkt sind (`R`, `A`; `issues/076-update-preview-left-out-scheduled-removals.md`).
3. ✓ Die obere Zeile der Tastenleiste nennt während einer Prüfung keine gesperrten Tasten mehr (`issues/077-key-bar-named-keys-a-review-refuses.md`).
4. ✓ Zwei Tests für den Abbruch der Wiederholung beim Status-Abruf (`tui/partition_retry_test.go`).
5. ✓ Tasten-Audit (`issues/025-keymap-audit-2026-11-11.md`): Tastenleiste und `D` auf einer Ordnerzeile (`issues/078-key-bar-and-handlers-disagreed-on-seven-keys.md`), fehlende Hilfe-Zeilen, die kleineren Punkte, Handbuch. Vier Commits.
6. ✓ Doppelungen (`dev/AUDIT-2026-12-07-homes.md`): Befunde 7, 9, 13, 15, 16, 17, 18, 20, 21 je ein Commit; 8 und 19 waren schon behoben.
7. → Statusfilter auf einen einzelnen Status: `F` öffnet ein Auswahlfenster (alle, nur mit Status, nur `M`, nur `C`, nur `?`, nur `U`), jede Zeile mit eigener Taste und anklickbar.
8. ○ `TODO.md` nachziehen, diesen Plan entfernen.

## Entscheidungen

- Die Tasten `u`/`U`/`esc` in der Update-Ansicht bleiben (statt `y`/`r`/`n`): Ja von Max, 2026-12-08.
- Offen, bei Max: Sollen die Standardtasten des Viewports (`f`, `b`, `d`, `u`, Leertaste in Hilfe, Konsole, History und im Diff) bleiben? Sie sind jetzt dokumentiert; im Diff neben der Datei blättert die Leertaste, statt zu markieren.
- Offen, bei Max: Der Dialog für Konflikte (lokal behalten / Server nehmen) hat seit Langem keinen Aufrufer. Entfernen oder wieder erreichbar machen?
- Einzelfilter nach Status: Max fragte am 2026-12-08, ob das als Auswahlfenster mit direkter Auswahl geht. Geht und wird so gebaut (Schritt 7); Tasten und Aussehen sind mein Vorschlag, ein Ja von Max dazu steht aus.

- Ignore-Liste am Server (`CVSROOT/cvsignore`): Max vermutet am 2026-12-08, dass der Server keine hat. Offen, bei Max: einmal `cvs -d :ext:huvi7201@webis.uni-weimar.de:/srv/cvsroot co -p CVSROOT/cvsignore` laufen lassen; kommt nichts zurück, fällt der Punkt aus `TODO.md`.

## Geprüft und nicht geprüft

- Geprüft: Schritt 1 mit `TestBulkIgnoreReportsAWriteFailure`, vor der Korrektur rot; Schritt 2 mit `TestReviewListsScheduledRemovalsAndAdditions` (vorher rot) und einem echten `cvs -n -q update` auf der Demo-Kopie; Schritt 3 mit `TestKeybarNavRowDuringAReview` (vorher rot); Schritt 4: beide Tests je einmal rot, mit abgeschalteter Abbruchregel und mit Abbruch trotz Antwort.
- Nicht geprüft: die Vorschau mit `R`- und `A`-Dateien auf dem Schirm; alles, was den echten Server braucht, bleibt in `TODO.md`.
