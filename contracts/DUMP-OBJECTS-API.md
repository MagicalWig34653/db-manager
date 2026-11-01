# Sichten, Routinen, Trigger und Events im SQL-Dump – API 0.25

Status: Implementierter Reviewkandidat DUMP-001, **keine Vertragsfreigabe**, kein Webpin.
Der [OpenAPI-Vertrag](api-v0.25.0.json) ist kumulativ und additiv auf [API 0.24](api-v0.24.0.json):
keine neuen Pfade, keine neue Laufzeit-Versionsnummer der Routen. Die Optionen gelten für
`POST /api/v21/export`; `GET /api/v21/capabilities` meldet weiterhin `contract_version` `0.21.0` und
zusätzlich `objects_contract_version` `0.25.0`. Bestehende Bytes bis 0.24 bleiben unverändert.
Authentisierung, Standardklasse, Trailer, Abschlussmarke, Limits und Fehlerbereinigung gelten wie in
[EXPORT-API](EXPORT-API.md), [EXTENDED-EXPORT-API](EXTENDED-EXPORT-API.md) und [EXPORT-FORMAT](EXPORT-FORMAT.md).
Die v11-Route weist die neuen Felder ab (400 `invalid_export`).

## Optionen

| Feld | Verhalten |
| --- | --- |
| `objects` | Liste eindeutiger Klassen aus `views`, `routines`, `triggers`, `events`. Leer oder fehlend: Verhalten wie bisher. Die Ausgabe ist kanonisch in Abhängigkeitsreihenfolge, unabhängig von der Anfragereihenfolge |
| `definer` | Zusätzlich `preserve` (nur MySQL/MariaDB, nur zusammen mit `objects`). Standard und `omit`: DEFINER-Klausel wird aus der vom Server erzeugten Definition entfernt |
| `if_not_exists` | Gilt für Objekte nur, wo der Dialekt es kennt (siehe Tabelle). Sonst 400 `invalid_export`; dann `drop` verwenden |
| `drop` | Schreibt `DROP ... IF EXISTS` für alle gewählten Objekte in umgekehrter Erstellungsreihenfolge **vor** dem Tabellenabschnitt |

Pflichtbedingungen (sonst 400 `invalid_export`, vor dem ersten Ausgabebyte): `format` ist `sql`,
`structure` wahr, `scope` ist `database` oder `server`, kein `views_as_tables`, keine `aliases`,
keine `compatibility` außer `native`. Objekte beschreiben immer die ganze Datenbank bzw. das ganze
Schema, nie eine Tabellenauswahl. SQL-Serverexport bleibt MySQL/MariaDB vorbehalten.

| Klasse | SQLite | MySQL/MariaDB | PostgreSQL |
| --- | --- | --- | --- |
| `views` | ja (`CREATE VIEW` aus dem Katalogtext) | ja (`SHOW CREATE VIEW`) | Sichten und materialisierte Sichten samt Indizes und Optionen |
| `routines` | nein | Funktionen und Prozeduren | Funktionen und Prozeduren; Aggregat- und Fensterfunktionen werden abgewiesen (`unsupported_export`) |
| `triggers` | ja | ja | ja, einschließlich nicht standardmäßigem Aktivierungszustand |
| `events` | nein | ja | nein |
| `if_not_exists` für Objekte | Sichten, Trigger | Routinen, Trigger, Events | Routinen (die Katalogdefinition ist immer `CREATE OR REPLACE`) |
| `definer=preserve` | nein | ja | nein |

Nicht enthalten: PostgreSQL-Eigentümer, Rechte, Kommentare, Regeln, Sequenzen, Typen, Ereignistrigger;
MySQL-Rechte der DEFINER-Konten. Bei `preserve` müssen die Konten auf dem Ziel existieren und das
wiederherstellende Konto braucht `SET_USER_ID` bzw. `SUPER`; der Dump warnt darin im Kommentar.

## Reihenfolge und Wiederherstellung

Die Objekte folgen auf Tabellen und Daten, damit das Einspielen der Zeilen keine Trigger oder Events auslöst.
MySQL/MariaDB: Routinen, Sichten (nach den Sichten, die sie lesen), Trigger, Events. PostgreSQL: Sichten und
Routinen gemeinsam nach den Abhängigkeiten des Katalogs, dann Trigger. SQLite: Sichten, Trigger.
Ein Abhängigkeitszyklus bricht ab (`export_object_cycle`). Definitionen werden einzeln gelesen und geschrieben;
der Speicher wächst mit einer Definition (höchstens 4 MiB, `max_object_bytes`), nicht mit der Objektzahl.
Höchstens 5000 Objekte je Datenbank (`max_objects`).

- MySQL/MariaDB: Routinen, Trigger und Events stehen zwischen `DELIMITER <Zeichenfolge>`-Zeilen mit einer
  gegen die Definition geprüften Zeichenfolge; Sitzungsmerkmale (`sql_mode`, Zeichensatz, Kollation, Zeitzone
  bei Events) werden je Objekt gesetzt und danach zurückgestellt. Der Dump ist für einen Client mit
  DELIMITER-Unterstützung oder den Projektimport (`sqlsplit`) gedacht, nicht für die Query-API einzelner Statements.
  Sichten behalten die Schemaqualifizierung der Quelldatenbank: Wiederherstellung nur in einer gleichnamigen Datenbank.
- PostgreSQL: Alle Namen sind vollqualifiziert, unabhängig vom `search_path` beim Wiederherstellen.
- SQLite: Der Katalogtext wird unverändert ausgegeben, ein Zeilenumbruch schützt den Abschluss vor Zeilenkommentaren.

## Konsistenz und Fehler

Es gibt **keine Snapshotzusage über Objekte** bei MySQL/MariaDB (Antwortheader `X-Export-Snapshot:
read-only-best-effort`). PostgreSQL liest Objekte im selben Snapshot wie die Tabellen, SQLite in derselben Transaktion.
Vor dem Abschluss wird die Objektliste erneut gelesen; ändert sie sich, endet der Stream ohne Abschlussmarke
(`export_objects_changed`). Jedes nicht vollständig lesbare Objekt bricht den Export ab; es gibt keine stille Auslassung.
MySQL/MariaDB prüfen vor dem ersten Ausgabebyte, dass das Konto jede gewählte Klasse vollständig lesen darf
(`SHOW VIEW`, `TRIGGER`, `EVENT`, Routinenrecht), sonst `export_object_privilege`.

Öffentliche Fehlercodes (feste deutsche Meldungen, keine rohen Treiberfehler, kein SQL):
`invalid_export`, `unsupported_export`, `export_object_limit`, `export_object_too_large`,
`export_object_unreadable`, `export_object_privilege`, `export_object_cycle`, `export_objects_changed`.
Wie jeder Export gilt auch dieser erst nach gültiger Abschlussmarke als vollständig; ein Restore darf nicht vorher beginnen.
MySQL-DDL committet implizit, ein Transaktionsrahmen macht den Restore nicht atomar.

## Fähigkeiten

Je Treiber melden `objects` und `if_not_exists_objects` die unterstützten Klassen, `definer` die zulässigen Werte.
Zusätzlich `objects_contract_version`, `max_objects` (5000) und `max_object_bytes` (4194304). Rechte entscheiden
ausschließlich die tatsächlichen Datenbankrechte, nicht diese Angaben.

## Nachweise

Wächter: `scripts/check-dump-objects-contract.py` (Kette v1 bis v24 als Bytes, kumulativ v25, strikte Schemas,
[Fixtures](fixtures/dump-objects/README.md); die echte Fähigkeitsantwort wird im Go-Test mit dem Fixture verglichen).
Livenachweis und offene Punkte: [Handoff DUMP-001](../docs/handoffs/DUMP-001.md).
