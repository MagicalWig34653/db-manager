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
