# Plan: Die Update-Vorschau zieht aus dem Pop-up in die Hauptansicht

**Stand:** 2026-12-07 · Schritt 0 von 6 · wartet auf Max: die drei offenen Entscheidungen unten

**Ziel.** Wer einen Ordner aktualisiert, sieht vorher im ganzen Fenster, was passiert: links im Baum die Zahl der betroffenen Dateien je Ordner, rechts die betroffenen Dateien als normale Dateiliste (scrollen, suchen, Diff ansehen), unten eine Zeile mit der Frage. Nach dem Update zeigt dieselbe Ansicht, was geholt wurde. Heute steht beides in einem Pop-up von höchstens 80 × 30 Zeichen, in dem man nur scrollen kann. Das gilt für jeden Einstieg gleich: Taste `u` auf einem Ordner, `lcvs -action update` (conspectus `⌥⌘U`, Shell `cu`), und für das Ergebnis von „Server gewinnt" (`U`, `-action force-update`, `⇧⌥⌘U`, `cuf`).

**Fertig, wenn:** in einem Wegwerf-Repository mit 40 betroffenen Dateien in 3 Ordnern `u` auf der Wurzel kein Pop-up öffnet, der Baum je Ordner die Zahlen zeigt, die Dateiliste genau die 40 Dateien zeigt und scrollt, `d` auf einer davon den Diff zeigt, `y` das Update fährt und die Ansicht danach die geholten Dateien zeigt; `go test ./...` Exit 0; in `tui/` gibt es keinen zweiten Ort mehr, der eine Update-Liste als Text zusammenbaut.

## Der Entwurf

**Ein Zustand, ein Modul.** Neu ist `tui/updatereview.go` mit einem Typ `updateReview`. Er ist der einzige Ort, der weiß, dass gerade ein Update geprüft wird, und liegt als ein Feld `review` in `App`.

| Feld      | Inhalt                                                                                                         |
|-----------|----------------------------------------------------------------------------------------------------------------|
| `phase`   | `reviewOff`, `reviewAsking` (Probelauf läuft), `reviewPreview` (Frage offen), `reviewResult` (Update gelaufen) |
| `target`  | der Ordner, um den es geht                                                                                     |
| `entries` | Pfad → Zeichen (`U`, `M`, `C`, `!`), aus dem Probelauf bzw. aus der Ausgabe des Updates                        |

Alles andere wird daraus berechnet, nichts davon ein zweites Mal gespeichert: die Zahlen je Zeichen für die Fragezeile, ob „Server gewinnt" angeboten wird (es gibt `M` oder `C`), die Menge der Pfade für die Dateiliste.

**Wer liest den Zustand.** Drei Stellen, jede nur lesend:

1. Die Dateiliste (`tui/filelist.go`) bekommt einen dritten Filter neben „ignorierte ausblenden" und „nur geänderte": „nur diese Pfade, mit diesen Zeichen". Die Entscheidung fällt weiter an der einen Stelle `showFile`.
2. Die Tastenleiste (`tui/app_layout.go`) zeigt statt der Aktionszeile die Frage, z. B. `Update sub/ — 12 U · 3 M · 1 C   y:update  r:server wins  n:cancel`, danach `Updated sub/ — 12 fetched · 1 conflict   esc:close`.
3. Die Tastenbehandlung (`tui/app_keys.go`) fragt zuerst `review`, ob die Taste ihm gehört (`y`, `r`, `n`, `esc`).

**Der Baum braucht keinen neuen Weg.** `statusMap` in `App` ist schon die eine Wahrheit über den Status jeder Datei, und der Baum zählt daraus je Ordner. Der Probelauf ist dieselbe Auskunft, die `s` (Status auffrischen) holt; sein Ergebnis wird für den Zielordner in `statusMap` übernommen, über den vorhandenen Weg `applyStatuses`. Damit stimmen die Zahlen im Baum von selbst, und nach einem Abbruch bleibt richtig stehen, dass auf dem Server Neueres liegt.

Zwei Auskünfte, zwei Heimaten: `statusMap` sagt, wie die Arbeitskopie jetzt steht; `review.entries` sagt, was dieses eine Update tut oder getan hat. Nach dem Update sind die geholten Dateien in `statusMap` sauber, in `review.entries` stehen sie weiter als „geholt", bis die Ansicht geschlossen wird.

**Was wegfällt.** Der Dialog `DialogUpdatePreview` samt `OpenUpdatePreview`, `updateUpdatePreview`, `viewUpdatePreview`; die Textbauer `updatePreviewText`, `updateReportText`, `forceUpdateReportText`, `writeEntryBlock`; die beiden `OpenNotice`-Aufrufe für das Ergebnis; das Feld `report` in `updateDoneMsg`. `tui/startaction.go` behält nur das Lesen der Startoption.

**Was bleibt.** Die Ja/Nein-Frage vor „Server gewinnt" bleibt ein Dialog: eine Rückfrage vor etwas, das lokale Arbeit überschreibt, ist kein Überblick. Der Dialog für Dateien, die einer neuen Serverdatei im Weg liegen, bleibt ebenfalls.

## Schritte

1. ○ Nachsehen, bevor gebaut wird: zeigt die Dateiliste eine Datei, die es nur auf dem Server gibt (`U`, lokal noch nicht vorhanden)? Übernimmt `applyStatuses` einen Probelauf für einen Teilbaum richtig (alte Einträge darunter löschen)? Ergebnis hier eintragen; fehlt eines von beiden, wird es ein eigener Schritt.
2. ○ `tui/updatereview.go`: der Typ, die reinen Funktionen (Einträge aus einem Probelauf, aus einer Update-Ausgabe, aus dem Ergebnis von „Server gewinnt"; Zahlen; Text der Fragezeile). Tests zuerst, je einmal rot.
3. ○ Dateiliste: der Pfad-Filter. Test: mit gesetztem Filter erscheinen genau die Pfade mit ihren Zeichen, in der flachen und in der Ordner-Ansicht (`f`).
4. ○ Einhängen: `updatePreviewMsg` setzt `review` und übernimmt den Probelauf in `statusMap`; Tastenleiste und Tasten lesen `review`; `y` startet das Update, dessen Ergebnis die Phase auf `reviewResult` stellt; das Ergebnis von „Server gewinnt" landet in derselben Phase.
5. ○ Abräumen: Dialog, Textbauer, `report`-Feld, ihre Tests und die Hilfe-Golden-Datei.
6. ○ Im Pseudo-Terminal am Wegwerf-Repository mit 40 Dateien fahren (Kriterium oben), Doku nachziehen (`README.md`, `docs/USER_GUIDE.md`, in conspectus `docs/handbook.md`), `lcvs build`.

## Entscheidungen

- Hauptansicht statt größerem Pop-up: Max, 2026-12-07 — so machen es Magit (Abschnitt im Status-Buffer) und SmartCVS/TortoiseCVS (volle Tabelle), und die Bausteine (Baum mit Zahlen, Dateiliste, Diff) sind da.
- Ein Zustand in einem Modul, keine zweite Liste neben der Dateiliste: Max, 2026-12-07.
- Offen, bei Max: **1. Was darf man tun, solange die Frage offen ist?** Vorschlag: ansehen ja (blättern, suchen, Ordner wechseln, Diff, Datei öffnen), ändern nein (markieren, committen, löschen, noch ein Update) — die Taste meldet dann „erst die Update-Frage beantworten". Sagt Max nein, bleiben alle Tasten frei, und die Liste kann unter der offenen Frage veralten.
- Offen, bei Max: **2. Wie endet die Ergebnis-Ansicht?** Vorschlag: sie bleibt stehen, bis `esc` gedrückt wird, damit man die geholten Dateien in Ruhe durchgehen kann. Die Alternative ist eine Meldungszeile, und die normale Ansicht ist sofort zurück; dann ist die Liste der geholten Dateien weg, sobald man hinsieht.
- Offen, bei Max: **3. Start-Ansicht der Dateiliste in der Vorschau.** Vorschlag: flach, also alle betroffenen Dateien untereinander mit Pfad; `f` schaltet auf die Ordner-Ansicht. Die Alternative startet nach Ordnern gruppiert und zugeklappt; das ist bei sehr großen Updates übersichtlicher, kostet bei kleinen einen Tastendruck.

## Geprüft und nicht geprüft

- Geprüft (gelesen, 2026-12-07): `statusMap` ist die Quelle des Baums (`tui/app_core.go:456`, `tui/app_core.go:650`); die Dateiliste filtert an einer Stelle (`tui/filelist.go:232`); der heutige Dialog ist höchstens 80 × 30 (`tui/dialog.go:347`).
- Nicht geprüft: die beiden Fragen aus Schritt 1; wie breit die Fragezeile auf einem 80-Spalten-Terminal ausfällt.
