#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Deploy scripts without a Docker daemon: deploy-branch file list, swarm-deploy.sh (fake docker), settings.sh, setup.sh."""
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

# Records every call; answers "service inspect" with failure (no service yet) and reports a completed migration task.
FAKE_DOCKER = r'''#!/usr/bin/env bash
printf '%s\n' "$*" >> "$DOCKER_LOG"
case "$1 $2" in
  "config create") echo lockid ;;
  "service inspect") exit 1 ;;
  "service ps") if grep -q '^service update' "$DOCKER_LOG"; then echo task1; fi ;;
  "inspect --format") echo complete ;;
esac
exit 0
'''


def bash4():
    for candidate in ('/opt/homebrew/bin/bash', shutil.which('bash')):
        if candidate and Path(candidate).exists() and subprocess.run(
                [candidate, '-c', '((BASH_VERSINFO[0] >= 5))']).returncode == 0:
            return candidate
    return None


class DeployScripts(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp)

    def run_deploy(self, **env):
        docker = self.tmp / 'docker'
        docker.write_text(FAKE_DOCKER)
        docker.chmod(0o755)
        log = self.tmp / 'calls'
        log.write_text('')
        subprocess.run(['bash', 'scripts/swarm-deploy.sh'], cwd=ROOT, check=True, capture_output=True, timeout=60,
                       env={'PATH': f'{self.tmp}:{os.environ["PATH"]}', 'DOCKER_LOG': str(log), **env})
        return log.read_text().splitlines()

    def test_without_database_only_the_app_is_deployed(self):
        calls = self.run_deploy()
        deploys = [c for c in calls if c.startswith('stack deploy')]
        self.assertEqual(len(deploys), 1)
        self.assertIn('-c stack.yaml', deploys[0])
        self.assertNotIn('stack.state', deploys[0])
        self.assertFalse([c for c in calls if c.startswith('service update')])

    def test_with_database_the_migration_runs_before_the_app(self):
        calls = self.run_deploy(DB_HOST='db.example.org')
        deploys = [i for i, c in enumerate(calls) if c.startswith('stack deploy')]
        migration = next(i for i, c in enumerate(calls) if c.startswith('service update'))
        self.assertEqual(len(deploys), 2)
        # First only the migrate service, so a running app is not switched to an unmigrated database.
        self.assertNotIn('-c stack.yaml', calls[deploys[0]])
        self.assertNotIn('state-app', calls[deploys[0]])
        self.assertLess(deploys[0], migration)
        self.assertLess(migration, deploys[1])
        self.assertIn('-c stack.state-app.yaml', calls[deploys[1]])

    def test_setup_keeps_the_secrets_and_tls_of_an_old_state_install(self):
        docker = self.tmp / 'docker'
        docker.write_text('#!/usr/bin/env bash\n'
                          'case "$1 $2 $3" in "info --format {{.Swarm.LocalNodeState}}") echo active ;;\n'
                          '  "info --format {{.Swarm.ControlAvailable}}") echo true ;;\n'
                          '  "secret inspect "*) [[ "$3" == *_v1 ]] || exit 1 ;;\n  "secret create "*) exit 1 ;;\nesac\n')
        docker.chmod(0o755)
        env_file = self.tmp / '.env'
        answers = self.tmp / 'answers'
        answers.write_text('DB_HOST=db.example.org\nDBM_IMAGE_TAG=sha-abc1234\n')
        subprocess.run(['bash', 'deploy/swarm/setup.sh', '--non-interactive', '--no-deploy', '--skip-checks',
                        '--env-file', str(env_file), '--answers-file', str(answers), '--tag', 'sha-abc1234'],
                       cwd=ROOT, check=True, capture_output=True, text=True, timeout=60,
                       env={**os.environ, 'PATH': f'{self.tmp}:{os.environ["PATH"]}'})
        text = env_file.read_text()
        self.assertIn('\nSTATE_SERVER_KEY_SECRET=dbmanager_state_server_key_v1\n', text)
        self.assertIn('\nDB_TLS=verify\n', text)
        self.assertIn('\nSTACK=dbmanager\n', text)
        self.assertIn('s/^STACK=//p', (ROOT / 'deploy/swarm/update.sh').read_text())

    def test_deploy_branch_paths_match_the_copied_files(self):
        workflow = (ROOT / '.github/workflows/deploy-branch.yml').read_text()
        files = re.search(r'files="([^"]*)"', workflow).group(1).split()
        paths = re.findall(r"^      - '([^']+)'$", workflow, re.M)
        for name in files:
            self.assertTrue((ROOT / name).is_file(), name)
            self.assertTrue(any(name == p or (p.endswith('/**') and name.startswith(p[:-2])) for p in paths), name)
        for script in (ROOT / 'deploy/swarm').iterdir():
            self.assertIn(f'deploy/swarm/{script.name}', files)

    def test_setup_dry_run_writes_no_secret_values(self):
        answers = self.tmp / 'answers'
        answers.write_text('DB_HOST=db.example.org\nDB_PASSWORD=not-for-the-file\nDBM_PORT=9100\n')
        out = subprocess.run(['bash', 'deploy/swarm/setup.sh', '--dry-run', '--non-interactive', '--env-file',
                              str(self.tmp / 'none'), '--answers-file', str(answers)],
                             cwd=ROOT, check=True, capture_output=True, text=True, timeout=60).stdout
        env_file = Path(re.search(r'Env-Datei geschrieben: (\S+)', out).group(1))
        self.addCleanup(shutil.rmtree, env_file.parent)
        text = env_file.read_text()
        self.assertIn('\nDB_HOST=db.example.org\n', text)
        self.assertIn('\nDBM_PORT=9100\n', text)
        self.assertNotIn('not-for-the-file', text)

    @unittest.skipUnless(bash4(), 'settings.sh needs bash 4.4 or newer')
    def test_settings_validates_and_saves(self):
        env_file = self.tmp / '.env'
        shutil.copy(ROOT / '.env.example', env_file)
        env_file.chmod(0o600)

        def settings(*args):
            return subprocess.run([bash4(), 'deploy/swarm/settings.sh', '--env', str(env_file), *args],
                                  cwd=ROOT, capture_output=True, text=True, timeout=60)
        self.assertEqual(settings('--check').returncode, 0)
        self.assertEqual(settings('--set', 'DBM_PORT=9000').returncode, 0)
        self.assertNotEqual(settings('--set', 'DB_TLS=bogus').returncode, 0)
        self.assertEqual(settings('--get', 'DBM_PORT').stdout.strip(), '9000')

class GoToolchain(unittest.TestCase):
    """The image and CI build with a Go release that carries the known standard library security fixes."""
    MINIMUM = (1, 27, 5)

    def test_image_and_workflows_use_a_patched_go(self):
        pins = {'Dockerfile': re.findall(r'golang:([\d.]+)-', (ROOT / 'Dockerfile').read_text())}
        for path in sorted((ROOT / '.github/workflows').glob('*.yml')):
            pins[path.name] = re.findall(r"go-version:\s*'?([\d.]+)", path.read_text())
        self.assertTrue(pins['Dockerfile'])
        old = {name: v for name, found in pins.items() for v in found if tuple(map(int, v.split('.'))) < self.MINIMUM}
        self.assertEqual(old, {})


if __name__ == '__main__':
    unittest.main()
