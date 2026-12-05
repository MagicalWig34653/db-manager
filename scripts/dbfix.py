#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Reusable disposable database fixtures for package test scripts.

Starts MySQL 8.4, MariaDB 12.3 and PostgreSQL 18.6 (own throw-away CA, server
certificate with SAN localhost, TLS on) plus a SQLite directory. Every resource
carries the unique prefix ``dbmanager-<package>-<hex>`` and the label
``dbmanager.task=<package>``; cleanup removes only resources created here.

Usage pattern for a package script::

    from dbfix import Fixtures
    with Fixtures('w-p07', systems=('mysql', 'maria', 'postgres')) as fx:
        env = fx.environment()   # DBM_TEST_*_PORT, DBM_TEST_CA_FILE, DBM_TEST_SQLITE_DIR
        subprocess.run(['go', 'test', ...], env=env, cwd=fx.root, check=True)
"""
import contextlib
import fcntl
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parent.parent
PASSWORD = 'public-b1-fixture'
CA_SUBJECT = '/CN=DB Manager Test CA'
ALL_SYSTEMS = ('mysql', 'maria', 'postgres')
PACKAGE_PATTERN = re.compile(r'^[a-z0-9][a-z0-9-]{0,24}$')

# The Docker VM is shared (Colima with 4 GiB, several other projects' database containers). With the image defaults
# MySQL alone took about 400 MiB (performance schema, 128 MiB buffer pool, temptable RAM up to 1 GiB) and was OOM-killed
# mid-run. Every fixture therefore runs lean and under a hard per-container limit; MySQL keeps headroom because
# test-monitor.py switches the performance schema back on (mysqld honours the last occurrence of an option).
MEMORY_LIMIT_MIB = {'mysql': 640, 'maria': 384, 'postgres': 256}
REQUIRED_FREE_MIB = 768
TLS = ['--ssl-ca=/fixture/ca.pem', '--ssl-cert=/fixture/server.pem', '--ssl-key=/fixture/server.key']
MYSQL_LEAN = ['--performance-schema=OFF', '--innodb-buffer-pool-size=64M', '--innodb-log-buffer-size=8M',
              '--temptable-max-ram=64M', '--key-buffer-size=8M', '--table-open-cache=400']
MARIADB_LEAN = ['--innodb-buffer-pool-size=64M', '--innodb-log-buffer-size=8M', '--aria-pagecache-buffer-size=8M',
                '--key-buffer-size=8M']

# name -> (image, port, env, server command, owner of /fixture)
SPECS = {
    'mysql': ('mysql:8.4', 3306,
              ['MYSQL_ROOT_PASSWORD=' + PASSWORD, 'MYSQL_ROOT_HOST=%', 'MYSQL_DATABASE=probe'],
              ['mysqld', *TLS, *MYSQL_LEAN], 'mysql'),
    'maria': ('mariadb:12.3', 3306,
              ['MARIADB_ROOT_PASSWORD=' + PASSWORD, 'MARIADB_DATABASE=probe'],
              ['mariadbd', *TLS, *MARIADB_LEAN], 'mysql'),
    'postgres': ('postgres:18.6-alpine', 5432,
                 ['POSTGRES_PASSWORD=' + PASSWORD, 'POSTGRES_DB=probe'],
                 ['postgres', '-c', 'ssl=on', '-c', 'ssl_cert_file=/fixture/server.pem', '-c', 'ssl_key_file=/fixture/server.key',
                  '-c', 'shared_buffers=32MB'], 'postgres'),
}


def run(*args, **kwargs):
    kwargs.setdefault('check', True)
    return subprocess.run(args, **kwargs)


def quiet(*args, **kwargs):
    return run(*args, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **kwargs)


def create_ca(directory):
    """Write ca.pem, server.pem and server.key (SAN localhost) into directory."""
    d = Path(directory)
    quiet('openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', CA_SUBJECT,
          '-keyout', str(d / 'ca.key'), '-out', str(d / 'ca.pem'))
    quiet('openssl', 'req', '-newkey', 'rsa:2048', '-nodes', '-subj', '/CN=localhost',
          '-keyout', str(d / 'server.key'), '-out', str(d / 'server.csr'))
    (d / 'ext.cnf').write_text('subjectAltName=DNS:localhost\nextendedKeyUsage=serverAuth\n')
    quiet('openssl', 'x509', '-req', '-days', '1', '-in', str(d / 'server.csr'), '-CA', str(d / 'ca.pem'),
          '-CAkey', str(d / 'ca.key'), '-CAcreateserial', '-extfile', str(d / 'ext.cnf'), '-out', str(d / 'server.pem'))


def create_args(prefix, package, name, container):
    """docker create arguments for one fixture, with a hard memory limit (no swap beyond it)."""
    image, port, variables, command, owner = SPECS[name]
    limit = '%dm' % MEMORY_LIMIT_MIB[name]
    args = ['docker', 'create', '--name', container, '--label', 'dbmanager.task=' + package,
            '--label', 'dbmanager.fixture=' + prefix, '-p', '127.0.0.1::' + str(port),
            '--memory=' + limit, '--memory-swap=' + limit, '--entrypoint', '/bin/sh']
    for variable in variables:
        args += ['-e', variable]
    script = ('chown -R ' + owner + ' /fixture && chmod 600 /fixture/server.key && '
              'exec /usr/local/bin/docker-entrypoint.sh "$@"')
    return args + [image, '-c', script, 'fixture'] + command


def available_mib(meminfo):
    for line in meminfo.splitlines():
        if line.startswith('MemAvailable:'):
            return int(line.split()[1]) // 1024
    raise RuntimeError('MemAvailable missing in /proc/meminfo')


def docker_vm_available_mib(image='postgres:18.6-alpine'):
    """Free memory of the Docker host (inside Colima/Docker Desktop: the VM, not the Mac)."""
    return available_mib(subprocess.check_output(['docker', 'run', '--rm', '--entrypoint', 'cat', image, '/proc/meminfo'], text=True))


def wait_for_memory(read, timeout, poll=15, sleep=time.sleep, now=time.monotonic, required=REQUIRED_FREE_MIB):
    """Wait until the Docker host has `required` MiB available; afterwards fail as an environment error."""
    start = now()
    while True:
        free = read()
        if free >= required:
            return free
        if now() - start >= timeout:
            raise RuntimeError(f'Test environment: the Docker host has only {free} MiB available, the fixtures need '
                               f'{required} MiB (waited {timeout} s). Stop other database containers or give the VM more memory.')
        print(f'fixtures: waiting for Docker memory, {free} of {required} MiB available', flush=True)
        sleep(poll)


def memory_wait_seconds():
    return int(os.environ.get('DBM_TEST_MEMORY_WAIT_S', '1800'))


def default_lock_path():
    return os.environ.get('DBM_TEST_FIXTURE_LOCK') or str(Path.home() / '.cache' / 'dbmanager-fixtures.lock')


_held_locks = {}


@contextlib.contextmanager
def host_lock(path=None, wait=True):
    """At most one fixture set per host (parallel validations doubled the VM load and triggered the OOM killer).

    Shared by test-engine.py and every Fixtures user; reentrant within one process, so nested Fixtures work."""
    path = Path(path or default_lock_path()).resolve()
    if path in _held_locks:
        _held_locks[path] += 1
        try:
            yield
        finally:
            _held_locks[path] -= 1
        return
    path.parent.mkdir(parents=True, exist_ok=True)
    with open(path, 'a') as handle:
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            if not wait:
                raise RuntimeError('another fixture run holds ' + str(path))
            print('fixtures: waiting for another fixture run to finish (' + str(path) + ')', flush=True)
            fcntl.flock(handle, fcntl.LOCK_EX)
        _held_locks[path] = 1
        try:
            yield
        finally:
            del _held_locks[path]
            fcntl.flock(handle, fcntl.LOCK_UN)


def memory_report(name, peak, stat, events, limits=MEMORY_LIMIT_MIB):
    """One line from cgroup v2 memory.peak, memory.stat and memory.events. The peak includes page cache, which the
    cgroup reclaims at the limit; only OOM kills mean the limit was too small."""
    fields = lambda text: dict(line.split() for line in text.splitlines() if len(line.split()) == 2)
    anon, events = int(fields(stat)['anon']), fields(events)
    return (f'fixture memory {name}: peak {int(peak) // 1048576} MiB incl. page cache of {limits[name]} MiB limit, '
            f'process memory {anon // 1048576} MiB at the end, limit reached {events["max"]} times, OOM kills {events["oom_kill"]}')


def report_peaks(containers, limits=MEMORY_LIMIT_MIB):
    """Print each fixture's memory against its limit; best effort."""
    for container in containers:
        files = [subprocess.run(['docker', 'exec', container, 'cat', '/sys/fs/cgroup/' + f], capture_output=True, text=True)
                 for f in ('memory.peak', 'memory.stat', 'memory.events')]
        if all(f.returncode == 0 for f in files):
            try:
                print(memory_report(container.rsplit('-', 1)[1], *(f.stdout for f in files), limits=limits), flush=True)
            except (KeyError, ValueError):
                pass


def ready_command(name, container):
    if name == 'postgres':
        # TCP, not the socket: the image's temporary bootstrap server listens on the socket only.
        return ['docker', 'exec', container, 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres', '-d', 'probe']
    admin = 'mysqladmin' if name == 'mysql' else 'mariadb-admin'
    ssl = '--ssl-mode=REQUIRED' if name == 'mysql' else '--skip-ssl'
    return ['docker', 'exec', container, admin, ssl, '--protocol=tcp', '--host=127.0.0.1', '--user=root',
            '--password=' + PASSWORD, 'ping']


class Fixtures:
    """Context manager owning containers, CA files and the SQLite directory."""

    def __init__(self, package, systems=ALL_SYSTEMS, attempts=240):
        if not PACKAGE_PATTERN.match(package):
            raise ValueError('package must match ' + PACKAGE_PATTERN.pattern)
        unknown = set(systems) - set(SPECS)
        if unknown:
            raise ValueError('unknown systems: ' + ', '.join(sorted(unknown)))
        self.package = package
        self.systems = tuple(systems)
        self.attempts = attempts
        self.prefix = 'dbmanager-' + package + '-' + secrets.token_hex(4)
        self.root = ROOT
        self.containers = []
        self.ports = {}
        self._tmp = None
        self._guard = contextlib.ExitStack()
        self.fixture_dir = None
        self.sqlite_dir = None

    def __enter__(self):
        self._tmp = tempfile.TemporaryDirectory(prefix=self.prefix + '-')
        base = Path(self._tmp.name)
        self.fixture_dir = base / 'tls'
        self.sqlite_dir = base / 'sqlite'
        self.fixture_dir.mkdir()
        self.sqlite_dir.mkdir()
        try:
            if self.systems:
                self._guard.enter_context(host_lock())
                required = min(REQUIRED_FREE_MIB, sum(MEMORY_LIMIT_MIB[name] for name in self.systems))
                wait_for_memory(lambda: docker_vm_available_mib(SPECS[self.systems[0]][0]), memory_wait_seconds(),
                                required=required)
                create_ca(self.fixture_dir)
            for name in self.systems:
                self._start(name)
        except BaseException:
            self.cleanup()
            raise
        return self

    def __exit__(self, *exc):
        self.cleanup()
        return False

    def _start(self, name):
        port = SPECS[name][1]
        container = self.prefix + '-' + name
        args = create_args(self.prefix, self.package, name, container)
        self.containers.append(container)  # register first so a failed create is still cleaned
        quiet(*args)
        quiet('docker', 'cp', str(self.fixture_dir), container + ':/fixture')
        quiet('docker', 'start', container)
        for _ in range(self.attempts):
            if subprocess.run(ready_command(name, container), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0:
                break
            time.sleep(.5)
        else:
            run('docker', 'logs', '--tail', '25', container)
            raise RuntimeError('Disposable database startup failed: ' + name)
        inspected = json.loads(subprocess.check_output(['docker', 'inspect', container], text=True))[0]
        self.ports[name] = inspected['NetworkSettings']['Ports'][str(port) + '/tcp'][0]['HostPort']

    def environment(self, base=None):
        """Environment for child processes; names match the existing Go live tests."""
        env = dict(os.environ if base is None else base)
        if self.systems:
            env['DBM_TEST_CA_FILE'] = str(self.fixture_dir / 'ca.pem')
        for name, port in self.ports.items():
            env['DBM_TEST_' + name.upper() + '_PORT'] = port
        env['DBM_TEST_SQLITE_DIR'] = str(self.sqlite_dir)
        env['DBM_TEST_PASSWORD'] = PASSWORD
        return env

    def cleanup(self):
        """Remove only the containers and directories created by this instance."""
        failures = []
        report_peaks(self.containers)
        for container in reversed(self.containers):
            result = subprocess.run(['docker', 'rm', '-f', '-v', container], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            if result.returncode != 0:
                failures.append(container)
        self.containers = failures
        try:
            if self._tmp is not None:
                self._tmp.cleanup()
                self._tmp = None
        finally:
            self._guard.close()
        if failures:
            raise RuntimeError('Could not remove containers: ' + ', '.join(failures))

    def leftovers(self):
        """Names of containers carrying this instance's label (should be empty after cleanup)."""
        out = subprocess.check_output(['docker', 'ps', '-a', '--filter', 'label=dbmanager.fixture=' + self.prefix,
                                       '--format', '{{.Names}}'], text=True)
        return out.split()
