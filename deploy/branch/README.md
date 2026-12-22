# db-manager: Betrieb auf Docker Swarm

Dieser Branch enthält nur, was für den Betrieb auf einem Docker-Swarm-Server nötig ist: Setup-, Update- und Einstellungsskripte (`settings.sh` samt Tabellen), die Stack-Dateien, Backup/Restore und die Betriebsdokumentation. Der Quellcode liegt auf dem Branch `main` (https://github.com/MagicalWig34653/db-manager).
**Dieser Branch wird automatisch erzeugt** (Workflow `deploy-branch.yml` auf `main`, ein Commit pro Änderung). Bitte hier nichts direkt ändern, Änderungen gehören nach `main`.
Das Image kommt fertig von `ghcr.io`, der Server braucht nur Docker (Swarm) und dieses Verzeichnis.

## Installation

```sh
git clone --branch deploy --depth 1 https://github.com/MagicalWig34653/db-manager.git
cd db-manager
deploy/swarm/setup.sh            # interaktiv; zuerst: deploy/swarm/setup.sh --dry-run
```

`setup.sh` fragt die Konfiguration ab, schreibt `.env` (Modus 600, nicht im Git), legt die Swarm-Secrets an, markiert den Daten-Knoten, deployt und prüft die Bereitschaft. Optionen: `setup.sh --help`.

## Update

```sh
git pull --ff-only
deploy/swarm/update.sh --dry-run   # zeigt, was passieren würde
deploy/swarm/update.sh
```

Mit externer MariaDB läuft zuerst die Migration, danach das Rollout. Vorher die Datenbank sichern.

## Einstellungen

```sh
deploy/swarm/settings.sh                      # Menü (braucht whiptail oder dialog und Bash 4.4+)
deploy/swarm/settings.sh --list               # alle Variablen mit Wert, Default und Quelle
deploy/swarm/settings.sh --set KEY=VALUE      # prüft und speichert (mit Sicherung), rollt nie aus
deploy/swarm/settings.sh --check              # gesamte .env prüfen
```

## Backup und Restore (externe MariaDB)

```sh
scripts/backup-db.sh NEUES_BACKUP_VERZEICHNIS
scripts/restore-db.sh BACKUP_VERZEICHNIS NEUE_RESTORE_DATENBANK
```
