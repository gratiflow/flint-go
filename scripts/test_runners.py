"""Prevent false positives when sharing builds or batching package tests."""
import hashlib
import io
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import Mock, patch

import check_all
import check_fast
import go_modules
import install_golangci_lint
import parallel_browser
from release_modules import CORE


class RunnerTest(unittest.TestCase):
    def test_check_records_the_build_wall_time_and_invalidates_previous_success(self):
        with tempfile.TemporaryDirectory() as folder, \
                patch.dict(os.environ, {'FLINT_REPORT_DIR': folder, 'FLINT_CHECK_JOBS': '2'}, clear=True), \
                patch('check_all.ensure_unfiltered') as preflight, \
                patch('check_all.metadata', return_value=dict(sha='abc', dirty=True, cache='warm')), \
                patch('check_all.plan', return_value=[['check-runners'], ['test', 'test-ui']]), \
                patch('check_all.check_inventory', return_value={'uiPassed': 564}), \
                patch('check_all.time.monotonic') as clock, patch('sys.stdout'), patch('sys.stderr', new_callable=io.StringIO) as err:
            path = Path(folder) / 'check-timings.json'

            def batch(names, _env, _work, report, *_):
                self.assertEqual(json.loads(path.read_text())['status'], 'running')
                for name in names:
                    report['stages'][name] = dict(startSeconds=clock.return_value, seconds=100, status='pass')
                clock.return_value += 100 if names == ['ui-build'] else 150
                return True

            clock.return_value = 0
            with patch('check_all.run_batch', side_effect=batch) as run:
                check_all.main(False, build=True)
            self.assertEqual([call.args[0] for call in run.call_args_list],
                             [['ui-build'], ['check-runners'], ['test', 'test-ui']])
            report = json.loads(path.read_text())
            self.assertEqual(report['status'], 'pass')
            self.assertEqual(report['seconds'], 400)
            self.assertEqual(report['jobs'], 2)
            self.assertEqual(report['stages']['ui-build']['startSeconds'], 0)
            self.assertEqual(report['sha'], 'abc')
            self.assertTrue(report['dirty'])
            self.assertIn('360s', err.getvalue())

            for result in (True, False):
                with patch('check_all.run_batch', return_value=result), self.assertRaises(SystemExit):
                    check_all.main(False, build=True)
                self.assertEqual(json.loads(path.read_text())['status'], 'fail')
            for error in (KeyboardInterrupt(), SystemExit('filtered')):
                preflight.side_effect = error
                with self.assertRaises(type(error)):
                    check_all.main(False, build=True)
                self.assertEqual(json.loads(path.read_text())['status'], 'fail')

    def test_common_matrix_requires_complete_go_ui_and_browser_inventories(self):
        from test_release_check import analytics_log, browser_log, extension_stages, publication_lines, video_log
        from release_evidence import stage_logs

        def run(rows):
            return '\n'.join([f'Running {len(rows)} tests using 2 workers', *rows, f'  {len(rows)} passed (1s)'])

        logs = stage_logs(browser_log())
        logs.pop('test-consumer-matrix')
        for stage, text in extension_stages().items():
            if stage == 'check-browser-TELEMETRY':
                logs[stage] += '\n' + text
            else:
                logs[stage] = run(text.splitlines())
        logs['test-analytics'] = analytics_log()
        logs['check-browser-ACCOUNTS'] += '\n' + '\n'.join(publication_lines())
        logs['check-browser-SECTIONS'] += ('\n=== Flint SQL Matrix Summary (suite: sections) ===\n'
                                           'sqlite | PASS (7/7) | PASS (7/7)\n'
                                           'Result: 2/2 selected cells passed (0 failed, 0 not run, 4 unselected).\n')
        logs['test'] = f'Checked local Go: {len(go_modules.TEST_MODULES)} modules, 85 test packages, 23 classified skips\n'
        logs['test-ui'] = ('ℹ tests 564\nℹ pass 564\nℹ fail 0\nℹ cancelled 0\nℹ skipped 0\nℹ todo 0\n'
                           'Flint UI files [["tools/a.test.ts",564]]\n')
        with tempfile.TemporaryDirectory() as folder, patch('check_all.ui_tests', return_value=['tools/a.test.ts']):
            work = Path(folder)
            for name, log in logs.items():
                (work / (name + '.log')).write_text(log)
            result = check_all.check_inventory(work, logs)
            self.assertEqual(result['goTestPackages'], 85)
            self.assertEqual(result['uiPassed'], check_fast.MIN_FULL_UI)
            self.assertEqual(result['browserSkipped'], 19)
            drafts = logs['check-browser-WIZARD_DRAFTS'].splitlines()
            filtered = run([line for line in drafts if 'restores one staff draft' in line])
            self.assertIn('Running 2 tests', filtered)
            accounts = logs['check-browser-ACCOUNTS']
            standard = logs['check-browser-STANDARD']
            main, separator, appearance = standard.partition('Browser profile appearance')
            main_rows = [line for line in main.splitlines() if 'private.invalid' in line]

            def main_run(rows):
                return 'Browser profile main\n' + run(rows) + '\n' + separator + appearance

            # Keep the overall count above the floor while removing Vue cases.
            filtered_client = [line for line in main_rows if '[vue]' in line][:83]
            filtered_client += [line for line in main_rows if '[react]' in line]
            filtered_client += [line.replace('private.invalid', 'extra.invalid') for line in main_rows[:160]
                                if '[react]' in line]
            omitted = next(line for line in main.splitlines() if '[react] › tests/module-composition.' in line)
            guest = next(line for line in accounts.splitlines() if '[react] › tests/accounts.' in line and 'guest MFA' in line)
            (work / 'check-browser-STANDARD.log').write_text(standard.replace(omitted, guest))
            (work / 'check-browser-ACCOUNTS.log').write_text(accounts.replace(guest, omitted))
            with self.subTest(stage='exchanged skips'), self.assertRaisesRegex(SystemExit, 'skip profile'):
                check_all.check_inventory(work, logs)
            (work / 'check-browser-STANDARD.log').write_text(standard)
            (work / 'check-browser-ACCOUNTS.log').write_text(accounts)
            for name, replacement in (
                    ('test', ''), ('test', logs['test'] * 2), ('test-ui', logs['test-ui'].replace('a.test', 'b.test')),
                    ('check-browser-STANDARD', main_run(main_rows[:2])),
                    ('check-browser-STANDARD', main_run(filtered_client)),
                    ('check-browser-POSTS', ''), ('check-browser-POSTS', logs['check-browser-POSTS'].replace('[vue]', '[react]')),
                    ('check-browser-WIZARD_DRAFTS', filtered),
                    ('check-browser-WIZARD', logs['check-browser-WIZARD'].replace('memory-only steps', 'other')),
                    ('check-browser-INSPECTOR', logs['check-browser-INSPECTOR'].replace('inspect page', 'other', 1)),
                    ('check-browser-MODEL_FIELDS', logs['check-browser-MODEL_FIELDS'].replace('Back denies', 'other', 1)),
                    ('check-browser-TELEMETRY', logs['check-browser-TELEMETRY'].replace('mode=basic', 'mode=off')),
                    ('check-browser-SECTIONS', logs['check-browser-SECTIONS'].replace('7/7', '8/8')),
                    ('check-browser-ACCOUNTS', accounts.replace('vue/independent/ru', 'other')),
                    ('check-browser-ACCOUNTS', accounts.replace('independent login,', 'another case,', 1)),
                    ('test-analytics', logs['test-analytics'].replace('TestReportRestart/vue', 'other')),
                    ('check-browser-REQUIRED', logs['check-browser-REQUIRED'].replace('admin@example.test', 'other'))):
                path = work / (name + '.log')
                path.write_text(replacement)
                with self.subTest(stage=name), self.assertRaises(SystemExit):
                    check_all.check_inventory(work, logs)
                path.write_text(logs[name])
            logs['check-browser-VIDEO'] = video_log()
            video = work / 'check-browser-VIDEO.log'
            video.write_text(logs['check-browser-VIDEO'])
            self.assertEqual(check_all.check_inventory(work, logs), result)
            video.write_text(logs['check-browser-VIDEO'].replace('sellers/vue', 'products/vue'))
            with self.assertRaisesRegex(SystemExit, 'Missing video restart'):
                check_all.check_inventory(work, logs)

    def test_compile_benchmark_requires_complete_baseline(self):
        bench = runpy.run_path(str(Path(__file__).with_name('bench-compile-memory.py')))
        report = dict(meta=dict(sha='head', go='go1', goos='linux', goarch='amd64', cpus=2),
                      runs=1, results=[dict(scenario='one', median_compile_rss_mib=4,
                                           median_compile_wall_s=1, archive_mib=1,
                                           nm=dict(laravelmodel_text=2, store_types=1))])
        for bad in (dict(report, status='partial'), dict(report, error='failed'),
                    dict(report, results=[]), {}, None):
            with self.assertRaisesRegex(ValueError, 'complete'):
                bench['validate_baseline'](bad)
        for good in (report, dict(report, status='ok')):
            bench['validate_baseline'](good)
        with self.assertRaisesRegex(ValueError, 'complete'):
            bench['format_markdown'](report, dict(report, status='partial'), allow_mismatch=True)

    def test_orders_require_both_clients_once_in_both_matrices(self):
        for sql in (False, True):
            stages = [stage for batch in check_all.plan(sql, sql) for stage in batch]
            self.assertEqual(stages.count('test-orders'), 1)
        parent = '--- PASS: TestOrders (0.10s)\n'
        react = '    --- PASS: TestOrders/react (0.05s)\n'
        vue = '    --- PASS: TestOrders/vue (0.05s)\n'
        self.assertTrue(check_all.orders_passed(parent + vue + react))
        for log in (parent, parent + react, react + vue.replace('PASS', 'SKIP'), react + vue + react):
            self.assertFalse(check_all.orders_passed(log))

    def test_diagnostics_and_invitations_require_six_passes_in_both_gates(self):
        for sql in (False, True):
            self.assertIn('check-browser-REQUIRED', check_all.plan(sql=sql, video=sql)[-1])
        reports = []
        for spec in ('feedback', 'accounts'):
            reports.append('\n'.join(f'  ✓  1 [{client}] › tests/{case}.spec.js:1:1 › {title} (1s)'
                                     for client, case, title in parallel_browser.REQUIRED if case == spec))
        self.assertEqual(sum(len(log.splitlines()) for log in reports), 6)
        with patch.dict(os.environ, FLINT_TEST_SERIAL='1', FLINT_TEST_CLIENTS='vue',
                        FLINT_AUTH_MAILPIT_ADDR='127.0.0.1:9999', FLINT_AUTH_MAILER='resend'), \
                patch('parallel_browser.allocate_ports', return_value=['1', '2', '3', '4']), \
                patch('parallel_browser.socket.socket') as sock, \
                patch('parallel_browser.subprocess.run') as run, patch('sys.stdout'), patch('sys.stderr'):
            sink = sock.return_value.__enter__.return_value
            sink.getsockname.return_value = ('127.0.0.1', 12222)
            for missing in (False, True):
                run.side_effect = [subprocess.CompletedProcess([], 0, log.replace('✓', '-', 1) if missing else log)
                                   for log in reports]
                self.assertEqual(parallel_browser.required_profiles(), int(missing))
                diagnostics, invites = [call.kwargs['env'] for call in run.call_args_list[-2:]]
                self.assertNotIn('FLINT_TEST_CLIENTS', diagnostics)
                self.assertEqual(diagnostics['FLINT_TEST_AUDIT_FAILURE'], 'true')
                self.assertEqual(diagnostics['FLINT_DIAGNOSTICS'], 'true')
                self.assertEqual(invites['FLINT_ADMIN_INVITATIONS'], 'true')
                self.assertEqual(invites['QUEUE_CONNECTION'], 'database')
                self.assertEqual(invites['WORKFLOW_STORE'], 'database')
                self.assertEqual(invites['FLINT_AUTH_MAILER'], 'mailpit')
                self.assertEqual(invites['FLINT_AUTH_MAILPIT_ADDR'], '127.0.0.1:12222')
                sink.bind.assert_called_with(('127.0.0.1', 0))
                sink.listen.assert_not_called()

    def test_telemetry_requires_both_clients_even_without_metrics_files(self):
        telemetry = runpy.run_path(str(Path(__file__).with_name('test-telemetry.py')))
        title = telemetry['TELEMETRY_CASE']
        react = f'  ✓  1 [react] › tests/operations.spec.js:1:1 › {title} (1s)\n'
        vue = react.replace('[react]', '[vue]')
        for mode, export in (('off', True), ('extended', False)):
            for log in (vue + react, react, react + vue.replace('✓', '-'),
                        react + react, react + vue + react, vue + react.replace(title, 'other')):
                with self.subTest(mode=mode, log=log), tempfile.TemporaryDirectory() as folder, \
                        patch('subprocess.run', return_value=subprocess.CompletedProcess([], 0, log)):
                    rc, output = telemetry['exercise'](Path(folder), 'starter', mode, export, ['1', '2'])
                    self.assertEqual(rc == 0, log == vue + react)
                    self.assertEqual('passed in' in output, rc == 0)

    def test_browser_writers_cannot_share_a_database_with_another_suite(self):
        first = 'FLINT_TEST_SECTIONS_REACT_POSTGRES_URL'
        for other in ('FLINT_TEST_ACTION_FORMS_VUE_POSTGRES_URL', 'FLINT_TEST_GRID_POSTGRES_URL'):
            env = {first: 'postgres://one:private@localhost/example?sslmode=disable',
                   other: 'postgresql://two@127.0.0.1:5432/example'}
            with self.subTest(other=other), self.assertRaises(SystemExit) as error:
                check_all.check_sql_isolation(env)
            self.assertIn(other, str(error.exception))
            self.assertNotIn('private', str(error.exception))
            env[other] += '_separate'
            check_all.check_sql_isolation(env)

    def test_stage_isolation(self):
        ports = set()
        base = {'FLINT_REACT_PORT': '1'}
        rows = [check_all.stage_env(base, name, Path('/work'), ports)
                for name in ('check-browser-STANDARD', 'check-browser-POSTS', 'test-consumer-matrix')]
        self.assertEqual(len({env[key] for env in rows for key in check_all.PORTS}), 9)
        self.assertEqual(len({env['FLINT_CHECK_PROFILE'] for env in rows}), 3)
        self.assertEqual(rows[0]['FLINT_TEST_FIXTURE_BIN'], rows[1]['FLINT_TEST_FIXTURE_BIN'])
        self.assertNotIn('FLINT_TEST_FIXTURE_BIN', rows[2])
        self.assertNotIn('FLINT_CONSUMER_INCLUDE_UI_FEATURES',
                         check_all.matrix_environment({'FLINT_CONSUMER_INCLUDE_UI_FEATURES': '0'}))
        self.assertFalse(check_all.runnable('test-datagrid', ['test-panel-request']))
        self.assertEqual(check_all.concurrency(dict(FLINT_TEST_SERIAL='1', FLINT_CHECK_JOBS='4')), 1)
        self.assertRaises(SystemExit, check_all.concurrency, dict(FLINT_CHECK_JOBS='0'))

    def test_go_test_and_lint_do_not_compile_the_same_test_packages_in_parallel(self):
        for jobs in range(1, 9):
            self.assertFalse(check_all.runnable('lint', ['test'], jobs))
            self.assertFalse(check_all.runnable('test', ['lint'], jobs))
        for name in ('lint', 'test'):
            self.assertTrue(check_all.runnable(name, [], 5))
            self.assertTrue(check_all.runnable('test-ui', [name], 5))

    def test_waiting_lint_keeps_independent_work_runnable(self):
        ticks = {}
        starts = {}

        def launch(command, **kwargs):
            name = command[-1]
            starts[name] = set(ticks)
            ticks[name] = 8 if name == 'check-local-matrix' else 1

            def poll():
                ticks[name] -= 1
                if not ticks[name]:
                    del ticks[name]
                    return 0

            return Mock(poll=poll, returncode=0)

        # test-accessibility fills the remaining weight budget on the first pass.
        # Its slot should be reused while lint waits for the Go test stage.
        stages = ['test', 'lint', 'test-accessibility', 'test-components']
        with tempfile.TemporaryDirectory() as tmp, patch('check_all.subprocess.Popen', launch), \
                patch('check_all.stage_env', return_value={}), patch('check_all.time.sleep'), \
                patch('sys.stdout', new=io.StringIO()):
            report = dict(jobs=2, stages={})
            self.assertTrue(check_all.run_batch(stages, {}, Path(tmp), report, 0, set()))
        self.assertEqual(set(report['stages']), set(stages))
        self.assertIn('check-local-matrix', starts['test-components'])
        self.assertNotIn('check-local-matrix', starts['lint'])

    def test_browser_reports_keep_list_format_with_ci_and_colors(self):
        env = check_all.matrix_environment(dict(PATH=os.environ['PATH'], CI='true', FORCE_COLOR='1', PLAYWRIGHT_FORCE_TTY='1',
                                                PLAYWRIGHT_REPORTER='dot', PW_TEST_REPORTER='stale'))
        with tempfile.TemporaryDirectory() as folder, patch('check_all.free_port', return_value='1'):
            # Load the actual config objects without an installed browser or npm dependencies.
            root = Path(folder)
            stub = root / 'node_modules/@playwright/test'
            stub.mkdir(parents=True)
            (stub / 'index.js').write_text('exports.defineConfig = config => config')
            for name in ('check-browser-STANDARD', 'check-browser-ACCOUNTS', 'test-browser-minimal'):
                child = check_all.stage_env(env, name, Path('/work'), set())
                with self.subTest(stage=name):
                    self.assertEqual(child['CI'], 'true')
                    self.assertEqual(child['FORCE_COLOR'], '0')
                    self.assertEqual(child['PLAYWRIGHT_FORCE_TTY'], '0')
                    self.assertNotIn('PLAYWRIGHT_REPORTER', child)
                    self.assertNotIn('PW_TEST_REPORTER', child)
                    self.assertTrue(child['FLINT_CHECK_PROFILE'])
                    if name != 'check-browser-ACCOUNTS':
                        config = 'playwright.minimal.config.js' if name == 'test-browser-minimal' else 'playwright.config.js'
                        (root / 'config.mjs').write_bytes((check_fast.ROOT / 'examples/starter/web' / config).read_bytes())
                        script = "import config from './config.mjs'; console.log(config.reporter)"
                        output = subprocess.check_output(['node', '--input-type=module', '-e', script], text=True,
                                                         cwd=root, env=child)
                        self.assertEqual(output.strip(), 'list')

    def test_sql_batch_keeps_short_jobs_for_the_database_and_consumer(self):
        # Stagger completions so waiting for an exclusive job can drain all
        # short tasks before the database and consumer stages can start.
        _, _, plan = check_all.plan(sql=True, video=True)
        short = {'test-health', 'test-browser-minimal', 'test-analytics', 'fmt-check', 'test-datagrid'}
        selected = short | {'test', 'lint', 'test-integration-db', 'test-consumer-matrix'}
        stages = [name for name in plan if name in selected]
        ticks, overlaps = {}, set()

        def launch(command, **kwargs):
            name = command[-1]
            ticks[name] = 2 if name in short else 3

            def poll():
                if ticks.keys() & short:
                    overlaps.update(ticks.keys() & {'test-sql', 'test-consumer-matrix'})
                ticks[name] -= 1
                if not ticks[name]:
                    del ticks[name]
                    return 0

            return Mock(poll=poll, returncode=0)

        with tempfile.TemporaryDirectory() as tmp, patch('check_all.subprocess.Popen', launch), \
                patch('check_all.stage_env', return_value={}), patch('check_all.time.sleep'), \
                patch('sys.stdout', new=io.StringIO()):
            report = dict(jobs=2, stages={})
            self.assertTrue(check_all.run_batch(stages, {}, Path(tmp), report, 0, set()))
        self.assertEqual(overlaps, {'test-sql', 'test-consumer-matrix'})

    def test_serial_consumer_does_not_mask_nested_build_failure(self):
        path = Path(__file__).resolve().parents[1] / 'examples/starter/web/test-clean-consumer.sh'
        loop = path.read_text().split('\nclient_rc=0\n', 1)[1].split('if [ -n "${FLINT_MATRIX_RESULTS_FILE', 1)[0]
        script = '''set -eu
serial=1
clients="react vue"
client_rc=0
check_types() { false; echo masked; }
run_client() {
    echo "$1"
    if [ "$1" = react ]; then check_types; fi
}
''' + loop + '\nexit "$client_rc"\n'
        result = subprocess.run(['sh', '-c', script], capture_output=True, text=True)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stdout.splitlines(), ['react', 'vue'])

    def test_clean_failure_still_runs_packaged_ui_on_a_prepared_client(self):
        source = (Path(__file__).resolve().parents[1] / 'examples/starter/web/test-clean-consumer.sh').read_text()
        helpers = source[source.index('clean_failed()'):source.index('# Keep Go itself')]
        composition = source[source.index('if [ -z "${1:-}" ]; then\n    echo'):source.index('# Pre-allocate')]
        client = source[source.index('    if [ "$combined" = 1 ]; then\n        ( run_engine_cell'):
                        source.index('    prepare_extensions\n    cp "$output/vite.config.ts"')]
        script = '''set -eu
combined=1
client=react
suite_arg=
profile_prefix=mock
output=fixture
alloc_port() { echo 1234; }
run_engine_cell() { test "$failure" != action; }
wait_catalog() { test "$failure" != catalog; }
npm() {
    case "$*" in
        *composition*) test "$failure" != composition ;;
        *) echo checked-ui ;;
    esac
}
''' + helpers + composition + 'run_client() {\n' + client + '\n}\nrun_client\n'
        for serial in ('0', '1'):
            for failure in ('action', 'composition', 'catalog'):
                with self.subTest(serial=serial, failure=failure), tempfile.TemporaryDirectory() as folder:
                    result = subprocess.run(['sh', '-c', script], text=True, capture_output=True,
                                            env={'temporary': folder, 'serial': serial, 'failure': failure,
                                                 'FLINT_CONSUMER_INCLUDE_UI_FEATURES': '1'})
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(result.stdout.count('checked-ui'), 5)
                    self.assertTrue((Path(folder) / 'clean-failed').exists())

    def test_full_matrices_own_browser_selection_even_for_make_overrides(self):
        env = dict(FLINT_TEST_SERIAL='1', FLINT_TEST_CLIENTS='vue', FLINT_TEST_DOCS='1',
                   FLINT_TEST_SKIP_APPEARANCE='1', FLINT_TEST_WIZARD='draft', FLINT_TEST_STOCK_DIST='other',
                   FLINT_TEST_STARTER_BIN='old', MAKEFLAGS=' -- FLINT_TEST_CLIENTS=vue',
                   MAKEOVERRIDES='FLINT_TEST_CLIENTS=vue', FLINT_TEST_REDIS_SOCKET='socket',
                   FLINT_TEST_SECTIONS_REACT_MYSQL_URL='fixture',
                   FLINT_MODULES='examples/health', FLINT_UI_INCREMENTAL_TS='1')
        for sql in (False, True):
            with patch.dict(os.environ, env), patch('check_all.run_batch', return_value=True) as run:
                check_all.main(sql)
                for call in run.call_args_list:
                    child = call.args[1]
                    for key, value in env.items():
                        if key in ('FLINT_TEST_REDIS_SOCKET', 'FLINT_TEST_SECTIONS_REACT_MYSQL_URL', 'FLINT_TEST_SERIAL'):
                            self.assertEqual(child[key], value)
                        else:
                            self.assertNotIn(key, child)

    def test_ordinary_matrix_cannot_reuse_a_stale_starter_build(self):
        flags = dict(FLINT_CHECK_SHARE='/missing', FLINT_CHECK_WEB_BUILT='1', FLINT_CHECK_DIR='/old',
                     FLINT_CHECK_PROFILE='old', FLINT_TEST_BROWSER_ASSETS_READY='1',
                     FLINT_TEST_STARTER_BIN='stale', FLINT_TEST_FIXTURE_BIN='stale')
        with patch.dict(os.environ, flags, clear=True), patch('check_all.ensure_unfiltered'), \
                patch('check_all.run_batch', return_value=False) as run, patch('sys.stdout'):
            for build in (False, True):
                with self.subTest(build=build):
                    if build:
                        with self.assertRaises(SystemExit):
                            check_all.main(False, build=True)
                    else:
                        check_all.main(False)
                    env = run.call_args.args[1]
                    self.assertFalse(flags.keys() & env.keys())
                    starter = check_all.stage_env(env, 'check-starter', Path('/new'), set())
                    self.assertEqual(starter['FLINT_CHECK_DIR'], '/new')
                    self.assertNotIn('FLINT_CHECK_WEB_BUILT', starter)

    def test_sql_sharing_requires_a_fresh_release_directory(self):
        flags = dict(FLINT_CHECK_WEB_BUILT='1')
        self.assertNotIn('FLINT_CHECK_WEB_BUILT', check_all.matrix_environment(flags, sql=True))
        with tempfile.TemporaryDirectory() as folder:
            shared = Path(folder) / 'shared'
            flags['FLINT_CHECK_SHARE'] = str(shared)
            with self.assertRaisesRegex(SystemExit, 'FLINT_CHECK_SHARE'):
                check_all.matrix_environment(flags, sql=True)
            shared.mkdir()
            self.assertEqual(check_all.matrix_environment(flags, sql=True), flags)
            self.assertFalse(check_all.matrix_environment(flags))
            (shared / 'starter').touch()
            with self.assertRaisesRegex(SystemExit, 'FLINT_CHECK_SHARE'):
                check_all.matrix_environment(flags, sql=True)

    def test_docker_flag_requires_sql_and_injects_disposable_fixtures(self):
        with self.assertRaisesRegex(SystemExit, '--docker requires --sql'):
            check_all.main(sql=False, docker=True)
        from contextlib import contextmanager
        seen = {}

        @contextmanager
        def fake_databases():
            yield {'FLINT_TEST_POSTGRES_URL': 'postgres://u@127.0.0.1:5432/db0'}

        def fake_batch(names, env, *_args):
            seen.update(env)
            return True

        with patch('release_fixtures.databases', fake_databases), \
                patch('check_all.run_batch', side_effect=fake_batch), \
                patch('check_all.plan', return_value=[['check-runners']]):
            check_all.main(sql=True, docker=True)
        self.assertEqual(seen.get('FLINT_TEST_POSTGRES_URL'), 'postgres://u@127.0.0.1:5432/db0')
        self.assertEqual(seen.get('FLINT_CHECK_VIDEO'), '1')

    def test_failed_preflight_blocks_build_and_parallel_failure_survives(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            fake = root / 'make'
            fake.write_text('''#!/bin/sh
echo "$2" >> "$0.calls"
if [ "$2" = test-orders ]; then
    echo "--- PASS: TestOrders/react (0.1s)"
    echo "--- PASS: TestOrders/vue (0.1s)"
elif [ "$2" = test-ui ]; then
    printf '%s\\n' "ℹ tests 564" "ℹ pass 564" "ℹ fail 0" "ℹ cancelled 0" "ℹ skipped 0" "ℹ todo 0"
fi
test "$2" != "$FAIL_TARGET"
''')
            fake.chmod(0o700)
            env = dict(PATH=folder + os.pathsep + os.environ['PATH'], FLINT_REPORT_DIR=folder,
                       FLINT_CHECK_JOBS='3', FAIL_TARGET='check-go-sql-fixtures')
            run = [sys.executable, '-B', check_all.__file__, '--sql']
            preflight, build, stages = check_all.plan(sql=True, video=True)
            self.assertNotEqual(subprocess.run(run, env=env, capture_output=True).returncode, 0)
            self.assertCountEqual((root / 'make.calls').read_text().splitlines(), preflight)
            (root / 'make.calls').write_text('')
            env['FAIL_TARGET'] = 'check-browser-POSTS'
            self.assertNotEqual(subprocess.run(run, env=env, capture_output=True).returncode, 0)
            calls = (root / 'make.calls').read_text().splitlines()
            paired = {'test': 'check-local-matrix', 'test-integration-db': 'test-sql'}
            self.assertCountEqual(calls, preflight + build + [paired.get(n, n) for n in stages])
            self.assertEqual(calls[len(preflight)], 'check-starter')
            report = json.loads((root / 'check-all-timings.json').read_text())
            self.assertEqual(report['stages']['check-browser-POSTS']['status'], 'fail')
            self.assertEqual(report['stages']['check-browser-VIDEO']['status'], 'pass')
            self.assertEqual(report['stages']['test-ui']['status'], 'pass')

    def test_sql_companion_requires_ordinary_stage_and_propagates_both_failures(self):
        with tempfile.TemporaryDirectory() as folder:
            work = Path(folder)
            for names, fail, expected in (
                    (['test-integration-db'], 'test-integration-db', ['test-integration-db']),
                    (['test'], 'check-local-matrix', ['check-local-matrix']),
                    (['test', 'test-integration-db'], 'check-local-matrix', ['check-local-matrix', 'test-sql']),
                    (['test-integration-db', 'test'], 'test-sql', ['test-sql', 'check-local-matrix'])):
                calls = []

                def start(cmd, **kwargs):
                    calls.append(cmd[-1])
                    rc = int(cmd[-1] == fail)
                    return Mock(returncode=rc, **{'poll.return_value': rc})

                for jobs in (1, 4):
                    calls.clear()
                    report = {'jobs': jobs, 'stages': {}}
                    with self.subTest(fail=fail, jobs=jobs), patch('subprocess.Popen', side_effect=start), \
                            patch('sys.stdout', new_callable=io.StringIO):
                        self.assertFalse(check_all.run_batch(names, {}, work, report, 0, set()))
                        self.assertEqual(calls, expected)
                        self.assertCountEqual(report['stages'], names)

    def test_go_suites_reject_ambient_test_filters(self):
        for flags in ('-run=TestSmoke', '--skip=.', '-short', '-tags=flintfast', '-test.list=.*', '-exec=/bin/true', '-c', '-n', '--n=true'):
            with self.subTest(flags=flags), patch('subprocess.check_output', return_value=flags) as query:
                with self.assertRaisesRegex(SystemExit, 'GOFLAGS'):
                    go_modules.ensure_unfiltered({})
                self.assertEqual(query.call_args.args[0][-2:], ['env', 'GOFLAGS'])
        with patch('subprocess.check_output', return_value='-mod=readonly -trimpath'):
            go_modules.ensure_unfiltered({})

    def test_go_flags_follow_go_quoting_even_without_separating_spaces(self):
        env = dict(os.environ, GOENV='off', GOTOOLCHAIN='local', GOPROXY='off')
        for flags in ("-n", "'-trimpath'-n", "'-trimpath'-skip=TestOrderListProfile", '"-trimpath""--test.run=TestSmoke"',
                      r'-ldflags=-s\ -skip=TestSmoke', '"-trimpath'):
            with self.subTest(flags=flags), self.assertRaisesRegex(SystemExit, 'GOFLAGS'):
                go_modules.ensure_unfiltered(dict(env, GOFLAGS=flags))
        # Go only treats a quote at the start of a field as special.
        for flags in ("'-ldflags=-s -w'\t-trimpath", '"-gcflags=all=-N -l"-mod=readonly',
                      "-ldflags=-X=main.title=O'Neil", "'-ldflags=-X main.title=foo -skip=literal'"):
            with self.subTest(flags=flags):
                go_modules.ensure_unfiltered(dict(env, GOFLAGS=flags))

    def test_fast_suite_discovers_new_packages_and_test_names(self):
        runner = runpy.run_path(str(Path(__file__).with_name('test-fast.py')))
        package = CORE + '/newpackage'
        with patch('subprocess.check_output', return_value=package + '\n' + CORE + '/e2etest\n'):
            self.assertEqual(runner['packages']('.', {}), [package])
        test = dict(Package=package, Test='TestNewUnit', Action='pass')
        done = dict(Package=package, Action='pass')
        with patch('subprocess.run') as run:
            run.return_value = subprocess.CompletedProcess([], 0, '\n'.join(map(json.dumps, [test, done])))
            status, log = runner['check']('.', [package], {})
            self.assertEqual(status, 0, log)
            command = run.call_args.args[0]
            self.assertIn('-short', command)
            self.assertNotIn('-count=1', command)
            self.assertNotIn('-run', command)
            self.assertIn(package, command)

    def test_fast_go_requires_package_results_and_classified_skips(self):
        check = runpy.run_path(str(Path(__file__).with_name('test-fast.py')))['check']
        first, second = CORE + '/a', CORE + '/b'
        passed = dict(Package=first, Test='TestA', Action='pass')
        finished = dict(Package=first, Action='pass')
        skipped = dict(Package=second, Test='TestB/child', Action='skip')
        other = dict(Package=second, Action='pass')
        reason = dict(skipped, Action='output', Output='    fixture_test.go:12: full suite\n')
        for events, status in [
            ([passed, finished], 1),
            ([passed, finished, skipped, other], 1),
            ([passed, finished, dict(reason, Package=first), skipped, other], 1),
            ([passed, finished, reason, skipped, other], 0),
            ([finished, other], 1),
        ]:
            with self.subTest(events=events), patch('subprocess.run') as run:
                run.return_value = subprocess.CompletedProcess([], 0, '\n'.join(map(json.dumps, events)))
                self.assertEqual(check('.', [first, second], {})[0], status)

    def test_server_requires_fresh_sql_check_and_successful_seed(self):
        server = Path(__file__).resolve().parents[1] / 'examples/starter/web/test-server.sh'
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            calls = root / 'calls'

            def script(name, body):
                path = root / name
                path.write_text('#!/bin/sh\necho "$0 $*" >> "$CALLS"\n' + body + '\n')
                path.chmod(0o700)
                return str(path)

            env = dict(PATH=folder + os.pathsep + os.environ['PATH'], TMPDIR=folder, CALLS=str(calls),
                       FLINT_TEST_STARTER_BIN=script('app', 'exit 0'), FLINT_TEST_ADMIN_DIRECTORY='1',
                       FLINT_TEST_SQL_FIXTURE='FLINT_TEST_SECTIONS_REACT_MYSQL_URL',
                       FLINT_TEST_SECTIONS_REACT_MYSQL_URL='unused', FLINT_TEST_PORT='1')
            script('go', 'echo "--- SKIP: TestCheckBrowserDatabase (0.00s)"')
            env['FLINT_TEST_FIXTURE_BIN'] = script('seed', 'exit 0')
            result = subprocess.run(['sh', server], cwd=root, env=env, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('TestCheckBrowserDatabase did not pass', result.stderr)
            self.assertIn('/go test -count=1', calls.read_text())
            self.assertNotIn('migrate', calls.read_text())

            del env['FLINT_TEST_SQL_FIXTURE']
            name = 'TestSeedAdministratorDirectoryBrowserFixture'
            for message, status in [('', 0), ('SKIP', 0), ('PASS', 1)]:
                with self.subTest(message=message, status=status):
                    script('seed', f'echo "--- {message}: {name} (0.00s)"\nexit {status}')
                    result = subprocess.run(['sh', server], cwd=root, env=env, capture_output=True, text=True)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(f'{name} did not pass', result.stderr)
                    self.assertIn(f'-test.run=^{name}$', calls.read_text())
                    self.assertNotIn('serve --host', calls.read_text())

    def test_browser_static_checks_supplement_root_checks_and_propagate_failure(self):
        for check, flag in ((go_modules.cmd_vet, '-tags=flintbrowser'),
                            (go_modules.cmd_lint, '--build-tags=flintbrowser')):
            with self.subTest(flag=flag), patch('go_modules.run_step') as run:
                run.side_effect = lambda cmd, cwd, env: (int(flag in cmd), '')
                self.assertEqual(check({'FLINT_MODULES': '.'}, workers=1), 1)
                ordinary, tagged = [call.args[0] for call in run.call_args_list]
                self.assertIn('.', ordinary)
                self.assertNotIn(flag, ordinary)
                self.assertEqual(tagged[-2:], ['./api/settings', './api/servicekeys'])
                run.reset_mock()
                self.assertEqual(check({'FLINT_MODULES': 'examples/health'}, workers=1), 0)
                run.assert_called_once()

    def test_go_modules_keeps_shared_db_packages_and_authhub_serial(self):
        self.assertEqual(go_modules.worker_count({'FLINT_TEST_SERIAL': '1'}), 1)
        self.assertGreaterEqual(go_modules.worker_count({}), 2)
        sample = '\n'.join([
            CORE,
            CORE + '/datagrid',
            CORE + '/api/delegation/internal/sqltest',
            CORE + '/api/jobstore/internal/sqltest',
            CORE + '/api/servicekeys/internal/sqltest',
            CORE + '/api/settings/internal/sqltest',
            CORE + '/e2etest',
            CORE + '/internal/adminauth',
            CORE + '/internal/rbacsql',
            CORE + '/internal/laravelmodel',
            CORE + '/internal/importing',
            CORE + '/internal/commands',
        ]) + '\n'
        with patch('subprocess.check_output', return_value=sample):
            shared, disjoint = go_modules.root_package_split()
        self.assertEqual(shared, list(go_modules.SHARED_DB_PACKAGES))
        self.assertEqual(disjoint, [CORE, CORE + '/datagrid', CORE + '/internal/commands'])
        self.assertEqual(go_modules.SHARED_DB_ADAPTER, 'integrations/authhub')

        order = []
        with patch('go_modules.root_package_split', return_value=(['s1'], ['d1'])), \
                patch('go_modules.run_step', side_effect=lambda cmd, cwd, env: (order.append(cmd), (0, 'ok\n'))[1]):
            rc = go_modules.cmd_test_integration_db({}, workers=2)
        self.assertEqual(rc, 0)
        shared_cmds = [c for c in order if 's1' in c or go_modules.SHARED_DB_ADAPTER in c]
        self.assertEqual(len(shared_cmds), 2)
        for cmd in shared_cmds:
            self.assertIn('-p=1', cmd)

    def test_direct_local_matrix_cannot_inherit_external_fixtures(self):
        with patch.object(sys, 'argv', ['go_modules.py', 'test-local-matrix']), \
                patch.dict(os.environ, FLINT_TEST_REDIS_SOCKET='host', FLINT_TEST_MYSQL_URL='host',
                           FLINT_TEST_ADMIN_POSTGRES_URL='host', FLINT_TEST_SERIAL='1'), \
                patch('go_modules.ensure_unfiltered'), patch('go_modules.cmd_test', return_value=0) as run:
            self.assertEqual(go_modules.main(), 0)
            env, workers = run.call_args.args
            self.assertEqual(workers, 1)
            self.assertEqual({k for k in env if k.startswith('FLINT_TEST_')}, {'FLINT_TEST_SERIAL'})

    def test_sql_inventory_requires_each_dialect_and_every_package(self):
        local, external = go_modules.sql_matrix()
        results = dict.fromkeys(local, 'pass')
        results.update({(pkg, ''): 'pass' for pkg, _ in external})
        results.update(dict.fromkeys(external, 'skip'))
        results[CORE, 'TestRedisProfile'] = 'skip'
        go_modules.check_local_cases(results)
        pkg = CORE + '/datagrid/laravel'
        table = 'TestModelSourceScopesBeforeFilteringAndPaging'
        for suffix in ('sqlite', 'mysql', 'postgres'):
            incomplete = results.copy()
            del incomplete[pkg, table + '/' + suffix]
            with self.subTest(suffix=suffix), self.assertRaisesRegex(ValueError, suffix):
                go_modules.check_local_cases(incomplete)
        with self.assertRaisesRegex(ValueError, 'datagrid/laravel'):
            go_modules.check_local_cases({k: v for k, v in results.items() if k[0] != pkg})
        results[pkg, 'TestUnclassified'] = 'skip'
        with self.assertRaisesRegex(ValueError, 'TestUnclassified'):
            go_modules.check_local_cases(results)

    def test_sql_selector_preserves_complete_paths_and_escapes_regexp(self):
        cases = [(CORE, 'TestGallery/business/mysql'), (CORE, 'TestGallery/business/postgres'),
                 (CORE, 'TestMySQL'), (CORE, 'TestSQL/a.b+x')]
        self.assertEqual(go_modules.sql_selector(cases),
                         r'-run=^TestGallery$/^business$/^mysql$|^TestGallery$/^business$/^postgres$|^TestMySQL$|^TestSQL$/^a\.b\+x$')
        local, external = go_modules.sql_matrix()
        pkg = CORE + '/e2etest'
        self.assertIn((pkg, 'TestQueuedBusinessImport/SQLITE'), local)
        self.assertEqual(external[pkg, 'TestAdministratorDirectoryDatabases/mysql'], [])
        self.assertEqual(external[pkg, 'TestQueuedBusinessImport/SQLITE_POSTGRES'],
                         ['FLINT_TEST_IMPORT_MIXED_POSTGRES_URL'])

    @staticmethod
    def go_events(pkg, name, result='pass'):
        return '\n'.join(json.dumps(dict(Package=pkg, Test=t, Action=a))
                         for t, a in [('', 'start'), (name, 'run'), (name, result), ('', 'pass')])

    def test_incomplete_skipped_failed_and_cached_sql_results_fail(self):
        name = 'TestTable/mysql'
        good = self.go_events(CORE, name)
        cached = json.dumps(dict(Package=CORE, Action='output', Output='ok  pkg (cached)'))
        for bad in ['', good.rsplit('\n', 1)[0], self.go_events(CORE, 'TestTable'),
                    self.go_events(CORE, name, 'skip'), self.go_events(CORE, name, 'fail'),
                    self.go_events(CORE + '/different', name), good + '\n' + cached,
                    good + '\n' + self.go_events(CORE + '/different', name)]:
            with self.subTest(bad=bad), patch('go_modules.run_step', return_value=(0, bad)):
                rc, _ = go_modules.run_sql_cases(['go'], 1, [CORE], {(CORE, name): []}, {})
                self.assertNotEqual(rc, 0)

    def test_local_go_requires_fresh_events_for_each_discovered_package(self):
        other = CORE + '/new'
        first = self.go_events(CORE, 'TestOne')
        second = self.go_events(other, 'TestTwo')
        complete = first + '\n' + second
        cached = json.dumps(dict(Package=CORE, Action='output', Output='ok\tpkg (cached)\n'))
        empty = '\n'.join([first, second.splitlines()[0], second.splitlines()[-1]])
        with patch('go_modules.TEST_MODULES', ('.',)), patch('go_modules.sql_matrix', return_value=(set(), {})), \
                patch('subprocess.check_output', return_value=CORE + '\n' + other + '\n'), \
                patch('go_modules.run_step') as run, patch('sys.stdout'):
            for bad in (first, empty, complete + '\n' + cached, complete.rsplit('\n', 1)[0],
                        complete.replace('TestTwo', 'TestTwo/only-subtest')):
                run.return_value = (0, bad)
                self.assertNotEqual(go_modules.cmd_test({}, 1, paired=True), 0)
            run.return_value = (0, first + '\n' + self.go_events(other, 'TestTwo', 'skip'))
            with self.assertRaisesRegex(ValueError, 'Unclassified skips'):
                go_modules.cmd_test({}, 1, paired=True)
            run.reset_mock()
            run.return_value = (0, complete)
            self.assertEqual(go_modules.cmd_test({}, 1, paired=True), 0)
            run.assert_called_once()
            command = run.call_args.args[0]
            self.assertIn('-json', command)
            self.assertIn('-count=1', command)

    def test_sql_repeated_runs_require_consistent_complete_events(self):
        name = 'TestTable/mysql'
        start, run, passed, end = self.go_events(CORE, name).splitlines()
        skipped = self.go_events(CORE, name, 'skip').splitlines()[2]
        for events, success in (
                ([start, run, passed, run, passed, end], True),
                ([start, run, skipped, run, passed, end], False),
                ([start, run, passed, run, end], False),
                ([start, run, run, passed, end], False),
                ([start, run, passed, passed, end], False),
                ([start, run, passed, end, start], False),
                ([start, run, end, passed], False),
                ([start, passed, run, end], False)):
            output = '\n'.join(events)
            with self.subTest(events=events), patch('go_modules.run_step', return_value=(0, output)):
                rc, _ = go_modules.run_sql_cases(['go'], 1, [CORE], {(CORE, name): []}, {})
                self.assertEqual(rc == 0, success)

    def test_optional_sql_skip_only_for_its_own_missing_service(self):
        pkg, name = CORE + '/integrations/locks', 'TestLaravelRedisCoordinatesApplications'
        cases = {(pkg, name): ['FLINT_TEST_LOCKS_REDIS_URL']}
        for result, env, success in (
                (self.go_events(pkg, name, 'skip'), {}, True),
                (self.go_events(pkg, name, 'skip'), {'FLINT_TEST_LOCKS_REDIS_URL': 'set'}, False),
                (self.go_events(pkg, 'TestOther', 'skip'), {}, False),
                (self.go_events(pkg, name, 'fail'), {}, False)):
            with self.subTest(env=env, success=success), patch('go_modules.run_step', return_value=(0, result)):
                rc, _ = go_modules.run_sql_cases(['go'], 1, [pkg], cases, env)
                self.assertEqual(rc == 0, success)

    def test_paired_sql_only_runs_selected_packages_and_serializes_shared_databases(self):
        shared, auth = go_modules.SHARED_DB_PACKAGES[0], CORE + '/integrations/authhub'
        cases = {(shared, 'TestMySQL'): [], (CORE + '/otp', 'TestCode/postgres'): [], (auth, 'TestAuth/mysql'): []}
        with patch('go_modules.sql_matrix', return_value=(set(), cases)), patch('sys.stdout', new_callable=io.StringIO):
            for workers in (1, 2):
                commands = []

                def run(cmd, *_):
                    commands.append(cmd)
                    self.assertIn('-count=1', cmd)
                    selected = [(pkg, name) for pkg, name in cases if pkg in cmd]
                    self.assertIn(go_modules.sql_selector(selected), cmd)
                    return 0, '\n'.join(self.go_events(*case) for case in selected)

                with self.subTest(workers=workers), patch('go_modules.run_step', side_effect=run):
                    self.assertEqual(go_modules.cmd_test_integration_db({}, workers, paired=True), 0)
                    shared_commands = [cmd for cmd in commands if shared in cmd or auth in cmd]
                    self.assertEqual(len(shared_commands), 2)
                    self.assertIn(shared, shared_commands[0])
                    self.assertIn(auth, shared_commands[1])
                    self.assertTrue(all('-p=1' in cmd for cmd in shared_commands))
                    self.assertEqual(len(commands), 2 if workers == 1 else 3)

    def test_standalone_sql_never_filters(self):
        for workers in (1, 2):
            commands = []
            with self.subTest(workers=workers), patch('go_modules.root_package_split', return_value=(['s'], ['d'])), \
                    patch('go_modules.run_step', side_effect=lambda c, *_: (commands.append(c) or 0, '')):
                self.assertEqual(go_modules.cmd_test_integration_db({}, workers), 0)
                self.assertEqual({c[2] if c[1] == '-C' else '.' for c in commands}, set(go_modules.TEST_MODULES))
                self.assertFalse(any(arg.startswith(('-skip', '-run')) for c in commands for arg in c))

    def test_selected_modules_preserves_canonical_order_and_rejects_invalid(self):
        self.assertEqual(go_modules.selected_modules({}), go_modules.CHECK_MODULES)
        self.assertEqual(
            go_modules.selected_modules({'FLINT_MODULES': 'examples/health, integrations/oidc, examples/health'}),
            ('integrations/oidc', 'examples/health'),
        )
        for bad in ('unknown/module', ' , '):
            with self.subTest(bad=bad), self.assertRaisesRegex(SystemExit, 'Invalid FLINT_MODULES'):
                go_modules.selected_modules({'FLINT_MODULES': bad})

    def test_install_golangci_lint_verifies_checksum_caches_and_falls_back(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            (root / 'go.mod').write_text('module example.com/test\n\ngo 1.27.5\n', encoding='utf-8')
            target = root / 'bin'
            bare = install_golangci_lint.PINNED_VERSION.lstrip('v')
            archive_name = f'golangci-lint-{bare}-linux-amd64'
            buf = io.BytesIO()
            with tarfile.open(fileobj=buf, mode='w:gz') as tf:
                payload = b'#!/bin/sh\necho "golangci-lint has version 2.15.0"\n'
                info = tarfile.TarInfo(f'{archive_name}/golangci-lint')
                info.size = len(payload)
                info.mode = 0o755
                tf.addfile(info, io.BytesIO(payload))
            data = buf.getvalue()
            good_sha = hashlib.sha256(data).hexdigest()

            class FakeResponse:
                def __enter__(self):
                    return self

                def __exit__(self, *_args):
                    return False

                def read(self):
                    return data

            with self.assertRaisesRegex(SystemExit, 'checksum mismatch'):
                install_golangci_lint.download_prebuilt(
                    install_golangci_lint.PINNED_VERSION, target, 'linux', 'amd64', '0' * 64,
                    urlopen=lambda *_args, **_kwargs: FakeResponse(),
                )
            self.assertFalse((target / 'golangci-lint').exists())

            install_golangci_lint.download_prebuilt(
                install_golangci_lint.PINNED_VERSION, target, 'linux', 'amd64', good_sha,
                urlopen=lambda *_args, **_kwargs: FakeResponse(),
            )
            binary = target / 'golangci-lint'
            self.assertTrue(binary.is_file())
            self.assertTrue(os.access(binary, os.X_OK))

            with patch('install_golangci_lint.has_matching_binary', return_value=True), \
                    patch('install_golangci_lint.download_prebuilt') as download, \
                    patch('install_golangci_lint.install_from_source') as source:
                mode = install_golangci_lint.install(
                    {'GOLANGCI_LINT_DIR': str(target), 'GOLANGCI_LINT_VERSION': install_golangci_lint.PINNED_VERSION},
                    root=root,
                )
            self.assertEqual(mode, 'cached')
            download.assert_not_called()
            source.assert_not_called()

            with patch('install_golangci_lint.has_matching_binary', return_value=False), \
                    patch('install_golangci_lint.detect_platform', return_value=('linux', 'amd64')), \
                    patch('install_golangci_lint.download_prebuilt') as download, \
                    patch('install_golangci_lint.install_from_source') as source:
                mode = install_golangci_lint.install(
                    {'GOLANGCI_LINT_DIR': str(target), 'GOLANGCI_LINT_VERSION': 'v2.99.0'},
                    root=root,
                )
                self.assertEqual(mode, 'source')
                source.assert_called_once()
                download.assert_not_called()

            (root / 'go.mod').write_text('module example.com/test\n\ngo 1.28.0\n', encoding='utf-8')
            with patch('install_golangci_lint.has_matching_binary', return_value=False), \
                    patch('install_golangci_lint.detect_platform', return_value=('linux', 'amd64')), \
                    patch('install_golangci_lint.download_prebuilt') as download, \
                    patch('install_golangci_lint.install_from_source') as source:
                mode = install_golangci_lint.install(
                    {'GOLANGCI_LINT_DIR': str(target), 'GOLANGCI_LINT_VERSION': install_golangci_lint.PINNED_VERSION},
                    root=root,
                )
                self.assertEqual(mode, 'source')
                source.assert_called_once()
                download.assert_not_called()

    def test_install_golangci_lint_uses_macos_ca_bundle_when_default_missing(self):
        empty_paths = type('Paths', (), {'cafile': None, 'capath': None})()
        with patch.object(install_golangci_lint.sys, 'platform', 'darwin'), \
                patch('install_golangci_lint.ssl.get_default_verify_paths', return_value=empty_paths), \
                patch('install_golangci_lint.ssl.create_default_context') as context:
            install_golangci_lint._ssl_context()
            context.assert_called_once_with(cafile='/etc/ssl/cert.pem')


if __name__ == '__main__':
    unittest.main()
