#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Run the OBJ-004 database copy and rename suites on MySQL 8.4, MariaDB 12.3 and PostgreSQL 18.6.

The database systems start one after the other (one disposable container at a time). Real engine
results are dumped and validated against the v26 schemas. SQLite is unsupported and covered by the
Go unit tests (capability reason, no connection).
"""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from dbfix import Fixtures, ROOT  # noqa: E402

spec = importlib.util.spec_from_file_location('check_dbcopy', ROOT / 'scripts/check-dbcopy-contract.py')
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)

SYSTEMS = (('mysql', 'mysql'), ('maria', 'maria'), ('postgres', 'postgres'))
# What every system must have produced (kind of the dumped value).
REQUIRED = {
    'mysql': {'plan', 'plan-rename', 'result', 'result-rename', 'result-partial', 'result-partial-objects', 'result-resumed', 'result-canceled', 'result-timeout', 'result-rejected'},
    'maria': {'plan', 'plan-rename', 'result', 'result-rename', 'result-partial', 'result-partial-objects', 'result-resumed', 'result-canceled', 'result-timeout', 'result-rejected'},
    'postgres': {'plan', 'plan-rename', 'plan-database', 'result', 'result-rename', 'result-rejected', 'result-unknown', 'result-database', 'result-rename-database'},
}


def component(kind):
    if kind.startswith('plan'):
        return 'DBCopyPlan'
    if kind.startswith('result'):
        return 'DBCopyResult'
    return {'capabilities': 'DBCopyCapabilities', 'error': 'Error'}.get(kind)


def go_test(env, pattern, dump, package='./internal/database'):
    env = dict(env, DBM_DBCOPY_DUMP=dump)
    subprocess.run(['go', 'test', '-race', '-count=1', '-v', package, '-run', pattern], env=env, cwd=ROOT, check=True)


def main():
    keep = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else None  # optional directory that keeps the dumps
    subprocess.run(['docker', 'ps', '--format', '{{.Names}} {{.Status}}'], check=True)
    with tempfile.TemporaryDirectory(prefix='dbmanager-obj-004-dump-') as scratch:
        dump = str(keep or scratch)
        Path(dump).mkdir(parents=True, exist_ok=True)
        go_test(os.environ.copy(), 'TestDBCopy', dump)
        go_test(os.environ.copy(), 'TestDBCopyHTTP', dump, './internal/httpapi')
        for label, name in SYSTEMS:
            with Fixtures('obj-004', systems=(label,)) as fx:
                go_test(fx.environment(), 'TestLiveDBCopy/' + name, dump)
            left = subprocess.check_output(['docker', 'ps', '-a', '--filter', 'label=dbmanager.fixture=' + fx.prefix, '--format', '{{.Names}}'], text=True).split()
            assert not left, left
        spec26 = check.load()
        seen = {}
        for path in sorted(Path(dump).glob('*.json')):
            test, kind, _ = path.name.rsplit('.', 2)
            target = component(kind)
            assert target, path.name
            problems = check.validate(target, json.loads(path.read_text()), spec26)
            assert not problems, (path.name, problems)
            seen.setdefault(test, set()).add(kind)
        for label, _ in SYSTEMS:
            have = set().union(*(kinds for test, kinds in seen.items() if test.startswith('TestLiveDBCopy_' + label)))
            missing = REQUIRED[label] - have
            assert not missing, (label, missing)
        assert any('capabilities' in kinds for kinds in seen.values()), seen
        total = sum(len(kinds) for kinds in seen.values())
        print(f'dbcopy ok: {total} real engine results validated against API 0.26 for {sorted(seen)}')


if __name__ == '__main__':
    main()
