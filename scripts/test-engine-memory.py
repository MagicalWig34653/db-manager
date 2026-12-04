#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Unit tests (no Docker) for the memory guard of scripts/test-engine.py and scripts/dbfix.py.

Background: on a shared Docker VM (Colima, 4 GiB, several other database containers) the default-configured MySQL
fixture was killed by the OOM killer mid-run (exit 137, OOMKilled=true). The fixtures must therefore run with a lean
server configuration and a hard memory limit, wait for enough free VM memory before starting, and never run as two
fixture sets at once on one host."""
import importlib.util
from pathlib import Path
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('engine', Path(__file__).resolve().parent / 'test-engine.py')
engine = importlib.util.module_from_spec(spec)
spec.loader.exec_module(engine)
sys.path.insert(0, str(Path(__file__).resolve().parent))
import dbfix  # noqa: E402

MEMINFO = 'MemTotal:        3999232 kB\nMemFree:          137216 kB\nMemAvailable:     354304 kB\nBuffers:            1024 kB\n'


def flag_mib(command, prefix):
    """Size in MiB of a --flag=<n>M / -c name=<n>MB server option."""
    for item in command:
        if item.startswith(prefix):
            value = item[len(prefix):].upper().rstrip('B')
            assert value.endswith('M'), item
            return int(value[:-1])
    raise AssertionError(prefix + ' missing in ' + ' '.join(command))


class FixtureMemory(unittest.TestCase):
    def specs(self):
        return {name: (image, command) for name, image, _, _, command, _ in engine.fixture_specs()}

    def test_every_fixture_has_a_hard_limit_within_the_budget(self):
        names = [name for name, *_ in engine.fixture_specs()]
        self.assertEqual(sorted(names), sorted(engine.MEMORY_LIMIT_MIB))
        for name, limit in engine.MEMORY_LIMIT_MIB.items():
            args = engine.create_args('p', name, 'image', 3306, [], ['server'], 'mysql')
            self.assertIn('--memory=%dm' % limit, args)
            self.assertIn('--memory-swap=%dm' % limit, args)
        self.assertLessEqual(sum(engine.MEMORY_LIMIT_MIB.values()), 1536)
        self.assertLessEqual(engine.REQUIRED_FREE_MIB, sum(engine.MEMORY_LIMIT_MIB.values()))

    def test_mysql_runs_without_performance_schema_and_with_small_buffers(self):
        command = self.specs()['mysql'][1]
        self.assertIn('--performance-schema=OFF', command)
        self.assertLessEqual(flag_mib(command, '--innodb-buffer-pool-size='), 64)
        self.assertLessEqual(flag_mib(command, '--temptable-max-ram='), 64)
        self.assertLessEqual(flag_mib(command, '--innodb-log-buffer-size='), 16)

    def test_mariadb_fixtures_use_small_buffers(self):
        for name in ('maria', 'no_tls'):
            command = self.specs()[name][1]
            self.assertLessEqual(flag_mib(command, '--innodb-buffer-pool-size='), 64, name)
            self.assertLessEqual(flag_mib(command, '--aria-pagecache-buffer-size='), 16, name)
            self.assertLessEqual(flag_mib(command, '--key-buffer-size='), 16, name)

    def test_postgres_uses_small_shared_buffers(self):
        self.assertLessEqual(flag_mib(self.specs()['postgres'][1], 'shared_buffers='), 32)

    def test_meminfo_available(self):
        self.assertEqual(engine.available_mib(MEMINFO), 346)

    def test_wait_for_memory_returns_once_enough_is_free(self):
        values = iter([100, 200, engine.REQUIRED_FREE_MIB])
        slept = []
        got = engine.wait_for_memory(lambda: next(values), timeout=60, poll=5, sleep=slept.append, now=lambda: 0)
        self.assertEqual(got, engine.REQUIRED_FREE_MIB)
        self.assertEqual(slept, [5, 5])

    def test_wait_for_memory_fails_as_environment_error(self):
        clock = iter([0, 0, 30, 61])
        with self.assertRaises(RuntimeError) as caught:
            engine.wait_for_memory(lambda: 346, timeout=60, poll=30, sleep=lambda _: None, now=lambda: next(clock))
        message = str(caught.exception)
        self.assertIn('Test environment', message)
        self.assertIn('346 MiB', message)
        self.assertIn(str(engine.REQUIRED_FREE_MIB) + ' MiB', message)

    def test_memory_report_separates_page_cache_from_process_memory(self):
        # memory.peak counts the page cache that the cgroup reclaims at its limit; "512 of 512 MiB" alone looked like
        # an OOM risk although no process was killed (CI run of 524ae42).
        line = engine.memory_report('mysql', '536870912\n', 'anon 220200960\nfile 300000000\n',
                                    'low 0\nhigh 0\nmax 42\noom 0\noom_kill 0\n')
        self.assertEqual(line, 'fixture memory mysql: peak 512 MiB incl. page cache of 512 MiB limit, '
                               'process memory 210 MiB at the end, limit reached 42 times, OOM kills 0')

    def test_only_one_fixture_set_per_host(self):
        import subprocess
        other = ('import sys; sys.path.insert(0, sys.argv[1]); import dbfix\n'
                 'with dbfix.host_lock(sys.argv[2], wait=False): pass')
        scripts = str(Path(__file__).resolve().parent)
        with tempfile.TemporaryDirectory() as directory:
            lock = Path(directory) / 'fixtures.lock'
            with engine.host_lock(lock, wait=False):
                held = subprocess.run([sys.executable, '-c', other, scripts, str(lock)], capture_output=True, text=True)
                self.assertNotEqual(held.returncode, 0)
                self.assertIn('another fixture run', held.stderr)
            free = subprocess.run([sys.executable, '-c', other, scripts, str(lock)], capture_output=True, text=True)
            self.assertEqual(free.returncode, 0, free.stderr)


class DbfixMemory(unittest.TestCase):
    """The package scripts (testbefehl_db) start their fixtures through dbfix.py; same shared-VM rules as test-engine."""

    def test_every_dbfix_fixture_runs_lean_under_a_hard_limit(self):
        self.assertEqual(sorted(dbfix.SPECS), sorted(dbfix.MEMORY_LIMIT_MIB))
        mysql = dbfix.SPECS['mysql'][3]
        self.assertIn('--performance-schema=OFF', mysql)
        self.assertLessEqual(flag_mib(mysql, '--innodb-buffer-pool-size='), 64)
        self.assertLessEqual(flag_mib(mysql, '--temptable-max-ram='), 64)
        maria = dbfix.SPECS['maria'][3]
        self.assertLessEqual(flag_mib(maria, '--innodb-buffer-pool-size='), 64)
        self.assertLessEqual(flag_mib(maria, '--aria-pagecache-buffer-size='), 16)
        self.assertLessEqual(flag_mib(dbfix.SPECS['postgres'][3], 'shared_buffers='), 32)
        for name, limit in dbfix.MEMORY_LIMIT_MIB.items():
            args = dbfix.create_args('p', 'pkg', name, 'container')
            self.assertIn('--memory=%dm' % limit, args)
            self.assertIn('--memory-swap=%dm' % limit, args)

    def test_monitor_can_still_enable_the_performance_schema(self):
        # test-monitor.py appends --performance-schema=ON; mysqld honours the last occurrence of an option.
        command = dbfix.SPECS['mysql'][3] + ['--performance-schema=ON']
        self.assertGreater(command.index('--performance-schema=ON'), command.index('--performance-schema=OFF'))

    def test_engine_uses_the_shared_guard(self):
        self.assertIs(engine.wait_for_memory, dbfix.wait_for_memory)
        self.assertIs(engine.host_lock, dbfix.host_lock)

    def test_host_lock_is_reentrant_within_one_process(self):
        # A script holding the fixture lock may open a second Fixtures (nested); that must not deadlock.
        with tempfile.TemporaryDirectory() as directory:
            lock = Path(directory) / 'fixtures.lock'
            with dbfix.host_lock(lock, wait=False):
                with dbfix.host_lock(lock, wait=False):
                    pass


if __name__ == '__main__':
    unittest.main()
