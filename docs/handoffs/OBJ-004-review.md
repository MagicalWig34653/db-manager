# Review OBJ-004: Datenbank kopieren und umbenennen (API 0.26)

Stand: 01.11.2026. Unabhängiger Review (nicht der Autor) von Branch `feat/obj-004-db-copy` (WIP `ec9b4cd`, Abschluss `0ee53f8`, Basis `main` `5ee57fd`).
Review-Branch `review/obj-004`, Worktree `.worktrees/obj-004-review`. Im Produktcode wurde nichts geändert.

## Empfehlung

**Nachbessern, danach freigeben.** Es gibt keinen Blocker. Die Umbenennung schützt die Quelle gut gegen geänderte Zeilen (Zeilenzahl und
`CHECKSUM TABLE` unter Sperre), gegen fehlende Objekte, gegen Rechtefehler und gegen Abbruch; Quoting, Bestätigung, Einmal-Plan und Teilzustände halten
der Prüfung stand. Eine Lücke bleibt bei der Datenverlust-Kernzusage: Der Quellvergleich vor dem Löschen prüft nur **Namen** von Objekten und die
Daten der Tabellen, nicht deren **Definition**. Änderungen an Indizes, Routinenkörpern und Ähnlichem zwischen Kopie und Löschen gehen still verloren,
und die Antwort lautet `completed` (W-1). Das sollte vor der Freigabe behoben oder zumindest im Vertrag und im Plan offengelegt werden.

## Eigene Läufe

| Befehl | Ergebnis |
| --- | --- |
| `go vet ./...` | ohne Ausgabe |
| `go test -count=1 ./...` | alle Pakete ok (database 35 s, httpapi 7 s) |
| `go test -race -count=1 ./internal/database ./internal/httpapi ./internal/core` | ok (database 179 s) |
| `python3 scripts/check-dbcopy-contract.py` | bestanden: v1 bis v24 gepinnt, 49 Fixtures, SHA-256 `a17cbcf3...f759c5c4` wie im Handoff |
| `python3 scripts/check-docs.py` | 1518 Dateien, 0 Fehler |
| `scripts/test-dbcopy.py` aus einer Kopie außerhalb der Dokumente-Ordner (`git archive`) | `dbcopy ok: 31 real engine results validated against API 0.26` (MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6, TLS, Wegwerfcontainer, danach keine Container übrig) |
| Eigene Sonden (Go-Test in der Kopie, nicht im Repo; Wegwerfcontainer MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6) | siehe Befunde und Abschnitt "Positiv geprüft" |

Port 4179 wurde nicht belegt, fremde Container und Prozesse wurden nicht berührt.

## Befunde

### Blocker

Keine.

### Wichtig

**W-1: Das Löschen der Quelle vergleicht nur Objektnamen und Tabellendaten, nicht Definitionen (stiller Verlust bei MySQL/MariaDB).**
`internal/database/dbcopy_exec.go:414-433` (`mysqlSourceUnchanged`) vergleicht Tabellen-, Sicht-, Routinen-, Trigger-, Ereignis- und Fremdschlüsselnamen; `dbcopy_exec.go:518-594` (`dropTables`)
vergleicht unter `LOCK TABLES` Zeilenzahl und `CHECKSUM TABLE`. `CHECKSUM TABLE` erfasst Zeilen- und Spalteninhalt, aber keine Indizes, Standardwerte, Kommentare,
Engine oder Partitionierung. Die Definitionen werden in den Phasen `tables`, `routines`, `views`, `triggers` und `events` kopiert; bei großen Datenbanken liegt die Phase `data` (Minuten bis Stunden) zwischen dem Anlegen der Tabellen und dem Löschen.
Jede Definitionsänderung in der Quelle nach dem Kopieren der jeweiligen Definition fehlt in der Kopie, die Quelle wird gelöscht, das Ergebnis lautet `completed`, `verification.state=passed`.
Reproduktion (MySQL 8.4 und MariaDB 12.3, Go-Sonde in Kopie des Branches, Hook `beforeLock`):
1. Quelle `rp_b` mit Tabelle `t(id, v)`, Umbenennung planen, ausführen; im Hook `ALTER TABLE rp_b.t ADD INDEX ix_v (v)`. Ergebnis: `outcome=completed`, `source_state=removed`, Index `ix_v` in `rp_b_to` nicht vorhanden (0 Zeilen in `information_schema.STATISTICS`).
2. Quelle `rp_c` mit `PROCEDURE p() SELECT 1`; im Hook Prozedur löschen und mit `SELECT 2` neu anlegen. Ergebnis: `completed`, Kopie enthält `SELECT 1`.
3. Zusätzlich (im Vertrag als Restrisiko genannt, hier belegt): im Hook von `drop_source` (nach der Katalogprüfung, vor der Sperre) `CREATE TABLE rp_a.late` mit einer Zeile anlegen. Ergebnis: `completed`, `late` ist mit `DROP DATABASE` gelöscht und nicht in der Kopie.
Der Vertrag (`contracts/DBCOPY-API.md`, Abschnitt zu MySQL) nennt als Restrisiko nur "Objekte, die zwischen der letzten Katalogprüfung und `DROP DATABASE` neu entstehen"; Änderungen vorhandener Objekte
und das lange Fenster über die Datenphase sind weder dort noch im Plan-Warntext (`dbcopy_mysql.go:626`) noch im Handoff erwähnt.
Behebung (klein): (a) nach `LOCK TABLES` den Katalogvergleich wiederholen und direkt vor `DROP DATABASE` prüfen, dass die Schema-Inhalte (Tabellen, Sichten, Routinen, Ereignisse) genau den erwarteten entsprechen;
(b) neben den Namen einen Hash der `SHOW CREATE`-Texte (oder von `information_schema.STATISTICS`, `COLUMNS`, `ROUTINES`, `TRIGGERS`, `VIEWS`) beim Planen merken und unmittelbar vor dem Löschen vergleichen;
(c) zumindest Vertrag, Plan-Warnung und Handoff um "Definitionsänderungen nach dem Kopieren werden nicht erkannt" ergänzen.

**W-2: `reason` ist in den Ergebnisschemas ein freier String, ohne Enum und ohne Querbedingungen.**
`contracts/api-v0.26.0.json:10601` (`DBCopyResult.reason`), `:10734` (`DBCopyPhaseResult.reason`) sowie `DBCopyFailure.reason` haben nur `type: string`. Die Vorgänger (`ObjectOpResult`, `StructureResult`, `ColumnsResult`, `AccountResult`, `ProgramResult`) listen die Gründe als Enum;
nur `ImportResult`, `RowsBulkResult` und `MonitorResult` sind frei. Der Code gibt mindestens `canceled`, `timeout`, `connection_error`, `verification_failed`, `verification_unavailable`, `source_changed`, `blocked`, `objects_failed`, `copy_incomplete`, `database_error`,
`permission_denied` und `lock_timeout` aus (Letztere aus `opReason`). Ohne Enum kann ein Client sie nicht gegen den Vertrag absichern, und ein späteres Einfrieren wäre ein Bruch. Ebenso fehlen Querbedingungen im Schema
(`outcome=completed` verlangt `verification.state=passed`, `outcome_unknown` verlangt `target_state=unknown` oder eine Phase `unknown`, `rejected` verlangt `source_state=intact`); die Wächter prüfen nur Pflichtfelder und Enums.
Reproduktion: `python3 scripts/check-dbcopy-contract.py` besteht, obwohl ein Fixture mit `reason: "beliebig"` oder `outcome=completed` bei `verification.state=failed` gültig wäre (das Fixture `DBCopyResult.bad-outcome.invalid.json` prüft nur einen falschen Enum-Wert).
Behebung: Enum für `reason` (Union der tatsächlich ausgegebenen Gründe, Wächter gleicht mit den Go-Quellen ab, wie bei DUMP-001 `ExportObjectErrorCode`) und `if/then`-Bedingungen für die Hauptinvarianten oder ausdrücklicher Vertragsvermerk, dass sie nur im Go-Test gelten.

### Hinweis

**H-1: Abbruch zwischen zwei Schritten liefert `outcome_unknown`, der Vertrag verspricht `partial`; der Folgetext kann fehlleiten.**
`dbcopy_exec.go:169-197` (`execStep` gibt `ctx.Err()` zurück, `dcClassify` meldet das als nicht eindeutig), `:629-636`. Der Vertrag sagt: Abbruch zwischen zwei Schritten (`canceled`, `timeout`) ist `partial`; `outcome_unknown` nur, wenn eine Anweisung in Arbeit war.
Reproduktion (Sonde, Kontext im Hook abbrechen): (a) vor `DROP DATABASE` der Quelle: `outcome=outcome_unknown`, `source_state=partially_removed`, `target_state=complete`, `can_resume=false`, aber `next_step` empfiehlt "mit neuer Vorschau und resume=true fortsetzen". Die Quelltabellen sind dann weg; Fortsetzen ist falsch.
(b) vor `LOCK TABLES`: `outcome_unknown`, obwohl nichts in Arbeit war (Quelle intakt, Kopie vollständig). Die Richtung ist sicher (zu vorsichtig), aber vertragswidrig und der Folgetext widersprüchlich. Behebung: bei `drop_source` und nicht mehr zu fortsetzbarem Zustand einen eigenen `next_step`; Abbruch vor dem Senden einer Anweisung als `partial`/`canceled` melden oder den Vertrag anpassen.

**H-2: Beim Fortsetzen oder Löschen kann ein Abbruch des Aufrufers im Löschvorgang liegen.**
`internal/httpapi/dbcopy.go:112` übergibt `r.Context()`; ein getrennter Client bricht das Löschen zwischen `DROP TABLE` und `DROP DATABASE` ab (siehe H-1a) und erhält den Bericht nicht. Der Handoff nennt das ("Abbruch des Aufrufers verliert den Bericht"). Empfehlung: ab Beginn von `drop_source` vom Aufrufer-Kontext lösen (`context.WithoutCancel` mit eigenem Zeitlimit), damit ein Löschen entweder gar nicht beginnt oder zu Ende läuft.

**H-3: Der Einmal-Plan ist erneuerbar durch jede neue Vorschau.**
`dbcopy.go:218` ruft `plans.arm` bei jeder (nicht vorab geprüften) Vorschau, was den Verbrauch des Schlüssels `dbcopy:<digest>` löscht; `dbcopy.go:305` (`dcDigest`) enthält Treiber, Namen, Optionen und Anweisungen, aber weder Host noch Port.
Reproduktion (Sonde): Kopie `rp_e`->`rp_e_to` ausführen; erneute Ausführung derselben Bestätigung liefert `object_exists`; nach Löschen von `rp_e_to` und einer neuen Vorschau derselben Anfrage läuft die **alte** Bestätigung (gleicher Hash) wieder durch. Dasselbe passiert, wenn eine Vorschau auf einem anderen Server mit gleichen Namen und gleicher Anweisungsliste gemacht wird.
Das entspricht dem gemeinsamen Ledger der Vorgängerpakete und ist damit kein neuer Fehler; die Aussage des Vertrags "dieselbe Bestätigung wirkt kein zweites Mal" gilt nur bis zur nächsten Vorschau, und der Ledger liegt nur im Speicher. Empfehlung: Vertragstext präzisieren ("bis zu einer neuen Vorschau"), langfristig Host/Port in den Digest oder einen Nonce aufnehmen.

**H-4: Die Schreibsperre wirkt auf Leser und Schreiber der Quelle bis zu 10 Sekunden schon beim Warten.**
`LOCK TABLES` wartet unter `lock_wait_timeout = 10` (`internal/database/objectops.go:179`, vom `openOp` gesetzt). Reproduktion (Sonde): offene Transaktion mit gelesener Zeile in `t`, Umbenennung mit 12 s Zeitlimit; ein weiterer Leser auf `t` hängt, solange `LOCK TABLES` ansteht (Zeitüberschreitung nach 3 s). Das Ergebnis nach rund 10 s ist ehrlich: `partial`, `reason=lock_timeout`, Quelle intakt, Kopie vollständig.
Der Plan-Warntext erwähnt "Schreibsperre", nicht, dass auch Leser warten und der Betrieb der Quelle bis zu 10 Sekunden stockt. Empfehlung: Warnung ergänzen.

**H-5: PostgreSQL: Umbenennen/Kopieren des Schemas `public` ist ohne Warnung ausführbar.**
`dbcopy.go:155-175` (`dcName`) schließt `pg_*`, `information_schema` aus, nicht `public`. Reproduktion: Plan `database_rename` mit Quelle `public` liefert `executable=true`, `blockers=[]`. Erweiterungen, Standard-`search_path` und Anwendungen brechen. Die getippte Quellbestätigung schützt vor Versehen, aber eine Warnung im Plan fehlt.

**H-6: Handoff, Ehrlichkeit.** Der Handoff ist überwiegend ehrlich und nennt die offenen Punkte (kein Review, keine Läufe mit anderen Versionen, `lower_case_table_names`, große Datenbanken, Ledger im Speicher, Fenster vor `DROP DATABASE`). Abweichungen:
- Die Restrisiko-Aussage zum Löschfenster ist zu eng (siehe W-1: Definitionsänderungen, lange Datenphase).
- "Abbruch zwischen zwei Schritten: `partial`" gilt nicht durchgängig (H-1).
- "check-docs: siehe Abschlussbericht" ist hiermit belegt (1518 Dateien, 0 Fehler); "alle Pakete grün" und die Zahlen 49 Fixtures, 31 Echtantworten, Featurezahl 24 und SHA-256 stimmen.
- `go test -race ./...` über alle Pakete steht ausdrücklich offen; für database, httpapi, core ist es hier grün.

**H-7: Weitere kleine Beobachtungen.**
- Kopie (nicht Umbenennung) in MySQL/MariaDB verifiziert Objekte und Zeilenzahlen, keine Prüfsummen (`checksums=false`); der Vertrag sagt das ehrlich, der Meldungstext "kopiert und verifiziert" könnte stärker einschränken.
- Die Verifikation vergleicht Zeilenzahlen ohne gemeinsame Sperre; erst die Umbenennung prüft unter Sperre. Das ist so dokumentiert.
- Der Wächter `check-dbcopy-contract.py` akzeptiert ein später vorhandenes v25 nur, wenn v26 es enthält. Da v26 auf v24 gebaut ist, schlägt er bei der Integration mit DUMP-001 absichtlich fehl (bekannt, kein Befund); `contract_chain.py` braucht dann die Pins v24 und v25. `contracts/README.md` (Vertragsindex) und `docs/STATUS.md` sind laut Handoff unverändert und Sache des Leads.
- Nicht geprüft: Server mit `lower_case_table_names`, große Datenbanken, andere Serverversionen, PostgreSQL-Rollen ohne Superuser, Partitionen und Vererbung live, Browser.

## Positiv geprüft (ohne Befund)

- **Quoting und Namen:** MySQL-Quelle `` r`x; DROP DATABASE rp_d_victim; --'" `` nach `` t`y' OR 1=1 # `` mit Tabelle `` ta`b `` und Spalten `` c`ol ``: Umbenennung `completed`, Opferdatenbank unberührt, Zeile kopiert (MySQL und MariaDB). PostgreSQL-Schema `s"x; DROP SCHEMA public CASCADE; --'` nach `t'y"z` ebenso. `dcName` weist `/`, `\`, `.`, Steuerzeichen und NUL ab. Alle Bezeichner laufen durch `dbplan.QuoteIdentifier`.
- **Zielkollision:** ohne `resume` `object_exists` (409). Mit `resume` auf ein Ziel mit gleicher Struktur, gleicher Zeilenzahl, aber **anderen Daten** (`rp_g_to`): `partial`, `verification_failed`, `checksum_differs`, Quelle intakt, nichts gelöscht.
- **Rechte:** Benutzer ohne `DROP` auf der Quelle: Kopie vollständig, `outcome=partial`, `reason=permission_denied`, `source_state=intact`, `target_state=complete`, Sperre freigegeben (Folgeschreibzugriff möglich), Text ehrlich ("Quelle nach Behebung von Hand löschen"). Rechte beim Anlegen: `rejected`/`permission_denied` ohne Kontodaten in der Meldung (Autortest, wiederholt).
- **Sperrzeitüberschreitung:** `partial`/`lock_timeout`, Quelle intakt (Sonde H-4).
- **Bestätigung:** getippter Quellname, Aktion und Plan-Hash werden vor jeder Änderung geprüft (Autortests grün, Wiederholung identischer Bestätigung liefert 409/`object_exists`); Verbindungsdatenbank verlangt zusätzliche Bestätigung; TLS-Standard der Route ist `verify-full`.
- **Datenmodus:** `NO_AUTO_VALUE_ON_ZERO` beim Kopieren, generierte Spalten ausgelassen, Zähler aus der Quelle, Fremdschlüssel nach den Daten.
- **PostgreSQL-Schemakopie:** eine Transaktion mit Verifikation vor dem Commit, `rejected` ohne Rückstände bei Fehler (Autortests und Live-Läufe grün).
- **Konventionen:** additive Routen, `additionalProperties:false`, Bearer-Token, Fehlercodes wie in W-P08/W-P09/W-P19 (Plan, getippter Name, Plan-Hash, `plan_mismatch`, ehrliche Zustände); Fixtures nach `<Komponente>.<Name>.json` mit `invalid`-Gegenproben.

# Zusatzauftrag: DUMP-001-Nachbesserung `a0e5619` (Branch `feat/dump-objects`)

**Urteil: behebt W-1 aus `docs/handoffs/DUMP-001-review.md` korrekt, keine neuen Probleme gefunden.**

Geprüft per `git show`/Archiv-Kopie außerhalb der Dokumente-Ordner (nichts am Branch geändert):

- **Code:** `writeMySQLObject` (`internal/database/export_objects.go`, rund Zeile 977-990) schreibt nun vor jedem Objekt `SET SESSION sql_mode='<Modus>';`, für Sichten mit leerem Modus. Damit erbt die erste Sicht weder den Modus der letzten Routine noch den des Restore-Clients. Triggern, Routinen und Events bleibt der eigene gespeicherte Modus; am Ende der Objektfolge stellt `objectsEnd` den Modus des Dumps wieder her. Das ist auch die empfohlene Linie des Reviews.
- **Regressionsprüfung:** Der Livetest (`export_objects_live_test.go`) legt als letzte Prozedur `zz_nbe_p` unter `NO_BACKSLASH_ESCAPES` und danach `bs_view` mit Literal `'a\\b'` an. Mit der Korrektur: `DUMP-001 live proof passed` (MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6, Clientrestore je 18/18/16 Katalogzeilen gleich). **Ohne** die Korrektur (Zeile in einer Kopie zurückgenommen): rot mit `catalog mismatch`, `before: select 'a\\b'`, `after: select 'a\\\\b'`. Der Test fängt W-1 also tatsächlich.
- **Vertrag:** SHA-256 von `contracts/api-v0.25.0.json` ist `7d104dae5c5739808971c477c6f42dc5d111532b8c85f0aad15a3ef760554ded` und stimmt mit `contracts/README.md` und dem Handoff überein. Die Änderung ist rein additiv (neues Schema `ExportObjectErrorCode`, ergänzte Beschreibung); `check-dump-objects-contract.py` besteht (19 Fixtures), `check-docs.py` besteht (1483 Dateien, 0 Fehler), `go vet ./...` ohne Ausgabe.
- **Dokumentation:** `DUMP-OBJECTS-API.md` nennt die Grenzen jetzt (MariaDB-Aggregatfunktionen, PostgreSQL-Routinenkörper, Events und Zeitzone `SYSTEM`, `IF NOT EXISTS`, `delimiter`, konservative Rechteprüfung, Größen); der Handoff vermerkt die Nachbesserung ehrlich und sagt, dass sie nicht erneut geprüft war (hiermit nachgeholt).

Hinweise (keine Auflagen):
- Der neue Wächter für die Fehlercodes erkennt nur Codes, die als Literal in `public("export_object...")` stehen; anders erzeugte Codes würden nicht auffallen. Heute vollständig.
- Die Sicht wird unter leerem Modus angelegt und trägt damit nicht den Ursprungsmodus (`SHOW CREATE VIEW` liefert keinen); semantisch richtig, weil die Ausgabe modusunabhängig geschrieben wird.
- Beim Integrieren von v25 in v26 gilt weiterhin: v26 muss auf der **neuen** SHA-256 von v25 neu aufgebaut werden.

# Nachtrag: Re-Review der Nachbesserung `fcec8d9`

Stand: 01.11.2026. Geprüft ist `fcec8d9` (Merge in `review/obj-004`, Produktcode unverändert).

## Empfehlung

**Freigeben (mit Hinweisen).** W-1 und W-2 sind behoben, H-1, H-2, H-4 und H-5 sind wie beschrieben umgesetzt. Es gibt keinen Blocker und keinen neuen
Datenverlust-Befund, der nicht schon als Restrisiko im Vertrag steht. Die unten genannten Lücken des Definitionsvergleichs (N-1) sollten als bekannte Grenze
im Vertrag stehen, sind aber keine Auflage für die Integration.

## Eigene Läufe

| Befehl | Ergebnis |
| --- | --- |
| `go vet ./...`, `go test -count=1 ./...` | sauber, alle Pakete ok |
| `go test -race -count=1` für database, httpapi, core | ok (database 166 s) |
| `check-dbcopy-contract.py` | bestanden, 58 Fixtures, SHA-256 `5f65d7fc...fe3010` wie im Handoff |
| `check-docs.py` | 1528 Dateien, 0 Fehler |
| `test-dbcopy.py` aus Kopie außerhalb der Dokumente-Ordner | `dbcopy ok: 47 real engine results validated` (MySQL 8.4, MariaDB 12.3, PostgreSQL 18.6, inklusive neuer Läufe `guards`), keine Container zurück |
| Eigene Sonden (Go-Test in der Kopie, Wegwerfcontainer) | siehe unten |

## W-1 (Definitionsvergleich): behoben

Code: `myFingerprint` (Hashes je Gruppe Tabellen, Spalten, Indizes, Constraints, Fremdschlüssel, Routinen, Parameter, Trigger, Sichten, Ereignisse), Vergleich in
`sourceStill` vor dem Löschen und unter `LOCK TABLES` sowie `finalSourceCheck` vor `DROP DATABASE`. Meine drei Reproduktionen aus dem Erstreview sind jetzt
`partial`/`source_changed`, Quelle intakt, `mismatches` nennt `definition_changed` oder `objects_changed`. Die Hashes nutzen Längenpräfix und `NULL`-Marker,
Kollisionen durch Verkettung sind damit nicht möglich.

Zusätzliche Umgehungsversuche (Änderung im Hook `beforeLock`, MySQL 8.4 und MariaDB 12.3):

| Änderung | Ergebnis |
| --- | --- |
| nichts, `ANALYZE TABLE`, Einfügen und Löschen derselben Zeile | `completed` (kein Fehlalarm) |
| Spaltenreihenfolge, Spaltentyp, Zeichensatz-Konvertierung, Tabellen-Collation, Index hinzufügen, Triggerkörper | erkannt, Quelle bleibt |
| funktionaler Index geändert (MySQL) | erkannt, aber nur über `checksum_differs` (kein `definition_changed`) |
| **Partition hinzufügen** | **nicht erkannt**, `completed`, Partition fehlt in der Kopie |
| **CHECK-Ausdruck ändern** (gleicher Name) | **nicht erkannt**, `completed` |
| Index `DESC`, Index `INVISIBLE`/`IGNORED` | nicht erkannt, `completed` |
| Routinen- oder Ereigniskommentar | nicht erkannt, `completed` |
| Standard-Zeichensatz der Datenbank | nicht erkannt, `completed` |
| AUTO_INCREMENT-Zähler nach dem Kopieren erhöht (Zeile eingefügt und gelöscht) | nicht erkannt; Zähler der Kopie ist kleiner als der der Quelle |

**N-1 (Hinweis): Der Fingerabdruck deckt nicht alles ab.** Nicht erfasst sind Partitionierung (`information_schema.PARTITIONS`), CHECK-Ausdrücke
(`CHECK_CONSTRAINTS`), Indexrichtung und Sichtbarkeit, Kommentare von Routinen und Ereignissen, der Datenbank-Standardzeichensatz sowie der Zählerstand.
Diese Änderungen müssten in dem Zeitraum zwischen Kopie und Löschen erfolgen; Folge wäre ein stiller Verlust genau dieser Eigenschaft. Behebung klein:
`SHOW CREATE TABLE` je Tabelle (ohne `AUTO_INCREMENT=`) in den Hash aufnehmen, das deckt Partitionen, CHECKs, Indexeigenschaften ab; `SCHEMATA`-Zeile
ergänzen. Mindestens im Vertrag unter dem Zeitfenster als Grenze nennen.

**N-2 (Hinweis, nicht eindeutig geklärt): Trigger in meinem MariaDB-Probeschema.** In meiner Sonde (MariaDB, Tabelle mit CHECK, Partitionstabelle, Ereignis, Trigger
`BEFORE INSERT ... SET NEW.w = 1`) scheiterte schon die Kopie des Triggers (`database_error`), auch ohne Änderung; die Umbenennung blieb deshalb korrekt `partial`
mit Quelle intakt. Die Trigger der Autor-Fixtures laufen. Ich habe die Ursache (Probeschema oder echter Fehlalarm) nicht isoliert; ein Nachgehen mit minimalem Schema ist empfohlen.
Die Richtung ist sicher (kein Verlust).

## W-2 (Vertrag): behoben

`reason` ist in `DBCopyResult`, `DBCopyPhaseResult` und `DBCopyFailure` ein Enum (17 Werte), `DBCopyMismatch.reason` um `definition_changed` und `objects_changed`
erweitert, `allOf`-Invarianten: `completed` verlangt `verification=passed`, keine Fehler, kein `can_resume`, Zielzustand `complete`/`renamed`, Quelle `intact`/`removed`;
`rejected`/`partial`/`outcome_unknown` verlangen `reason`; `rejected` verlangt Quelle `intact`; `renamed` nur bei `database_rename` mit Quelle `removed`. Sieben neue
ungültige Fixtures und zwei neue gültige Echtfixtures (`source-changed`, `source-partially-removed`) laufen im Wächter. Go-Test `TestDBCopyReasonsAreInContract` gleicht die Gründe mit dem Code ab.

## H-1, H-2, H-4, H-5

- **H-1/H-2:** Abbruch vor der Löschphase ergibt `partial`/`canceled`, Quelle intakt, `next_step` ohne `resume` (Haken `beforeDrop`). Ab Beginn der Löschphase läuft ein eigener
  Kontext (`context.WithoutCancel`, 10 Minuten); ein Abbruch des Aufrufers unterbricht `DROP TABLE`/`DROP DATABASE` nicht mehr. Livetests `guards` decken das ab. Beim Fehlschlag nach begonnenem Löschen sagt `next_step` ausdrücklich "kein resume".
  Beobachtung: nach dem Lösch-Start gilt auch die Zeitbegrenzung des Aufrufers nicht mehr (Ausführungs-`timeout_ms`); das steht in der Plan-Warnung (höchstens 10 Minuten).
- **H-4:** Plan-Warnung nennt die Blockade der Leser bis 10 s und die Abkopplung.
- **H-5:** `public` wird beim Umbenennen blockiert, beim Kopieren mit Warnung.
- H-3 bleibt wie erklärt (bekannte Einschränkung, Vertrag: "bis zur nächsten Vorschau").

## Flaky-Gegenprüfung `TestSQLiteSimulationTimeoutRollsBackWithoutUnknown`

Der Test liegt in `internal/database/sqlbatch_test.go` und ist von OBJ-004 nicht berührt (kein Diff in sqlbatch). Auf `main` (Archivkopie): 30 Läufe, 15 Läufe mit `-race` und 20 Läufe
mit `-race` unter sechs CPU-Last-Prozessen, alle grün; der einmalige Fehler ließ sich nicht reproduzieren. Der Test arbeitet mit `TimeoutMS = 300`, ist also zeitempfindlich;
vorbestehende Flakiness unter Last ist plausibel, ein Bezug zu OBJ-004 besteht nicht. Vollständiger Lauf `go test ./...` und `-race` auf dem Branch waren grün.

## Offen

Nicht geprüft: andere Serverversionen, `lower_case_table_names`, große Datenbanken, Browser, PostgreSQL ohne Superuser. Bei der Integration v26 auf die neue SHA-256 von v25 neu bauen.

# Gegenprüfung `6f04366` vor der Integration

Stand: 24.12.2026, unabhängig vom Autor der Nachbesserung (neue Sitzung). Geprüft: `git diff fcec8d9 6f04366`.

**Ergebnis: N-1 behoben, freigegeben.**

- `SHOW CREATE TABLE` je Basistabelle (ohne `AUTO_INCREMENT=`), Datenbank-Standardzeichensatz sowie Routinen- und Ereigniskommentare
  gehen in den Fingerabdruck ein. Nicht-Basistabellen (z. B. MariaDB-Sequenzen) blockieren weiter als „objects_changed“.
- Bei geänderten Namen wird der Fingerabdruck übersprungen, die Löschung bleibt trotzdem verhindert (`!unchanged`).
- Bekannte Grenze: Der `AUTO_INCREMENT`-Zähler zählt nicht mit.
- `go test -race -count=1 ./internal/database` nach der Integration auf heutigem `main`: ok (228,7 s).
- Die Livetests `mixed` und `fingerprint` (MySQL, MariaDB) laufen in der CI (`dbcopy.yml`).

Bei der Integration geändert: Die Planverbrauchs-Prüfung nutzt jetzt das gemeinsame `PlanLedger` von `main` (Fehler des Speichers bricht ab),
Vertrag 0.26 ist auf 0.25 neu aufgebaut.
