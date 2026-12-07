# Plan: Die sieben Punkte des Audits vom 2026-12-07 beheben

**Stand:** 2026-12-07 · Schritt 3 von 7 · arbeitet

**Ziel.** Die Fehler und Doppelungen aus `dev/AUDIT-2026-12-07.md` sind behoben; ein abgelehnter Commit wird als Fehler gemeldet, die Update-Ansicht hängt nicht mehr und zeigt nachgeholte Dateien richtig, die Doku stimmt, und `make check` läuft vor jedem Commit auf dem Stand, der committet wird.

**Fertig, wenn:** jeder Punkt unten einen Commit hat, sein Test einmal rot war, `make check` Exit 0 gibt und das Register in `dev/AUDIT-2026-12-07.md` den Stand je Befund nennt.

## Schritte

1. ✓ Eine Fehlerprüfung für jeden cvs-Aufruf: `cvs.Failure` (`cvs/executor.go`) sieht Startfehler, Zeitüberschreitung, Exit-Code und den Abbruch-Text; elf Handkopien und `FirstFailure` ersetzt, der unbenutzte `add`-Zweig von `markedBulkAction` entfernt (B1, H1).
2. ✓ Ein gescheiterter Probelauf und gescheiterte Status-Scans (`s`, Start-Scan, Verzeichnis-Scan, markierte Dateien) sind Fehler mit Meldung; die Statustabelle bleibt stehen (B2, H2).
3. → Update-Ansicht: Phasenwechsel ganz ins Modul, zweiter Lauf nach „Datei im Weg" erreicht die Ansicht, kein Hängenbleiben, Tab-Wechsel gesperrt, Fehlertext bei „Server gewinnt" (B3, B4, K1, K3, K4).
4. ○ Statusabfragen über den Auflöser; `i` wirkt, wo es angeboten wird (B5, H3).
5. ○ Doku nachziehen (B6 und die Liste in `dev/AUDIT-2026-12-07-drift.md`), dazu K2, K5, K6.
6. ○ Übrige Doppelungen: je eine Funktion für „gewählte Datei", „Abnehmer nachziehen", „ignoriert", „Code zählen", „liegt unter Ordner" (H4–H8).
7. ○ `make check` als Git-Hook.

## Entscheidungen

- Punkte 1–6 ja: Max, 2026-12-07.
- Punkt 7 grundsätzlich ja, mit Auflagen von Max, 2026-12-07: vorher Laufzeit messen und bestehende Hooks prüfen; der Hook muss den Stand prüfen, der committet wird — offene, nicht vorgemerkte Änderungen dürfen kein falsches Grün liefern.

## Geprüft und nicht geprüft

- Geprüft: Ausgangslage, `make check` Exit 0 bei HEAD 9a50d57.
- Geprüft, Schritt 1: `TestFailure` (Tabelle) und `TestCommitRejectedByCvsIsAnError` (echtes cvs, Server hat neuere Revision) waren rot, sind grün; `go test ./...` Exit 0.
- Nicht geprüft: alles Weitere.
- Geprüft, Schritt 2: `TestStatusRefreshWithoutRepositoryIsAnError` (echtes cvs, Repository weg) und `TestFailedStatusScanKeepsTheStatus` waren rot, sind grün; `go test ./...` Exit 0.
