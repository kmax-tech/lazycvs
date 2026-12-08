# Plan: Backups vor dem Löschen in einer eigenen Ansicht im Dateibereich prüfen

**Stand:** 2026-12-08 · Schritt 4 von 5 · arbeitet

**Ziel.** `X` auf einem Verzeichnis zeigt die Backups (`<datei>.lazycvs-backup`) darunter im Dateibereich statt in einem Kasten: alle, mit Größe und Vergleich zum Original. Man wählt aus, löscht mit einer eigenen Taste nach kurzer Bestätigung und sieht danach, was gelöscht, übersprungen oder fehlgeschlagen ist.

**Fertig, wenn:** die Tests in `tui/backupreview_test.go` und `fs/backups_test.go` grün sind (jeder einmal rot gesehen) und ein Lauf im echten Programm auf der Demo-Kopie Liste, Auswahl, Bestätigung und Ergebnis zeigt.

## Schritte

1. ✓ Suche meldet unlesbare Ordner (`fs.FindBackupCopies`); `lazycvs clean-backups` nennt sie und endet mit Exit 1.
2. ✓ Vergleich eines Backups mit seinem Original (`fs.InspectBackup`): identisch, abweichend, Original fehlt, nicht geprüft.
3. ✓ Dateiliste kann für eine Prüfung eigene Auswahl, ein Wort je Zeile und seitliches Verschieben langer Namen zeigen.
4. → Die Backup-Prüfung selbst: Zustand, Liste, Tasten, Bestätigung, Löschen mit erneuter Prüfung, Ergebnis; ersetzt den Kasten aus Commit `835dc10`. Hilfe, README, Handbuch.
5. ○ Lauf im echten Programm auf der Demo-Kopie; TODO-Eintrag zum Vergleich streichen; diesen Plan entfernen.

## Entscheidungen

- Eigener Zustand für die Backup-Prüfung, keine allgemeine Prüfungsansicht; die Bausteine der Dateiliste werden wiederverwendet (Max, 2026-12-08).
- Vorausgewählt sind nur Backups, die byte-gleich mit ihrem Original sind. Abweichende und ungeprüfte nicht (Max). Auch „Original fehlt" ist nicht vorausgewählt: das Backup ist dann die einzige Kopie (Claude, 2026-12-08).
- Die Auswahl ist eine eigene Menge, nicht die Markierungen für Commit: die stehen im Tab Marked und dürfen sich durch die Prüfung nicht ändern (Claude).
- Löschen liegt auf `D` („delete selected"), danach Bestätigung mit Anzahl. Ein zweites `X` löscht nichts (Max).
- Vor dem Löschen wird jedes ausgewählte Backup neu verglichen; hat sich Vergleich, Größe oder Änderungszeit gegenüber der Liste geändert, wird es übersprungen und so gemeldet (Max).
- Lange Namen: die Liste gruppiert nach Unterverzeichnis, und `<`/`>` verschiebt die Namensspalte (Claude).
- Die Kopien von cvs (`.#datei.<rev>`) bleiben außen vor; dafür gibt es `clean-backups -cvs-copies`.

## Geprüft und nicht geprüft

- Geprüft: Schritt 1 mit `go test . ./fs/` (Exit 0); die drei neuen Tests waren rot, als die Suche unlesbare Ordner nicht aufschrieb bzw. eine fehlende Wurzel hinnahm.
- Geprüft: Schritt 2 mit `go test ./fs/`, Schritt 3 mit `go test ./tui/ -run 'Overlay|SpaceOnHeader'` (Exit 0); beide gegen absichtlich gebrochenen Code rot gesehen.
- Nicht geprüft: `X` in der Oberfläche zeigt unlesbare Ordner bis Schritt 4 noch nicht an.
