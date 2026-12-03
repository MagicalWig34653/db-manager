# ADR-0009: Persistenter, instanzübergreifender Einmal-Plan-Ledger

Status: **Vorschlag, umgesetzt** (Agentenentscheidung im Auftrag f-29892e14, Karte 469DEFB3; Bestätigung durch Lino offen).
Datum: 03.12.2026. Betrifft CSV-Import ([IMPORT-API](../../contracts/IMPORT-API.md)) und Mehrzeilen-Kopieren
([ROWS-BULK-API](../../contracts/ROWS-BULK-API.md)); ersetzt die Grenze „nur im Speicher“ aus ADR-W-P12/ADR-W-P13.

## Kontext

Bestätigte Import- und Kopierpläne sind einmalig: die Ausführung verbraucht den Plan-Hash vor der ersten Änderung,
ein neuer Plan-Aufruf schaltet ihn wieder frei. Bisher lag dieser Ledger im Speicher (1 h, höchstens 4096 Einträge).
Nach einem Neustart oder auf einer zweiten Instanz konnte dieselbe bestätigte Anfrage (z. B. Netzwerk-Retry nach
verlorener Antwort) erneut ausgeführt werden und Daten doppelt schreiben.

## Entscheidung

- Der Ledger ist eine Schnittstelle der Engine (`database.PlanLedger`: `Arm`, `Consume`, `Consumed`).
- **Ohne Serverzustand:** SQLite-Datei `DBM_DATA_DIR/.plan-ledger.sqlite`. Ein Eintrag je Hash (Primärschlüssel),
  `Consume` in einer `BEGIN IMMEDIATE`-Transaktion mit `INSERT … ON CONFLICT DO NOTHING`; genau ein Aufrufer bekommt
  `true`. SQLite-Dateisperren (OFD-Locks unter Linux und macOS) gelten über Verbindungen und Prozesse; damit teilen
  alle Prozesse auf demselben lokalen Datenvolume den Ledger, und er überlebt Neustarts. Wie bei ADR-0004 kein NFS.
  Der führende Punkt hält die Datei aus dem Namensraum der Nutzer-Datenbanken (IDs beginnen mit Buchstabe/Ziffer).
- **Mit Serverzustand (ADR-0006):** Tabelle `plan_ledger` in der Zustands-MariaDB (Migration 3). Der Primärschlüssel
  entscheidet zwischen Replikaten (Fehler 1062 = schon verbraucht), Zeiten kommen aus der Datenbankuhr
  (`UTC_TIMESTAMP(6)`), Uhrabweichungen der Replikate spielen keine Rolle. Abgelaufene Zeilen räumt jedes Replikat
  höchstens einmal pro Minute auf (best effort).
- Lebensdauer unverändert 1 h je verbrauchtem Hash; die Obergrenze von 4096 Einträgen und die Verdrängung entfallen.
- **Fail closed:** Ist der Ledger nicht erreichbar, wird weder eine Vorschau freigeschaltet noch ausgeführt. Die Antwort
  nutzt die bestehenden Codes (`plan_mismatch` beim Import, `plan_conflict` beim Kopieren, HTTP 409) mit eigener
  Meldung; damit bleibt der API-Vertrag ohne neuen Fehlercode.

## Verworfen

- Ledger nur im Zustandsspeicher: ohne MariaDB (Standardbetrieb, ein Replikat) bliebe der Neustartfall ungeschützt.
- Eigene Datei mit `flock` statt SQLite: mehr Eigenbau für Ablauf, Aufräumen und Atomarität; SQLite ist schon Abhängigkeit.
- Neuer Fehlercode `state_unavailable` für Import/Kopieren: wäre eine Vertragsänderung ohne Nutzen für den Client.

## Folgen

- Bestehende Zustands-Installationen brauchen `state-migrate` (Schema 3) vor dem Start der neuen Version.
- Mehrere Replikate auf verschiedenen Hosts sind nur mit Serverzustand geschützt; ohne ihn gilt der Schutz pro Datenvolume.
- Importjobs selbst bleiben instanzgebunden (Status nur auf derselben Instanz), siehe IMPORT-API.
- Tests: `internal/database/plan_ledger_test.go` (Neustart, zwei Instanzen, vier Prozesse, Nebenläufigkeit, fail closed),
  `internal/httpapi/plan_ledger_test.go` (HTTP über zwei Instanzen und Neustart), `internal/serverstate/planledger_live_test.go`
  (MariaDB: Replikate, Neustart, Nebenläufigkeit, Ablauf, Engine-Replikate mit getrennten Volumes).
