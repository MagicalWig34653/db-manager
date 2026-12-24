# Handoff DUMP-001: Sichten, Routinen, Trigger und Events im SQL-Dump

Stand: 01.11.2026 (nach Review nachgebessert). Branch `feat/dump-objects`, Basis `main` `5ee57fd`, WIP-Commit `dcbd407`, Abschlusscommit siehe `git log` des Branches.
Status: **Reviewkandidat, kein unabhängiger Review, nicht integriert.** Zentrale Status-/Planungsdateien wurden nicht geändert.

## Änderung bei der Integration (24.12.2026)

`GET /api/v21/capabilities` bleibt unverändert: Die ausgelieferte Weboberfläche prüft die Antwort streng, die neuen Felder
hätten den Export-Dialog blockiert. Die Objektfähigkeiten liefert `GET /api/v25/capabilities`
(Schemas `ObjectExportCapabilities`, `ObjectExportDriverCapabilities`). Abweichende Angaben weiter unten sind überholt.
Neuer SHA-256 steht in `contracts/README.md`.

## Ergebnis

Der SQL-Dump kann optional Sichten, Routinen, Trigger und Events enthalten (`objects`, `definer=preserve` für MySQL/MariaDB).
Vertrag: [DUMP-OBJECTS-API](../../contracts/DUMP-OBJECTS-API.md), OpenAPI [api-v0.25.0.json](../../contracts/api-v0.25.0.json)
(SHA-256 `7d104dae5c5739808971c477c6f42dc5d111532b8c85f0aad15a3ef760554ded`), additiv und kumulativ auf 0.24, keine neuen Pfade;
die Optionen laufen über `POST /api/v21/export`, `GET /api/v21/capabilities` meldet zusätzlich `objects_contract_version`, `max_objects`, `max_object_bytes`.
Die Schemas `ExtendedExportRequest`, `ExtendedExportDriverCapabilities` und `ExtendedExportCapabilities` sind ausschließlich erweitert (Wächter erzwingt das).
Die Implementierung stammt aus dem WIP-Commit. Der ursprüngliche Round-Trip fand mit seiner Fixture keinen Fehler; der unabhängige Review fand danach W-1 (siehe Nachbesserung).

## Dateien

- Implementierung (aus WIP): `internal/database/export_objects.go`, `internal/database/export.go`, `internal/core/export.go`, `internal/core/export_extended.go`, `internal/httpapi/export.go`, `internal/httpapi/export_extended.go`.
- Tests (aus WIP): `internal/database/export_objects_test.go`, `internal/database/export_objects_live_test.go`; neu: `TestExtendedExportCapabilitiesMatchContractFixture` in `internal/httpapi/export_extended_test.go`.
- Vertrag (neu): `contracts/api-v0.25.0.json`, `contracts/DUMP-OBJECTS-API.md`, `contracts/fixtures/dump-objects/` (19 Fixtures: gültige und ungültige Optionskombinationen, echte Fähigkeitsantwort), Zeile 0.25.0 in `contracts/README.md`, Hinweis in `contracts/EXTENDED-EXPORT-API.md`.
- Wächter: `scripts/check-dump-objects-contract.py` (neu), `scripts/contract_chain.py` (Pin für v24, Erweiterungsliste für v25).
- Livenachweis: `scripts/test-dump-objects.py` (WIP; hier Diff-Ausgabe bei Abweichung und `--comments` für den mysql-/mariadb-Client ergänzt).

## Prüfungen (01.11.2026, lokal)

| Befehl | Ergebnis |
| --- | --- |
| `go vet ./...` und `go test -count=1 ./...` im Worktree | ohne Fehler |
| `python3 scripts/check-dump-objects-contract.py` | bestanden (v1 bis v24 als Bytes, kumulativ v25, 19 Fixtures) |
| `check-extended-export-contract.py`, `check-config-store-contract.py`, `check-reasons-contract.py`, `check-export-contract.py` | bestanden |
| `python3 scripts/check-docs.py` | 1485 Dateien geprüft, 0 Fehler |
| `python3 scripts/test-dump-objects.py` aus einer Kopie außerhalb von Documents (Go-Tests mit `-race`, dann je System ein Wegwerfcontainer, serielle Läufe) | `DUMP-001 live proof passed`, Container danach entfernt |

Round-Trip-Beweis je System (Dump, Wiederherstellung, Katalogvergleich):

- **SQLite** (im Prozess, `TestSQLiteExportObjectsRoundTrip`): Sichten und Trigger mit feindlichen Namen und Texten, Katalog und Verhalten gleich.
- **MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6** (`TestLiveExportObjects`, `...Failures`, `...CatalogDump`): Dump, Wiederherstellung mit dem Projekt-Splitter, Katalogvergleich, DROP-Variante und Wiederholung mit `if_not_exists`, Fehlerfälle (kein Abschluss, Limits, Rechte).
- **Zweiter, unabhängiger Weg:** derselbe Dump wird mit dem Kommandozeilenclient der Engine (`mysql`, `mariadb`, `psql`) in die gelöschte und neu angelegte Datenbank eingespielt und der Katalog (16 Zeilen je System, Hashes der Routinen-, Trigger- und Eventkörper) mit eigenen Abfragen verglichen: gleich auf allen drei Servern, auch nach der DROP-Variante. Das beweist insbesondere die `DELIMITER`-Blöcke.

Befund beim Beweis: Der MariaDB-Client entfernt standardmäßig Kommentare aus Routinenkörpern (Hash wich ab). Das war ein Clienteffekt, kein Dumpfehler; das Script ruft den Client jetzt mit `--comments` auf. Wer Dumps mit dem mysql-/mariadb-Client einspielt, braucht `--comments`, sonst gehen Kommentare in Routinen verloren.

## Nachbesserung nach dem Review (Datei `docs/handoffs/DUMP-001-review.md` auf Branch `review/dump-objects`)

- **W-1 behoben:** Sichten erbten bei MySQL/MariaDB das `sql_mode` der zuletzt geschriebenen Routine (Backslash-Literal unter `NO_BACKSLASH_ESCAPES` wurde still verfälscht). `writeMySQLObject` schreibt jetzt vor jedem Objekt ein `SET SESSION sql_mode`, für Sichten leer. Regressionsprüfung: Fixture mit letzter Prozedur `zz_nbe_p` unter `NO_BACKSLASH_ESCAPES` und Sicht `bs_view` mit Literal `a\b`; der Katalogvergleich ist ohne Fix rot (geprüft) und mit Fix auf MySQL und MariaDB grün.
- **H-1:** MariaDB-Aggregatfunktionen werden nicht unterstützt (Abbruch mit `unsupported_export`); im Vertrag ehrlich dokumentiert.
- **H-3:** Events werden aktiv wiederhergestellt, Zeitzone `SYSTEM` ist hostabhängig; im Vertrag dokumentiert.
- **H-5:** Eine Routinenzeile, die mit `delimiter` beginnt, bricht den Export ab; im Vertrag dokumentiert.
- **H-8:** Fehlercodes stehen jetzt maschinenlesbar im Schema `ExportObjectErrorCode` (Wächter gleicht mit den Go-Quellen ab); neue Pflichtfelder der Fähigkeitsantwort sind im Vertrag und im Beschreibungstext vermerkt. Neuer SHA-256 siehe oben und `contracts/README.md`.
- **Als bekannte Einschränkungen ohne Code dokumentiert:** H-2 (PostgreSQL-Routinenkörper nicht qualifiziert, Sprachen `c`/`internal`), H-4 (`IF NOT EXISTS` braucht neue Serverversionen), H-6 (konservative Rechteprüfung), H-7 (64-MiB-Sichtsumme, späte 4-MiB-Prüfung, nur Verweise derselben Datenbank). H-9: dieses Handoff ist angepasst.
- `scope=server` mit `objects` wurde vom Review live gesondert bestätigt, ein dauerhafter Test fehlt weiter.

## Offene Punkte

- Der unabhängige Review liegt vor (Empfehlung: nachbessern, dann freigeben); die Nachbesserung ist nicht erneut geprüft. Kein Merge, kein Pin, keine Einbindung in die Weboberfläche (Web-Client kennt `objects` nicht; Pin-Bündel 7 und PARITAET/STATUS sind Sache des Leads).
- Der Vertrag trägt noch keine Freigabe. Die Zeile in `contracts/README.md` nennt ihn Reviewkandidat.
- **MySQL/MariaDB-Serverumfang** (`scope=server` mit `objects`) ist implementiert (je Datenbank `USE`), aber ohne eigenen Livetest; nur `scope=database` ist live bewiesen.
- **Nicht lokal ausführbar bzw. nicht geprüft:** andere Server-Hauptversionen (MySQL 9, MariaDB 11, PostgreSQL 16/17), Routinen mit Fremd-DEFINER und `preserve` auf einem Konto ohne `SET_USER_ID`, große Objektzahlen nahe 5000 und Definitionen nahe 4 MiB gegen echte Server (nur Limittests mit synthetischen Größen), PostgreSQL mit Erweiterungsobjekten über `CREATE EXTENSION` (werden bewusst ausgelassen), Cross-Dialekt-Restore (nicht Teil des Pakets).
- Bekannte Grenzen laut Vertrag: keine Snapshotzusage über Objekte bei MySQL/MariaDB, keine PostgreSQL-Eigentümer/Rechte/Regeln/Sequenzen/Typen, keine Aggregate; Sichten nur in gleichnamiger MySQL-Datenbank wiederherstellbar.
- Der Wächter `site/check.py` lief nicht getrennt; `scripts/check-docs.py` spiegelt ihn.

## Nächster Schritt

Unabhängiger Review (Vertrag, `export_objects.go`, Fehlerpfade, Rechteprüfung), danach Integration durch den Lead mit Eintrag in STATUS/ARBEITSPLAN/PARITAET und Webanbindung (Optionen im Exportdialog) in einem eigenen Paket.
