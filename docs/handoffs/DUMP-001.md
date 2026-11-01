# Handoff DUMP-001: Sichten, Routinen, Trigger und Events im SQL-Dump

Stand: 01.11.2026. Branch `feat/dump-objects`, Basis `main` `5ee57fd`, WIP-Commit `dcbd407`, Abschlusscommit siehe `git log` des Branches.
Status: **Reviewkandidat, kein unabhängiger Review, nicht integriert.** Zentrale Status-/Planungsdateien wurden nicht geändert.

## Ergebnis

Der SQL-Dump kann optional Sichten, Routinen, Trigger und Events enthalten (`objects`, `definer=preserve` für MySQL/MariaDB).
Vertrag: [DUMP-OBJECTS-API](../../contracts/DUMP-OBJECTS-API.md), OpenAPI [api-v0.25.0.json](../../contracts/api-v0.25.0.json)
(SHA-256 `679081492db0a87879d0e2086d7d2ac31fe448c9fc122ebe3c7a452d2d9a1f10`), additiv und kumulativ auf 0.24, keine neuen Pfade;
die Optionen laufen über `POST /api/v21/export`, `GET /api/v21/capabilities` meldet zusätzlich `objects_contract_version`, `max_objects`, `max_object_bytes`.
Die Schemas `ExtendedExportRequest`, `ExtendedExportDriverCapabilities` und `ExtendedExportCapabilities` sind ausschließlich erweitert (Wächter erzwingt das).
Die Implementierung aus dem WIP-Commit wurde unverändert übernommen; der Round-Trip fand keinen Fehler im Produktcode.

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

## Offene Punkte

- **Kein unabhängiger Review**, kein Merge, kein Pin, keine Einbindung in die Weboberfläche (Web-Client kennt `objects` nicht; Pin-Bündel 7 und PARITAET/STATUS sind Sache des Leads).
- Der Vertrag trägt noch keine Freigabe. Die Zeile in `contracts/README.md` nennt ihn Reviewkandidat.
- **MySQL/MariaDB-Serverumfang** (`scope=server` mit `objects`) ist implementiert (je Datenbank `USE`), aber ohne eigenen Livetest; nur `scope=database` ist live bewiesen.
- **Nicht lokal ausführbar bzw. nicht geprüft:** andere Server-Hauptversionen (MySQL 9, MariaDB 11, PostgreSQL 16/17), Routinen mit Fremd-DEFINER und `preserve` auf einem Konto ohne `SET_USER_ID`, große Objektzahlen nahe 5000 und Definitionen nahe 4 MiB gegen echte Server (nur Limittests mit synthetischen Größen), PostgreSQL mit Erweiterungsobjekten über `CREATE EXTENSION` (werden bewusst ausgelassen), Cross-Dialekt-Restore (nicht Teil des Pakets).
- Bekannte Grenzen laut Vertrag: keine Snapshotzusage über Objekte bei MySQL/MariaDB, keine PostgreSQL-Eigentümer/Rechte/Regeln/Sequenzen/Typen, keine Aggregate; Sichten nur in gleichnamiger MySQL-Datenbank wiederherstellbar.
- Der Wächter `site/check.py` lief nicht getrennt; `scripts/check-docs.py` spiegelt ihn.

## Nächster Schritt

Unabhängiger Review (Vertrag, `export_objects.go`, Fehlerpfade, Rechteprüfung), danach Integration durch den Lead mit Eintrag in STATUS/ARBEITSPLAN/PARITAET und Webanbindung (Optionen im Exportdialog) in einem eigenen Paket.
