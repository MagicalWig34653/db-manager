#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Guard the additive v26 contract (database copy and rename, OBJ-004) and its fixtures.

v26 is built cumulatively on v24, the latest version of this branch. A v25 (DUMP-001) is not part of
this branch; if api-v0.25.0.json exists at integration, v26 must additionally contain all of its paths
and schemas (the lead rebuilds v26 on top of it and pins v24/v25 here).
"""
import hashlib
import importlib.util
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / 'scripts'))
import contract_chain  # noqa: E402

base_spec = importlib.util.spec_from_file_location('object_guard', ROOT / 'scripts/check-object-ops-contract.py')
previous = importlib.util.module_from_spec(base_spec)
base_spec.loader.exec_module(previous)

V24_SHA256 = 'e2f2e057f341e52d23b9ec098c2a1b04e5f90dd18f5e560cbfaad844f463da7a'
ROUTES = {
    '/api/v26/capabilities', '/api/v26/databases/copy', '/api/v26/databases/copy/plan',
    '/api/v26/databases/rename', '/api/v26/databases/rename/plan',
}
FIXTURES = ROOT / 'contracts/fixtures/dbcopy'


def load():
    return json.loads((ROOT / 'contracts/api-v0.26.0.json').read_text())


def validate(component, value, spec=None):
    spec = spec or load()
    return previous.errors(spec, {'$ref': '#/components/schemas/' + component}, value)


def main():
    contract_chain.check(24)
    data = (ROOT / 'contracts/api-v0.24.0.json').read_bytes()
    assert hashlib.sha256(data).hexdigest() == V24_SHA256, 'api-v0.24.0.json'
    spec = load()
    old = json.loads(data)
    assert spec['info']['version'] == '0.26.0'
    for name, route in old['paths'].items():
        assert spec['paths'][name] == route, name
    for name, schema in old['components']['schemas'].items():
        assert spec['components']['schemas'][name] == schema, name
    assert spec['components']['securitySchemes'] == old['components']['securitySchemes']
    optional = ROOT / 'contracts/api-v0.25.0.json'
    if optional.exists():
        mid = json.loads(optional.read_text())
        for name, route in mid['paths'].items():
            assert spec['paths'].get(name) == route, ('v25', name)
        for name, schema in mid['components']['schemas'].items():
            assert spec['components']['schemas'].get(name) == schema, ('v25', name)
    added = set(spec['paths']) - set(old['paths'])
    if optional.exists():
        added -= set(json.loads(optional.read_text())['paths'])
    assert added == ROUTES, added ^ ROUTES
    for route in ROUTES:
        for operation in spec['paths'][route].values():
            assert operation['security'] == [{'bearerAuth': []}], route
            assert {'200', '400', '404', '409', '422', 'default'} <= set(operation['responses']), route
    for name, schema in spec['components']['schemas'].items():
        if name.startswith(('DBCopy', 'DBRename')) and schema.get('type') == 'object':
            assert schema['additionalProperties'] is False, name

    def walk(node):
        if isinstance(node, dict):
            if '$ref' in node:
                previous.resolve(spec, node['$ref'])
            for value in node.values():
                walk(value)
        elif isinstance(node, list):
            for value in node:
                walk(value)
    walk(spec)
    # Request schemas carry no free SQL and no unreviewed fields.
    for name in ('DBCopyRequest', 'DBRenameRequest', 'DBCopyExecuteRequest', 'DBRenameExecuteRequest'):
        props = set(spec['components']['schemas'][name]['properties'])
        assert not ({'sql', 'statements', 'query'} & props), name
    assert 'content' not in spec['components']['schemas']['DBRenameRequest']['properties']
    assert 'include' not in spec['components']['schemas']['DBRenameExecuteRequest']['properties']
    # Fixtures: <component>.<name>.json valid; <component>.<name>.invalid.json must be rejected.
    checked = 0
    for path in sorted(FIXTURES.glob('*.json')):
        component, _, rest = path.name.partition('.')
        problems = validate(component, json.loads(path.read_text()), spec)
        if rest.endswith('.invalid.json'):
            assert problems, f'{path.name} must be rejected'
        else:
            assert not problems, f'{path.name}: {problems}'
        checked += 1
    assert checked >= 20, checked
    digest = hashlib.sha256((ROOT / 'contracts/api-v0.26.0.json').read_bytes()).hexdigest()
    print(f'Additive v26 routes, strict schemas, v1-v24 chain and {checked} fixtures passed; SHA256 {digest}')


if __name__ == '__main__':
    main()
