#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Prove scripts/dbfix.py: start fixtures, run the v6 reference case, verify cleanup."""
from pathlib import Path
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(Path(__file__).resolve().parent))
import dbfix  # noqa: E402
from dbfix import Fixtures, ROOT  # noqa: E402


def bootstrap_is_not_ready():
    """The postgres image first runs a socket-only bootstrap server; that must not count as ready."""
    prefix = 'dbmanager-w-p01-ready-' + str(time.time_ns())
    with dbfix.host_lock(), tempfile.TemporaryDirectory(prefix=prefix) as scratch:
        fixture = Path(scratch) / 'tls'
        fixture.mkdir()
        dbfix.create_ca(fixture)
        barrier = Path(scratch) / 'barrier.sh'
        barrier.write_text('touch /fixture/waiting\nwhile [ ! -e /fixture/release ]; do sleep 0.1; done\n')

        def wait(command):
            for _ in range(240):
                if subprocess.run(command, capture_output=True).returncode == 0:
                    return
                time.sleep(.5)
            raise AssertionError('timeout: ' + ' '.join(command))

        try:
            dbfix.quiet(*dbfix.create_args(prefix, 'w-p01', 'postgres', prefix))
            dbfix.quiet('docker', 'cp', str(fixture), prefix + ':/fixture')
            dbfix.quiet('docker', 'cp', str(barrier), prefix + ':/docker-entrypoint-initdb.d/00_barrier.sh')
            dbfix.quiet('docker', 'start', prefix)
            wait(['docker', 'exec', prefix, 'test', '-e', '/fixture/waiting'])
            ready = dbfix.ready_command('postgres', prefix)
            assert subprocess.run(ready, capture_output=True).returncode != 0, 'bootstrap server reported as ready'
            dbfix.quiet('docker', 'exec', prefix, 'touch', '/fixture/release')
            wait(ready)
        finally:
            subprocess.run(['docker', 'rm', '-f', '-v', prefix], capture_output=True)
    print('dbfix ok: socket-only postgres bootstrap is not ready, final TCP server is')


def main():
    subprocess.run(['docker', 'ps', '--format', '{{.Names}} {{.Status}}'], check=True)
    bootstrap_is_not_ready()
    prefix = None
    with Fixtures('w-p01') as fx:
        prefix = fx.prefix
        env = fx.environment()
        for name in ('mysql', 'maria', 'postgres'):
            assert env['DBM_TEST_' + name.upper() + '_PORT'].isdigit(), name
        assert Path(env['DBM_TEST_CA_FILE']).is_file() and Path(env['DBM_TEST_SQLITE_DIR']).is_dir()
        assert len(fx.containers) == 3 and all(c.startswith(prefix) for c in fx.containers)
        subprocess.run(['go', 'test', '-race', '-count=1', '-v', './internal/database', '-run', 'TestLiveCreate'], env=env, cwd=ROOT, check=True)
        tmp = Path(env['DBM_TEST_CA_FILE']).parent.parent
    left = subprocess.check_output(['docker', 'ps', '-a', '--filter', 'label=dbmanager.fixture=' + prefix, '--format', '{{.Names}}'], text=True).split()
    assert not left, left
    assert not tmp.exists(), tmp
    print('dbfix ok: containers and temp directory removed (' + prefix + ')')


if __name__ == '__main__':
    main()
