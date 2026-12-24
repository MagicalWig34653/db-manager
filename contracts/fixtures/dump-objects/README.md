# DUMP-001-Vertragsfixtures

Die Anfragefixtures verwenden ausschließlich markierte Platzhalter und keine Verbindungsdaten.
Sie prüfen gültige und ungültige Objektoptionen gegen API 0.25 (`scripts/check-dump-objects-contract.py`).
`ExtendedExportCapabilities.actual.json` ist die tatsächliche Antwort von `GET /api/v21/capabilities`;
`TestExtendedExportCapabilitiesMatchContractFixture` im Paket `internal/httpapi` vergleicht sie bytegenau
als JSON mit der laufenden Implementierung, der Wächter validiert sie gegen das Schema.
Der Livenachweis liegt in `scripts/test-dump-objects.py`.

Eigener Code: SPDX-License-Identifier: AGPL-3.0-only.
