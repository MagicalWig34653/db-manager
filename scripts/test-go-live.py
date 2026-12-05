#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Run the whole Go suite (`go test -v ./...`) with every live test enabled.

A plain `go test -v ./...` skips about 180 of 800 tests, because the live tests need disposable MySQL, MariaDB and
PostgreSQL servers with TLS and a state database. This script starts them through scripts/dbfix.py (lean, memory
limited, one fixture set per host) and runs the complete suite once against them, so the live tests really run.
Only explicit opt-in tests (stress, heap measurement, review demonstrations) and the few that need a specially
configured server (monitor, second server without TLS) stay skipped; the run fails if 20 % or more are skipped.
"""
from pathlib import Path
import re
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
from dbfix import Fixtures, PASSWORD, ROOT  # noqa: E402

MAX_SKIP_SHARE = 0.2
RESULT = re.compile(r'^\s*--- (PASS|FAIL|SKIP): (\S+)')


def summary(lines):
    """(run, skipped names) from `go test -v` output, counting subtests like the orchestrator's validator."""
    results = [match.groups() for match in map(RESULT.match, lines) if match]
    return len(results), [name for state, name in results if state == 'SKIP']


def main():
    subprocess.run(['docker', 'info', '--format', '{{.ServerVersion}}'], check=True, stdout=subprocess.DEVNULL)
    with Fixtures('go-live') as fx, Fixtures('go-state', systems=('maria',)) as state:
        env = fx.environment()
        # The state store gets its own MariaDB so its migrations and runtime users never meet the engine tests.
        env.update({'DBM_TEST_STATE_PORT': state.ports['maria'], 'DBM_TEST_STATE_CA_FILE': str(state.fixture_dir / 'ca.pem'),
                    'DBM_TEST_STATE_ROOT_PASSWORD': PASSWORD})
        # -p 1: the packages share the fixture servers; the database package alone needs about 400 s.
        process = subprocess.Popen(['go', 'test', '-count=1', '-p', '1', '-timeout', '40m', '-v', './...'], cwd=ROOT,
                                   env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        lines = []
        for line in process.stdout:
            sys.stdout.write(line)
            lines.append(line)
        process.wait()
    total, skipped = summary(lines)
    print(f'go live: {total} tests, {len(skipped)} skipped: ' + ', '.join(skipped), flush=True)
    if process.returncode:
        raise SystemExit(process.returncode)
    if not total or len(skipped) >= MAX_SKIP_SHARE * total:
        raise SystemExit(f'go live: {len(skipped)} of {total} tests skipped, live fixtures not used')


if __name__ == '__main__':
    main()
