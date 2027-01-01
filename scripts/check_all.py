"""Run the Flint Make recipes in bounded, isolated stages."""
import argparse
from collections import Counter
from contextlib import nullcontext
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from urllib.parse import unquote, urlsplit

from check_fast import MIN_FULL_UI, ROOT, UI, ensure_unfiltered_node, full_ui_count, ui_count, ui_tests
from fixture_env import fixture_environment
from go_modules import TEST_MODULES, ensure_unfiltered


# Use the same inventory for the scheduler and the release evidence check.
# Start long jobs first. Keep each individual Go/SQL suite and each browser
# profile intact, including tests sharing a login or visiting the other client.
PREFIX = 'check-browser-'
WARM_TARGET = 360
PROFILES = """
    TELEMETRY OPERATIONS MESSAGES POSTS ACTIONS ORDERS DIRECTORY
    RELATIONS ACCOUNTS REQUIRED EDITOR_ACCOUNTS TRANSLATIONS IMPORTS NOTIFICATIONS WIZARD
    WIZARD_DRAFTS MODEL_FIELDS INSPECTOR EDITOR MONITORING MCP MCP_PROPOSALS
    MCP_REMOTE MCP_REMOTE_PROPOSALS MCP_COMMANDS
""".split()
# Both Vite development servers use the same dependency optimizer cache.
VITE = {'test-datagrid', 'test-panel-request'}
# On a cache miss, go test and the linter can both compile the same large
# test package before either process has populated the shared build cache.
GO_TEST_BUILD = {'test', 'lint'}
PORTS = ('FLINT_REACT_PORT', 'FLINT_VUE_PORT', 'FLINT_CUSTOM_VUE_PORT')
# Weighted stage budget prevents nested-parallelism CPU/memory thrashing when
# internally parallel stages (lint, integration DB, clean consumer, browsers)
# execute concurrently under check-all.
STAGE_WEIGHT = {
    'lint': 4,
    'test': 2,
    'test-integration-db': 3,
    'test-consumer-matrix': 3,
    PREFIX + 'VIDEO': 3,
    PREFIX + 'STANDARD': 2,
    PREFIX + 'REQUIRED': 2,
    PREFIX + 'TELEMETRY': 2,
    'test-accessibility': 2,
    'test-components': 2,
    'test-ui': 2,
    'ui-check-generated': 2,
    'vet': 2,
    'test-upload-consumer': 2,
    'test-backoffice': 2,
}


def stage_weight(name):
    return STAGE_WEIGHT.get(name, 1)


def plan(sql, video):
    preflight = ['check-runners']
    # With two jobs lint needs the entire weight budget. Run it first in
    # the SQL matrix so small tasks can still overlap SQL and the consumer.
    stages = ['lint', 'test'] if sql else [PREFIX + 'STANDARD', 'test', 'lint']
    if sql:
        preflight += ['check-go-sql-fixtures']
        stages += ['test-integration-db', 'test-consumer-matrix',
                   'test-upload-consumer', 'test-backoffice']
        stages += [PREFIX + 'STANDARD']
    if video:
        stages += [PREFIX + 'VIDEO']
    stages += [PREFIX + 'SECTIONS', 'test-ui', 'ui-check-generated',
               'test-accessibility', 'test-components', 'vet', 'test-health', 'test-browser-minimal',
               'test-analytics', 'test-orders', 'test-datagrid', 'test-panel-request', 'fmt-check']
    stages += [PREFIX + name for name in PROFILES]
    return preflight, ['check-starter'], stages


def concurrency(env):
    cpus = os.cpu_count() or 1
    value = env.get('FLINT_CHECK_JOBS', str(min(6, max(2, cpus // 3))))
    if not value.isdecimal() or not 1 <= int(value) <= 8:
        raise SystemExit('FLINT_CHECK_JOBS must be an integer from 1 to 8')
    return 1 if env.get('FLINT_TEST_SERIAL') == '1' else int(value)


def check_sql_isolation(env):
    # Each browser matrix already checks its own fixtures. Catch accidental
    # cross-suite reuse before two concurrent migrations see an empty database.
    seen = {}
    for key, url in env.items():
        if not key.startswith('FLINT_TEST_') or not key.endswith('_URL'):
            continue
        if not url.startswith(('postgres://', 'postgresql://', 'mysql://')):
            continue
        try:
            db = urlsplit(url)
            host = db.hostname
            if host in ('127.0.0.1', 'localhost', '::1'):
                host = 'localhost'
            port = db.port or (3306 if db.scheme == 'mysql' else 5432)
        except ValueError:
            raise SystemExit(f'Invalid database URL in {key}') from None
        identity = host, port, unquote(db.path)
        browser = key.startswith(('FLINT_TEST_SECTIONS_', 'FLINT_TEST_ACTION_FORMS_'))
        if identity in seen:
            other, other_browser = seen[identity]
            if browser or other_browser:
                raise SystemExit(f'Use separate disposable databases for {other} and {key}')
        seen[identity] = key, browser


def free_port(allocated):
    # No two stages in this invocation can select the same port, even while
    # a slow consumer is still compiling or a profile restarts its servers.
    for _ in range(100):
        with socket.socket() as probe:
            probe.bind(('127.0.0.1', 0))
            port = probe.getsockname()[1]
        if port not in allocated:
            allocated.add(port)
            return str(port)
    raise RuntimeError('Unable to allocate an independent browser port')


def matrix_environment(base, *, sql=False):
    # Each profile owns its selection. Keep fixture addresses and scheduling
    # controls, even for the externally provisioned SQL matrix.
    env = {k: v for k, v in base.items()
           if (not k.startswith('FLINT_TEST_') or k.endswith('_URL')
               or k in ('FLINT_TEST_REDIS_SOCKET', 'FLINT_TEST_SERIAL'))
           and k not in ('MAKEFLAGS', 'GNUMAKEFLAGS', 'MAKEOVERRIDES', 'MFLAGS',
                         'PLAYWRIGHT_GREP', 'PLAYWRIGHT_GREP_INVERT', 'PLAYWRIGHT_REPORTER', 'PW_TEST_REPORTER',
                         'FLINT_CHECK_DIR', 'FLINT_CHECK_PROFILE', 'FLINT_CHECK_SHARE', 'FLINT_CHECK_WEB_BUILT',
                         'FLINT_MODULES', 'FLINT_UI_INCREMENTAL_TS', 'FLINT_CONSUMER_INCLUDE_UI_FEATURES')}
    # Only the release scheduler shares binaries with later checks. It creates
    # a new private directory for this SQL matrix before launching any jobs.
    if sql and base.get('FLINT_CHECK_SHARE'):
        shared = Path(base['FLINT_CHECK_SHARE'])
        if shared.is_symlink() or not shared.is_dir() or any(shared.iterdir()):
            raise SystemExit('Expected a new empty FLINT_CHECK_SHARE directory')
        env['FLINT_CHECK_SHARE'] = str(shared)
        if base.get('FLINT_CHECK_WEB_BUILT') == '1':
            env['FLINT_CHECK_WEB_BUILT'] = '1'
    return env


def stage_env(base, name, work, allocated):
    if name in ('test', 'test-orders'):
        # Always cover the ordinary SQLite configuration, including under
        # --sql. Do not share the SQL suite's disposable service addresses.
        env = fixture_environment('GO', 'FLINT_TEST_SERIAL')
        for key in ('GOMAXPROCS', 'FLINT_INNER_WORKERS', 'FLINT_REPORT_DIR'):
            if key in base:
                env[key] = base[key]
        return env
    env = base.copy()
    if name == 'check-runners':
        # The scheduler's own tests invoke a fake nested scheduler.
        for key in ('FLINT_REPORT_DIR', 'FLINT_CHECK_SHARE', 'FLINT_CHECK_WEB_BUILT'):
            env.pop(key, None)
    if name == 'check-starter':
        env['FLINT_CHECK_DIR'] = str(work)
    if name.startswith(PREFIX):
        env.update(FLINT_TEST_BROWSER_ASSETS_READY='1', FLINT_TEST_STARTER_BIN=str(work / 'starter'),
                   FLINT_TEST_FIXTURE_BIN=str(work / 'fixtures.test'))
    if name.startswith(PREFIX) or name == 'test-consumer-matrix':
        env.update({key: free_port(allocated) for key in PORTS})
    if name.startswith(PREFIX) or name in ('test-consumer-matrix', 'test-browser-minimal'):
        env.pop('NO_COLOR', None)
        env.update(FORCE_COLOR='0', PLAYWRIGHT_FORCE_TTY='0')
        env['FLINT_CHECK_PROFILE'] = work.name + '-' + name
    return env


def conflicts(name, running):
    return any(name in group and group.intersection(running) for group in (VITE, GO_TEST_BUILD))


def runnable(name, running, jobs=5):
    if conflicts(name, running):
        return False
    # Enforce a weighted concurrency budget so heavy internally-parallel stages
    # do not oversubscribe CPU or push the host into swap.
    weight_cap = max(4, jobs + 2) if jobs > 1 else 4
    active_weight = sum(stage_weight(job) for job in running)
    if running and active_weight + stage_weight(name) > weight_cap:
        return False
    browser_cap = min(3, max(2, jobs - 2))
    return not name.startswith(PREFIX) or sum(job.startswith(PREFIX) for job in running) < browser_cap


def stop_children(running):
    for signum in (signal.SIGTERM, signal.SIGKILL):
        for proc, _ in running.values():
            try:
                os.killpg(proc.pid, signum)
            except ProcessLookupError:
                pass
        deadline = time.monotonic() + 10
        for proc, _ in running.values():
            try:
                proc.wait(timeout=max(0, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                break
        else:
            return


def orders_passed(log):
    # Go can report success for a parent with skipped client subtests.
    clients = re.findall(r'^[ \t]*--- PASS: TestOrders/(react|vue) \(', log, re.M)
    return sorted(clients) == ['react', 'vue']


def run_batch(names, env, work, report, start, allocated):
    pending = list(names)
    running = {}
    failed = False
    try:
        while pending or running:
            # Don't reserve slots for a job waiting on an incompatible peer.
            head_heavy = bool(pending) and stage_weight(pending[0]) >= 3 and not conflicts(pending[0], running)
            for name in pending.copy():
                if len(running) == report['jobs']:
                    break
                if head_heavy and name != pending[0] and stage_weight(name) >= 2:
                    continue
                if not runnable(name, running, report['jobs']):
                    continue
                child = stage_env(env, name, work, allocated)
                # Both matrices verify the same isolated local tests. Narrow
                # the external SQL command only alongside its local companion.
                target = 'check-local-matrix' if name == 'test' else name
                if name == 'test-integration-db' and 'test' in names:
                    target = 'test-sql'
                print('Starting stage', name, flush=True)
                before = time.monotonic()
                with (work / (name + '.log')).open('wb') as log:
                    proc = subprocess.Popen(['make', '-j1', target], env=child, stdout=log,
                                            stderr=subprocess.STDOUT, start_new_session=True)
                running[name] = proc, before
                pending.remove(name)
            for name, (proc, before) in running.copy().items():
                if proc.poll() is None:
                    continue
                del running[name]
                seconds = round(time.monotonic() - before, 2)
                status = 'fail' if proc.returncode else 'pass'
                # Replay whole blocks. Interleaving terminal output corrupts
                # the Playwright counts and the SQL matrix evidence.
                with (work / (name + '.log')).open('r', errors='replace') as log:
                    if name == 'test-orders':
                        if not orders_passed(log.read()):
                            print('Expected one successful TestOrders run for each client.', file=sys.stderr)
                            status = 'fail'
                        log.seek(0)
                    elif name == 'test-ui':
                        if not full_ui_count(log.read()):
                            print(f'Expected at least {MIN_FULL_UI} passing UI tests and no skips.', file=sys.stderr)
                            status = 'fail'
                        log.seek(0)
                    shutil.copyfileobj(log, sys.stdout)
                report['stages'][name] = dict(startSeconds=round(before - start, 2),
                                              seconds=seconds, status=status)
                if report.get('command') == 'make check':
                    report['stages'][name]['exitCode'] = proc.returncode
                print(f'\nStage {name} {status} {seconds:.2f}s', flush=True)
                failed |= status == 'fail'
            if running:
                time.sleep(0.1)
    finally:
        stop_children(running)
    return not failed


def check_inventory(work, stages):
    # Reuse the release parser for the common profiles. Clean consumers run
    # separately in the SQL matrix and are never credited to make check.
    from release_evidence import (CONSUMER_SPECS, OPTIONAL, Invalid, alternatives, analytics_restart,
                                  panel_extensions, profile_inventory, profile_runs, publication_cases,
                                  required_cases, section_counts, skip_pairs, verify_panel_profiles,
                                  verify_skip_profiles, video_restarts)

    ui = ui_tests(UI)
    passed = ui_count((work / 'test-ui.log').read_text(errors='replace'), ui)
    go = re.findall(r'^Checked local Go: (\d+) modules, ([1-9]\d*) test packages, (\d+) classified skips$',
                    (work / 'test.log').read_text(errors='replace'), re.M)
    if not passed or len(go) != 1 or int(go[0][0]) != len(TEST_MODULES):
        raise SystemExit('Incomplete Go or UI test inventory')
    logs = {name: (work / (name + '.log')).read_text(errors='replace') for name in stages
            if name.startswith(PREFIX) or name in ('test-browser-minimal', 'test-analytics')}
    try:
        cases, skipped, profiles = profile_runs(logs)
        expected = {name: clients for name, clients in profile_inventory().items() if name not in CONSUMER_SPECS}
        actual = {name: {client: len(runs) for client, runs in clients.items()} for name, clients in profiles.items()}
        omitted = [name for name, _ in skipped]
        if actual != expected or Counter(omitted) - Counter(OPTIONAL['browser']):
            raise SystemExit('Incomplete browser profiles or unexpected browser skips')
        alternate = alternatives()
        verify_skip_profiles(omitted, skip_pairs(skipped, alternate), alternate)
        verify_panel_profiles(profiles, panel_extensions(logs), section_counts(logs[PREFIX + 'SECTIONS']))
        publication_cases(logs)
        analytics_restart(logs.get('test-analytics', ''))
        if PREFIX + 'VIDEO' in logs:
            video_restarts(logs[PREFIX + 'VIDEO'])
    except Invalid as error:
        raise SystemExit(str(error)) from error
    local_alternatives = [case for case in alternate.values() if case['profile'] in expected]
    for case in required_cases() + local_alternatives:
        if cases[case['profile'], case['project'], case['spec'], case['title']] != 1:
            raise SystemExit('Missing or duplicate browser case: ' + case['title'])
    modules, packages, skips = map(int, go[0])
    return dict(goModules=modules, goTestPackages=packages, goSkipped=skips, uiFiles=len(ui), uiPassed=passed,
                browserPassed=sum(cases.values()), browserSkipped=len(skipped), browserProfiles=profiles)


def metadata(env):
    def read(*cmd):
        try:
            return subprocess.check_output(cmd, cwd=ROOT, text=True, stderr=subprocess.DEVNULL).strip()
        except (OSError, subprocess.CalledProcessError):
            return None

    status = read('git', 'status', '--porcelain')
    cache = env.get('FLINT_CHECK_CACHE', 'unknown')
    return dict(sha=read('git', 'rev-parse', '--verify', 'HEAD'), dirty=None if status is None else bool(status),
                cache=cache if cache in ('warm', 'cold') else 'unknown', os=platform.system(),
                arch=platform.machine(), cpus=os.cpu_count(), python=platform.python_version(),
                go=read(env.get('GO', 'go'), 'version'), node=read('node', '--version'),
                npm=read(env.get('NPM', 'npm'), '--version'))


def save_report(path, report):
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile('w', dir=path.parent, delete=False) as temp:
        temp.write(json.dumps(report, indent=2) + '\n')
    os.replace(temp.name, path)


def main(sql, docker=False, *, build=False):
    if not build:
        return matrix(sql, docker, {}, None)
    if sql or docker:
        raise SystemExit('--build is only for make check')
    start = time.monotonic()
    report = dict(command='make check', status='running', stages={}, targetSeconds=WARM_TARGET,
                  startedAt=datetime.now(timezone.utc).isoformat())
    path = None
    if os.getenv('FLINT_REPORT_DIR'):
        directory = Path(os.environ['FLINT_REPORT_DIR']).resolve()
        if directory.is_relative_to(ROOT):
            raise SystemExit('Set FLINT_REPORT_DIR outside the checkout')
        path = directory / 'check-timings.json'
        save_report(path, report)  # Invalidate any previous success before preflight.
    try:
        report['status'] = 'fail'
        if path:
            report.update(metadata(os.environ))
        matrix(False, False, report, start)
        report['status'] = 'pass'
    finally:
        report['seconds'] = round(time.monotonic() - start, 2)
        if path:
            save_report(path, report)
        if report['seconds'] > WARM_TARGET and os.getenv('FLINT_CHECK_CACHE') != 'cold':
            print(f'Above the {WARM_TARGET}s warm target. Review stage timings and compare with main.', file=sys.stderr)


def matrix(sql, docker, report, start):
    ensure_unfiltered_node(os.environ)
    if docker and not sql:
        raise SystemExit('--docker requires --sql')
    ensure_unfiltered(os.environ)
    env = matrix_environment(os.environ, sql=sql)
    jobs = concurrency(env)
    if jobs > 1:
        env.setdefault('GOMAXPROCS', str(max(2, (os.cpu_count() or 1) // min(jobs, 3))))
        env.setdefault('FLINT_INNER_WORKERS', str(max(2, min(4, (os.cpu_count() or 4) // 4))))
    fixtures = nullcontext({})
    if docker:
        from release_fixtures import databases
        fixtures = databases()
    with fixtures as fixture_env:
        env.update(fixture_env)
        if sql:
            check_sql_isolation(env)
            env.update(FLINT_CHECK_VIDEO='1')
        build = start is not None
        report.update(jobs=jobs, stages={})
        if not build:
            start = time.monotonic()
        batches = list(plan(sql, env.get('FLINT_CHECK_VIDEO') == '1'))
        if build:
            batches.insert(0, ['ui-build'])
        with tempfile.TemporaryDirectory(prefix='flint-check-') as tmp:
            work = Path(tmp).resolve()
            ports = set()
            for batch in batches:
                if not run_batch(batch, env, work, report, start, ports):
                    break
            else:
                if build:
                    expected = [name for batch in batches for name in batch]
                    if not expected or len(expected) != len(set(expected)) or set(expected) != report['stages'].keys():
                        raise SystemExit('Incomplete or duplicate make check stages')
                    report['tests'] = check_inventory(work, report['stages'])
                if sql and env.get('FLINT_CHECK_SHARE'):
                    for name in ('starter', 'fixtures.test'):
                        shutil.copy2(work / name, Path(env['FLINT_CHECK_SHARE']) / name)
        report['seconds'] = round(time.monotonic() - start, 2)
        print(f"Checked {len(report['stages'])} stages in {report['seconds']:.2f}s with {jobs} jobs")
        if not build and env.get('FLINT_REPORT_DIR'):
            directory = Path(env['FLINT_REPORT_DIR'])
            directory.mkdir(parents=True, exist_ok=True)
            path = directory / ('check-all-timings.json' if sql else 'check-common-timings.json')
            path.write_text(json.dumps(report, indent=2) + '\n')
        failures = [name for name, row in report['stages'].items() if row['status'] != 'pass']
        if failures:
            raise SystemExit('Failed stages: ' + ', '.join(failures))
        if build and 'tests' not in report:
            raise SystemExit('Incomplete make check stages')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--build', action='store_true')
    parser.add_argument('--sql', action='store_true')
    parser.add_argument('--docker', action='store_true')
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    args = parser.parse_args()
    main(args.sql, docker=args.docker, build=args.build)
