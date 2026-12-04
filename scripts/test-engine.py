#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Exercise only disposable, uniquely named database containers and fixtures."""
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(Path(__file__).resolve().parent))
import dbfix  # noqa: E402
from dbfix import (MARIADB_LEAN, REQUIRED_FREE_MIB, TLS, available_mib, docker_vm_available_mib,  # noqa: E402,F401
                   host_lock, memory_wait_seconds, wait_for_memory)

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

# Shared-VM guard (lean flags, hard limits, free-memory wait, one fixture set per host) lives in dbfix.py; the engine
# keeps its own limits because it runs four fixtures at once, including the second MariaDB without TLS.
MEMORY_LIMIT_MIB = {'mysql': 512, 'maria': 320, 'postgres': 256, 'no_tls': 320}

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

def memory_report(name, peak, stat, events):
    return dbfix.memory_report(name, peak, stat, events, limits=MEMORY_LIMIT_MIB)

def report_peaks(containers):
    dbfix.report_peaks(containers, limits=MEMORY_LIMIT_MIB)

def main():
    run('docker', 'ps', '--format', '{{.Names}} {{.Status}}')
    with host_lock():
        free = wait_for_memory(docker_vm_available_mib, timeout=memory_wait_seconds())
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
