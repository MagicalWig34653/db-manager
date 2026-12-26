#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Selects the test level of a change and judges the result (.github/workflows/tests.yml).

docs: only texts. small: all Go tests, browser path, image build and the live checks of the touched read-mostly areas.
full: everything. Anything that is not clearly harmless is full (login, rights, secrets, encryption, migrations,
deleting, deploy, CI and test tools, dependencies, shared code, unknown files).

    test_level.py select      write level/areas/site of the current GitHub event to GITHUB_OUTPUT
    test_level.py run AREA    run the checks of one area
    test_level.py gate        exit 1 unless every job needed for the level succeeded (env NEEDS = toJSON(needs))
    test_level.py nightly     start a full run unless the current main commit already has one
"""
import json
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

JOBS = ('level', 'docs', 'go', 'live', 'web', 'deploy', 'site', 'image')


def _checks(contract, test, *args):
    return [[f'scripts/check-{contract}-contract.py'], [f'scripts/test-{test}.py', *args]]


# Areas that may run alone after a small change: reading, inserting and creating only.
SMALL = {
    'overview': _checks('overview', 'overview'),
    'table': _checks('table', 'table-browse'),
    'structure': _checks('structure', 'structure'),
    'monitor': _checks('monitor', 'monitor'),
    'serveradmin': _checks('server-admin', 'server-admin'),
    'export': _checks('export', 'export', '--live'),
    'extended-export': _checks('extended-export', 'extended-export', '--live') + _checks('dump-objects', 'dump-objects'),
    'insert': _checks('insert', 'row-insert'),
    'create': _checks('create', 'create'),
}
AREAS = SMALL | {
    'accounts': _checks('accounts', 'accounts'),
    'columns': _checks('columns', 'columns'),
    'config-store': _checks('config-store', 'config-store'),
    'dbcopy': _checks('dbcopy', 'dbcopy'),
    'engine': [['scripts/test-engine-memory.py'], ['scripts/test-engine.py'], ['scripts/test-engine-container.py']],
    'go-live': [['scripts/test-go-live.py']],
    'import': _checks('import', 'import', '--live'),
    'indexes': _checks('indexes', 'indexes'),
    'maintenance': _checks('maintenance', 'maintenance'),
    'mutations': _checks('mutation', 'row-mutations'),
    'object-ops': _checks('object-ops', 'object-ops'),
    'partitions': _checks('partitions', 'partitions'),
    'programs': _checks('programs', 'programs'),
    'rows-bulk': _checks('rows-bulk', 'rows-bulk'),
    'search': _checks('search', 'search'),
    'sqlbatch': _checks('sqlbatch', 'sqlbatch'),
}
# File stem in internal/{core,database,httpapi} -> areas. Review suites (review_*, wave*_*) deliberately do not match.
_VARIANT = r'(_(mysql|postgres|sqlite|test|live_test|plan))?'
STEMS = [
    (re.compile(r'overview' + _VARIANT), ['overview']),
    (re.compile(r'table(_(browse|metadata|test))?'), ['table']),
    (re.compile(r'structure' + _VARIANT), ['structure']),
    (re.compile(r'monitor(_(details|test))?'), ['monitor']),
    (re.compile(r'serveradmin' + _VARIANT), ['serveradmin']),
    (re.compile(r'export(_(details|format|objects|rows|text|extended))?(_(test|live_test))?'), ['export', 'extended-export']),
    (re.compile(r'insert' + _VARIANT), ['insert']),
    (re.compile(r'create' + _VARIANT), ['create']),
]
_GO = re.compile(r'internal/(?:core|database|httpapi)/([a-z0-9_]+)\.go')


_NOISE = re.compile(r'//[^\n]*|/\*.*?\*/|"(?:\\.|[^"\\\n])*"|`[^`]*`', re.S)
_DECLARATION = re.compile(r'^(?:func (?:\([^)]*\) )?|type |const |var )([A-Za-z_]\w*)', re.M)
_BLOCK = re.compile(r'^(?:const|var|type) \(\n(.*?)^\)', re.M | re.S)


def _code(path):
    return _NOISE.sub('""', path.read_text())


def _area_of(path):
    match = _GO.fullmatch(path)
    for pattern, areas in STEMS:
        if match and pattern.fullmatch(match[1]):
            return areas
    return []


def used_elsewhere(path, areas):
    """True when production code outside `areas` uses a name declared in `path`: then it is shared code.
    Matches by name, so a coincidence errs towards full. A missing file (deleted, renamed) counts as shared."""
    source = ROOT / path
    if not source.is_file():
        return True
    code = _code(source)
    names = set(_DECLARATION.findall(code))
    for block in _BLOCK.findall(code):
        names |= set(re.findall(r'^\t([A-Za-z_]\w*)', block, re.M))
    names = {n for n in names if not n.startswith('register')}      # route wiring in httpapi/features.go
    if not names:
        return False
    wanted = re.compile(r'\b(?:' + '|'.join(sorted(names)) + r')\b')
    for folder in ('cmd', 'internal'):
        for other in (ROOT / folder).rglob('*.go'):
            name = other.relative_to(ROOT).as_posix()
            if name == path or name.endswith('_test.go') or set(_area_of(name)) & set(areas):
                continue
            if wanted.search(_code(other)):
                return True
    return False


def is_docs(path):
    if path.startswith(('internal/', 'site/', 'tests/', '.github/')):
        return False
    return path.startswith('docs/') or path.endswith('.md')


def _small_areas(path):
    """(areas, site) of a harmless file, or None = full."""
    if is_docs(path):
        return [], False
    if path.startswith('site/'):
        dependency = path.rsplit('/', 1)[-1] in ('package.json', 'package-lock.json', 'requirements.lock')
        return None if dependency else ([], True)
    if re.fullmatch(r'tests/web-runtime/[a-z-]+\.spec\.ts', path):
        return [], False
    areas = _area_of(path)
    if not areas or (not path.endswith('_test.go') and used_elsewhere(path, areas)):
        return None
    if path.endswith('_test.go') and not (ROOT / path).is_file():
        return None
    return areas, False


def select(paths, force=False):
    found = [_small_areas(p) for p in paths]
    if force or not paths or None in found:
        return {'level': 'full', 'areas': sorted(AREAS), 'site': True}
    if all(is_docs(p) for p in paths):
        return {'level': 'docs', 'areas': [], 'site': False}
    return {'level': 'small', 'areas': sorted({a for areas, _ in found for a in areas}), 'site': any(s for _, s in found)}


def expected(outputs):
    """Jobs that have to succeed for the outputs of the level job."""
    level = outputs.get('level')
    if level == 'docs':
        return ['docs']
    jobs = ['docs', 'go', 'web', 'image']
    if outputs.get('areas') != '[]':
        jobs.append('live')
    if outputs.get('site') == 'true':
        jobs.append('site')
    if level != 'small':
        jobs.append('deploy')
    return jobs


def gate(needs):
    """Problems as text; empty = green. Jobs skipped on purpose are fine, failed or cancelled ones never."""
    level = needs.get('level', {})
    if level.get('result') != 'success' or level.get('outputs', {}).get('level') not in ('docs', 'small', 'full'):
        return ['level selection did not succeed']
    required = expected(level['outputs'])
    return [f'{job}: {info["result"]}' for job, info in needs.items()
            if info['result'] != 'success' and (job in required or info['result'] != 'skipped')]


def _git_changes(*revisions):
    out = subprocess.run(['git', 'diff', '--name-only', '--no-renames', '-z', *revisions], capture_output=True, check=True)
    return [p for p in out.stdout.decode().split('\0') if p]


def changed_paths(event_name, event, ref):
    """Changed files of the event, or [] (= full) where there is nothing reliable to compare with."""
    if event_name == 'pull_request':
        return _git_changes('HEAD^1', 'HEAD')       # merge commit of the pull request against its base
    if event_name == 'push' and ref.startswith('refs/heads/'):
        try:
            return _git_changes(event['before'], event['after'])
        except (subprocess.CalledProcessError, KeyError):
            return []                               # new branch or rewritten history
    return []                                       # tags, manual and nightly runs


def _gh(*args):
    return subprocess.run(['gh', *args], capture_output=True, text=True, check=True).stdout


def nightly():
    repo, sha = os.environ['GITHUB_REPOSITORY'], os.environ['GITHUB_SHA']
    runs = json.loads(_gh('api', f'repos/{repo}/actions/workflows/tests.yml/runs?head_sha={sha}&status=success'))
    for run in runs['workflow_runs']:
        jobs = json.loads(_gh('api', f'repos/{repo}/actions/runs/{run["id"]}/jobs?per_page=100'))['jobs']
        if any(j['name'] == 'test-scope (full)' and j['conclusion'] == 'success' for j in jobs):
            print(f'{sha} already has a green full run: {run["html_url"]}')
            return
    _gh('workflow', 'run', 'tests.yml', '--repo', repo, '--ref', 'main')
    print(f'full run started for {sha}')


def main(argv):
    command = argv[0] if argv else ''
    if command == 'run':
        for script, *args in AREAS[argv[1]]:
            subprocess.run([sys.executable, script, *args], check=True)
    elif command == 'gate':
        problems = gate(json.loads(os.environ['NEEDS']))
        print('\n'.join(problems) or 'all required jobs succeeded')
        return 1 if problems else 0
    elif command == 'nightly':
        nightly()
    elif command == 'select':
        with open(os.environ['GITHUB_EVENT_PATH']) as handle:
            event = json.load(handle)
        name = os.environ['GITHUB_EVENT_NAME']
        labels = [label['name'] for label in event.get('pull_request', {}).get('labels', [])]
        got = select(changed_paths(name, event, os.environ['GITHUB_REF']), force='full-tests' in labels)
        lines = f'level={got["level"]}\nareas={json.dumps(got["areas"])}\nsite={str(got["site"]).lower()}\n'
        print(lines, end='')
        with open(os.environ['GITHUB_OUTPUT'], 'a') as handle:
            handle.write(lines)
    else:
        print(__doc__, file=sys.stderr)
        return 2
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
