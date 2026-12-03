# Handoff: Einmal-Plan-Ledger persistent und instanzübergreifend

Auftrag f-29892e14, Karte 469DEFB3. Branch `t3/execute-orchestrator-assignment`, auf `main` gepusht. Entscheidung: [ADR-0009](../decisions/ADR-0009-einmal-plan-ledger.md).

## Geändert

- `internal/database/plan_ledger.go`: Schnittstelle `PlanLedger`, `FilePlanLedger` (SQLite-Datei), `WithPlanLedger`, fail closed.
- `internal/database/engine.go`, `import.go`, `rows_bulk.go`: Engine nutzt den Ledger, Fehler lehnen Vorschau-Freischaltung und Ausführung ab.
- `internal/serverstate/planledger.go`, `migrate.go`: MariaDB-Ledger, Migration 3 `plan_ledger` mit Spaltenprüfung.
- `cmd/db-manager/main.go`: mit Serverzustand wird dessen Ledger an die Engine gegeben.
- `scripts/test-config-store.py`: führt die Ledger-Live-Tests gegen MariaDB aus (CI-Workflow „Konfigurationsspeicher“).
- Verträge (IMPORT-API, ROWS-BULK-API, README), BETRIEB (Schema 3), STATUS.

## Tests (erst rot, dann grün)

- `internal/database/plan_ledger_test.go`: Neustart (Import), zwei Engines auf einem Datenverzeichnis (Kopieren, Re-Arm),
  gleichzeitige Ausführung auf zwei Engines (genau eine), vier echte Prozesse auf einer Ledger-Datei (jeder Hash genau einmal),
  zwei Handles im Wettlauf, Ablauf/Re-Arm/Aufräumen, fail closed, Datei nicht als Nutzer-DB erreichbar.
- `internal/httpapi/plan_ledger_test.go`: HTTP-Import auf Instanz A, Replay auf B und nach Neustart 409 `plan_mismatch`.
- `internal/serverstate/planledger_live_test.go`: Replikate und Neustart, drei Replikate im Wettlauf, Ablauf/Aufräumen,
  zwei Engines mit getrennten Datenvolumes über eine MariaDB, nicht erreichbare Datenbank liefert Fehler.
- Die drei alten In-Memory-Ledgertests aus `wave4_rereview_test.go` sind durch diese ersetzt (Grenze 4096 entfällt).

## Nachbesserung Lastfestigkeit (03.12.2026)

- Unter Maschinenlast (Load 35–85) war die volle Validierung rot: `TestCrashRecovery` wartete fest 5 s auf den Kindprozess
  (13 von 40 Läufen „child timeout“), der Zwei-Prozess-Test konnte an der Sperrwartezeit von 10 s scheitern
  („database is locked“; SQLite wartet nicht fair, ein Wartender kann unter Last mehrfach verlieren).
- Sperrwartezeit der Ledger-Datei jetzt 30 s, weiter durch den Kontext des Aufrufers begrenzt (fail closed).
  Test `TestPlanLedgerFileWaitsForSlowWriterButHonoursDeadline`: Schreiber hält die Sperre 12 s, die zweite Instanz
  verbraucht danach; eine Aufrufer-Frist beendet das Warten früher (vorher rot nach 10 s).
- `TestCrashRecovery` wartet auf die Bereitmeldung des Kindes bis zu einer aus der Testfrist abgeleiteten Grenze (höchstens 3 min),
  meldet einen vorzeitigen Kindabbruch sofort mit dessen Fehlerausgabe. Die Helferprozesse des Zwei-Prozess-Tests laufen mit
  einer Frist (höchstens 5 min); die Startreihenfolge spielt keine Rolle, nur die Endzählung.

## Offen

- Kein unabhängiges Review. `scripts/test-server-state.py` (nicht in CI) zählt `schema_migrations` mit Erwartung `1`;
  nicht angepasst und nicht ausgeführt.
- TTL bleibt 1 h; ein Replay nach Ablauf ohne neue Vorschau ist weiter möglich (dokumentiert).
