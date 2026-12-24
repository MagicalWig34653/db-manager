# Sichten, Routinen, Trigger und Events im SQL-Dump – API 0.25

Status: Implementierter Reviewkandidat DUMP-001, **keine Vertragsfreigabe**, kein Webpin.
Der [OpenAPI-Vertrag](api-v0.25.0.json) ist kumulativ und additiv auf [API 0.24](api-v0.24.0.json):
keine neuen Pfade, keine neue Laufzeit-Versionsnummer der Routen. Die Optionen gelten für
`POST /api/v21/export`. `GET /api/v21/capabilities` bleibt unverändert, weil ausgelieferte Clients die Antwort streng prüfen.
Der neue Pfad `GET /api/v25/capabilities` liefert dieselbe Antwort plus die Objektfähigkeiten und `objects_contract_version` `0.25.0`.
Bestehende Bytes bis 0.24 bleiben unverändert.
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
- PostgreSQL: Köpfe, Signaturen, Sichten und Trigger sind vollqualifiziert, unabhängig vom `search_path` beim Wiederherstellen. Routinenkörper werden unverändert aus `pg_get_functiondef` übernommen: unqualifizierte Namen darin lösen sich beim Ausführen über den `search_path` auf.
- Sichten schreibt der Dump unter `SET SESSION sql_mode=''` (SHOW CREATE VIEW liefert keinen Modus); sie erben weder den Modus der zuvor geschriebenen Routine noch den des Restore-Clients (Backslash-Literale unter `NO_BACKSLASH_ESCAPES`). Routinen, Trigger und Events tragen ihren eigenen gespeicherten Modus.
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

## Bekannte Einschränkungen

Alle Fälle enden sicher (Abbruch ohne Abschlussmarke oder ausdrücklicher Hinweis), keiner verliert still Daten.

- **MariaDB `AGGREGATE FUNCTION`** und PostgreSQL-Aggregat- und Fensterfunktionen werden nicht exportiert. Eine MariaDB-Aggregatfunktion bricht den Export mit `unsupported_export` ("Objektdefinition hat ein unerwartetes Format") ab, die Meldung nennt den Grund nicht.
- **Routinenkörper in PostgreSQL** werden nicht umgeschrieben (siehe oben). Funktionen der Sprachen `c` und `internal` werden mitexportiert und können auf dem Ziel scheitern, wenn die Bibliothek fehlt.
- **Events** werden aktiv wiederhergestellt (Status wie in der Quelle, `STARTS` als lokale Zeit). Die Zeitzone `SYSTEM` ist hostabhängig: auf einem Ziel mit anderer Systemzeit verschiebt sich der Plan, ein Event kann auf dem Ziel sofort laufen (zum Beispiel bei Staging-Kopien). Eine Option für deaktivierte Events gibt es nicht.
- **`if_not_exists`** für Routinen, Trigger und Events benötigt neue Serverversionen (MySQL ab 8.0.29, bei MariaDB nur neuere Linien); ältere Server scheitern erst beim Restore. Die Fähigkeitsantwort ist nicht versionsabhängig.
- **`delimiter`-Zeilen:** Beginnt in einer Routine irgendeine Zeile (auch in einem Blockkommentar) nach Leerraum mit `delimiter`, bricht der Export mit `unsupported_export` ab.
- **Rechteprüfung (MySQL/MariaDB)** ist konservativ: der Grantee wird aus `CURRENT_USER()` gebildet (Benutzernamen mit `@` oder `'` passen nicht), Tabellen- und Rollenrechte zählen nicht. Folge kann ein falsches `export_object_privilege` sein, nie ein stiller Verlust.
- **Größen:** Zusätzlich zu 5000 Objekten und 4 MiB je Definition werden die Sichttexte einer MySQL-Datenbank für die Abhängigkeitsordnung gesammelt (Summe höchstens 64 MiB, sonst `export_object_limit`). Die 4-MiB-Grenze wird nach dem Lesen der Definition geprüft; der Speicher ist durch die Serverdefinition begrenzt.
- **MySQL-Sichtreihenfolge** berücksichtigt nur Verweise innerhalb derselben Datenbank. Ändert sich der Text eines Objekts gleichen Namens während des Exports, erkennt das die Namensprüfung nicht (Best-Effort ohne Snapshot).

## Fehlercodes und Fähigkeitsfelder im Vertrag

Das Schema `ExportObjectErrorCode` im OpenAPI-Vertrag listet die neuen Codes (`export_object_*`, `export_objects_changed`); der Wächter
gleicht es mit den Go-Quellen ab. Die Fähigkeitsantwort trägt neue Pflichtfelder (`objects`, `if_not_exists_objects` je Treiber;
`objects_contract_version`, `max_objects`, `max_object_bytes`). Diese Felder stehen nur in der Antwort von `GET /api/v25/capabilities`; die v21-Antwort hat sich nicht geändert.

## Fähigkeiten

Je Treiber melden `objects` und `if_not_exists_objects` die unterstützten Klassen, `definer` die zulässigen Werte.
Zusätzlich `objects_contract_version`, `max_objects` (5000) und `max_object_bytes` (4194304). Rechte entscheiden
ausschließlich die tatsächlichen Datenbankrechte, nicht diese Angaben.

## Nachweise

Wächter: `scripts/check-dump-objects-contract.py` (Kette v1 bis v24 als Bytes, kumulativ v25, strikte Schemas,
[Fixtures](fixtures/dump-objects/README.md); die echte Fähigkeitsantwort wird im Go-Test mit dem Fixture verglichen).
Livenachweis und offene Punkte: [Handoff DUMP-001](../docs/handoffs/DUMP-001.md).
