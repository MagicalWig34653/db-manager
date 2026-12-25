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

- **2026-12-24 – HIG-Behebung (Karte 530F7261): hier nur der Web-Pin, keine zweite Lösung.**
  Grund: Die Befunde der Prüfung A5D40FF1 liegen in der Weboberfläche und werden in `db-manager-web` behoben (Karte 402986A6, PR 8);
  der Server liefert sie erst mit einem neuen Pin in `web-build.lock.json` aus. Offen bleiben B3 (Reiter am Handy, erst nach
  Linos Ja zum Bild) und ein Teil von S8: Der Server meldet Passwort-, SQL- und Rechtefehler noch mit demselben Code
  `database_error`; feinere Ursachen brauchen einen neuen Vertragspfad (siehe Eintrag zu `/api/v25/capabilities`).

- **2026-12-25 – Web-Pin auf db-manager-web `1f9aebc` (Stand von PR 8, noch nicht gemergt).**
  Grund: Der Stand ist in der Web-CI grün und über den PR dauerhaft erreichbar; `build-web.py` holt den vollen Commit, nicht
  die Branchspitze. Die Befunde der Apple-App (A1–A7) sind höchstens „Mittel“ und gehören nicht in diese Behebung.
- **2026-12-25 – Der Pin bleibt auf `1f9aebc`; spätere Commits von db-manager-web PR 8 (bis `3d41f1c`) folgen mit dem nächsten Pin.**
  Grund: Sie kamen nach dem Bau (gleiche Spaltenaktionen nur einmal nennen, Formularzustand beim Tabellenwechsel), und GitHub
  hatte über 35 Minuten keinen freien Läufer für Neubau und erneute Prüfung.
- **2026-12-25 – Fehlerursache als Antwortheader `X-Error-Cause` (S8).** Werte: `login`, `permission`, `syntax`, `unknown_name`;
  ohne erkannte Ursache fehlt der Header. Grund: Der Fehlerkörper bestehender Pfade bleibt `database_error` (strenge Prüfung in der
  Weboberfläche), und die Meldung des Datenbankservers wird weiter nicht weitergegeben. Ersetzt die Aussage vom 24.12., dafür
  brauche es einen neuen Vertragspfad.
- **2026-12-25 – Begründungen, Hinweise und Warnungen des Servers sind Nutzertexte (S4).** Die Oberfläche zeigt sie wörtlich an;
  `internal/httpapi/plain_wording_test.go` hält Entwicklerbegriffe fern.
- **2026-12-25 – Web-Pin auf db-manager-web `e8c5a65` (ersetzt die beiden Einträge zu `1f9aebc`).** Grund: Der Stand enthält die
  PRs 8 bis 13 der Weboberfläche; die Aufnahmen bei 390, 820 und 1280 px stammen genau von diesem Commit.
- **2026-12-25 – Spaltenaktionen stehen bis 1100 px Fensterbreite neben dem Spaltennamen (vorher bis 600 px).** Grund: Bei
  820 px waren die Knöpfe am rechten Tabellenrand abgeschnitten.
- **2026-12-25 – CI: `push` läuft nur auf `main`, Zweige werden über `pull_request` geprüft; ältere Läufe desselben Workflows und Stands (Ref) werden abgebrochen, auf `main` nicht.**
  Grund: Jeder Push an einem PR-Zweig startete jeden Workflow doppelt, alte Läufe blieben in der Warteschlange. Folge: Ein Zweig ohne PR
  hat keine CI, und Tags (`v*`) starten nur noch den Workflow Container-Image. Branchschutz und Skripte im Repository brauchen die
  Zweig-`push`-Läufe nicht. Auf `main` darf GitHub trotzdem einen noch wartenden Lauf durch den neueren ersetzen.
- **2026-12-25 – Web-Pin auf db-manager-web `d58394d` (Karte 402986A6).** Grund: Der gemergte HIG-Stand (Alltagssprache,
  Spaltenreihenfolge an Tablet und Rechner) soll ausgeliefert werden. Die Anpassungen der Web-Runtime-Tests stammen aus PR 19
  (Karte 530F7261). Deren Server-Änderungen sind hier nicht enthalten.
- **2026-12-25 – Web-Pin auf db-manager-web `c84faa5` (ersetzt den Eintrag zu `e8c5a65`).** Grund: Der Stand enthält zusätzlich
  die von Lino freigegebenen Änderungen zu B3 (zwei Ansichtsmenüs an Handy und Tablet) und S4 (eingeklappte Hinweise beim
  SQL-Stapel); die Aufnahmen stammen genau von diesem Commit. Er umfasst auch den Stand `d58394d` aus dem Pin-Zweig zu Karte 402986A6.
- **2026-12-25 – Web-Pin auf db-manager-web `dbb9baa` (ersetzt den Eintrag zu `c84faa5`).** Grund: Bei 390 px war die
  Knopfreihe im Löschdialog breiter als der Dialog und schob den Inhalt über den rechten Rand; die Knöpfe brechen jetzt um.
