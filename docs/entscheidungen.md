# Entscheidungen

Kurze Einträge (Datum, Entscheidung, Grund). Ausführliche ADRs stehen in [decisions/](decisions/).

- **2026-12-05 – Fixture-Bereitschaft nur über `scripts/dbfix.py:ready_command`, Postgres per TCP.**
  Grund: Der Übergangsserver des Postgres-Images hört nur auf dem Unix-Socket; `pg_isready` ohne `-h`
  meldete ihn als bereit, und der erste Live-Test scheiterte beim Verbinden. Keine eigenen Prüfungen in Testskripten.
