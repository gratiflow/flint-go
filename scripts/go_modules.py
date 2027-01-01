"""Run Go test, vet, and lint targets concurrently across disjoint modules and packages."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from fixture_env import fixture_environment
from release_modules import ADAPTER_DIRS, CORE

ROOT = Path(__file__).resolve().parents[1]
GO = os.environ.get('GO', 'go')
TEST_MODULES = ('.', 'examples/starter', *ADAPTER_DIRS)
CHECK_MODULES = ('.', 'examples/starter', *ADAPTER_DIRS, 'examples/health')
BROWSER_PACKAGES = ('./api/settings', './api/servicekeys')

# Packages in the root module that share FLINT_TEST_{ADMIN,RESOURCE,IMPORT}_*
# disposable SQL fixtures and therefore must not execute concurrently with each
# other or with integrations/authhub (which also uses FLINT_TEST_ADMIN_*).
SHARED_DB_PACKAGES = (
    CORE + '/api/delegation/internal/sqltest',
    CORE + '/api/jobstore/internal/sqltest',
    CORE + '/api/servicekeys/internal/sqltest',
    CORE + '/api/settings/internal/sqltest',
    CORE + '/e2etest',
    CORE + '/internal/adminauth',
    CORE + '/internal/rbacsql',
    CORE + '/internal/laravelmodel',
    CORE + '/internal/importing',
)
SHARED_DB_ADAPTER = 'integrations/authhub'


def worker_count(env, cap=6):
    if env.get('FLINT_TEST_SERIAL') == '1':
        return 1
    override = env.get('FLINT_INNER_WORKERS', '')
    if override.isdecimal() and int(override) >= 1:
        return min(cap, int(override))
    cpus = os.cpu_count() or 1
    return min(cap, max(2, cpus // 2))


def split_go_flags(flags):
    """Match cmd/internal/quoted.Split, including adjacent fields and literal backslashes."""
    spaces = ' \t\r\n'
    pos = 0
    while pos < len(flags):
        if flags[pos] in spaces:
            pos += 1
        elif flags[pos] in ("'", '"'):
            end = flags.find(flags[pos], pos + 1)
            if end == -1:
                raise SystemExit('Unterminated quote in GOFLAGS')
            yield flags[pos + 1:end]
            pos = end + 1
        else:
            start = pos
            while pos < len(flags) and flags[pos] not in spaces:
                pos += 1
            yield flags[start:pos]


def ensure_unfiltered(env):
    """Check effective settings, including flags persisted by go env -w."""
    flags = subprocess.check_output([GO, 'env', 'GOFLAGS'], cwd=ROOT, env=env, text=True)
    for flag in split_go_flags(flags):
        name = flag.split('=', 1)[0].lstrip('-').removeprefix('test.')
        if name in {'run', 'skip', 'short', 'list', 'exec', 'tags', 'bench', 'fuzz', 'c', 'n'}:
            raise SystemExit(f'GOFLAGS -{name} can change test selection. Run the suite without filters.')


def root_package_patterns(root=ROOT):
    """Return root module Go package patterns while excluding local tmp/output and nested modules."""
    excluded = {'.git', '.cache', '.codegraph', '.github', '.agents', '.openidea', 'tmp', 'output', 'ui', 'site', 'docs', 'reference', 'maintainers', 'scripts', 'views', 'testdata'}
    patterns = ['.']
    for entry in sorted(root.iterdir()):
        if not entry.is_dir() or entry.name in excluded or entry.name.startswith('.'):
            continue
        if (entry / 'go.mod').exists():
            continue
        # Walk one level deeper for containers like examples/ that mix root packages and nested modules.
        submods = [child for child in entry.iterdir() if child.is_dir() and (child / 'go.mod').exists()]
        if submods:
            if any(entry.glob('*.go')):
                patterns.append('./' + entry.name)
            for child in sorted(entry.iterdir()):
                if child.is_dir() and not (child / 'go.mod').exists() and not child.name.startswith('.'):
                    patterns.append(f'./{entry.name}/{child.name}/...')
        else:
            patterns.append(f'./{entry.name}/...')
    return patterns


def root_package_split(go=GO, env=None):
    """Split root module packages into shared-DB (serial) and disjoint (parallel) sets."""
    output = subprocess.check_output([go, 'list', *root_package_patterns()], cwd=ROOT, env=env, text=True)
    packages = [line.strip() for line in output.splitlines() if line.strip()]
    shared_set = set(SHARED_DB_PACKAGES)
    shared = [pkg for pkg in packages if pkg in shared_set]
    disjoint = [pkg for pkg in packages if pkg not in shared_set]
    return shared, disjoint


def run_step(cmd, cwd, env):
    proc = subprocess.run(cmd, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    return proc.returncode, proc.stdout


def execute_tasks(tasks, workers):
    """Run independent (label, fn) tasks up to workers concurrency and replay logs in order."""
    if workers <= 1 or len(tasks) <= 1:
        results = [(label, fn()) for label, fn in tasks]
    else:
        with ThreadPoolExecutor(max_workers=min(workers, len(tasks))) as pool:
            futures = [(label, pool.submit(fn)) for label, fn in tasks]
            results = [(label, future.result()) for label, future in futures]
    failed = False
    for _label, (rc, output) in results:
        if output:
            sys.stdout.write(output)
            if not output.endswith('\n'):
                sys.stdout.write('\n')
        sys.stdout.flush()
        if rc != 0:
            failed = True
    return 1 if failed else 0


def selected_modules(env, allowed=CHECK_MODULES):
    raw = env.get('FLINT_MODULES', '').strip()
    if not raw:
        return allowed
    requested = [item.strip() for item in raw.split(',') if item.strip()]
    invalid = [mod for mod in requested if mod not in allowed]
    if not requested or invalid:
        raise SystemExit(f'Invalid FLINT_MODULES entries: {", ".join(invalid or [raw])}')
    wanted = set(requested)
    return tuple(mod for mod in allowed if mod in wanted)


def cmd_vet(env, workers):
    tasks = []
    root_patterns = root_package_patterns()
    for mod in selected_modules(env, CHECK_MODULES):
        cmd = [GO, 'vet', *root_patterns] if mod == '.' else [GO, '-C', mod, 'vet', './...']
        tasks.append((mod, lambda c=cmd: run_step(c, ROOT, env)))
        if mod == '.':
            tagged = [GO, 'vet', '-mod=readonly', '-tags=flintbrowser', *BROWSER_PACKAGES]
            tasks.append(('flintbrowser', lambda: run_step(tagged, ROOT, env)))
    return execute_tasks(tasks, workers)


def cmd_lint(env, workers):
    linter = os.environ.get('GOLANGCI_LINT', 'golangci-lint')
    linter_cmd = str(Path(linter).resolve()) if '/' in linter else linter
    cpus = os.cpu_count() or 1
    config_root = str((ROOT / '.golangci.yml').resolve())
    modules = selected_modules(env, CHECK_MODULES)
    single_conc = max(2, min(8, cpus // 2)) if env.get('FLINT_INNER_WORKERS') else max(4, min(10, cpus - 2))
    sub_conc = max(2, min(4, cpus // 4))
    root_patterns = root_package_patterns()
    tasks = []
    for mod in modules:
        cwd = ROOT if mod == '.' else ROOT / mod
        cmd = [linter_cmd, 'run', '--allow-parallel-runners']
        conc = single_conc if len(modules) == 1 or mod == '.' else sub_conc
        if mod != '.':
            cmd += ['--config', config_root, f'--concurrency={conc}']
        else:
            cmd += [f'--concurrency={conc}']
        if mod in ('.', 'examples/starter'):
            cmd.append('-v')
        cmd.append('--timeout=10m')
        targets = root_patterns if mod == '.' else ['./...']
        tasks.append((mod, lambda c=cmd + targets, d=cwd: run_step(c, d, env)))
        if mod == '.':
            tagged = [*cmd, '--build-tags=flintbrowser', *BROWSER_PACKAGES]
            tasks.append(('flintbrowser', lambda: run_step(tagged, ROOT, env)))
    # Bound concurrent golangci-lint instances to stay well within host RAM.
    return execute_tasks(tasks, min(workers, 2))


def test_results(output, rc):
    """Read real terminal events once. Preserve the full diagnostics on failure."""
    results, log = {}, []
    active = set()
    for line in output.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            log.append(line + '\n')
            continue
        action = event.get('Action')
        pkg, name = event.get('Package'), event.get('Test', '')
        key = pkg, name
        # A package can run the same test repeatedly (for example with -cpu).
        # Pair each run with its own result before accepting another run.
        if action in ('start', 'run'):
            if action == 'start':
                valid = pkg and not name and key not in results
            else:
                valid = name and (pkg, '') in active
            if not valid or key in active:
                rc = 1
                log.append(f'Unexpected Go {action} event for {key}\n')
            active.add(key)
        elif action in ('pass', 'skip', 'fail'):
            previous = results.setdefault(key, action)
            if key not in active or (pkg, '') not in active or previous != action:
                rc = 1
                log.append(f'Unmatched or inconsistent Go {action} event for {key}\n')
            active.discard(key)
        if action in ('output', 'build-output'):
            message = event['Output']
            if rc or (not key[1] and message != 'PASS\n'):
                log.append(message)
            if not key[1] and re.match(r'^ok\s', message) and '(cached)' in message:
                rc = 1
                log.append('Unexpected cached Go result\n')
    if not results or active or 'fail' in results.values():
        rc = 1
        log.append('Incomplete or failed Go test events\n')
    return rc, ''.join(log), results


def sql_matrix():
    """The expected cases are independent of the events produced by either run."""
    matrix = json.loads((ROOT / 'testdata/sql-matrix.json').read_text())
    local, external = set(), {}
    for directory, tests in matrix.items():
        pkg = CORE if directory == '.' else CORE + '/' + directory
        for test, row in tests.items():
            if not test.startswith('Test') or not row['external']:
                raise ValueError(f'Invalid SQL entry: {pkg}/{test}')
            for name in row['local']:
                local.add((pkg, test + '/' + name))
            for name, fixtures in row['external'].items():
                if not isinstance(fixtures, list) or not all(k.startswith('FLINT_TEST_') for k in fixtures):
                    raise ValueError(f'Invalid fixture list: {pkg}/{test}/{name}')
                external[pkg, test + '/' + name if name else test] = fixtures
    if not external or local.intersection(external):
        raise ValueError('Empty or overlapping SQL matrix')
    return local, external


def check_local_cases(results):
    local, external = sql_matrix()
    optional = set(json.loads((ROOT / 'testdata/release/optional.json').read_text())['coverage'])
    skipped = {(pkg, name) for (pkg, name), status in results.items()
               if name and status == 'skip' and (pkg + '/' + name).removeprefix(CORE + '/') not in optional}
    required = local | {(pkg, '') for pkg, _ in external}
    missing = sorted(k for k in required if results.get(k) != 'pass')
    if missing or skipped != external.keys():
        raise ValueError(f'Missing local results: {missing}. Absent external cases: {sorted(external.keys() - skipped)}. '
                         f'Unclassified skips: {sorted(skipped - external.keys())}. Check testdata/sql-matrix.json.')


def cmd_test(env, workers, *, paired=False):
    root_patterns = root_package_patterns()
    results = {}

    def run(module):
        prefix = [GO] if module == '.' else [GO, '-C', module]
        targets = root_patterns if module == '.' else ['./...']
        if paired:
            # Ask Go to apply the actual build constraints. A terminal package
            # event alone doesn't prove that a single test was run there.
            inventory = subprocess.check_output(
                [*prefix, 'list', '-f', '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}', *targets],
                cwd=ROOT, env=env, text=True)
            expected = set(inventory.split())
        flags = ['-json'] if paired else []
        rc, output = run_step([*prefix, 'test', '-count=1', *flags, *targets], ROOT, env)
        if not paired:
            return rc, output
        rc, log, results[module] = test_results(output, rc)
        actual = {pkg for (pkg, name) in results[module] if name and '/' not in name
                  and results[module].get((pkg, '')) == 'pass'}
        if not expected or actual != expected:
            log += (f'{module}: incomplete Go packages: missing {sorted(expected - actual)}, '
                    f'unexpected {sorted(actual - expected)}\n')
            rc = 1
        return rc, log

    rc = execute_tasks([(m, lambda m=m: run(m)) for m in TEST_MODULES], workers)
    if not rc and paired:
        if results.keys() != set(TEST_MODULES):
            raise ValueError('Missing local Go modules')
        cases = {k: v for module in results.values() for k, v in module.items()}
        check_local_cases(cases)
        packages = {pkg for pkg, name in cases if name}
        skipped = sum(bool(name) and status == 'skip' for (_, name), status in cases.items())
        print(f'Checked local Go: {len(results)} modules, {len(packages)} test packages, {skipped} classified skips')
    return rc


def sql_selector(cases):
    # The Go matcher splits alternatives and subtests outside parentheses.
    paths = sorted({name for _, name in cases})
    return '-run=' + '|'.join('/'.join('^' + re.escape(part) + '$' for part in path.split('/'))
                              for path in paths)


def run_sql_cases(prefix, parallel, targets, cases, env):
    batch = {(p, t) for p, t in cases if p in targets}
    cmd = [*prefix, 'test', '-count=1', f'-p={parallel}', '-json', sql_selector(batch), *targets]
    rc, output = run_step(cmd, ROOT, env)
    rc, log, results = test_results(output, rc)
    missing = (batch | {(pkg, '') for pkg in targets}) - results.keys()
    # Go applies one -run expression to every package in this invocation.
    # A coincidentally matching local test in another package is not SQL.
    unexpected = [(pkg, name) for pkg, name in results if name and not any(
        pkg == p and (name == t or name.startswith(t + '/') or t.startswith(name + '/')) for p, t in batch)]
    # Manual DSNs may omit documented optional services. A named case still
    # has to be observed. Only its own missing fixture can justify a skip.
    optional = {k for k in batch if any(not env.get(var) for var in cases[k])}
    failed = [k for k, status in results.items()
              if status != 'pass' and not (status == 'skip' and k in optional)]
    for key in sorted(optional):
        if results.get(key) == 'skip':
            log += f'Optional fixture unavailable: {key[0]}/{key[1]}\n'
    if missing or failed or unexpected:
        log += (f'Incomplete SQL integration run: missing {sorted(missing)}, '
                f'skipped or failed {failed}, unexpected {unexpected}\n')
        rc = 1
    return rc, log


def sql_targets(cases):
    """Partition only the declared external packages by their owning Go module."""
    targets = {}
    for pkg in sorted({p for p, _ in cases}):
        path = pkg.removeprefix(CORE + '/')
        module = next((m for m in TEST_MODULES[1:] if path == m or path.startswith(m + '/')), '.')
        targets.setdefault(module, []).append(pkg)
    return targets


def cmd_test_integration_db(env, workers, *, paired=False):
    cases = sql_matrix()[1] if paired else None
    targets = sql_targets(cases) if paired else {m: ['./...'] for m in TEST_MODULES[1:]}
    if paired:
        root = targets.pop('.', [])
        shared = [p for p in root if p in SHARED_DB_PACKAGES]
        disjoint = [p for p in root if p not in SHARED_DB_PACKAGES]
    elif workers <= 1:
        shared, disjoint = root_package_patterns(), []
    else:
        shared, disjoint = root_package_split(GO, env)

    def run(module, parallel, packages):
        if not packages:
            return 0, ''
        prefix = [GO] if module == '.' else [GO, '-C', module]
        if cases:
            return run_sql_cases(prefix, parallel, packages, cases, env)
        return run_step([*prefix, 'test', '-count=1', f'-p={parallel}', *packages], ROOT, env)

    if workers <= 1:
        tasks = [('.', lambda: run('.', 1, shared + disjoint))]
        tasks.extend((m, lambda m=m: run(m, 1, targets[m])) for m in targets)
        return execute_tasks(tasks, 1)

    pkg_p = min(4, workers)

    def run_shared_chain():
        rc1, out1 = run('.', 1, shared)
        rc2, out2 = run(SHARED_DB_ADAPTER, 1, targets.get(SHARED_DB_ADAPTER))
        return (rc1 or rc2), out1 + out2

    tasks = [('root-shared+authhub', run_shared_chain)]
    if disjoint:
        tasks.append(('root-disjoint', lambda: run('.', pkg_p, disjoint)))
    tasks.extend((m, lambda m=m: run(m, pkg_p, targets[m])) for m in targets if m != SHARED_DB_ADAPTER)
    return execute_tasks(tasks, workers)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('command', choices=('vet', 'lint', 'test', 'test-integration-db',
                                            'test-local-matrix', 'test-sql'))
    args = parser.parse_args()
    env = dict(os.environ)
    if args.command == 'test-local-matrix':
        env = fixture_environment('GO', 'FLINT_TEST_SERIAL', 'FLINT_INNER_WORKERS', 'FLINT_REPORT_DIR')
    ensure_unfiltered(env)
    workers = worker_count(env)
    dispatch = {
        'vet': cmd_vet,
        'lint': cmd_lint,
        'test': cmd_test,
        'test-integration-db': cmd_test_integration_db,
        'test-local-matrix': lambda e, w: cmd_test(e, w, paired=True),
        'test-sql': lambda e, w: cmd_test_integration_db(e, w, paired=True),
    }
    return dispatch[args.command](env, workers)


if __name__ == '__main__':
    raise SystemExit(main())
