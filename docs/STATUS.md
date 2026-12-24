# Tatsächlicher Projektstand

## DUMP-001 und OBJ-004 integriert (24.12.2026)

SQL-Dump mit Sichten, Routinen, Triggern und Events (API 0.25, `objects`) sowie Datenbank kopieren/umbenennen
(API 0.26) sind im Backend. Beide Livenachweise laufen in der CI (`extended-export.yml`, `dbcopy.yml`).
**Offen:** Die Weboberfläche bietet beide Funktionen noch nicht an; Pin-Bündel 7 und W-P22 stehen aus.

## Engine-Fixtures in geteilter Docker-VM stabil (04.12.2026)

`scripts/test-engine.py` brach in der Validierung von `962168f` ab: Die MySQL-Fixture wurde vom OOM-Killer beendet
(exit 137, OOMKilled=true). Ursache war die Umgebung: In der Colima-VM (4 GiB) belegten Datenbank-Container anderer
Projekte rund 2,9 GiB, und die vier Fixture-Server liefen mit den Standardwerten der Images, ohne Speichergrenze.
Seit PR #6 (`1561fca`) laufen sie sparsam: MySQL ohne Performance-Schema und mit 64-MiB-Puffern, harte Grenze je
Container (zusammen 1408 MiB). Der Lauf startet erst bei 768 MiB freiem Speicher im Docker-Host und hält mit einer
Sperrdatei höchstens einen Fixture-Satz je Rechner. Am Ende meldet er je Fixture Spitze, Prozessspeicher und OOM-Kills.
Geprüft: Unit-Test `scripts/test-engine-memory.py` (vor dem Fix rot), CI grün. In der CI lief `./internal/database` mit
den neuen Fixtures 378 s und 484 s ohne OOM-Kill (Prozessspeicher am Ende: MySQL 266 MiB, MariaDB 193 MiB).
Ein lokaler Lauf in der Colima-VM ist eingereiht, aber wegen der vollen Rechner-Warteschlange (sparsam) noch nicht
gelaufen.

Nachtrag 05.12.2026: Die Validierung von `2855f1b` war nur teilweise grün (179 von 804 Tests übersprungen). Die
übersprungenen Tests sind die Live-Tests, die eine Wegwerf-Datenbank brauchen; der Standardbefehl `go test -v ./...`
startet keine. Sie laufen nur über die Paketskripte `scripts/test-*.py` (im Orchestrator `testbefehl_db`). Damit diese
in der geteilten Colima-VM nicht wie `test-engine.py` vom OOM-Killer getroffen werden, startet jetzt auch
`scripts/dbfix.py` alle Fixtures sparsam mit harter Speichergrenze, wartet auf freien VM-Speicher, nutzt dieselbe
Sperrdatei wie `test-engine.py` (prozessintern wiedereintrittsfähig) und meldet am Ende den Speicher je Fixture.
Geprüft: `scripts/test-engine-memory.py` (vor dem Fix rot).

Die Validierung von `0eb0aea` war erneut nur teilweise grün (179 von 804 übersprungen), weil sie weiter
`go test -v ./...` ohne Datenbank ausführt. Neu ist `scripts/test-go-live.py`: Es führt genau diese Suite einmal mit
allen Wegwerf-Datenbanken aus (eigene MariaDB als Zustandsdatenbank) und schlägt bei 20 % oder mehr übersprungenen
Tests fehl; CI-Workflow `go-live.yml`. Als Testbefehl der Validierung eingetragen, laufen die Live-Tests dort wirklich.

## Einmal-Plan-Ledger persistent und instanzübergreifend (03.12.2026)

Bestätigte CSV-Import- und Kopierpläne bleiben nach Neustart und auf anderen Instanzen verbraucht
([ADR-0009](decisions/ADR-0009-einmal-plan-ledger.md), [Handoff](handoffs/PLAN-LEDGER.md)). Ohne Serverzustand:
`DBM_DATA_DIR/.plan-ledger.sqlite`; mit Serverzustand: MariaDB-Tabelle `plan_ledger` (Migration 3, `state-migrate` nötig).
Nicht erreichbarer Ledger: Ausführung wird abgelehnt. Geprüft: `go test -race ./...`, Live-Tests gegen MariaDB
(`scripts/test-config-store.py`), Zwei-Prozess-Test und HTTP-Test über zwei Instanzen und Neustart. Kein unabhängiges Review.

## Swift-Treiberspike: swift-nio-ssl 2.37.8 (27.11.2026)

`spikes/drivers/swift/Package.resolved` pinnt swift-nio-ssl auf `2.37.8` (vorher `2.37.5`); der vendorte
BoringSSL-Stand ist `8eb25be6` (Apache-2.0, vorher `817ab07e` mit OpenSSL-/ISC-Lizenzmix), es änderte sich nur
dieser Pin. Die Lizenz- und Notice-Originaltexte liegen unverändert in `spikes/drivers/swift/licenses/` samt
Erläuterung des veralteten „ISC and OpenSSL“-Verweises der Upstream-NOTICE
([THIRD-PARTY-NOTICES](../spikes/drivers/swift/licenses/THIRD-PARTY-NOTICES.md)); `scripts/check-swift-spike-notices.py`
prüft Pin, Prüfsummen und dass das Go-Image keinen Spike enthält. Lokal geprüft: `go test ./...`, Lockfile
reproduzierbar (`swift package resolve --force-resolved-versions` ohne Änderung), `swift build -c release` und
SQLite-Lauf des Spikes; Live-Datenbanklauf des Spikes (`SPIKE_LIVE=1`) nicht ausgeführt.

## Review-Reparaturen 17.11.2026

Auf Branch `codex/review-fixes` sind drei hohe/mittlere und ein kleiner niedriger
Reviewbefund am Code bestätigt und jeweils nach neu geschriebenem Regressionstest
behoben: PostgreSQL-REVOKE, SASLprep, MySQL-/MariaDB-Routinenrechte bei
Wiederherstellung und SQLite-Importstatus. Vier getrennte deutsche Fix-Commits;
Details und exakte Aufruferbefehle im [Fixbericht](../BERICHT-FIXES.md).
Dies ist kein geprüfter Main-/Releasezustand. Auf Nutzeranweisung keine Builds,
Tests, Docker- oder Netzaufrufe ausgeführt; Laufzeitabnahme durch den Aufrufer offen.
Paket und Dateibesitz: [Review-Reparaturen](handoffs/REVIEW-FIXES.md).

Nachtrag: Der Aufrufer meldet Fixture-Abnahme mit einem Restfehler bei führenden
Nullen in PostgreSQL-Routinen-OIDs. Plan, GRANT-Nachprüfung und REVOKE-Vergleich
verwenden jetzt dieselbe dezimale Kanonisierung; Regressionen erweitert.
Nachbesserung nur statisch geprüft, erneute Laufzeitabnahme offen. Details im Fixbericht.

Stand: 31.10.2026, Sitzungsabschluss nach Bündel 6 (Backend-`main` `93e0bc1`, Web-`main` `3e422dd`); Einzelheiten und Fortsetzung in [SESSION-2026-10-31](handoffs/SESSION-2026-10-31.md). Die Tabellen und Listen darunter stammen teils noch vom 27.10.2026 (Bündel 5) und sind dort markiert. Die PWA-Paritätslinie
(Nutzerfreigabe 24.10.2026, [PWA-PLAN](PWA-PLAN.md)) hat die Wellen 1 bis 4 und vier Pakete der Welle 5 umgesetzt; siehe
[PWA-Linie](#pwa-paritatslinie-stand-27102026) und die [ehrliche Liste offener Punkte](#offene-punkte-ehrliche-liste-stand-27102026).
Die Abschnitte „Veröffentlichte Hauptstände“ (Zeile Apple), „Abgenommene Inkremente“ und alles unter „Aktuelle Reviewkandidaten“ bis
„B4a-/F5b-/W1-Releasecheckpoint“ sind **historische Stände vom 23.10.2026** und wurden hier nicht neu geprüft; das gilt auch für die
Aussagen zu Pages-Live-Veröffentlichung und TestFlight-Verarbeitung. Dies ist keine Behauptung vollständig umgesetzter Produktparität.
Docker Compose und Docker Swarm bleiben verbindliche Betriebsziele (ADR-0003).

## Veröffentlichte Hauptstände

| Repository | Geprüfter Hauptstand | Tatsächlicher Umfang |
| --- | --- | --- |
| [db-manager](https://github.com/MagicalWig34653/db-manager) | `main` `93e0bc1` (Stand 31.10.2026: Bündel 6, API bis 0.24, Pages-Fix; CI auf diesem Stand grün; Tabelle unten beschreibt den Umfang bis 0.23 vom 27.10.) | Go mit SQLite/MySQL/MariaDB/PostgreSQL und API 0.1 bis 0.23 (Tabellen, Einzelzeilen, Struktur, Objekt- und Spaltenoperationen, Indizes, Wartung, Export/Dump, SQL-Stapel, Suche/Ersetzen, Konten, Programmobjekte, Import, Mehrzeilenaktionen, lesende Serververwaltung/Monitor, Exportformate, Partitionen). Eingebettet ist die PWA aus Web-`main` `4b24e53` (Bündel 5: 50 Dateien, Precache 4,32 MiB, Grenzen 8 MiB und 64 Chunks eingehalten). Der Pin-Merge wurde lokal geprüft (siehe [PIN-BUNDLE-5](handoffs/PIN-BUNDLE-5.md)); die GitHub-Actions-Läufe für `84a5e2e` wurden in dieser Nachführung nicht abgefragt. |
| [db-manager-web](https://github.com/MagicalWig34653/db-manager-web) | `main` `3e422dd` (31.10.2026: zusätzlich CodeMirror-Editor und Konfigurationsspeicher-Oberfläche) | Svelte-PWA mit Shell/Routing, Tabelle anlegen, Katalog/Übersicht, Objekt- und Spaltenoperationen, Indizes, Wartung, Export (lokal und serverseitig inkl. SQL-Dump), SQL-Stapel/Editor mit lokalem Verlauf, Suche/Ersetzen, Konten, Programme, Import, Mehrzeilenaktionen, Serveradministration und Überwachung (lesend), erweiterte Exportformate, Partitionen, Themen und Deutsch/Englisch. Letzter dokumentierter Prüfstand ([WEB-WAVE2-FIXES](https://github.com/MagicalWig34653/db-manager-web/blob/4b24e53/docs/handoffs/WEB-WAVE2-FIXES.md)): 970 Vitest-Tests, 118 Playwright-Specs, CSP 2, PWA 6. |
| [db-manager-apple](https://github.com/MagicalWig34653/db-manager-apple) | `359666f` (Stand 23.10.2026, hier nicht neu geprüft) | Eigenständige SwiftUI-App mit SQLite/PostgreSQL ohne Go, isolierter Vault-Core und geprüfte TestFlight-/Iconvorbereitung. Bundle-IDde.linolaske.dbmanager,0.1.0Build1; signierte Exporte privat gesichert. Kein produktiver Anchor/App-Geheimnisspeicher. Erstupload wird separat vom Delivery-Agent nachgewiesen. |

Branch-/Handoffstände sind von Integration und Veröffentlichung getrennt. Eine grüne
CI ersetzt keine unabhängige Abnahme oder einen tatsächlichen Geräte-/Uploadnachweis.

## PWA-Paritätslinie (Stand 27.10.2026)

Auftrag: alle phpMyAdmin-Funktionen in der PWA verfügbar machen ([ARBEITSPLAN](ARBEITSPLAN.md#prio-pwa-paritat-nutzerfreigabe-24102026)).
Umgesetzt und gemergt sind Backend und Weboberfläche der Pakete W-P01 bis W-P19 (ohne die schreibenden Teile von W-P17) sowie
W-P26 (Web), W-P27, W-P28 und W-P29; Paketliste, Vertragsnummern und Review je Paket in [PWA-PLAN](PWA-PLAN.md#paketstatus-stand-27102026),
abgedeckte Feature-IDs in [PARITAET](PARITAET.md#teilnachweise-der-pwa-linie-wellen-1-bis-4-stand-27102026).

| Welle | Backend (API) | Unabhängige Reviews | Web-Pin |
| --- | --- | --- | --- |
| 1 | 0.7 (W-P06), Registry/Harness, Build-Lock | W-P01, W-P03, W-P04, W-P06 (Backend, Web) | Bündel 1 (abgelehnt), Bündel 2 (`48c2f67`, [Review](handoffs/PIN-BUNDLE-2-review.md)) |
| 2 | 0.8 bis 0.12 ([Integration](handoffs/WAVE2-INTEGRATION.md)) | W-P07, W-P08, W-P10, W-P11, W-P15 mit Nachprüfungen: Freigaben | Bündel 3 (`c14271e`, [Review](handoffs/PIN-BUNDLE-3-review.md)) |
| 3 | 0.13 bis 0.16 ([Integration](handoffs/WAVE3-INTEGRATION.md)) | W-P09, W-P14, W-P18, W-P19 und [Re-Review](handoffs/WAVE3-REREVIEW.md): Freigabe mit Auflagen, keine Blocker | Bündel 4 (`f830326`, [Review](handoffs/PIN-BUNDLE-4-review.md): Freigabe) |
| 4 | 0.17 bis 0.23 ([Integration](handoffs/WAVE4-INTEGRATION.md)) | [Review A](handoffs/WAVE4-REVIEW-A.md), [Review B](handoffs/WAVE4-REVIEW-B.md), [Re-Review](handoffs/WAVE4-REREVIEW.md): **nicht freigegeben (B1)** | Bündel 5 (`4b24e53`, [Pin](handoffs/PIN-BUNDLE-5.md); Review `bd7e97f`: Freigabe mit drei Auflagen, kein Pin-Blocker; Auflagen vom Autor nachgezogen, ohne erneutes Review) |

Web-Wellen: Die erste Webwelle (W-P09/10/14/15/16/18/19/26) und die zweite (W-P12/13/17/27/28/29) wurden je unabhängig geprüft (WEB-WAVE-REVIEW und
WEB-WAVE2-REVIEW im Web-Repo); die Befunde (Programme-Meldungen, `grant_without_effect`, SQL-Verlauf-Geheimnisse, SQL-Editor als Writer;
Schließsperre der Schreibdialoge, SQL-Abschlusslexer, Katalog-Texte, Import-Upload-Race) sind laut WEB-WAVE-FIXES und WEB-WAVE2-FIXES behoben.

## Nachtrag 31.10.2026 (Sitzungsende)

- Gemergt seit dem 27.10.: W-P20 Konfigurationsspeicher (API 0.24, Backend mit Review und Re-Review, Blocker B-01 behoben), W-P16 CodeMirror-Editor
  (drei Reviews), W-P20-Weboberfläche, Pin Bündel 6 ([PIN-BUNDLE-6](handoffs/PIN-BUNDLE-6.md), Toolchain Node 26.12.1), Pages- und Workflow-Reparaturen.
- ADR-W-P12 bleibt „Vorschlag“ (B1-Fix nur vom Lead über HTTP-Replay-Tests bestätigt); ADR-W-P20 steht auf „vorgeschlagen“.
- Unfertig und ungeprüft als WIP-Branches gesichert: DUMP-001 (`feat/dump-objects`), OBJ-004 (`feat/obj-004-db-copy`), W-P22 (Web `feat/w-p22-web`).
- Die Liste „Weitere nicht umgesetzte Pakete“ unten gilt unverändert, mit Ausnahme von W-P20 (umgesetzt, Layouts und gespeicherte Suchen nicht verdrahtet).
- Arbeit pausiert bis 2.11.2026 (Wochenlimit des Kontos).

## Nachtrag 03.11.2026

- DUMP-001 (API 0.25), OBJ-004 (API 0.26, auf 0.24 gebaut) und W-P22 (Web) sind fertiggestellt und unabhängig geprüft, aber **nicht gemergt**; Hauptstände
  unverändert (Backend `5ee57fd`, Web `3e422dd`). Die Nachbesserung N-1 von OBJ-004 (`6f04366`) ist noch ohne erneute unabhängige Prüfung.
- Integrationsreihenfolge, Grenzen und Worktree-Aufräumen: [SESSION-2026-11-03](handoffs/SESSION-2026-11-03.md).
- Die Aussage „unfertig und ungeprüft“ im Nachtrag vom 31.10.2026 gilt für diese drei Pakete nicht mehr.

## Offene Punkte (ehrliche Liste, Stand 27.10.2026)

- **B1-Fix ungeprüft:** Das Welle-4-Re-Review fand, dass ein bestätigter CSV-Import über HTTP wiederholbar war. Der Autorenfix `9f73efa`
  (Plan wird bei der Vorabprüfung nicht mehr freigeschaltet, PostgreSQL-Abbruch einheitlich `rejected`) ist auf `main`, wurde aber nicht
  erneut unabhängig geprüft. ADR-W-P12 bleibt deshalb „Vorschlag“.
- **N1 Importspeicher (CSV erledigt, 02.12.2026):** CSV-Import streamt (Upload in Zwischendatei unter `DBM_DATA_DIR/import-spool`,
  Entpackung/Zeichensatz/CSV als Strom); Heap-Zuwachs gemessen 2 bis 3 MiB bei 45-MiB-CSV, Limit 16 MiB je Import
  (`TestSQLiteImportLargeCSVStaysWithinMemoryBudget`, `TestImportHTTPLargeCSVStaysWithinMemoryBudget`; vorher 130 MiB). **Offen:**
  der SQL-Import liest die Datei weiter vollständig (gemessen etwa 122 MiB bei 42 MiB); dafür bleibt ein Containerlimit von mindestens
  1 GiB empfohlen, im Repo ist keines gesetzt. Zwischendatei braucht bis 128 MiB freien Platz im Datenvolume.
- **Einmal-Plan-Ledger** nur für CSV-Import und Mehrzeilen-Kopieren, 1 h je Hash. Seit 03.12.2026 dauerhaft: Datei im Datenvolume
  (Neustart, mehrere Prozesse), mit Serverzustand Tabelle `plan_ledger` für alle Replikate ([ADR-0009](decisions/ADR-0009-einmal-plan-ledger.md)).
  Alle anderen Planfunktionen (Struktur, Konten, Programme, Indizes, Suche/Ersetzen, Wartung, Partitionen) sind ohne Einmal-Plan.
- **SQL-Import ohne Plan by design** (Dumps sind nicht planbar). Schutz: Klassenzählungs-Warnung und ausdrückliche Bestätigung in der Oberfläche.
- **MySQL/MariaDB im Browser:** Import (CSV mit Einmal-Plan und abgelehntem Replay, SQL) und Mehrzeilenaktionen laufen seit 03.12.2026 im
  Browser-Echtlauf gegen alle vier Systeme (Web `66516f7`, `scripts/test-real-import.py`, 12 Tests grün gegen Backend `9af0a30`, gegen die
  Vite-Vorschau, nicht gegen `DBM_EMBEDDED=1`). Die Web-Frontend-CI war seit 27.10. rot (Formatierung, `node:sqlite` unter Node 22, quadratischer
  Formatiererpfad, Wettlauf im Konfigurationsspeicher-Test) und ist ab Web `d5ae5a6` wieder grün.
  Seit 03.12.2026 (Web `a1ba928`, [Handoff](https://github.com/MagicalWig34653/db-manager-web/blob/a1ba928/docs/handoffs/ECHTLAUF-WELLE4-MYSQL.md))
  laufen auch Exportformate (4 Tests), Partitionen (8; MySQL/MariaDB mit echten RANGE-Partitionen: festlegen, analysieren, leeren,
  zusammenführen, löschen, entfernen; Präfix-Stapel), Wartung (4, erstmals mit Runner) und Konten (2, nur MySQL/MariaDB: anlegen,
  GRANT, Passwort, löschen, geprüft über echte Anmeldungen) im Browser gegen MySQL und MariaDB, und zwar gegen die eingebetteten
  Assets (`DBM_EMBEDDED=1`, Backend `b3ebb8c`). Kein Produktfehler gefunden; rote Zwischenläufe waren Lastzeitüberschreitungen
  (Echtlauf-Fristen daher 30 s/60 s). Weiter offen: HASH/KEY/LIST-Partitionen und `coalesce` nur in
  der Backend-Suite. Seit 13.12.2026 laufen auch Exportwizard-Grundformate (SQL-Dump mit Rückspielen, Web-PR #3), Indizes (#4),
  Suche und Programme (#5) sowie PostgreSQL-Rollen im Browser (#6) gegen SQLite, PostgreSQL, MySQL und MariaDB. Die Backend-Pakete selbst wurden auf allen vier Systemen live geprüft.
- **Serveradministration:** nur lesend (Status, Variablen, Prozesse); Variablen setzen, Prozesse beenden und andere Eingriffe sind nicht umgesetzt.
  **Monitor:** nur lesend; Replikation nur Einzelserver ohne Steuerung (kein Replikationspaar getestet); kein General-Log-Rohtext, nur eingeschränktes EXPLAIN.
- **Exportformate:** XML, YAML, PHP, LaTeX (tabular/longtable), MediaWiki, Texy, CodeGen-Text sind eigene dokumentierte Profile ohne Bytekompatibilität zu
  phpMyAdmin und ohne Gegenprüfung mit einem LaTeX-/MediaWiki-/Texy-Renderer. ODS/ODT/Word/PDF, Importformate ODS/XML/MediaWiki, Serververzeichnisse fehlen.
  **PMA-DUMP-001** (Trigger, Routinen, Events im Dump) ist im Backend umgesetzt, in der Oberfläche offen; Cross-Dialekt-Dumps werden abgewiesen.
- **Weitere nicht umgesetzte Pakete:** Konfigurationsspeicher (W-P20), Designer/QBE, Transformationen, Tracking/Zentralspalten/Normalisierung, Diagramme,
  Geodaten, Produktkonten/Teams/Passkeys, Produktinfo/Setup-Ersatz und der Paritätsaudit (W-P32). Datenbank kopieren/umbenennen (PMA-OBJ-004) fehlt in der Oberfläche.
  Einstellungen, Verlauf und Lesezeichen sind browserlokal (kein Serverspeicher); weitere Sprachen außer Deutsch/Englisch, RTL und Touch-Nachweis fehlen.
- **Weitere bekannte Grenzen:** SQL-Simulation nur SQLite; kein serverweiter Snapshot über Seiten oder Tabellen; DDL ist nicht pauschal transaktional,
  unbekannte Commitausgänge werden nicht automatisch wiederholt. Wellen-3-Re-Review N4/N5 (niedrig) offen. Keine Lighthouse-, Unterpfad-, Screenreader- oder
  Safari/Firefox-Prüfung; Bytegleichheit des Builds nur auf der lokalen Plattform nachgewiesen.
- **Nicht in dieser Nachführung geprüft:** GitHub-Actions-Läufe auf `84a5e2e`, Pages-Livestand, TestFlight-Verarbeitung, Apple-Stand.

## Abgenommene Inkremente und historische Nachweise

| Paket | Tatsächliches Ergebnis | Nachweis |
| --- | --- | --- |
| P0–P4a, P2b | Drei öffentliche Repos, Paritätsreferenz/Anforderungen, Go-/Swift-/Securityspikes, HTTP/Auth-/Containergrundlage und eingeschränkte SQLite-VFS-Entscheidung | [P0](handoffs/P0-review.md), [P1a](handoffs/P1a.md), [P2a](handoffs/P2a.md), [P3a](handoffs/P3a.md), [P4a](handoffs/P4a.md), [P2b](handoffs/P2b.md) |
| B1 | Reale SQLite-/MySQL-/MariaDB-/PostgreSQL-Engine; vier Reviewbefunde geschlossen | [B1](handoffs/B1.md) |
| A1/A2 | Native SQLite-/PostgreSQL-App, präzise Werte und verifizierter TLS-/Abbruchpfad; Lifecycle-/Kalenderbefunde geschlossen | Apple-Handoffs [A1](https://github.com/MagicalWig34653/db-manager-apple/blob/e50d745/docs/handoffs/A1.md), [A2](https://github.com/MagicalWig34653/db-manager-apple/blob/e50d745/docs/handoffs/A2.md), [unabhängiger A2-Review](https://github.com/MagicalWig34653/db-manager-apple/blob/e50d745/docs/handoffs/A2-review.md) |
| F1/F1b, F2a/F2b, F3/F3b | Deutscher Web-SQL-/Tabellenarbeitsplatz mit Quellen-/Originallizenzdialog, reproduzierbaren Assets und echtem Browser→Go→DB-Pfad; Session-/CSP-/Filterzustandsbefunde geschlossen | [F2a](handoffs/F2a.md), [F2b](handoffs/F2b.md), [F3b](handoffs/F3b.md), [F3b-Review](handoffs/F3b-backend-review.md) |
| B2a/B2b/B2c | Metadaten, Sortierung, gebundene Filter und Pagination sowie bestätigte einzelne Inserts/Updates/Deletes mit konservativer Eignung und ehrlichem unbekanntem Commitausgang | [B2a](handoffs/B2a.md), [B2b](handoffs/B2b.md), [B2c](handoffs/B2c.md) |
| B2b-Schutzfixes | SQLite OR ABORT verhindert fremde REPLACE-Löschungen; PostgreSQL-Rewrite-Tabellen werden gesperrt. Beide nachträglichen Integritätsbefunde unabhängig geschlossen | [SQLite](handoffs/B2b-konfliktstrategie.md), [PostgreSQL](handoffs/B2b-rewrite-regeln.md) |
| F4/F4b | Web-Einzelzeileneditor und exakt reproduzierte Go-/Docker-Einbettung. Produkt `3770c4e`, Handoff `46e4bf1`, unabhängiger Review `533348a`; als `ffcf519`/`2ad78b2` integriert | [F4b](handoffs/F4b.md), [F4b-Review](handoffs/F4b-backend-review.md) |
| B3a | Lesende Index-/Constraintmetadaten. Namespacebefund B3a-01 im Fix `7c66bb9` unabhängig geschlossen; Feature/Review als `fddc574`/`ac9542d` integriert, API0.5 freigegeben | [B3a](handoffs/B3a.md), [B3a-Review](handoffs/B3a-review.md) |
| F5b | Unabhängig akzeptierte Webquelle8ef738d mit F5-Struktur und F6-Export reproduziert eingebettet; Produkt0dc9557/Review968f375, unveränderte fünf Originalassets | [F5b](handoffs/F5b.md), [F5b-Review](handoffs/F5b-backend-review.md) |
| W1 | Landingpage, kanonisch gerenderte Doku, Roadmap und vier echte versionierte Webscreenshots. Produkt08021c1/Review983ac36, Layout-/Quelltabellenbefunde geschlossen; Live-URL ist separates Deploygate | [W1](handoffs/W1.md), [W1-Review](handoffs/W1-review.md) |
| B4a | Strukturierte neue Tabellen mit festen Typen, konstanten Defaults und konservativem PK/Nullable-Modell. Produkt `40defdc` und unabhängiger Review `f36463d` ohne Findings, alle neun Produkt-CIs erfolgreich; Feature/Review als `77c4c41`/`3d21e42` integriert, API0.6 freigegeben | [B4a](handoffs/B4a.md), [B4a-Review](handoffs/B4a-review.md), [Releasecheckpoint](handoffs/B4a-integration.md) |
| F6 | Lokaler Export geladener Ergebnisse ohne zusätzliche DB-Abfrage. QA-F6-01 geschlossen, Quelle `1a8adfa` mit Review `8301b0c` im Web-main integriert | [F6](https://github.com/MagicalWig34653/db-manager-web/blob/204cb07/docs/handoffs/F6.md), [F6-Review](https://github.com/MagicalWig34653/db-manager-web/blob/204cb07/docs/handoffs/F6-review.md) |
| S1/S2a | Interoperables Tresorformat und isolierter nativer Core: Reservierung/CAS/Pending/Recovery und atomare Dateiablage geprüft. Kein produktiver Anchor oder App-Geheimnisspeicher | [S1](handoffs/S1.md), [Format](security/VAULT-FORMAT-V1.md), Apple [S2a](https://github.com/MagicalWig34653/db-manager-apple/blob/e50d745/docs/handoffs/S2a.md), [S2a-Review](https://github.com/MagicalWig34653/db-manager-apple/blob/e50d745/docs/handoffs/S2a-review.md) |

Die Handoffs erhalten vollständige historische Commits, Repros, Prüfungen und Grenzen.
Überholte Zwischenstände werden hier nicht als weiterhin aktive Blocker wiederholt.

## Freigegebene Verträge

| Vertrag | Herkunft / Referenzbackend | SHA256 |
| --- | --- | --- |
| API0.1.0 | `80f203b3e0c7fa3f7f4aa5ec06825cb83bc0c5d0` | `4b598dc69a1904685e67a717997412654440ac10f47c17f7a025ccd114e294be` |
| API0.2.0 | `427444d7bcb8e30c9563ded2000ec3d5e19646c4` | `c15a848f01bb779429fd68a2b6eb6bba1575d3e07a4c68e6796cf7840a661838` |
| API0.3.0 | `946241d7f10f7444e9e5efebbe8b3a38a8120a9b` (historische Herkunft) | `ec77c9739cda11df3f4cb9fe756a632e67840fdc0f6190deee1aa1d1333dc308` |
| API0.4.0 | `72855cf57ceb6620dead42856ee6c9d52d0612bd` enthält beide v3-Schutzfixes | `4763ebf8632a9ef977cf7d3a6037299fc4dafde0a581fe10cb34d844f8356fbf` |
| API0.5.0 | `ac9542d81e6f096626c24bc1e0cb9bccb3a62a7c` enthält Namespacefix und Review | `b5225339511d80fe4f52f09118fdad2060d8a92f31d44b73dd89fe9f76178c95` |
| API0.6.0 | `3d21e42b0806f2a1953bcbad47f1e9fcb2acda93` enthält geprüfte Tabellenanlage und Review | `b08b6aba858f72a3bad1fce2933e487eed017f5e35b4690cfd9fae3a590a6887` |
| Tresorformat1 | `1a4eb3c`/`03bd3f4`, ADR0005 | `b688656056fe2e23848ce17149bc817609c7369f230a3f49dd91f05db4d3f4dd` |

Neue Schreibclients benötigen den korrigierten Backendstand `72855cf` oder eine
nachgeprüfte Nachfolge. Gleiche API0.3-Vertragsbytes beweisen keinen Serverfix; die
frühere Implementierung war für SQLite-REPLACE-/PostgreSQL-Rewrite-Fälle unsicher.
API0.5 ist ausschließlich lesend und verspricht keinen atomaren Schemasnapshot.
API0.6 bestätigt ausschließlich die neue Tabellenanlage; bestätigter Abschluss und
Strukturbeobachtung bleiben getrennt, keine bestehenden Objekte ändern und keine
universelle DDL-Rollback-/Zustandsnach-Antwortgarantie ableiten.
API- und Tresorversionen haben getrennte Versionsräume. [Vertragsindex](../contracts/README.md).
API0.7 bis API0.23 sind seit 24.10. bis 27.10.2026 hinzugekommen, mit SHA256, Verhaltensverträgen, Reviewergebnissen und Grenzen im
[Vertragsindex](../contracts/README.md). Die Tabelle oben ist nicht fortgeschrieben, weil der Index maßgeblich ist. Wellen 3 und 4 sind
Freigaben mit Auflagen; Welle 4 ist wegen eines nicht erneut geprüften Blockerfixes (B1) nicht uneingeschränkt freigegeben.

## Aktuelle Reviewkandidaten und Nutzeraufträge

| Paket | Tatsächlicher Stand | Noch erforderliches Gate |
| --- | --- | --- |
| F5/F5b – integriert | Webquelle8ef738d mit geschlossenem QA-F5-01 im Web-mainf75bfa1; unabhängige F5b-Source-/Browser-/Compose-/Swarm-/Reproduktionsprüfung abgeschlossen. | Kombinierte neue Main-CIs nach Veröffentlichung kontrollieren. Echte UI-Belege SQLite/PG, MySQL/Maria nur Unitrepräsentationen; kein AllDB-/Paritätsclaim. |
| W1 – Site integriert | Geprüfte Quelle08021c1 mit Review983ac36 übernommen; Landing/Doku/Roadmap/Screenshots aus kanonischen Quellen. | Nach kombiniertem Build autorisierte Pagesaktivierung, main-Dispatch mit publish=true und tatsächliche Liveprüfung. Noch keine erfolgreiche Live-URL behauptet. |
| A-TF1 – integriert | Apple-main359666f, freigegebener Sourcepin645c8c1/Review7e6619e. Bundle-IDde.linolaske.dbmanager explizit registriert, Nutzer-ASC-EintragDBManager, beide signierten Exporte und echte Composerquelle belegt, privat dauerhaft gesichert. | Der Nutzer hat den Erstupload auf TestFlight autorisiert. Der dedizierte Delivery-Agent meldet genau einen erfolgreichen Erstupload06:36:36UTC mit PROCESSING; endgültige Verarbeitung/Buildanzeige separat bestätigen. Kein App-Store-Release oder öffentliche externe Einladungen. |
| G-S2b – OS-Anchor | Separater Spike `4953399`/`07c284a`, Vorschlagscheckpoint `a6df2dc`: damaliger eigener ad-hoc-Host ohne Team-ID erhielt bei DP-Keychain-SecItemAdd `-34018`; kein Item angelegt, keine Dialoge oder Fallbacks. | Atomarer CAS, OS-Lock und Unsicherheitsfälle auf geeignetem signierten/provisionierten Host nicht belegt. Die inzwischen vorbereitete Appsignierung schließt dieses unabhängige Plattformgate nicht automatisch. Kein produktiver Anchor/App-Geheimnisspeicher. |
| C-Export1/A3 | Gemeinsamer Root-/Web-/Apple-Exportvertrag und nativer Ergebnisexport als Vorschlag gesichert; zugunsten Pages/TestFlight noch nicht implementiert. | Gemeinsamer Vertrag unabhängig freigeben, erst danach native Implementierung. |

„GoMyAdmin“ wurde als Name diskutiert, aber nicht beschlossen. Kein Repository- oder
Produkt-Rename; der vom Nutzer angelegte App-Store-Connect-Eintrag heißt „DB Manager“.

## Verifizierte Prüfungen und CI

- Root-Produktstand `4de72bc`: alle sieben kombinierten CIs erfolgreich; IDs
  Docs39902300560, Web39902300600, Backend39902300593, Engine39902300588,
  Tabellen39902300594, Mutationen39902300556, Insert39902300614.
- Root-Stand `8aab52b`: alle acht kombinierten CIs erfolgreich; IDs
  Docs39903385427, Struktur39903385487, Engine39903385441, Backend39903385549,
  Tabellen39903385422, Mutationen39903385437, Insert39903385476, Web39903385529.
- Web-main `204cb07`: [Frontend39905016492](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39905016492), [echte Integration39905016530](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39905016530) und [Docs39905016391](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39905016391) erfolgreich.
- Apple-S2a-Produktstand `d0dea67`: [Vault39903661136](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39903661136), [Apple39903661074](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39903661074) und [Docs39903661079](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39903661079) erfolgreich.
- B4a `40defdc`: alle neun CIs erfolgreich; IDs Anlage39905577680,
  Struktur39905577665, Engine39905577655, Backend39905577678, Tabellen39905577617,
  Mutationen39905577615, Insert39905577609, Web39905577711, Docs39905577731.
- F5 `87751cc`: [Frontend39906977846](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39906977846), [echte Integration39906977849](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39906977849) und [Docs39906977828](https://github.com/MagicalWig34653/db-manager-web/actions/runs/39906977828) erfolgreich.
- Historischer A-TF1-Fehllauf `b702051`: [Docs39906842633](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39906842633) und [Vault39906842798](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39906842798) erfolgreich; [Apple39906842616](https://github.com/MagicalWig34653/db-manager-apple/actions/runs/39906842616) ist `completed/failure` geblieben. Die spätere Diagnose belegte fehlende CoreMedia-/MediaToolbox-Symbole des Hosts; die kontrollierte macos-26-Korrektur mit unverändertem Xcode26.3/Produkt ist am Sourcepin645c8c1 unabhängig grün.

F4b ist unabhängig mit zwei bytegleichen öffentlichen Builds, neun echten
Browserfällen, Go-Race/Vet, neun Pythonprüfungen, Compose und isoliertem DinD-Swarm
mit CRUD/409/typisierter SQLitepersistenz nach Neustart/Taskersatz geprüft. Frischer
Go-/Imagecheckout benötigt keine Node-/npm-Laufzeit oder Geschwisterrepos.
S1/S2a-Format-/Originalquell-/CAS-/Prozessabbruchnachweise stehen in ihren Handoffs.
Signierte A-TF1-Archive sind noch kein physischer Gerätelauf oder Runtime-Sandboxbeweis.

## Team, Grenzen und Fortsetzung

Die Laufzeit bietet jetzt **31 Plätze einschließlich Root**, also bis zu 30 Worker;
keine feste Modell-/Anbieterquote. Jeder schreibende Worker erhält eigenen Branch/
Worktree und begrenzten Dateibesitz. Root koordiniert und erteilt konkrete
Integrationsfreigaben. Für den begrenzten F5b-/W1-Releasecheckpoint liegen diese beiden zentralen Rootdateien
nach ausdrücklichem Transfer exklusiv beim Releasekoordinator; der Dokumentations-Agent
schreibt nicht parallel. Andere Worker liefern paketbezogene Handoffs. Apple-/Web-
Statuspflege erfolgt nur nach eigener ausdrücklicher Zuweisung.

Keine vollständige phpMyAdmin-Parität: [Matrix](PARITAET.md) und [Teilnachweise](PARITAET.md#teilnachweise-des-implementierten-zwischenstands)
trennen Ziele von Implementierung. Offen bleiben insbesondere produktiver Tresor/
Recoveryablauf, Passkeys, CloudKit-Sync, Teams/Rechte, umfassende Schema-/Import-/
Exportfunktionen und sichere native MySQL-/MariaDB-Adapter (belegter TLS-Downgrade).
Echte Geräte, alte OS-Laufzeiten, interaktive OS-UI und signierte Runtime-
Sandboxdurchsetzung bleiben separat offen. Kein App-Store-Release oder öffentliche
Testerfreigabe behauptet; den autorisierten TestFlightstatus erfasst der Delivery-Agent.

SQLite nach ADR0004: SingleReplica, exklusives lokales Volume, eine aktive Verbindung,
DELETE-Journal, kein WAL/NFS/fremder SQLiteprozess/HA-/Powerlossversprechen.
Abbruch garantiert keinen Rollback, unbekannter Commit keinen automatischen Retry;
Trigger-/externe Effekte, ABA und Exactly-once bleiben begrenzt. Nur eigene
Wegwerfressourcen verwenden; fremde Container und Host-Swarm nicht verändern.
Git-Refanomalie wurde reversibel ohne Änderung gültiger Refs quarantänisiert;
[Nachweis](handoffs/Git-Refs-2026-10-23.md), keine belegte Aussage zur Ursache.

Nächste Schritte (Stand 23.10.2026, historisch; aktuell gelten PWA-Linie und offene Punkte oben): kombinierten Rootstand und Pages-Liveveröffentlichung prüfen,
dedizierten TestFlight-Erstupload/Verarbeitung nachweisen, danach Dokumentation
vollständig nachziehen und Claude-Code-Übergabe fertigstellen. Keine weiteren
neuen Featureintegrationen für diesen Abschluss. Offene Produktfunktionen bleiben
in der Übergabe, keine vollständige Paritätsbehauptung. [Arbeitsplan](ARBEITSPLAN.md),
[Teammodell](TEAM.md), [Einrichtung](../EINRICHTUNG.md).

Dokumentationscheckpoint: eigener Branch `docs/project-status-20261023`,
Worktree `.worktrees/project-status`; ausschließlich STATUS/ARBEITSPLAN und das
zusätzlich zugewiesene TEAM-Dokument verändert. Dateibesitz endet erst nach
explizitem Transfer an den Releasekoordinator für dessen Integrationscheckpoint.
Keine eigenen Produkt-, DB-, Browser-, Signing- oder Deployjobs gestartet.
Produktprüfungen für diese reine Dokumentationsänderung nicht erneut ausgeführt.
Dokumentationsprüfung: 275 Dateien, null Fehler; Diffprüfung bestanden, sechs
Vertragsprüfsummen direkt bestätigt. Leadreview vor Integration bleibt offen.

## B4a-Integrationscheckpoint

Nach konkreter Leadfreigabe im eigenen `release/b4a-20261023`-Worktree integriert:
Featuremerge `77c4c41`, unabhängiger Reviewmerge `3d21e42`, angenommene vollständige
Dokumentationsprovenienz `35c151c`/`e554bb0` als `d1d4699`. Geprüfte B4a-Produkt-,
Vertrags- und Workflowbytes unverändert. API0.6 im [Vertragsindex](../contracts/README.md)
ausdrücklich freigegeben; Referenzbackend `3d21e42` enthält Implementation und Review.
Keine Site-, F5- oder Appleproduktänderung in diesem Release.

Kombinierte lokale Checks bestanden: `go test -race -count=1 ./...`, `go vet ./...`,
alle fünf Vertragswächter, tatsächliches Manifest mit fünf Originalassets, neun
Python-Buildprüfungen und Dokumentations-/Diffcheck. Keine neue lokale Docker-,
Live-DB-, Compose- oder Swarmserie für diese unveränderten Betriebsbereiche; die
unabhängigen vier Treiberproben und neun exakten Produkt-CIs stehen im Review.
Die Veröffentlichung dieses Checkpoints startet eine neue kombinierte Mainserie
mit neun CIs; deren Ergebnisse werden noch nicht als erfolgreich behauptet.

STATUS/ARBEITSPLAN wurden nach ausdrücklichem Abschluss/Transfer des Docs-Agents
für diesen begrenzten Release exklusiv durch den Releasekoordinator aktualisiert.
Keine eigenen lokalen Prüfjobs oder Ressourcen verbleiben. Nach Push: exakte
Main-SHA/CI-IDs melden und Dateibesitz durch Root neu zuweisen lassen.

## Kombinierter F5b-/W1-Releasecheckpoint

Auf konkrete Leadfreigabe im eigenen release/pages-f5b-20261023 integriert:
F5b-Feature bced2cb/Review17d4e04 und W1-Feature e59c620/Review7acea78,
zusätzlich reiner B4a-Main-CI-Handoff6d8d378. Geprüfte F5b-/Site-/Workflowbytes
unverändert, Webpin8ef738d. Keine neuen Assets generiert oder anderen Features
integriert. Sourceprofiletests verwenden die tatsächlich kombinierten kanonischen
STATUS-/Plan-/TEAM-Quellen. [Releasehandoff](handoffs/F5b-W1-integration.md).

B4a-Main1b02ea3 hatte inzwischen alle neun CIs erfolgreich, Web-mainf75bfa1 alle
drei. Die neue kombinierte Rootserie und Pages-Build/Deployment werden mit ihren
eigenen exakten IDs getrennt erfasst; keine vorweggenommenen Erfolge.

A-TF1-Sourcepin645c8c1: Apple39908768321/Vault39908768308/Docs39908768380
sind erfolgreich. Der dedizierte Erstupload wurde06:36:36UTC als SUCCESS/PROCESSING
gemeldet; daraus wird noch keine abgeschlossene TestFlightverarbeitung behauptet.
