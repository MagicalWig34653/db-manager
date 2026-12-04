#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Exercise only disposable, uniquely named database containers and fixtures."""
import contextlib
import fcntl
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parent.parent

def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)

def stopped(containers):
    """Fixture containers that are no longer running, with exit code and OOM flag."""
    dead = []
    for container in containers:
        state = json.loads(subprocess.check_output(['docker', 'inspect', '-f', '{{json .State}}', container], text=True))
        if not state.get('Running'):
            dead.append(f"{container}: exit {state.get('ExitCode')}, OOMKilled={state.get('OOMKilled')}")
    return dead

def run_watched(args, containers, poll=10, **kwargs):
    """Run the tests, but stop at once when a fixture database dies.

    A database killed under the tests (for example by the Docker VM's OOM killer when the VM is shared with other
    database containers) otherwise turns every later live test into a connection failure or a hang until the go test
    timeout, which looks like a product bug. Exit 137 without OOMKilled=true is a SIGKILL from outside the container,
    typically the VM's global OOM killer (see dmesg in the VM)."""
    process = subprocess.Popen(args, start_new_session=True, **kwargs)
    dead = []
    while True:
        try:
            process.wait(timeout=poll)
        except subprocess.TimeoutExpired:
            pass
        dead = stopped(containers)
        if process.returncode is not None or dead:
            break
    if process.returncode is None:
        os.killpg(process.pid, signal.SIGTERM)
        try:
            process.wait(timeout=30)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGKILL)
            process.wait()
    if dead:
        raise RuntimeError('Test environment failure: fixture database stopped during the run: ' + '; '.join(dead))
    if process.returncode:
        raise subprocess.CalledProcessError(process.returncode, args)

# The Docker VM is shared (Colima with 4 GiB, several other projects' database containers). With the image defaults the
# MySQL fixture alone took about 400 MiB (performance schema, 128 MiB buffer pool, temptable RAM up to 1 GiB) and was
# OOM-killed mid-run (exit 137, OOMKilled=true). The fixtures therefore run lean, under a hard per-container limit,
# only after enough free VM memory is seen, and as at most one fixture set per host.
MEMORY_LIMIT_MIB = {'mysql': 512, 'maria': 320, 'postgres': 256, 'no_tls': 320}
REQUIRED_FREE_MIB = 768
MARIADB_LEAN = ['--innodb-buffer-pool-size=64M', '--innodb-log-buffer-size=8M', '--aria-pagecache-buffer-size=8M',
                '--key-buffer-size=8M']
TLS = ['--ssl-ca=/fixture/ca.pem', '--ssl-cert=/fixture/server.pem', '--ssl-key=/fixture/server.key']

def fixture_specs():
    """(name, image, port, environment, server command, owner of /fixture) for every fixture database."""
    return [
        ('mysql', 'mysql:8.4', 3306, ['MYSQL_ROOT_PASSWORD=public-b1-fixture','MYSQL_ROOT_HOST=%','MYSQL_DATABASE=probe'],
         ['mysqld', *TLS, '--performance-schema=OFF', '--innodb-buffer-pool-size=64M', '--innodb-log-buffer-size=8M',
          '--temptable-max-ram=64M', '--key-buffer-size=8M', '--table-open-cache=400'], 'mysql'),
        ('maria', 'mariadb:12.3', 3306, ['MARIADB_ROOT_PASSWORD=public-b1-fixture','MARIADB_DATABASE=probe'],
         ['mariadbd', *TLS, *MARIADB_LEAN], 'mysql'),
        ('postgres', 'postgres:18.6-alpine', 5432, ['POSTGRES_PASSWORD=public-b1-fixture','POSTGRES_DB=probe'],
         ['postgres','-c','ssl=on','-c','ssl_cert_file=/fixture/server.pem','-c','ssl_key_file=/fixture/server.key',
          '-c','shared_buffers=32MB'], 'postgres'),
        ('no_tls', 'mariadb:12.3', 3306, ['MARIADB_ROOT_PASSWORD=public-b1-fixture','MARIADB_DATABASE=probe'],
         ['mariadbd', '--skip-ssl', *MARIADB_LEAN], 'mysql'),
    ]

def create_args(prefix, name, image, port, variables, command, user):
    limit = '%dm' % MEMORY_LIMIT_MIB[name]
    args = ['docker','create','--name',prefix+'-'+name,'--label','dbmanager.task=B1','-p',f'127.0.0.1::{port}',
            '--memory='+limit,'--memory-swap='+limit,'--entrypoint','/bin/sh']
    for variable in variables: args += ['-e',variable]
    script = f'chown -R {user} /fixture && chmod 600 /fixture/server.key && exec /usr/local/bin/docker-entrypoint.sh "$@"'
    return args + [image,'-c',script,'fixture'] + command

def available_mib(meminfo):
    for line in meminfo.splitlines():
        if line.startswith('MemAvailable:'):
            return int(line.split()[1]) // 1024
    raise RuntimeError('MemAvailable missing in /proc/meminfo')

def docker_vm_available_mib():
    """Free memory of the Docker host (inside Colima/Docker Desktop: the VM, not the Mac)."""
    return available_mib(subprocess.check_output(['docker','run','--rm','--entrypoint','cat','postgres:18.6-alpine','/proc/meminfo'], text=True))

def wait_for_memory(read, timeout, poll=15, sleep=time.sleep, now=time.monotonic):
    """Wait until the Docker host has REQUIRED_FREE_MIB available; afterwards fail as an environment error."""
    start = now()
    while True:
        free = read()
        if free >= REQUIRED_FREE_MIB:
            return free
        if now() - start >= timeout:
            raise RuntimeError(f'Test environment: the Docker host has only {free} MiB available, the fixtures need '
                               f'{REQUIRED_FREE_MIB} MiB (waited {timeout} s). Stop other database containers or give the VM more memory.')
        print(f'test-engine: waiting for Docker memory, {free} of {REQUIRED_FREE_MIB} MiB available', flush=True)
        sleep(poll)

@contextlib.contextmanager
def host_lock(path, wait=True):
    """At most one fixture set of this script per host (parallel validations doubled the VM load)."""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    with open(path, 'w') as handle:
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            if not wait:
                raise RuntimeError('another test-engine.py run holds ' + str(path))
            print('test-engine: waiting for another test-engine.py run to finish', flush=True)
            fcntl.flock(handle, fcntl.LOCK_EX)
        try:
            yield
        finally:
            fcntl.flock(handle, fcntl.LOCK_UN)

def memory_report(name, peak, stat, events):
    """One line from cgroup v2 memory.peak, memory.stat and memory.events. The peak includes page cache, which the
    cgroup reclaims at the limit; only OOM kills mean the limit was too small."""
    fields = lambda text: dict(line.split() for line in text.splitlines() if len(line.split()) == 2)
    anon, events = int(fields(stat)['anon']), fields(events)
    return (f'fixture memory {name}: peak {int(peak) // 1048576} MiB incl. page cache of {MEMORY_LIMIT_MIB[name]} MiB limit, '
            f'process memory {anon // 1048576} MiB at the end, limit reached {events["max"]} times, OOM kills {events["oom_kill"]}')

def report_peaks(containers):
    """Print each fixture's memory against its limit; best effort."""
    for container in containers:
        files = [subprocess.run(['docker','exec',container,'cat','/sys/fs/cgroup/'+f],capture_output=True,text=True)
                 for f in ('memory.peak','memory.stat','memory.events')]
        if all(f.returncode == 0 for f in files):
            try:
                print(memory_report(container.rsplit('-', 1)[1], *(f.stdout for f in files)), flush=True)
            except (KeyError, ValueError):
                pass

def main():
    run('docker', 'ps', '--format', '{{.Names}} {{.Status}}')
    lock = os.environ.get('DBM_TEST_ENGINE_LOCK', str(Path.home()/'.cache'/'dbmanager-test-engine.lock'))
    with host_lock(lock):
        free = wait_for_memory(docker_vm_available_mib, timeout=int(os.environ.get('DBM_TEST_MEMORY_WAIT_S', '1800')))
        print(f'test-engine: {free} MiB available on the Docker host, fixture limits {sum(MEMORY_LIMIT_MIB.values())} MiB', flush=True)
        run_fixtures()

def run_fixtures():
    prefix = 'dbmanager-engine-' + secrets.token_hex(4)
    owned = []
    with tempfile.TemporaryDirectory(prefix=prefix) as directory:
        fixture = Path(directory)
        run('openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=DB Manager Test CA', '-keyout', str(fixture/'ca.key'), '-out', str(fixture/'ca.pem'), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        run('openssl', 'req', '-newkey', 'rsa:2048', '-nodes', '-subj', '/CN=localhost', '-keyout', str(fixture/'server.key'), '-out', str(fixture/'server.csr'), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        (fixture/'ext.cnf').write_text('subjectAltName=DNS:localhost\nextendedKeyUsage=serverAuth\n')
        run('openssl', 'x509', '-req', '-days', '1', '-in', str(fixture/'server.csr'), '-CA', str(fixture/'ca.pem'), '-CAkey', str(fixture/'ca.key'), '-CAcreateserial', '-extfile', str(fixture/'ext.cnf'), '-out', str(fixture/'server.pem'), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        environment = os.environ.copy()
        environment['DBM_TEST_CA_FILE'] = str(fixture/'ca.pem')
        environment['DBM_TEST_PASSWORD'] = 'public-b1-fixture'
        try:
            for name, image, port, variables, command, user in fixture_specs():
                container = prefix+'-'+name
                run(*create_args(prefix, name, image, port, variables, command, user),stdout=subprocess.DEVNULL);owned.append(container)
                run('docker','cp',str(fixture),container+':/fixture',stdout=subprocess.DEVNULL)
                run('docker','start',container,stdout=subprocess.DEVNULL)
                for _ in range(120):
                    if name=='postgres': check=['docker','exec',container,'pg_isready','-U','postgres','-d','probe']
                    else: check=['docker','exec',container,'mysqladmin' if name=='mysql' else 'mariadb-admin','--ssl-mode=REQUIRED' if name=='mysql' else '--skip-ssl','--protocol=tcp','--host=127.0.0.1','--user=root','--password=public-b1-fixture','ping']
                    if subprocess.run(check,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode==0: break
                    time.sleep(.5)
                else:
                    run('docker','logs','--tail','25',container)
                    raise RuntimeError('Disposable database startup failed: '+name)
                bindings=json.loads(subprocess.check_output(['docker','inspect',container],text=True))[0]['NetworkSettings']['Ports']
                environment['DBM_TEST_'+name.upper()+'_PORT']=bindings[str(port)+'/tcp'][0]['HostPort']
            # The whole live package needs about 390 s on an idle CI runner (TestLargeImportLiveMemoryBudget alone
            # about 170 s), already 65 % of go test's 10 min default; a loaded host exceeded it without any hang.
            run_watched(['go','test','-count=1','-timeout','30m','-v','./internal/database'],owned,env=environment,cwd=ROOT)
        finally:
            report_peaks(owned)
            for container in reversed(owned):
                subprocess.run(['docker','rm','-f','-v',container],stdout=subprocess.DEVNULL,check=True)

if __name__=='__main__': main()
