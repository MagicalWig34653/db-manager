#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Tests for the selection of the three test levels (scripts/test_level.py)."""
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import test_level as tl  # noqa: E402

ROOT = Path(__file__).resolve().parent.parent


class Selection(unittest.TestCase):
    def level(self, *paths, **kw):
        return tl.select(list(paths), **kw)

    def test_docs_only(self):
        for paths in (['README.md'], ['docs/STATUS.md', 'docs/pma-inventar/a.csv'], ['contracts/TABLE-API.md', 'AGENTS.md']):
            self.assertEqual(self.level(*paths)['level'], 'docs', paths)
            self.assertEqual(self.level(*paths)['areas'], [])

    def test_small_change_runs_only_its_area(self):
        got = self.level('internal/httpapi/overview.go', 'internal/database/overview_test.go', 'docs/STATUS.md')
        self.assertEqual((got['level'], got['areas'], got['site']), ('small', ['overview'], False))
        self.assertEqual(self.level('internal/core/monitor.go')['areas'], ['monitor'])
        self.assertEqual(self.level('internal/database/export_rows.go')['areas'], ['export', 'extended-export'])

    def test_browser_tests_and_site_are_small(self):
        self.assertEqual(self.level('tests/web-runtime/rows.spec.ts')['level'], 'small')
        got = self.level('site/pages/index.md')
        self.assertEqual((got['level'], got['areas'], got['site']), ('small', [], True))

    def test_every_risk_area_is_full(self):
        risk = {
            'login and rights': 'internal/database/accounts.go',
            'secrets': 'internal/configstore/secrets.go',
            'encryption': 'internal/serverstate/crypto.go',
            'migration': 'internal/serverstate/migrate.go',
            'delete (objects)': 'internal/database/objectops_mysql.go',
            'delete (rows)': 'internal/database/mutation.go',
            'delete (bulk)': 'internal/httpapi/rows_bulk.go',
            'arbitrary SQL': 'internal/database/sqlbatch.go',
            'import': 'internal/database/import_sql.go',
            'network settings': 'internal/config/config.go',
            'server and login': 'internal/httpapi/server.go',
            'deploy': 'deploy/swarm/update.sh',
            'installation': 'compose.yaml',
            'image': 'Dockerfile',
            'CI file': '.github/workflows/tests.yml',
            'test tool': 'scripts/test_level.py',
            'dependency': 'go.mod',
            'web dependency': 'tests/web-runtime/package-lock.json',
            'site dependency': 'site/requirements.lock',
            'shared core': 'internal/database/engine.go',
            'shared types': 'internal/core/types.go',
            'API contract': 'contracts/api-v0.26.0.json',
            'unknown file': 'somewhere/new.thing',
        }
        for why, path in risk.items():
            got = self.level(path)
            self.assertEqual(got['level'], 'full', f'{why}: {path}')
            self.assertEqual(got['areas'], sorted(tl.AREAS), why)
            self.assertTrue(got['site'], why)

    def test_code_that_other_areas_use_is_shared_and_full(self):
        for path, user in {
            'internal/database/table_metadata.go': 'mutation.go, accounts_plan.go use quoteIdentifier',
            'internal/database/table_browse.go': 'mutation.go uses filterValue',
            'internal/database/insert.go': 'rows_bulk.go uses insertPlan',
            'internal/database/create_plan.go': 'accounts_plan.go and columns_plan.go build SQL with it',
            'internal/database/overview_sqlite.go': 'programs.go uses sqliteSchemaOK',
            'internal/core/table.go': 'mutation and many others use TableRef',
        }.items():
            self.assertEqual(self.level(path)['level'], 'full', f'{path}: {user}')

    def test_a_deleted_or_renamed_source_file_is_full(self):
        self.assertEqual(self.level('internal/database/monitor_gone.go')['level'], 'full')
        self.assertEqual(self.level('internal/database/overview_live_gone.go')['level'], 'full')

    def test_one_risky_file_makes_the_whole_change_full(self):
        self.assertEqual(self.level('internal/httpapi/overview.go', 'README.md', 'go.sum')['level'], 'full')

    def test_forced_and_unreadable_changes_are_full(self):
        self.assertEqual(self.level('README.md', force=True)['level'], 'full')
        self.assertEqual(self.level()['level'], 'full')

    def test_every_area_command_exists(self):
        for area, commands in tl.AREAS.items():
            for command in commands:
                self.assertTrue((ROOT / command[0]).is_file(), f'{area}: {command[0]}')

    def test_live_job_fetches_modules_first(self):
        """Some area scripts run `go test` with GOPROXY=off and need a filled module cache."""
        workflow = (ROOT / '.github/workflows/tests.yml').read_text()
        live = workflow[workflow.index('\n  live:'):workflow.index('\n  web:')]
        self.assertIn('go mod download', live)

    def test_workflow_runs_every_area_and_job(self):
        workflow = (ROOT / '.github/workflows/tests.yml').read_text()
        self.assertIn('name: test-scope (${{', workflow)
        for job in tl.JOBS:
            self.assertRegex(workflow, rf'(?m)^  {job}:$')


class Gate(unittest.TestCase):
    def needs(self, level, **results):
        needs = {job: {'result': 'skipped', 'outputs': {}} for job in tl.JOBS}
        needs['level'] = {'result': 'success', 'outputs': {'level': level, 'areas': '["overview"]' if level != 'docs' else '[]',
                                                           'site': 'true' if level == 'full' else 'false'}}
        for job in tl.expected(needs['level']['outputs']):
            needs[job] = {'result': 'success'}
        needs.update({job: {'result': result} for job, result in results.items()})
        return needs

    def test_skipped_on_purpose_is_fine(self):
        for level in ('docs', 'small', 'full'):
            self.assertEqual(tl.gate(self.needs(level)), [], level)

    def test_expected_jobs_must_succeed(self):
        self.assertEqual(tl.expected(self.needs('docs')['level']['outputs']), ['docs'])
        self.assertIn('deploy', tl.expected(self.needs('full')['level']['outputs']))
        self.assertNotIn('deploy', tl.expected(self.needs('small')['level']['outputs']))
        for result in ('failure', 'cancelled', 'skipped'):
            self.assertEqual(len(tl.gate(self.needs('small', live=result))), 1, result)

    def test_a_failed_or_cancelled_extra_job_is_not_green(self):
        self.assertTrue(tl.gate(self.needs('docs', site='failure')))
        self.assertTrue(tl.gate(self.needs('docs', image='cancelled')))

    def test_failed_selection_is_not_green(self):
        needs = self.needs('small')
        needs['level'] = {'result': 'failure', 'outputs': {}}
        self.assertTrue(tl.gate(needs))


if __name__ == '__main__':
    unittest.main()
