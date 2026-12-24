# Review DUMP-001: Sichten, Routinen, Trigger und Events im SQL-Dump

Stand: 01.11.2026. Unabhängiger Review (nicht der Autor) von Branch `feat/dump-objects` (WIP `dcbd407`, Abschluss `1d0354c`, Basis `main` `5ee57fd`).
Reviewbranch: `review/dump-objects`, eigener Worktree. Am Produktcode wurde nichts geändert.

## Freigabeempfehlung

**Nachbessern (kleine Auflage), danach freigeben.** Der Code ist insgesamt sorgfältig: Quoting, DELIMITER-Wahl, Fehlerpfade und
Rückwärtskompatibilität halten der Prüfung stand, alle Läufe sind grün. Es gibt keinen Blocker. Ein Befund (W-1) ist ein stiller
Wiederherstellungsfehler bei Sichten und sollte vor der Vertragsfreigabe behoben werden; er ist klein und lokal. Die übrigen Befunde
sind Hinweise, die zum Teil in den Vertragstext gehören.

## Eigene Läufe

| Befehl | Ergebnis |
| --- | --- |
| `go vet ./...` | ohne Ausgabe |
| `go test -count=1 ./...` | alle Pakete ok (database 42 s, httpapi 10 s) |
| `check-dump-objects-contract.py`, `check-extended-export-contract.py`, `check-config-store-contract.py`, `check-reasons-contract.py`, `check-export-contract.py` | alle bestanden |
| `python3 scripts/check-docs.py` | 1484 Dateien, 0 Fehler (Handoff nennt 1485, bedeutungslos) |
| `scripts/test-dump-objects.py` aus einer Kopie außerhalb der Dokumente-Ordner | `DUMP-001 live proof passed` (MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6, Clientrestore je 16 Katalogzeilen gleich), Wegwerfcontainer entfernt |
| SHA-256 `api-v0.25.0.json` | stimmt mit Handoff und `contracts/README.md` überein |
| Strukturdiff v0.24 zu v0.25 | rein additiv: `objects`, `definer` plus `preserve`, drei Fähigkeitsfelder; Pflichtfelder der Antwort erweitert, keine Pfade, keine Entfernungen |
| Eigene Livesonden (Kopie außerhalb der Dokumente-Ordner, Wegwerfcontainer) | siehe Befunde; zusätzlich positiv: MySQL `scope=server` mit `objects` und `drop` (zwei Datenbanken, `USE`, Wiederherstellung ergibt Sichten, Trigger und Routinen vollständig) |

Port 4179 und fremde Container wurden nicht berührt.

## Befunde

### Blocker

Keine.

### Wichtig

**W-1: Sichten erben `sql_mode` des zuletzt geschriebenen Objekts (stille Verfälschung bei MySQL/MariaDB).**
`internal/database/export_objects.go:968-999` (`writeMySQLObject`): Für Sichten wird keine `sql_mode`-Zeile geschrieben (Zeile 978 nur für Nicht-Sichten),
die Reihenfolge ist aber Routinen, dann Sichten (Zeilen 234-254). Die erste Sicht läuft daher unter dem `sql_mode` der letzten Routine, nicht unter dem
des Restore-Clients. Zeichenfolgenliterale in `SHOW CREATE VIEW` sind mit Backslash-Escapes geschrieben; unter `NO_BACKSLASH_ESCAPES` werden sie anders gelesen.
Reproduktion (MySQL 8.4 und MariaDB 12.3, Sonde in Kopie): Prozedur unter `sql_mode='NO_BACKSLASH_ESCAPES'` anlegen, Sicht `SELECT 'a\\b' AS x`
(Wert `a\b`), Dump mit `objects=[views,routines]`, in gleichnamige Datenbank wiederherstellen. Der Dump enthält
`SET SESSION sql_mode='NO_BACKSLASH_ESCAPES';` vor der Prozedur und danach `CREATE ... VIEW v1 AS select 'a\\b' AS x;` ohne neue Modezeile; die wiederhergestellte
Sicht liefert `a\\b` (zwei Backslashes). Kein Fehler, kein Hinweis, der Katalogvergleich des Autors hat das nicht gefangen, weil dessen Fixture kein solches Literal hat.
Behebung: vor jeder Sicht `SET SESSION sql_mode=''` (oder den gespeicherten Ausgangsmodus) schreiben; Livetest mit Backslash-Literal nach einer Routine mit abweichendem Modus ergänzen.
Zweite Wirkung derselben Ursache: Läuft der Restore-Client selbst mit `NO_BACKSLASH_ESCAPES`, ist die erste Sicht ebenfalls betroffen, wenn keine Routine vorausgeht; die Zeile würde beides lösen.

### Hinweis

**H-1: MariaDB-Aggregatfunktionen brechen den ganzen Export ab, der Vertrag nennt nur PostgreSQL.**
`internal/database/export_objects.go:546` (`default` in `mysqlRewriteCreate`) kennt `CREATE ... AGGREGATE FUNCTION` nicht. Reproduktion (MariaDB 12.3):
`CREATE AGGREGATE FUNCTION agg1(x INT) RETURNS INT DETERMINISTIC BEGIN DECLARE n INT DEFAULT 0; DECLARE CONTINUE HANDLER FOR NOT FOUND RETURN n; LOOP FETCH GROUP NEXT ROW; SET n = n + x; END LOOP; END`,
Export mit `routines` ergibt `unsupported_export` (Objektdefinition hat ein unerwartetes Format). Das Verhalten ist ehrlich (Abbruch ohne Marke), aber `contracts/DUMP-OBJECTS-API.md` Zeile 29 und das Handoff
(Grenze „keine Aggregate“) sollten MariaDB-Aggregate ausdrücklich nennen; die Meldung ist für den Anwender nicht erkennbar.

**H-2: Vertragsbehauptung „Alle Namen sind vollqualifiziert“ gilt für PostgreSQL-Routinenkörper nicht.**
`contracts/DUMP-OBJECTS-API.md:53`, Code `export_objects.go:760-765`: `pg_get_functiondef` liefert den Körper wie geschrieben; unqualifizierte Tabellennamen in SQL-Funktionen
(z. B. `SELECT count(*) FROM plain` in einer Funktion im Schema `app`) hängen beim Ausführen vom `search_path` ab. Sichten und Trigger sind qualifiziert (Quelle `search_path=pg_catalog`), Körper nicht.
Satz auf Köpfe/Signaturen einschränken. Verwandt: Funktionen in Sprache `c` oder `internal` werden mitexportiert und können auf dem Ziel scheitern (Bibliothek fehlt).
Nur aus dem Code und der Dokumentation der Katalogfunktionen abgeleitet, nicht live reproduziert.

**H-3: Events werden aktiv wiederhergestellt, Zeitzone `SYSTEM` ist hostabhängig.**
`export_objects.go:987-989`. Reproduktion (MySQL 8.4, MariaDB 12.3): `CREATE EVENT ev1 ON SCHEDULE EVERY 1 DAY DO SELECT 1`; der Dump enthält `SET time_zone='SYSTEM';`
und `STARTS '<lokale Zeit>' ... ENABLE`. Beim Restore auf einem Host mit anderer Systemzeitzone verschiebt sich der Plan, und der Event läuft auf dem Ziel sofort wieder
(z. B. Staging-Kopie mit Produktionsjobs). In den Vertrag aufnehmen; Option „Events deaktiviert“ wäre Folgepaket.

**H-4: `IF NOT EXISTS` für Routinen, Trigger und Events setzt neue Serverversionen voraus.**
`internal/core/export_extended.go:135`, `export_objects.go:520-523`. Die Syntax kennen MySQL erst ab 8.0.29 (Routinen, Trigger) und MariaDB nur in neueren Linien; MySQL 5.7 und 8.0 vor 8.0.29
scheitern erst beim Restore. Die Fähigkeitsantwort ist nicht versionsabhängig. Im Vertrag nennen; Handoff nennt andere Hauptversionen als ungeprüft, aber nicht diesen Punkt.

**H-5: Ein Kommentar in einer Routine, der mit „delimiter“ beginnt, bricht den Export ab.**
`export_objects.go:584-588`: jede Zeile, die (nach Leerraum) mit `delimiter` beginnt, führt zu `unsupported_export`, auch innerhalb eines Blockkommentars. Sicherer Fehlpfad, aber hart; im Vertrag erwähnen.

**H-6: Rechteprüfung ist bewusst konservativ und kann zu Unrecht ablehnen.**
`export_objects.go:168-225`: Grantee wird per `SUBSTRING_INDEX(CURRENT_USER(),'@',1)` gebildet (Benutzernamen mit `@` oder `'` passen nicht), Tabellen- und Rollenrechte werden nicht berücksichtigt.
Folge ist ein falscher `export_object_privilege`, nie ein stiller Verlust. Im Vertrag als Einschränkung vermerken.

**H-7: Nicht dokumentierte Grenzen und späte Größenprüfung.**
`export_objects.go:297-302`: Sichttexte werden für die Abhängigkeitsordnung gesammelt, Summe über 64 MiB bricht mit `export_object_limit` ab (im Vertrag nur 5000/4 MiB genannt).
Die 4-MiB-Grenze wird nach dem Lesen der Zeile bzw. der Definition geprüft (Zeilen 297 und 495), nicht davor; der Speicherbedarf ist durch die Serverdefinition begrenzt, nicht durch 4 MiB.
Abhängigkeitsordnung der MySQL-Sichten berücksichtigt nur Verweise in derselben Datenbank. Änderungen am Text eines Objekts mit gleichem Namen während des Exports (MySQL, ohne Snapshot)
erkennt `objectNamesEqual` nicht; vom Vertrag als Best-Effort angekündigt.

**H-8: Neue öffentliche Fehlercodes sind nicht maschinenlesbar im OpenAPI-Vertrag.**
`contracts/api-v0.25.0.json` enthält keinen der Codes `export_object_*`, `export_objects_changed`; sie stehen nur in `DUMP-OBJECTS-API.md`. Prüfwächter und Fixtures können sie nicht erzwingen.
Zusätzlich sind die neuen Pflichtfelder der Fähigkeitsantwort für strikte Altclients (v0.24-Schema) ein Bruch beim Validieren der Antwort; für lenient Clients unkritisch.

**H-9: Handoff, Ehrlichkeit.**
Das Handoff ist insgesamt ehrlich und vollständig in den offenen Punkten (kein Review, Server-Umfang ohne eigenen Livetest, andere Hauptversionen, Grenzen). Nicht genannt waren W-1, H-1 und H-3.
Die Aussage, `scope=server` sei „ohne eigenen Livetest“, ist zutreffend; die eigene Sonde dieses Reviews hat den Umfang bestätigt (siehe Läufe), ein dauerhafter Test steht weiter aus.
Der Handoff-Satz „der Round-Trip fand keinen Fehler im Produktcode“ gilt für die gewählte Fixture, nicht allgemein (W-1).

## Positiv geprüft (ohne Befund)

- Quoting: `SHOW CREATE` und DROPs nutzen `quoteIdentifier` (Backtick-Verdopplung), PostgreSQL nutzt Parameter bzw. `dbplan.QualifiedName`; SQLite nutzt Parameter; Kommentare gehen durch `safeExportComment`; Sitzungswerte (`sql_mode`, Zeichensatz, Zeitzone) sind per Regex begrenzt.
- DEFINER: `omit` entfernt nur das geprüfte Präfix (`DEFINER=` mit Backtick-/Anführungszeichen-Scan inkl. Rollen ohne Host), der Körper wird nie umgeschrieben; `preserve` nur für MySQL/MariaDB und nur mit `objects`, mit Warnkommentar.
- DELIMITER: Zeichenfolge kommt in der Definition nicht vor, steht in eigener Zeile; Zeichenfolgen mit `DELIMITER`-Zeilen werden abgewiesen; Clientrestore der drei Systeme bestätigt.
- Fehlerpfade: Abbruch ohne Abschlussmarke, Treiberfehler werden verborgen (`objectFailure`), Abbruch per Kontext wird je Objekt geprüft, Rechte vor dem ersten Ausgabebyte.
- Rückwärtskompatibilität: v11-Route weist `objects` ab (Test), Bytes des bisherigen Exports unverändert (bestehende Tests grün), `X-Export-Snapshot` ändert sich nur bei MySQL mit `objects`.
- Wächter und Kette: Pin für v24 ergänzt, `EXTENDED` auf genau drei Schemas begrenzt, Fähigkeitsfixture wird gegen die echte Antwort geprüft.

## Nicht geprüft

Andere Serverhauptversionen, Fremd-DEFINER mit `preserve` ohne `SET_USER_ID`, Objektzahlen nahe 5000 und Definitionen nahe 4 MiB gegen echte Server, `site/check.py` getrennt (nur `check-docs.py`), Cross-Dialekt-Restore.
PostgreSQL mit partitionierten oder vererbten Tabellen wird vom bestehenden Export ohnehin abgewiesen; Partitionstrigger sind damit nicht erreichbar.
