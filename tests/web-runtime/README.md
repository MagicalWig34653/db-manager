# Echte Web-Laufzeitprüfung

Dieses Verzeichnis enthält ausschließlich Testwerkzeuge und synthetische SQL-Fixtures.
Start über `python3 scripts/test-web-integration.py` im Hauptrepo; die Tests benötigen
die vom Orchestrator privat erzeugte Konfiguration. Keine Mock-API und keine echten
Zugangsdaten. Node/npm und Chromium sind keine Bestandteile des Produktimages.

`package-lock.json` fixiert `@playwright/test`, `playwright` und `playwright-core`
auf 1.64.1, jeweils [Apache-2.0](https://github.com/microsoft/playwright/blob/v1.64.1/LICENSE).
Die durch Playwright installierte Chromium-Testbinärdatei behält ihre Chromium-/Dritt-
Lizenzen; sie wird ausschließlich lokal oder im CI für Tests heruntergeladen.
Eigene Fixtures und Tests: AGPL-3.0-only.

Die Integration verwendet einen Worker, `npm ci` und die offizielle Chromium-Installation:
[Playwright CI](https://playwright.dev/docs/ci). Serverbeobachtung und Fixture-Anlage laufen
über echte Anfragen, gemäß [APIRequestContext](https://playwright.dev/docs/api/class-apirequestcontext).
Quellen am 20.10.2026 geprüft. Traces, Videos und Screenshots sind ausgeschaltet,
damit keine im Dialog eingegebenen kurzlebigen Zugangsdaten als Artefakte verbleiben.


F3b prüft fünf Fälle im tatsächlichen Go-Embed: SQL/Cancel/Session jeweils SQLite und
PostgreSQL-TLS, Tabellen/Paging/Filter/Metadaten einschließlich QA-F3-01 jeweils für
beide Engines sowie den sichtbaren Quellen-/Original-Lizenzdialog unter Server-CSP.
Die Tabellenregression wurde aus dem festen geprüften öffentlichen
[Webquellcommit](https://github.com/MagicalWig34653/db-manager-web/tree/6c6eb33c93eed355a10cd114f61ce27be7f3f55e)
übernommen und ausschließlich auf die privaten Root-Fixtureangaben angepasst.
Die PostgreSQL-Startbarriere in `scripts/web_test_support.py` beweist explizit,
dass erfolgreiche Unix-Socket-Readiness während des Bootstraps kein fertiger TCP-
Server ist. Erst endgültige TCP-Bereitschaft und positive verify-full-Verbindung
ermöglichen Setup/Browsertests; ein falscher Hostname wird erst anschließend geprüft.

F4b ergänzt vier echte Editorfälle: CRUD/Defaults/typisierte Rücklese/409 und echte
Commitantwortverluste/Sitzungswechsel jeweils SQLite/PostgreSQL-TLS. `rows.spec.ts`
ist aus der unabhängig angenommenen öffentlichen F4-Quelle3a4a3fd übernommen und nur
auf eigene Rootfixtures/same-origin-API/Compose-PG-Verbindungsangaben angepasst.
Keine API-Mocks: `route.fetch()` führt echte Mutation aus; erst nach tatsächlicher
Commitantwort verliert der Browser die Antwort. Eine separate echte Abfrage und
Requestzählung belegen genau eine gespeicherte Zeile und keinen Retry. Insgesamt neun
Chromiumfälle; ursprüngliche SQL-/Cancel-/F3-Paging-/Source-/CSP-Fälle bleiben erhalten.


F5b ergänzt vier echte Fälle aus der unabhängig akzeptierten öffentlichen Quelle
8ef738d22a1164291e2c8183d80e72d1f043c0f8: `export.spec.ts` und `structure.spec.ts`.
Nur private Rootfixture-/Compose-PG-Verbindungsangaben wurden angepasst. Insgesamt
13 Chromiumfälle: zwei Exportfälle lesen tatsächliche JSON-/CSV-Dateibytes und zählen
Requests, prüfen Präzision/NULL/Binary/Trunkierung/Page-Scope/CSV-Steuerzeichen und
URLcleanup; zwei Strukturfälle prüfen SQLite-/PG-Indexterms/FK/Coverage, Partial/
Expression/Include/Check, bekannte leere Bezeichner und echte verspätete Antwort
nach Tokenwechsel. Der gezielt injizierte v5-HTTP404-Kompatibilitätsfall ist ausdrücklich
synthetisch; alle übrigen Struktur-/Wertantworten kommen aus echten Datenbanken.
Keine vollständige native/MySQL-/MariaDB-Browserfreigabe aus diesen zwei Engines.

`compact.spec.ts` prüft in der eingebetteten Oberfläche (SQLite) Handy, Tablet und Rechner: zwei Auswahlmenüs statt der
Reiterzeilen auf kleinen Geräten, unveränderte Reiter am Rechner, eingeklappter SQL-Stapel-Hinweis.
Am Handy prüft es außerdem, dass ein Tippfehler und eine unbekannte Tabelle ihre Ursache nennen (`X-Error-Cause`).
