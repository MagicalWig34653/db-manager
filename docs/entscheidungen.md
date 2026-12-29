# Entscheidungen

Kurze Einträge (Datum, Entscheidung, Grund). Ausführliche ADRs stehen in [decisions/](decisions/).

- **2026-12-05 – Fixture-Bereitschaft nur über `scripts/dbfix.py:ready_command`, Postgres per TCP.**
  Grund: Der Übergangsserver des Postgres-Images hört nur auf dem Unix-Socket; `pg_isready` ohne `-h`
  meldete ihn als bereit, und der erste Live-Test scheiterte beim Verbinden. Keine eigenen Prüfungen in Testskripten.

- **2026-12-06 – Ablauf-Tests des Plan-Ledgers altern Zeilen per SQL, kein Warten auf eine kurze TTL.**
  Grund: `TestPlanLedgerExpiresAndPurges` mit 3 s TTL scheiterte unter Last (Pause >3 s zwischen zwei Statements ließ frische Zeilen ablaufen: „0 left“). Produktionscode war korrekt; Abläufe gehen über die Datenbankuhr, also wird `consumed_at` zurückdatiert.

- **2026-12-22 – Swarm-Betrieb nach der Todolino-Vorlage ([ADR-0010](decisions/ADR-0010-swarm-server-template.md)).**
  Grund: Vorgabe von Lino (8.12.). Abweichungen (stop-first, MariaDB optional, keine fremden Overlays) und
  `DB_TLS=disable` als Stack-Standard stehen im ADR.

- **2026-12-24 – DUMP-001 ist API 0.25, OBJ-004 API 0.26 (auf 0.25 neu aufgebaut).**
  Grund: Reihenfolge der Integration; die Kette in `scripts/contract_chain.py` verlangt eine strikte Obermenge. Der Einmalverbrauch
  der Kopier-Pläne läuft wie beim Import über das gemeinsame `PlanLedger`, damit er auch mit mehreren Replikaten gilt.
  Die Weboberfläche bietet beides noch nicht an (eigenes Paket).

- **2026-12-24 – Objektfähigkeiten auf `GET /api/v25/capabilities`, `/api/v21/capabilities` bleibt unverändert.**
  Grund: Die ausgelieferte Weboberfläche prüft v21 streng (`additionalProperties: false`); zusätzliche Felder hätten den
  Export-Dialog blockiert. Regel: Antworten bestehender Pfade nie erweitern, neue Felder bekommen einen neuen Pfad.

- **2026-12-24 – PostgreSQL-Schemakopie vergibt keine zusätzlichen Rechte.** Funktionen und Prozeduren: `EXECUTE` für `PUBLIC` wird entzogen;
  `SECURITY DEFINER` eines anderen Kontos blockiert den Plan (nicht in `INVOKER` umschreiben: das ändert, mit wessen Rechten fremder Code läuft).
  Sichten eines anderen Kontos bekommen `security_invoker` (vor PostgreSQL 15 blockiert der Plan). Grund: Die Kopie gehört dem verbundenen Konto;
  lieber weniger Rechte als in der Quelle. Eigentümer und Rechte der Quelle zu übernehmen wäre ein eigenes Paket.

- **2026-12-25 – Standardrechte des kopierenden Kontos werden in der Schemakopie entzogen, nicht zum Sperrgrund.** Grund: Die Kopie bleibt so
  nutzbar, ohne dass jemand die Standardrechte der Datenbank ändern muss. Entzogen wird mit festen `REVOKE`-Anweisungen am Ende der
  Kopiertransaktion; die Prüfung vor dem Commit verwirft die Kopie, falls noch fremde Rechte da sind. Ersetzt die am 24.12. genannte Grenze.

- **2026-12-25 – CI: `push` läuft nur auf `main`, Zweige werden über `pull_request` geprüft; ältere Läufe desselben Workflows und Stands (Ref) werden abgebrochen, auf `main` nicht.**
  Grund: Jeder Push an einem PR-Zweig startete jeden Workflow doppelt, alte Läufe blieben in der Warteschlange. Folge: Ein Zweig ohne PR
  hat keine CI, und Tags (`v*`) starten nur noch den Workflow Container-Image. Branchschutz und Skripte im Repository brauchen die
  Zweig-`push`-Läufe nicht. Auf `main` darf GitHub trotzdem einen noch wartenden Lauf durch den neueren ersetzen.

- **2026-12-25 – Ein CI-Workflow mit drei Stufen statt 29 Workflows je Pull Request (`scripts/test_level.py`).**
  Grund: Vorgabe von Lino („nicht bei jedem Kleinkram alles testen“). Vorher rund 229 Job-Minuten je Pull Request, weil jeder
  Bereich `go test -race ./...` wiederholte; jetzt laufen die Go-Tests einmal. `small` gibt es nur für Bereiche ohne Ändern
  oder Löschen bestehender Daten; unbekannte Dateien sind `full`. `:latest` kommt nur noch aus grünen full-Läufen.

- **2026-12-25 – Web-Pin auf db-manager-web `d58394d` (Karte 402986A6).** Grund: Der gemergte HIG-Stand (Alltagssprache,
  Spaltenreihenfolge an Tablet und Rechner) soll ausgeliefert werden. Die Anpassungen der Web-Runtime-Tests stammen aus PR 19
  (Karte 530F7261). Deren Server-Änderungen sind hier nicht enthalten.

- **2026-12-26 – Mitbenutzter Code ist immer `full`; die Auswahl prüft das selbst statt über eine Handliste.**
  Grund: `table_metadata.go`, `table_browse.go` und `insert.go` galten als `small`, obwohl Löschen und Rechteverwaltung ihre
  Funktionen benutzen (Abnahme zu DCDF05FC). `scripts/test_level.py` sucht die Namen einer Datei im übrigen Go-Code; gleiche
  Namen ohne Zusammenhang führen vorsichtshalber zu `full`. Testdateien bleiben davon ausgenommen (alle Go-Tests laufen ohnehin).


- **2026-12-29 – Web-Pin auf db-manager-web `f4a038e` (Karte 402986A6).** Grund: Der bisherige Stand `d58394d` enthielt die am 25.12.
  gewählten zwei Menüs und den eingeklappten SQL-Stapel-Hinweis noch nicht. PR 19 pinnt einen älteren Stand (`1f9aebc`) und darf den
  Pin beim Nachziehen nicht zurücksetzen.
- **2026-12-25 – Fehlerursache als Antwortheader `X-Error-Cause` (S8).** Werte: `login`, `permission`, `syntax`, `unknown_name`;
  ohne erkannte Ursache fehlt der Header. Grund: Der Fehlerkörper bestehender Pfade bleibt `database_error` (strenge Prüfung in der
  Weboberfläche), und die Meldung des Datenbankservers wird weiter nicht weitergegeben. Ersetzt die Aussage vom 24.12., dafür
  brauche es einen neuen Vertragspfad.
- **2026-12-25 – Begründungen, Hinweise und Warnungen des Servers sind Nutzertexte (S4).** Die Oberfläche zeigt sie wörtlich an;
  `internal/httpapi/plain_wording_test.go` hält Entwicklerbegriffe fern.
- **2026-12-29 – Die beiden Server-Entscheidungen vom 25.12. (S4, S8) kommen ohne den Rest von PR 19 nach `main`.**
  Grund: Die Abnahme zu f-d4ca665c fand, dass `main` bei SQL-Fehlern keine Ursache nennt; die ausgelieferte Oberfläche wertet
  `X-Error-Cause` schon aus. Übernommen ist genau Commit `d0df032` aus PR 19; Pin und Assets bleiben wie auf `main`.

- **2026-12-29 – Web-Pin auf db-manager-web `797600d` (Karte 402986A6).** Grund: Die Abnahme zu f-d4ca665c verlangte ganze
  Wörter im Verbinden-Dialog, einen sichtbaren Hinweis im abgeschnittenen Menü und verständliche Texte in Suche und Spalten.
