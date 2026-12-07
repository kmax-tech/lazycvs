# Plan: Die sieben Punkte des Audits vom 2026-12-07 beheben

**Stand:** 2026-12-07 · Schritt 7 von 7 · wartet auf Max: Hook einschalten trotz 36 Sekunden je Commit, oder erst eine schnelle Stufe bauen

**Ziel.** Die Fehler und Doppelungen aus `dev/AUDIT-2026-12-07.md` sind behoben; ein abgelehnter Commit wird als Fehler gemeldet, die Update-Ansicht hängt nicht mehr und zeigt nachgeholte Dateien richtig, die Doku stimmt, und `make check` läuft vor jedem Commit auf dem Stand, der committet wird.

**Fertig, wenn:** jeder Punkt unten einen Commit hat, sein Test einmal rot war, `make check` Exit 0 gibt und das Register in `dev/AUDIT-2026-12-07.md` den Stand je Befund nennt.

## Schritte

1. ✓ Eine Fehlerprüfung für jeden cvs-Aufruf: `cvs.Failure` (`cvs/executor.go`) sieht Startfehler, Zeitüberschreitung, Exit-Code und den Abbruch-Text; elf Handkopien und `FirstFailure` ersetzt, der unbenutzte `add`-Zweig von `markedBulkAction` entfernt (B1, H1).
2. ✓ Ein gescheiterter Probelauf und gescheiterte Status-Scans (`s`, Start-Scan, Verzeichnis-Scan, markierte Dateien) sind Fehler mit Meldung; die Statustabelle bleibt stehen (B2, H2).
3. ✓ Update-Ansicht: alle Phasenwechsel stehen in `tui/updatereview.go` (`beginForcedRun`, `dropReview`); der zweite Lauf nach „Datei im Weg" erreicht die Ansicht (`takesRerun`); „Server gewinnt" aus der Vorschau endet immer (`awaits`); der Fehlertext nennt „Server version" und zählt richtig; eine Fehlermeldung statt zwei (B3, B4, K1, K4). K3 verworfen: `Tab`/`Shift-Tab` wechseln den Fokus zwischen den Bereichen, nicht den Tab; die Tab-Tasten 1–4 und der Mausklick waren schon gesperrt.
4. ✓ Statusabfragen über den Auflöser `resolveFileStatus`: neun direkte Zugriffe auf die Statustabelle ersetzt (`i`, Merge-Taste, Revert, Restore, Commit-Sperre bei Konflikt, Tastenleiste, History); `i` wirkt, wo es angeboten wird (B5, H3).
5. ✓ Doku: Beispielkonfiguration lädt (Test `TestUserGuideExampleLoads`), `CLAUDE.md`, `docs/ARCHITECTURE.md`, Handbuch-Abläufe, veraltete Kommentare, `notes-design.md` als veraltet markiert; K2, K5, K6 (Kommentare, Satz in der Rückfrage). Dabei gefunden und im Code behoben statt in der Doku: `lazycvs <datei>` landet jetzt auf der Datei (Commit `3ac4ef1`).
6. ✓ Übrige Doppelungen: `selectedFilePath` ist die eine Antwort auf „gewählte Datei" (`delegateKey` ruft sie, `keyContext` folgt denselben Fällen); `statusChanged` zieht alle Abnehmer der Statustabelle nach; `isIgnoredEntry`, `dirPrefix`, `pathUnder` (`tui/app_files.go`), `addStatusToCount` für alle Zähler (H4–H8). Zwei Verhaltensänderungen: Favoriten-Zähler folgen jeder Statusänderung; eine eingecheckte Datei mit Ignore-Namen wird in der Dateiliste nicht mehr ausgeblendet. Zurückgenommen aus Schritt 4: die Tastenleiste liest wieder `statusMap` direkt — sie wird je Bild gezeichnet und darf die Platte nicht lesen (steht dort als Kommentar).
7. → Hook gebaut, nicht eingeschaltet: `scripts/hooks/pre-commit` exportiert den Index des Commits nach `.git/pre-commit-tree` und lässt dort `make check` laufen; `make hooks` schaltet ihn je Klon ein. Bestehende Hooks: keine (weder `.git/hooks` noch `core.hooksPath`, lokal oder global). Laufzeit: 36 s je Commit, kalt wie warm — die Tests in `tui/` laufen im Exportordner jedes Mal neu.

## Entscheidungen

- Punkte 1–6 ja: Max, 2026-12-07.
- Offen, bei Max: Hook mit 36 s je Commit einschalten (`make hooks`), oder vorher eine schnelle Stufe bauen (die Tests gegen echtes cvs nur bei `make check`, im Hook `go test -short`).
- Punkt 7 grundsätzlich ja, mit Auflagen von Max, 2026-12-07: vorher Laufzeit messen und bestehende Hooks prüfen; der Hook muss den Stand prüfen, der committet wird — offene, nicht vorgemerkte Änderungen dürfen kein falsches Grün liefern.

## Geprüft und nicht geprüft

- Geprüft: Ausgangslage, `make check` Exit 0 bei HEAD 9a50d57.
- Geprüft, Schritt 1: `TestFailure` (Tabelle) und `TestCommitRejectedByCvsIsAnError` (echtes cvs, Server hat neuere Revision) waren rot, sind grün; `go test ./...` Exit 0.
- Nicht geprüft: alles Weitere.
- Geprüft, Schritt 2: `TestStatusRefreshWithoutRepositoryIsAnError` (echtes cvs, Repository weg) und `TestFailedStatusScanKeepsTheStatus` waren rot, sind grün; `go test ./...` Exit 0.
- Geprüft, Schritt 3: `TestReviewTakesTheRerunForBlockedFiles`, `TestForceUpdateFromPreviewAlwaysEndsTheRun` und zwei Fälle in `TestReviewBarText` waren rot, sind grün; außerhalb von `tui/updatereview.go` schreibt nichts mehr `review` (grep); `go test ./...` Exit 0. Nicht im Pseudo-Terminal nachgefahren.
- Geprüft, Schritt 4: `TestIgnoreWorksOnUnknownFileInNewDirectory` war rot, ist grün; `go test ./...` Exit 0.
- Geprüft, Schritt 5: `TestUserGuideExampleLoads` rot gegen das alte Handbuch, grün gegen das neue; `TestFileArgument` war rot; Dateiauswahl und Start-Scan im Pseudo-Terminal gesehen; `go test ./...` Exit 0. Nicht jede der 24 Doku-Stellen einzeln gegengelesen nach der Korrektur.
- Geprüft, Schritt 6: vier Tests in `tui/homes_test.go` waren rot, sind grün; `go test ./...` Exit 0.
- Geprüft, Schritt 7, in einem Wegwerf-Klon: vorgemerkter Stand kaputt und Arbeitsverzeichnis in Ordnung → Commit abgelehnt; vorgemerkter Stand in Ordnung und offene Änderung kaputt → Commit geht durch; Pfad-Commit (`git commit -- <pfad>`) einer guten Datei, während eine kaputte Datei vorgemerkt, aber nicht genannt ist → geht durch; ein nicht gofmt-sauberer Stand → abgelehnt.
- Nicht geprüft: die Fehler aus Schritt 3 im Pseudo-Terminal; `⌥⌘U` im echten conspectus-Fenster.
