# Datenbank kopieren und umbenennen (API 0.26.0)

Additive Routen unter `/api/v26/` (Paket OBJ-004, PMA-OBJ-004). Schema: [api-v0.26.0.json](api-v0.26.0.json), kumulativ auf
[api-v0.24.0.json](api-v0.24.0.json), dem letzten Vertragsstand dieses Zweigs. Eine Version 0.25 (DUMP-001) gehört nicht zu diesem Zweig;
bei der Integration baut der Lead 0.26 auf 0.25 auf (siehe [Handoff](../docs/handoffs/OBJ-004.md)). Alle Routen verlangen das
Bearer-Token; die Anfrage trägt die Verbindung wie in den früheren Versionen (kein Passwort in Antworten, keine Persistenz). Unbekannte
Felder und `null` werden abgewiesen, Anfragen sind auf 1 MiB begrenzt. Es gibt kein freies SQL vom Client: Anfragen enthalten nur Namen und
Optionen. Jede Anweisung entsteht serverseitig aus dem Katalog, Bezeichner werden mit dem Treiberquoting gesetzt.

## Plan, Bestätigung, Ausführung

| Aktion (`confirm.action`) | Vorschau (ohne Wirkung) | Ausführen | zerstörend (getippter Name) |
| --- | --- | --- | --- |
| `database_copy` | `POST /api/v26/databases/copy/plan` | `POST /api/v26/databases/copy` | nein |
| `database_rename` | `POST /api/v26/databases/rename/plan` | `POST /api/v26/databases/rename` | ja, der Quellname |

Dazu `GET /api/v26/capabilities`. Beide Routen eines Paares nehmen dieselben Felder; die Ausführung verlangt zusätzlich `confirm` und
`expected_plan_sha256`.

1. **Vorschau:** liest den Katalog auf einer festen Verbindung und liefert die exakten `statements` (Reihenfolge der Ausführung), `phases`,
   `objects` (je Quellobjekt `create`, `fill`, `skip_complete`, `skip_option` oder `unsupported`), `estimate`, `warnings`, `blockers`,
   `dependencies`, `executable`, `atomic`, `confirmation` und `plan_sha256`. Ein Plan mit `blockers` hat `executable=false`; die Ausführung
   meldet ihn als `rejected` mit `reason=blocked`, ohne etwas zu ändern. Ein Platzhalter `{source_auto_increment}` in einer Anweisung wird
   bei der Ausführung durch den AUTO_INCREMENT-Zähler der Quelltabelle ersetzt (der einzige Platzhalter eines Plans).
2. **Ausführen:** berechnet den Plan auf einer frischen Verbindung neu, prüft Plan-Hash (409 `plan_mismatch`), Aktion und bei `database_rename`
   den getippten Quellnamen (400 `confirmation_mismatch`) und erst dann die Anweisungen. Liegt die Quelle auf der Datenbank der Verbindung
   (`confirmation.current_database`), verlangt die Umbenennung zusätzlich `confirm.acknowledge_current_database=true`.
3. **Einmalig:** Ein bestätigter Plan wird mit dem ersten Ausführungsversuch verbraucht, auch wenn dieser scheitert oder unbekannt endet;
   dieselbe Bestätigung wirkt kein zweites Mal (409 `plan_mismatch`). Die Verbrauchsliste liegt nur im Speicher und geht mit einem Neustart
   verloren; jede neue Vorschau mit gleichem Plan-Hash macht die Bestätigung wieder gültig (gemeinsames Verhalten der Plan-und-Bestätigung-Pakete), und der
   Hash enthält weder Host noch Port. Die Aussage gilt also bis zur nächsten Vorschau. Pro Server und Name läuft höchstens ein Kopier- oder Umbenennungsvorgang; ein zweiter wird mit 409 `database_busy`
   abgewiesen, ohne den Plan zu verbrauchen.
4. **Antwort:** immer `200` mit `outcome` (siehe nächsten Abschnitt), Phasenbericht, Fehlerliste, Verifikation und nächstem Schritt.

Fehlerstatus vor der Ausführung: 400 `invalid_object_op` (fehlende oder unzulässige Felder, ungültiger oder reservierter Name, Quelle gleich
Ziel, `resume` bei PostgreSQL, `content`/`include` bei der Umbenennung), 400 `confirmation_mismatch`, 400 `invalid_request`, 404
`object_not_found` (Quelle fehlt oder ist nicht sichtbar; mit `resume` das Ziel), 409 `object_exists` (Ziel vorhanden ohne `resume`), 409
`plan_mismatch`, 409 `database_busy`, 408, 413, 415, 422 `unsupported_action` (SQLite, mit Begründung), 422 `unsupported_feature`, 422
`limit_exceeded` (mehr als 2000 Objekte oder 1000 Tabellen), 422 `result_too_large` (Plan über 4 MiB), 422 `nothing_to_do`.

## Ergebnis, Teilzustand und Abbruch

`outcome`:

* `completed`: alles ausgeführt und verifiziert (`verification.state=passed`). `target_state` ist `complete` (Kopie) oder `renamed`.
* `rejected`: der Server hat vor jeder Änderung abgelehnt (Rechte, Name, Sperre, Blockade, Abbruch vor dem ersten Schreiben). Nichts hat sich geändert.
* `partial`: Änderungen sind erfolgt, aber nicht alles ist abgeschlossen. `phases` meldet je Phase `done`, `failed`, `skipped`, `not_started`
  oder `unknown` mit `objects_done` von `objects_total`; `failures` nennt je Objekt Phase, Art, Name und Grund. `can_resume` zeigt an, ob
  `resume=true` die Kopie in der vorhandenen Zieldatenbank fortsetzen kann. Beispiele: einzelne Objekte scheitern (`reason=objects_failed`),
  die Verifikation weicht ab (`verification_failed`), die Quelle änderte sich vor dem Löschen (`source_changed`), Abbruch zwischen zwei
  Schritten (`canceled`, `timeout`), Löschen der Quelle scheitert nach vollständiger Kopie.
* `outcome_unknown`: eine Anweisung war bei Abbruch (Verbindung, Zeitlimit, Abbruch durch den Aufrufer) in Arbeit. Es gibt keinen
  automatischen Retry; der Zustand ist im Katalog zu prüfen. `target_state` ist `unknown`, die Phase der laufenden Anweisung `unknown`.

`source_state`: `intact`, `partially_removed`, `removed` oder `unknown` (nach einem fehlgeschlagenen Löschen wird der Zustand auf einer
frischen Verbindung beobachtet, soweit möglich). `target_state`: `absent`, `partial`, `complete`, `renamed` oder `unknown`.
`statements_executed` zählt erfolgreich ausgeführte Anweisungen (eine wiederholte Sicht wird nur einmal gezählt), `statements_total` die des
Plans. Meldungen sind deutsch und enthalten nie rohe Treiberfehler, Pfade oder Kontodaten.

**Verifikation** (`verification`): `state` ist `passed`, `failed`, `unavailable` oder `not_run`. Geprüft wird, dass alle erwarteten Objekte im
Ziel vorhanden sind und mit Daten die Zeilenzahlen gleich sind (`tables_compared`). `checksums=true` bedeutet, dass zusätzlich Prüfsummen
verglichen wurden (MySQL/MariaDB: `CHECKSUM TABLE` bei der Umbenennung unter der Schreibsperre; PostgreSQL-Schema: Summe von Zeilen-Hashes in
derselben Transaktion). `mismatches` (höchstens 100) nennt Art, Name und Grund (`missing`, `still_present`, `row_count_differs`,
`checksum_differs`, `checksum_unavailable`).

## Fähigkeiten und Geltungsbereiche

`scope` wählt, was kopiert wird; Standard ist der erste Eintrag.

| Treiber | Geltungsbereich | Kopieren | Umbenennen |
| --- | --- | --- | --- |
| SQLite | keiner | nein (eine Datei ist eine verwaltete Kennung) | nein |
| MySQL/MariaDB | `database` | eingeschränkt: nicht atomar, Teilzustände je Phase; Rechte werden nicht kopiert | eingeschränkt: Kopie, Prüfung, danach Quelle löschen |
| PostgreSQL | `schema` (Standard) | eingeschränkt: eine Transaktion (ganz oder gar nichts), nicht mit benutzerdefinierten Typen, Partitionen, Vererbung, materialisierten Sichten | `ALTER SCHEMA RENAME`, transaktional |
| PostgreSQL | `database` | eingeschränkt: `CREATE DATABASE ... TEMPLATE`, scheitert bei offenen Sitzungen auf der Quelle | `ALTER DATABASE RENAME`, scheitert bei offenen Sitzungen |

`GET /api/v26/capabilities` liefert `drivers.<treiber>.<aktion>` mit `support` und bei `limited`/`unsupported` einem Grund, `scopes` je
Treiber und alle Grenzen. MariaDB ist Treiber `mysql`.

## MySQL und MariaDB im Einzelnen

Phasen in dieser Reihenfolge: `create_database` (Zeichensatz und Kollation der Quelle), `tables` (`CREATE TABLE ... LIKE`, Eltern vor
Kindern nach Fremdschlüsseln), `data` (je Tabelle `INSERT ... SELECT` mit Spaltenliste ohne generierte Spalten, danach AUTO_INCREMENT-Zähler;
nicht aus einem gemeinsamen Snapshot), `foreign_keys` (nach den Daten, gegen die Kopie), `routines`, `views`, `triggers`, `events`, `verify`,
bei der Umbenennung `drop_source` und `enable_events`. `content=structure` lässt `data` aus (leere Tabellen, Zähler beginnen neu).
`include` (`views`, `routines`, `triggers`, `events`, Standard `true`) lässt Objektarten aus; Tabellen gehören immer dazu.

* Definitionen stammen aus `SHOW CREATE`. Selbstbezüge, die der Server in Sichten (und im Kopf von MariaDB-Triggern) schreibt, werden auf das
  Ziel umgeschrieben; Texte von Routinen, Triggerkörpern und Ereignissen bleiben unverändert, ausdrückliche Nennungen der Quelle darin
  erscheinen als Warnung. Der gespeicherte `sql_mode`, die Verbindungskollation und die Zeitzone von Ereignissen werden je Objekt gesetzt.
  Definer bleiben; fehlt dafür das Recht, scheitert nur dieses Objekt. Abhängige Sichten werden wiederholt, solange das Fortschritt bringt.
* Ereignisse der Kopie werden deaktiviert angelegt (zwischen Anlegen und Deaktivieren liegt ein kurzes Zeitfenster). Bei der Umbenennung
  werden zuvor aktive Ereignisse erst nach dem Löschen der Quelle aktiviert.
* Rechte (Benutzer-, Datenbank-, Tabellen-, Spaltenrechte) werden nicht kopiert; Rechte am alten Namen bleiben nach einer Umbenennung im Server.
* `resume=true` ergänzt eine vorhandene Zieldatenbank: Tabellen mit gleicher Struktur und gleicher Zeilenzahl werden übersprungen
  (`skip_complete`), leere gleicher Struktur gefüllt (`fill`), abweichende oder teilweise gefüllte blockieren den Plan. Sichten, Routinen,
  Trigger und Ereignisse gleichen Namens werden nicht inhaltlich verglichen und nicht verändert.
* **Umbenennen** (MySQL und MariaDB kennen kein `RENAME DATABASE`): Kopie und Verifikation wie oben, dann in `drop_source`: der Katalog der
  Quelle wird mit dem Plan verglichen (neue oder fehlende Objekte: `source_changed`, nichts wird gelöscht), `LOCK TABLES` (Quelle `WRITE`,
  Kopie `READ`), Zeilenzahlen und `CHECKSUM TABLE` aller Tabellen werden erneut verglichen (Abweichung: nichts wird gelöscht), `DROP TABLE`,
  `UNLOCK TABLES`, `DROP DATABASE`. Die Quelle wird nie gelöscht, solange ein Objekt fehlte, die Verifikation nicht bestanden ist oder die
  Prüfung unter der Sperre abweicht. Dazu merkt sich die Ausführung zu Beginn je Gruppe einen Hash der Definitionen der Quelle (Tabellenoptionen,
  Spalten, Indizes, Constraints, Fremdschlüssel, Routinen samt Parametern und Kommentaren, Trigger, Sichten, Ereignisse samt Kommentaren, der vollständige `SHOW CREATE TABLE`-Text je Tabelle ohne AUTO_INCREMENT-Zähler (damit Partitionen, CHECK-Ausdrücke, Indexrichtung und -sichtbarkeit), Standardzeichensatz und -kollation der Datenbank) und vergleicht ihn zusammen mit den Objektnamen
  (1) vor dem Löschen, (2) unter `LOCK TABLES` unmittelbar vor `DROP TABLE` und (3) nach dem Löschen der Tabellen unmittelbar vor `DROP DATABASE`
  (dort: nur Sichten, Routinen und Ereignisse dürfen noch vorhanden sein, mit unveränderter Definition). Eine Abweichung in (1) oder (2) lässt die
  Quelle unverändert (`partial`, `reason=source_changed`, `source_state=intact`, `verification.mismatches` mit `definition_changed` oder
  `objects_changed`). Eine Abweichung in (3) lässt die Datenbank samt dem Neuen bestehen, die Basistabellen sind dann schon gelöscht
  (`partial`, `source_state=partially_removed`, die Kopie ist die Referenz, kein `resume`). Nicht kopierbare Tabellenarten (zum Beispiel MariaDB-Sequenzen und systemversionierte Tabellen) und unlesbare
  Definitionen blockieren die Umbenennung (`blockers`), weil das Löschen sie vernichten würde. Fremdschlüssel anderer Datenbanken auf die
  Quelle blockieren sie ebenfalls (`dependencies` mit Wirkung `blocks`); beim Kopieren sind sie `info`. Verbleibendes Zeitfenster (ehrlich, nicht
  schließbar): Sichten, Routinen, Trigger, Ereignisse und neue Tabellen sind nicht gesperrt. Änderungen oder neue Objekte nach der jeweils letzten
  Prüfung (zwischen (2) und `DROP TABLE`, zwischen (3) und `DROP DATABASE`, Größenordnung Millisekunden) gehen mit der Datenbank verloren. Änderungen
  der Definition einer Tabelle erkennt der Hash nur bis (2). Das Warten auf `LOCK TABLES` blockiert bis zu 10 Sekunden auch Leser der Quelle
  (Sitzungslimit `lock_wait_timeout`); danach bleibt die Quelle bestehen (`partial`, `lock_timeout`). Ab dem Beginn der Löschphase löst sich
  die Ausführung vom Kontext des Aufrufers (eigenes Limit 10 Minuten): ein Abbruch durch den Aufrufer kann das Löschen nicht mehr
  zwischen `DROP TABLE` und `DROP DATABASE` unterbrechen; davor führt ein Abbruch zu `partial`/`canceled` mit unveränderter Quelle.

## PostgreSQL im Einzelnen

* **Schema kopieren:** eine `REPEATABLE READ`-Transaktion mit festem Snapshot. Sequenzen, Tabellen (`LIKE ... INCLUDING ALL`, Standardwerte und
  Eigentum der Sequenzen auf die Kopie umgebogen), Funktionen und Prozeduren (Kopf umgeschrieben), Daten (`OVERRIDING SYSTEM VALUE`),
  Sequenzzähler, Fremdschlüssel, Sichten (Abhängigkeitsreihenfolge) und Trigger. Die Verifikation (Objekte, Zeilenzahlen, Prüfsummen)
  läuft vor dem Commit; ein Fehler verwirft alles (`rejected`, `atomic=true`). Funktionskörper werden nicht umgeschrieben.
  Die Kopie gehört dem verbundenen Konto und vergibt keine zusätzlichen Rechte: Was die für dieses Konto eingerichteten
  `ALTER DEFAULT PRIVILEGES` an andere (auch `PUBLIC`) vergeben, wird am Ende derselben Transaktion entzogen, der Plan nennt die Konten.
  Hat vor dem Commit noch jemand außer dem Eigentümer Rechte an Schema oder Objekten (etwa weil die Standardrechte erst nach der
  Vorschau geändert wurden), wird die Kopie verworfen (`verification_failed`, Abweichung `schema`/`still_present`). Allen kopierten Funktionen und Prozeduren wird `EXECUTE` für
  `PUBLIC` entzogen; eine `SECURITY DEFINER`-Routine eines anderen Kontos blockiert den Plan; Sichten eines anderen Kontos werden mit
  `security_invoker` angelegt (vor PostgreSQL 15 blockiert der Plan), `security_invoker` und `security_barrier` bleiben erhalten. Nicht kopiert:
  Rechte, Eigentümer, Kommentare an Sichten und Funktionen, Regeln, Sicherheitsrichtlinien, Statistikobjekte. Benutzerdefinierte Typen
  blockieren den Plan. Tritt ein Abbruch vor dem Commit auf, ist das Ergebnis `outcome_unknown` (der Server verwirft die Transaktion, die
  Antwort kann es nicht bestätigen); in der Transaktion bereits ausgeführte Phasen zählen als `not_started`, weil nichts bestehen bleibt.
* Das Schema `public` wird nicht umbenannt (`blockers`); beim Kopieren warnt der Plan.
* **Schema umbenennen:** `ALTER SCHEMA ... RENAME TO` mit Prüfung in derselben Transaktion. Nicht nachgeführt werden Namen in Texten
  (Funktionskörper, dynamisches SQL, `search_path`-Einstellungen, Anwendungen).
* **Datenbank kopieren und umbenennen:** `CREATE DATABASE ... TEMPLATE` und `ALTER DATABASE ... RENAME TO` sind einzelne Anweisungen. Die
  Verbindung darf nicht auf der Quelle liegen und keine andere Sitzung darf sie benutzen (soweit für die Rolle sichtbar); es wird nicht
  gewartet und keine Sitzung beendet, der Plan meldet `blockers`. Die Vorlagenkopie übernimmt Rechte und Eigentümer; nur `content=structure_and_data`
  ist möglich. `include` ist nicht zulässig. Die Verifikation prüft den Katalog (neuer Name vorhanden, alter nach der Umbenennung weg).

## Bekannte Grenzen der Quellprüfung

Nicht verglichen wird der AUTO_INCREMENT-Zähler der Quelltabellen: Er bewegt sich durch rechtmäßige Inserts und Löschungen, und die Kopie setzt ihren Zähler beim Kopieren
(ein später in der Quelle vergrößerter Zähler geht beim Löschen verloren; Zeilen werden unter der Sperre über Zeilenzahl und Prüfsumme verglichen). Ebenso nicht
erfasst sind Rechte und alles, was `SHOW CREATE TABLE` und die genannten Katalogsichten nicht zeigen. Statistikläufe (`ANALYZE TABLE`), Einfügen und Löschen derselben Zeile
und Änderungen ohne Wirkung lösen keinen Alarm aus (Livetests).

## Grenzen

`timeout_ms`: Vorschau 0 bis 60 000 (0 bedeutet 30 000), Ausführung 0 bis 3 600 000 (0 bedeutet 600 000). Das Zeitlimit umfasst auch die
Neuberechnung des Plans. Die HTTP-Antwort entsteht erst am Ende; der Server verlängert dafür sein Schreibzeitlimit, einen Fortschrittsstrom
gibt es nicht (`estimate.time_risk` ist eine grobe Schätzung aus Katalogstatistiken, kein Versprechen). Bricht der Aufrufer die Verbindung
ab, endet der Lauf an der nächsten Stelle mit Teilzustand, den der Client nicht mehr erhält. Höchstens 2000 Objekte, 1000 Tabellen,
Plan 4 MiB, 100 Fehler, 100 Abweichungen, 100 Abhängigkeiten, 2000 aufgelistete Objekte. Namen: nicht leer, ohne NUL und Steuerzeichen, ohne
führende oder folgende Leerzeichen; MySQL/MariaDB höchstens 64 Zeichen ohne `/`, `\` und `.`; PostgreSQL 63 Byte; Systemdatenbanken,
Systemschemas (`pg_*`, `information_schema`) und `postgres`, `template0`, `template1` sind ausgeschlossen.

## Konventionen für Clients

Nach `completed`, `partial` und `outcome_unknown` die Aktion sperren und für jede weitere Ausführung eine neue Vorschau laden und neu
bestätigen lassen. Kein automatischer Retry; `resume=true` ist eine neue, ausdrücklich bestätigte Aktion. Die Prüfung `check-dbcopy-contract.py`
bindet v1 bis v25 per SHA-256, fordert strikte Schemas und prüft die Fixtures unter `fixtures/dbcopy/`; echte Serverantworten werden mit
`scripts/test-dbcopy.py` erzeugt und gegen dieselben Schemas validiert.

## Gründe und Invarianten

`reason` (Ergebnis, Phase, Fehler) ist ein Enum: `canceled`, `timeout`, `connection_error`, `verification_failed`, `verification_unavailable`,
`source_changed`, `blocked`, `objects_failed`, `copy_incomplete`, `permission_denied`, `object_exists`, `object_not_found`, `dependency_blocks`,
`lock_timeout`, `in_use`, `invalid_value`, `database_error`. Ein Go-Test gleicht das Enum mit den Gründen des Codes ab. Das Schema erzwingt:
`completed` verlangt `verification.state=passed`, leere `failures`, `can_resume=false`, `target_state` `complete` oder `renamed` und `source_state` `intact`
oder `removed`; `rejected`, `partial` und `outcome_unknown` tragen einen `reason`; `rejected` verlangt `source_state=intact` und `can_resume=false`;
`target_state=renamed` verlangt `database_rename` und `source_state=removed`. Die Fixtures mit Endung `.invalid.json` belegen jede dieser Regeln.
