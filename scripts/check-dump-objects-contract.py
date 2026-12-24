#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Guard API 0.25 (DUMP-001): v24 plus additive object options on the v21 export; fixtures."""
import importlib.util
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / 'scripts'))
import contract_chain  # noqa: E402

source = importlib.util.spec_from_file_location('export_guard', ROOT / 'scripts/check-export-contract.py')
guard = importlib.util.module_from_spec(source)
source.loader.exec_module(guard)
CHANGED = {'ExtendedExportRequest'}
# The capability answer of /api/v21 is validated strictly by shipped clients and stays frozen;
# the extended answer has its own schemas and path.
WIDENED = {'ExtendedExportDriverCapabilities': 'ObjectExportDriverCapabilities', 'ExtendedExportCapabilities': 'ObjectExportCapabilities'}
ADDED = {'ExportObjectErrorCode', *WIDENED.values()}


def main():
    contract_chain.check(25)
    old, new = contract_chain.spec(24), contract_chain.spec(25)
    assert new['info']['version'] == '0.25.0'
    assert set(new['paths']) - set(old['paths']) == {'/api/v25/capabilities'}
    changed = {n for n in new['components']['schemas'] if new['components']['schemas'][n] != old['components']['schemas'].get(n)}
    assert changed == CHANGED | ADDED, changed
    assert not ADDED & set(old['components']['schemas'])
    # Widening only: every property of the old schemas stays, definer gains `preserve`.
    for source_name, name in [('ExtendedExportRequest', 'ExtendedExportRequest'), *WIDENED.items()]:
        before, after = old['components']['schemas'][source_name], new['components']['schemas'][name]
        assert set(before['properties']) <= set(after['properties']), name
        assert after['additionalProperties'] is False, name
        assert all(key in after['required'] for key in before['required']), name
    props = new['components']['schemas']['ExtendedExportRequest']['properties']
    assert props['definer']['enum'] == ['omit', 'preserve']
    assert props['objects']['items']['enum'] == ['views', 'routines', 'triggers', 'events']

    def walk(node):
        if isinstance(node, dict):
            if '$ref' in node:
                guard.base.resolve(new, node['$ref'])
            for item in node.values():
                walk(item)
        elif isinstance(node, list):
            for item in node:
                walk(item)
    walk(new)
    # The Go constants match the contract.
    core = (ROOT / 'internal/core/export.go').read_text() + (ROOT / 'internal/core/export_extended.go').read_text()
    assert 'ExportObjectsContractVersion = "0.25.0"' in core
    assert re.search(r'ExportMaxObjects = 5000\b', core) and re.search(r'ExportMaxObjectBytes = 4 << 20\b', core)
    caps = new['components']['schemas']['ObjectExportCapabilities']['properties']
    assert caps['max_objects']['const'] == 5000 and caps['max_object_bytes']['const'] == 4 << 20
    # Every public object error code in the Go sources is in the contract enum and vice versa.
    sources = (ROOT / 'internal/database/export_objects.go').read_text() + (ROOT / 'internal/database/export.go').read_text()
    codes = set(re.findall(r'public\("(export_object[a-z_]*)"', sources))
    assert codes == set(new['components']['schemas']['ExportObjectErrorCode']['enum']), codes
    count = 0
    for path in sorted((ROOT / 'contracts/fixtures/dump-objects').glob('*.json')):
        name = path.name.split('.')[0]
        valid = guard.validate(new['components']['schemas'][name], json.loads(path.read_text()), new)
        assert valid != path.name.endswith('.invalid.json'), path.name
        count += 1
    assert count >= 15
    print(f'Frozen v1-v24 bytes, cumulative v25 (objects option, definer preserve, /api/v25/capabilities), {count} fixtures passed.')


if __name__ == '__main__':
    main()
