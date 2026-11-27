# Drittanbieterhinweise des Swift-Treiberspikes

Stand: 27.11.2026. Gilt für `spikes/drivers/swift` (Untersuchungsabhängigkeiten, keine
Produktverteilung). Eigener Code: AGPL-3.0-only. Alle `*.txt`-Dateien in diesem Verzeichnis sind
**unveränderte** Originaltexte der Upstream-Projekte; ihre Prüfsummen prüft
`scripts/check-swift-spike-notices.py` (CI-Workflow „Documentation“). Wer den Spike oder daraus
gebaute Binärdateien weitergibt, muss dieses Verzeichnis vollständig beilegen.

## BoringSSL in diesem Abhängigkeitsgraphen

Zwei Pakete bringen je eine eigene, vendorte BoringSSL-Kopie mit (`Package.resolved`):

| Paket | Version (Revision) | Vendorter BoringSSL-Stand | Lizenz der Kopie |
| --- | --- | --- | --- |
| swift-nio-ssl (Modul `CNIOBoringSSL`) | `2.37.8` (`e6f8ff479955f619238063b7897269997e739fa6`) | `8eb25be6fa18d475291122887a7bccd3762ff236` | Apache-2.0 |
| swift-crypto (Modul `CCryptoBoringSSL`) | `4.5.2` | `0226f30467f540a3f62ef48d453f93927da199b6` | Apache-2.0 |

Die Revisionen stehen in `Sources/CNIOBoringSSL/hash.txt` bzw. `Sources/CCryptoBoringSSL/hash.txt`
der aufgelösten Pakete. Beide Upstream-Revisionen tragen denselben `LICENSE`-Text.

## Beigelegte Originaltexte

| Datei | Herkunft | SHA-256 |
| --- | --- | --- |
| `boringssl-LICENSE.txt` | `LICENSE` von BoringSSL, identisch bei `8eb25be6…` und `0226f304…`: Apache License 2.0 plus Go-Lizenz für Testcode (wird nicht in libcrypto/libssl kompiliert) | `827c8d8fc207c2392794eef9e00fe246f9f61fdcc132556c275be3dd8c3cd97f` |
| `boringssl-fiat-LICENSE.txt` | `third_party/fiat/LICENSE` von BoringSSL (Fiat-Crypto-Code, Apache-2.0, Copyright 2015-2020 the fiat-crypto authors) | `9eacbcb81be660840c714a560a9d65ba07913db98dd4baf969f78dd499fdd60f` |
| `swift-nio-ssl-LICENSE.txt` | `LICENSE.txt` von swift-nio-ssl 2.37.8: Apache-2.0 | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `swift-nio-ssl-NOTICE.txt` | `NOTICE.txt` von swift-nio-ssl 2.37.8, **unverändert** | `03e8ca5c65a3df21fe1ab48eef91bca7d370db56c290d8ef16eaaa09ba322abe` |
| `swift-crypto-LICENSE.txt` | `LICENSE.txt` von swift-crypto 4.5.2: Apache-2.0 | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `swift-crypto-NOTICE.txt` | `NOTICE.txt` von swift-crypto 4.5.2, **unverändert** | `b3ddc2ae068e76b3beb71be03c0400f90090f9469aa491bf7b1ac42320af37b8` |

Das Paket swift-nio-ssl liefert selbst keine `LICENSE`-Datei für BoringSSL mit (es gibt kein
`Sources/CNIOBoringSSL/LICENSE`). Der maßgebliche Text stammt deshalb aus dem BoringSSL-Upstream
bei der oben genannten Revision (`boringssl.googlesource.com`) und stimmt bytegleich mit der
Beilage der Apple-App überein.

## Copyright-Inhaber in den vendorten Quellen

Die Quelldateien nennen im Kopf unter anderem: The BoringSSL Authors; The OpenSSL Project Authors
(übernommener Code, seit OpenSSL 3.0 unter Apache-2.0); Oracle and/or its affiliates; Nokia;
Intel Corporation/Intel Inc; Arm Ltd; Brian Smith; Robert Nagy; the HRSS authors; die
fiat-crypto authors; Apple Inc. and the SwiftNIO/SwiftCrypto project authors. Bei swift-nio-ssl
2.37.8 tragen 534 Dateien den Kopf „Licensed under the Apache License, Version 2.0“, bei swift-crypto
4.5.2 sind es 491; erzeugte Assemblerdateien (`gen/`) und `.inc`-Fragmente fallen unter dieselbe
Lizenz aus `boringssl-LICENSE.txt`.

## Der veraltete Lizenzverweis in `swift-nio-ssl-NOTICE.txt`

Die Upstream-NOTICE beschreibt BoringSSL weiterhin als „Combination ISC and OpenSSL license“. Das
ist für den hier gepinnten Stand **veraltet** und wurde absichtlich **unverändert** gelassen
(Upstream-NOTICE wird nicht umgeschrieben):

- swift-nio-ssl 2.37.5 vendorte BoringSSL `817ab07e…` mit altem Lizenzmix: 323 Dateien mit
  OpenSSL-Lizenztext, 200 mit ISC-Text, keine mit Apache-2.0-Kopf.
- swift-nio-ssl 2.37.6 und höher (hier 2.37.8) vendort `8eb25be6…`: 534 Dateien mit
  Apache-2.0-Kopf, keine mit OpenSSL-Lizenztext oder ISC-Text (im Quellbaum nachgezählt).
- BoringSSL hat seine Lizenz im Upstream auf Apache-2.0 umgestellt; der geltende Text ist
  `boringssl-LICENSE.txt`. „ISC und OpenSSL“ in der NOTICE beschreibt nur noch den früheren Stand.

Folge für dieses Projekt: Maßgeblich sind der Apache-2.0-Text und die Copyright-Köpfe der Quellen, nicht
der Satz in der NOTICE. Die Apache-Bedingungen (Lizenztext und NOTICE beilegen, Änderungen kennzeichnen)
sind durch dieses Verzeichnis abgedeckt. Dies ist eine technische Einordnung, keine Rechtsberatung.

## Container-Image

Das Go-Container-Image (`Dockerfile`) enthält weder den Swift-Spike noch BoringSSL; `spikes` steht in
`.dockerignore`. Das Image bringt daher keine BoringSSL-Texte mit und behauptet dies auch nicht; seine
Lizenzbeilage (`/usr/share/licenses/db-manager/`) deckt nur den Go-Graphen ab. Die
`check-swift-spike-notices.py`-Prüfung schlägt fehl, falls das Dockerfile künftig aus `spikes/` kopiert,
ohne dass diese Texte mitgeliefert werden.

## Stand der Apple-App (nur gelesen)

Die App `db-manager-apple` bindet swift-nio-ssl `15e0b9e495786807272dd4891fa4bac76aa43034` mit demselben
BoringSSL-Stand `8eb25be6…` und liefert denselben `LICENSE`-Text (SHA-256 wie oben) sowie die
unveränderte NOTICE (SHA-256 `03e8ca5c…`, identisch mit swift-nio-ssl 2.37.8) in den
Ressourcen `ThirdParty/swift-nio-ssl/` mit. Diese Prüfung war rein lesend.
