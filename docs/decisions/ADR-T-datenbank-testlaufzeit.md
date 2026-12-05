# ADR T: Laufzeit des Pakets internal/database unter Maschinenlast

Datum: 05.12.2026. Status: angenommen. Karte 1758A76A (f-079eba9c).

## Befund

Die Validierung `go test -v ./...` auf 962168f war rot (Exit 1, Lauf nach Wartezeit rund 612 s, siehe
`runtime/validierung/db-manager-962168f2a427.json` des Orchestrators). Die letzten 100 Ausgabezeilen zeigten nur
grüne Pakete und ein abschließendes `FAIL`, keine `--- FAIL`-Zeile. Das passt zum Standard-Timeout von 10 min
(`panic: test timed out`, Paketzeile `FAIL ... internal/database`), nicht zu einem Testfehler.

Messung auf 9b5fbc4 ohne Last: `go test -json ./internal/database/...` grün in 157 s (262 Tests, 133 Skips für
Netzwerk-Datenbanken). Das CPU-Profil der langsamsten Tests zeigt 160 ms CPU in 6,9 s Laufzeit; der Rest wartet
auf `rootFile.Sync` (fsync je SQLite-Commit, Journal DELETE). Mit abgeschaltetem fsync: 40 s. Unter Maschinenlast
(Load 30 bis 90, viele parallele Läufe) verlängert sich fsync um ein Vielfaches und überschreitet die 10 min.

## Entscheidung

- Die Sandbox behält fsync als Standard. `sqlitesandbox.DisableFsyncForTests()` schaltet es nur im Testprozess aus;
  Produktionscode ruft es nicht auf.
- Nur `internal/database/plan_ledger_test.go` (TestMain) ruft es auf. Die Haltbarkeit selbst prüfen weiter die
  Tests in `internal/sqlitesandbox` (Absturzerholung, Verzeichnis-fsync) mit echtem fsync.
- Kein Skip, kein höheres `-timeout`.

## Beleg

`TestFsyncIsDefaultAndCanBeDisabledForTests` (rot vor der Umsetzung: Build-Fehler `undefined: DisableFsyncForTests`).
Paketlaufzeit `internal/database` 157 s auf 40 s.
