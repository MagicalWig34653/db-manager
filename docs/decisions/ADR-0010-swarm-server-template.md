# ADR-0010: Swarm-Betrieb nach der Server-Vorlage (Todolino)

Stand: 22.12.2026, akzeptiert (Vorgabe von Lino vom 8.12.: Todolino ist die Vorlage).

## Entscheidung

`deploy/swarm/`, `scripts/swarm-deploy.sh`, Backup/Restore und der Workflow für den Branch `deploy`
sind aus Todolino übernommen und nur an db-manager angepasst. Sie ersetzen `deploy/swarm*.yaml`.

## Begründete Abweichungen

- `order: stop-first` statt `start-first`: ein Replikat schreibt SQLite auf ein node-lokales Volume (ADR-0004).
- Externe MariaDB ist optional (ADR-0006); ohne `DB_HOST` gibt es keine Migration.
- Keine Overlays und Secrets für Mail, Push, S3, GitHub-App, Anthropic, OpenAI und Einstellungsschlüssel: db-manager hat diese Funktionen nicht.
- Kein angehefteter Zweitdienst (`backend-pinned`): die App ist schon per Label an den Datenknoten gebunden.
- `config-registry.tsv` ist leer: db-manager hat keine Einstellungen in der Anwendungsdatenbank.
- Das CA-Zertifikat der Zustandsdatenbank ist eine Swarm-Config, kein Secret.

## Folge

`DB_TLS` ist im Swarm-Stack standardmäßig `disable` (Vorlage: Datenbank ohne TLS). Die Anwendung selbst
prüft ohne diese Variable weiterhin das Zertifikat; `DB_TLS=verify` stellt das im Stack wieder her.
