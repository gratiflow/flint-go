"""Validate release evidence. Never copy arbitrary tool output into a release report."""
from collections import Counter
from datetime import datetime
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess

from check_all import orders_passed, plan
from check_fast import MIN_FULL_UI, full_ui_count
from parallel_browser import REQUIRED, passed_cases
from release_candidate import PATCHES, rehearsal_versions
from release_policy import BASELINE, PINS, shared_dependencies
from release_modules import ADAPTER_DIRS, DEPENDENCIES
from upgrade_client import archive_proof
from upgrade_mcp import RC1

MODULE = 'github.com/gratiflow/flint-go'
CLIENTS = ('react', 'vue')
PACKAGE_BASE = '129df100c5b99f6f42454e97df076b888647cf99'
LEGACY_SSO_BASE = '8b1978c456c7afb114dffb3ab6be4d541a2f57ce'
ARCHIVES = {f'@gratiflow/flint-{client}{suffix}': f'ui/sdk/flint-{client}{suffix}.tgz'
            for client in CLIENTS for suffix in ('', '-components')}
SPEECH_ARCHIVE = {'@gratiflow/flint-speech': 'ui/sdk/flint-speech.tgz'}
PUBLISH_ARCHIVES = {**ARCHIVES, **SPEECH_ARCHIVE}
ENGINES = ('sqlite', 'postgres', 'mysql')
PUBLICATION_CASES = [f'{client}/{auth}/{language}' for client in CLIENTS
                     for auth in ('laravel', 'independent') for language in ('en', 'ru')]
REQUIRED_PACKAGES = sorted(set(ARCHIVES) | {MODULE + '/' + path for path in (
    'api', 'api/cache', 'api/delegation', 'api/jobstore', 'api/keystore', 'api/servicekeys',
    'api/settings', 'apitokens', 'integrations/analytics')})
TOKEN_UPGRADE = 'PASS Starter kept the original Laravel token and revoked it after upgrade'
MODULES = ('.', 'examples/starter', *ADAPTER_DIRS)
CHECK_STAGES = tuple(name for batch in plan(sql=True, video=True) for name in batch)
CONSUMER_STAGE = 'test-consumer-matrix'
CONSUMER_GROUPS = ('test-clean-consumer', 'test-packaged-ui')
# Go uses e.g. v1.0.0-rc.1.0.<timestamp>-<hash> for commits after a pre-release.
VERSION = r'v\d+\.\d+\.\d+(?:-rc\.\d+|-(?:(?:rc\.\d+\.)?0\.)?\d{14}-[a-f0-9]{12})?'
OPTIONAL = json.loads((Path(__file__).resolve().parents[1] / 'testdata/release/optional.json').read_text())


def local_git(*args, text=False):
    """Read only the current checkout, including when rechecking a saved report."""
    env = {k: os.environ[k] for k in ('HOME', 'TMPDIR', 'LANG') if k in os.environ}
    env.update(PATH='/usr/bin:/bin', GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM='1',
               GIT_TERMINAL_PROMPT='0', GIT_ALLOW_PROTOCOL='', GIT_NO_REPLACE_OBJECTS='1',
               GIT_CONFIG_COUNT='1', GIT_CONFIG_KEY_0='core.fsmonitor', GIT_CONFIG_VALUE_0='false')
    return subprocess.check_output(['git', *args], env=env, stderr=subprocess.PIPE, text=text)


class Invalid(Exception):
    """Only pass static diagnostics safe for publication."""


def require(condition, message):
    if not condition:
        raise Invalid(message)


def one(directory, pattern):
    files = list(directory.glob(pattern))
    require(len(files) == 1, 'Missing or ambiguous evidence')
    return json.loads(files[0].read_text())


# Only identifiers from this inventory may enter a retained report. A project
# and test title alone cannot distinguish host login from independent auth.
def browser_case(profile, project, spec, title):
    return dict(profile=profile, project=project, spec=spec, title=title)


def alternatives():
    cases = {}
    for name in sorted(set(OPTIONAL['browser'])):
        client, spec, title = name.split(' ', 2)
        if spec == 'notification-preferences':
            independent = title == 'notification submission recovers same-session CSRF and signs in again after cross-tab logout'
            profile = 'independent' if independent else 'host'
        elif spec == 'appearance':
            # One React test opens both hosts.
            profile, client = 'appearance', 'react'
        elif spec == 'module-composition':
            profile = 'composition'
        else:
            profile = {'accounts': 'guest-mfa', 'admin': 'sdk'}[spec]
            client = 'custom-' + client
        cases[name] = browser_case(profile, client, spec, title)
    return cases


DIRECTORY_CASES = {
    'directory': ('administrator-directory', (
        'guest login preserves its destination across reload and uses one history entry',
        'settings and administrators share one document through sidebar clicks',
        'groups local administrators and roles without making the catalogue public',
        'edits and restores a demo product using the full starter',
        'resource dialogs retain the listing, guard changes and reveal errors across tabs',
    )),
    'admin-tokens': ('administrator-api-tokens', (
        'independent administrators issue a catalog token and revoke it in project settings',
    )),
    'check-browser-MCP_REMOTE': ('mcp-clients', (
        'remote clients receive explicit, replaceable read access under the panel prefix',
        'a client can still be revoked after losing the right to grant access',
        'switching languages relabels the second factor without discarding the selection',
    )),
}


def required_cases():
    cases = [browser_case('diagnostics' if spec == 'feedback' else 'invitations', client, spec, title)
             for client, spec, title in sorted(REQUIRED)]
    cases.extend(browser_case('accounts', client, 'accounts',
                              'independent login, account settings and the public project brand') for client in CLIENTS)
    for profile, (spec, titles) in DIRECTORY_CASES.items():
        cases.extend(browser_case(profile, client, spec, title) for client in CLIENTS for title in titles)
    return cases


# Most stages run both clients once. The named configurations below share
# a stage. SDK consumers launch one Playwright process per custom client.
MARKED_PROFILES = {
    'check-browser-DIRECTORY': ('directory', 'admin-tokens'),
    'check-browser-STANDARD': ('main', 'appearance'),
    'check-browser-REQUIRED': ('diagnostics', 'invitations'),
    'check-browser-NOTIFICATIONS': ('host', 'independent'),
    'check-browser-TRANSLATIONS': ('fallback', 'missing', 'required'),
    'test-clean-consumer': ('composition', 'sdk', 'guest-mfa'),
}


# Each listed configuration runs once per client, with at least this many cases.
CONSUMER_SPECS = {
    'test-clean-consumer': {'action-forms': 5, 'module-composition': 5, 'accounts': 2,
                            'catalog shop true': 2, 'catalog warehouse true': 2, 'catalog shop false': 1},
    'test-packaged-ui': {'batch-edit': 5, 'staff-profiles': 1, 'tree-picker': 1,
                         'gallery': 1, 'custom-pages': 2},
    'composition': {'module-composition': 2},
    'sdk': {'admin': 1},
    'guest-mfa': {'accounts': 1},
}


def profile_inventory():
    """Expected number of runs per project for every Playwright profile."""
    both = dict.fromkeys(CLIENTS, 1)
    inventory = {stage: both for stage in CHECK_STAGES
                 if stage.startswith('check-browser-') and stage not in MARKED_PROFILES
                 and stage != 'check-browser-VIDEO'}
    inventory['accounts'] = inventory.pop('check-browser-ACCOUNTS')
    for profiles in MARKED_PROFILES.values():
        inventory.update(dict.fromkeys(profiles, both))
    inventory['check-browser-TELEMETRY'] = dict.fromkeys(CLIENTS, 4)
    inventory['test-browser-minimal'] = dict.fromkeys((*CLIENTS, 'react-bare', 'vue-bare'), 1)
    for profile, specs in CONSUMER_SPECS.items():
        clients = CLIENTS if profile == 'composition' else ('custom-react', 'custom-vue')
        inventory[profile] = dict.fromkeys(clients, len(specs))
    return inventory


def verify_profiles(data, legacy=False):
    profiles = data.get('profiles')
    inventory = profile_inventory()
    require(isinstance(profiles, dict) and profiles.keys() == inventory.keys(), 'Incomplete browser profiles')
    total = 0
    for name, projects in inventory.items():
        actual = profiles[name]
        require(isinstance(actual, dict) and actual.keys() == projects.keys(), 'Incomplete browser clients ' + name)
        for project, runs in projects.items():
            counts = actual[project]
            require(isinstance(counts, list) and len(counts) == runs
                    and all(type(n) is int and n > 0 for n in counts), 'Incomplete browser runs ' + name)
            if not legacy and name in CONSUMER_SPECS:
                minimum = sorted(CONSUMER_SPECS[name].values())
                require(all(n >= floor for n, floor in zip(sorted(counts), minimum)),
                        'Incomplete consumer counts ' + name)
            total += sum(counts)
    require(total == data['passed'], 'Inconsistent browser totals')


def verify_browser_evidence(data, legacy=False):
    require(isinstance(data, dict) and type(data.get('passed')) is int and data['passed'] >= 411,
            'Missing browser suite')
    verify_profiles(data, legacy)
    require(data.get('required') == required_cases(), 'Incomplete required browser evidence')
    expected = alternatives()
    require(data.get('alternatePasses') == list(expected.values()), 'Missing alternative browser profile')
    named = Counter((case['profile'], case['project']) for case in data['required'] + data['alternatePasses'])
    for (profile, project), count in named.items():
        require(sum(data['profiles'][profile][project]) >= count, 'Insufficient named browser passes')
    names, pairs = data.get('optional'), data.get('alternatives')
    require(isinstance(names, list) and all(isinstance(name, str) for name in names)
            and not (Counter(names) - Counter(OPTIONAL['browser'])) and isinstance(pairs, list)
            and type(data.get('skipped')) is int and len(pairs) == len(names) == data['skipped']
            and data.get('skipReason') == ('Separate browser project or configuration' if names else None)
            and set(data) == {'passed', 'skipped', 'profiles', 'required', 'alternatePasses', 'optional', 'alternatives', 'skipReason'},
            'Incomplete alternative browser evidence')
    verify_skip_profiles(names, pairs, expected)


def skip_pairs(omissions, expected):
    return [dict(skipped=browser_case(source, *name.split(' ', 2)), passed=expected[name])
            for name, source in omissions]


def verify_skip_profiles(names, pairs, expected):
    seen = set()
    for name, pair in zip(names, pairs):
        client, spec, title = name.split(' ', 2)
        sources = {'accounts': ['accounts'], 'appearance': ['appearance'],
                   'notification-preferences': ['main', 'host' if expected[name]['profile'] == 'independent'
                                                else 'independent']}.get(spec, ['main'])
        source = next((p for p in sources if pair == dict(skipped=browser_case(p, client, spec, title),
                                                         passed=expected[name])), None)
        require(source and (name, source) not in seen, 'Wrong or duplicate browser skip profile')
        seen.add((name, source))


def stage_logs(log):
    # The scheduler replays complete logs followed by a single end marker.
    stages, offset = {}, 0
    for match in re.finditer(r'^Stage ([\w-]+) (pass|fail) \d+\.\d+s$', log, re.M):
        name = match[1]
        require(match[2] == 'pass' and name in CHECK_STAGES and name not in stages, 'Failed or duplicate browser stage')
        stages[name] = log[offset:match.start()]
        offset = match.end()
    return stages


def consumer_groups(log):
    """Separate the two UI blocks before counting any browser evidence."""
    clean, packaged = [], {}
    active = None
    for line in log.splitlines(keepends=True):
        if line.startswith('Flint packaged UI '):
            match = re.fullmatch(r'Flint packaged UI (begin|end) (react|vue)', line.rstrip())
            require(match, 'Invalid packaged UI boundary')
            action, client = match.groups()
            if action == 'begin':
                require(active is None and client not in packaged, 'Duplicate packaged UI group')
                active = client
                packaged[client] = []
            else:
                require(active == client, 'Unmatched packaged UI group')
                active = None
        else:
            (clean if active is None else packaged[active]).append(line)
    require(active is None and set(packaged) == set(CLIENTS), 'Missing packaged UI group')
    for client, lines in packaged.items():
        require({project for project, _, _ in passed_cases(''.join(lines))} == {'custom-' + client},
                'Wrong packaged UI client ' + client)
    return {'test-clean-consumer': ''.join(clean),
            'test-packaged-ui': ''.join(line for client in CLIENTS for line in packaged[client])}


def verify_consumer_runs(stage, runs):
    expected = {(profile, client if profile == 'composition' else 'custom-' + client, spec): count
                for profile in (stage, *MARKED_PROFILES.get(stage, ())) for client in CLIENTS
                for spec, count in CONSUMER_SPECS[profile].items()}
    require(runs.keys() == expected.keys(), 'Missing or unexpected specs in ' + stage)
    for key, minimum in expected.items():
        require(runs[key] >= minimum, 'Incomplete consumer runs for ' + '/'.join(key))


def profile_runs(stages):
    passed, skipped, profiles = Counter(), [], {}
    if CONSUMER_STAGE in stages:
        stages = stages.copy()
        stages.update(consumer_groups(stages.pop(CONSUMER_STAGE)))
    for stage, text in stages.items():
        # A marker applies only to the immediately following Playwright run.
        profile = None
        runs = {}
        for block in re.split(r'(?=^Browser profile |^Running \d+ tests? using )', text, flags=re.M):
            if block.startswith('Browser profile '):
                marker = block.splitlines()[0].removeprefix('Browser profile ')
                require(profile is None and marker in MARKED_PROFILES.get(stage, ()), 'Invalid browser profile')
                profile = marker
            elif block.startswith('Running '):
                source = profile or ('accounts' if stage == 'check-browser-ACCOUNTS' else stage)
                profile = None
                successes = passed_cases(block)
                omissions = re.findall(r'^[ \t]*-[ \t]+\d+ \[(react|vue)\] › tests/(.+?)\.spec\.js:\d+:\d+ › (.*)$',
                                       block, re.M)
                summaries = re.findall(r'^[ \t]*(\d+) passed \(', block, re.M)
                skip_counts = re.findall(r'^[ \t]*(\d+) skipped\s*$', block, re.M)
                require(int(block.split()[1]) == len(successes) + len(omissions)
                        and summaries == [str(len(successes))]
                        and skip_counts == ([str(len(omissions))] if omissions else []),
                        'Incomplete browser profile')
                cases = successes + omissions
                require(len(cases) == len(set(cases)), 'Duplicate case within browser run')
                if stage in CONSUMER_GROUPS:
                    projects = {p for p, _, _ in successes}
                    require(not omissions and len({spec for _, spec, _ in successes}) == 1
                            and (projects == set(CLIENTS) if source == 'composition' else len(projects) == 1),
                            'Unexpected browser run in ' + stage)
                    spec = successes[0][1]
                    if spec == 'catalog-package':
                        identities = re.findall(r'^Flint (catalog (?:shop|warehouse) (?:true|false))$', block, re.M)
                        require(len(identities) == 1, 'Missing or duplicate Catalog identity')
                        spec = identities[0]
                        require(any('without hints' in title for _, _, title in successes)
                                == (spec == 'catalog shop false'), 'Wrong Catalog configuration')
                    for project, count in Counter(p for p, _, _ in successes).items():
                        key = source, project, spec
                        require(key not in runs, 'Duplicate browser run in ' + stage)
                        runs[key] = count
                for project, count in Counter(case[0] for case in successes).items():
                    profiles.setdefault(source, {}).setdefault(project, []).append(count)
                passed.update((source, *case) for case in successes)
                skipped.extend((' '.join(case), source) for case in omissions)
        require(profile is None, 'Missing browser profile run')
        if stage in CONSUMER_GROUPS:
            verify_consumer_runs(stage, runs)
    return passed, sorted(skipped), profiles


def browser(log, allow_optional=False):
    def total(pattern):
        return sum(map(int, re.findall(pattern, log, re.M)))
    started = total(r'^Running (\d+) tests? using ')
    passed = total(r'^\s*(\d+) passed \(')
    skipped = total(r'^\s*(\d+) skipped\s*$')
    require(passed and started == passed + skipped, 'Incomplete browser runs')
    result = dict(passed=passed, skipped=skipped, optional=[],
                  skipReason='Separate browser project or configuration' if skipped else None)
    if not allow_optional:
        require(not skipped and not re.search(r'^\s*-\s+\d+ \[', log, re.M), 'Unexpected browser skip')
        return result
    successful, omissions, result['profiles'] = profile_runs(stage_logs(log))
    expected = alternatives()
    require(sum(successful.values()) == passed and all(name in expected for name, _ in omissions),
            'Incomplete browser evidence or unexpected skip')
    result.update(required=required_cases(), alternatePasses=list(expected.values()),
                  optional=[name for name, _ in omissions],
                  alternatives=skip_pairs(omissions, expected))
    for case in result['required'] + result['alternatePasses']:
        key = (case['profile'], case['project'], case['spec'], case['title'])
        require(successful[key] == 1, 'Missing or duplicate browser profile pass')
    verify_browser_evidence(result)
    return result


def section_counts(log):
    # Both clients run the same sections and slug specs on SQLite (SQL dialects
    # are exercised by Go e2etest suites rather than duplicating browser runs).
    header = '=== Flint SQL Matrix Summary (suite: sections) ==='
    require(log.count(header) == 1, 'Missing or duplicate sections summary')
    section = log.partition(header)[2].partition('\n=== Flint SQL Matrix Summary')[0]
    table, _, summary = section.partition('\nResult: ')
    cells_expected = len(CLIENTS)
    unselected = (len(ENGINES) - 1) * len(CLIENTS)
    require(summary.partition('\n')[0].strip() ==
            f'{cells_expected}/{cells_expected} selected cells passed (0 failed, 0 not run, {unselected} unselected).',
            'Incomplete sections summary')
    counts = []
    rows = re.findall(r'^sqlite[ \t]+\|(.+)$', table, re.M)
    require(len(rows) == 1, 'Missing or duplicate sections row')
    cells = rows[0].split('|')
    require(len(cells) == len(CLIENTS), 'Incomplete sections row')
    for cell in cells:
        result = re.fullmatch(r'PASS \(([1-9]\d*)/\1\)', cell.strip())
        require(result and int(result[1]) >= 7, 'Incomplete sections suite')
        counts.append(int(result[1]))
    require(len(set(counts)) == 1, 'Inconsistent sections counts')
    return dict(zip(CLIENTS, counts))


VIDEO_CASES = [target + '/' + client for target in ('products', 'messages', 'sellers') for client in CLIENTS]
ANALYTICS = dict(clients=list(CLIENTS), source='loopback', periods=[7, 30], outboundAfterRestart=0,
                 searchConsole=True, consent=True, revocation=True, liveGoogle='unverified')


def video_restarts(log):
    for test in ('TestVideoRuntimeFlagOnSharedBinary', 'TestVideoAcrossProcessRestart'):
        require('--- PASS: ' + test + ' (' in log, 'Missing video process check')
    for case in VIDEO_CASES:
        require('--- PASS: TestVideoAcrossProcessRestart/' + case + ' (' in log, 'Missing video restart ' + case)
    return VIDEO_CASES


def analytics_restart(log):
    for client in CLIENTS:
        require('--- PASS: TestReportRestart/' + client + ' (' in log
                and client + ': 7 days → 30 days → reload → 7 days, denied access, external requests: 0' in log,
                'Missing offline Analytics browser evidence')
    require(log.count('report restored from SQLite, outbound attempts after restart: 0') == len(CLIENTS),
            'Missing Analytics server evidence')
    for client in CLIENTS:
        require('--- PASS: TestConnectionsBrowser/' + client + ' (' in log and
                client + ': scoped GA4 and Search Console, role revocation, separate consent and reconnection passed' in log,
                'Missing scoped Analytics browser evidence')
    return ANALYTICS


INSPECTOR = {
    'siteSessionDenied': 'a site session and site credentials cannot open the independent panel or inspect SQL',
    'separateSQL': 'inspect page and SQL separately, expand queries by keyboard in both themes',
    'revocation': 'a second user receives metrics only and loses them on history traversal after revocation',
}
MIN_PROFILE_CASES = {'inspector': len(INSPECTOR), 'model-fields': 3, 'wizard': 6}
TELEMETRY = ['off', 'without exporter', 'basic', 'extended']


def panel_extensions(stages):
    for mode, export in (('off', True), ('extended', False), ('basic', True), ('extended', True)):
        require(f'Telemetry mode={mode} export={export} passed in ' in stages.get('check-browser-TELEMETRY', ''),
                'Missing telemetry mode')

    def titles(profile, spec, client):
        return {title for project, name, title in passed_cases(stages.get('check-browser-' + profile, ''))
                if project == client and name == spec}

    results = {name: {} for name in MIN_PROFILE_CASES}
    for client in CLIENTS:
        inspector = titles('INSPECTOR', 'inspector', client)
        require(set(INSPECTOR.values()) <= inspector, f'Missing Inspector tests for {client}')
        fields = titles('MODEL_FIELDS', 'model-fields', client)
        require('Back denies the field map after the owner revokes its grant' in fields,
                f'Missing model field revocation on Back for {client}')
        memory = titles('WIZARD', 'wizard', client)
        drafts = titles('WIZARD_DRAFTS', 'wizard', client)
        require(any(title.startswith('memory-only steps') for title in memory)
                and any(title.startswith('restores one staff draft') for title in drafts),
                'Missing Wizard storage mode')
        results['wizard'][client] = len(memory | drafts)
        results['inspector'][client] = len(inspector)
        results['model-fields'][client] = len(fields)
    return dict(telemetry=TELEMETRY, browser=results, inspector={client: list(INSPECTOR) for client in CLIENTS},
                modelFields={client: ['revocationOnBack'] for client in CLIENTS},
                wizard={client: ['memory', 'drafts'] for client in CLIENTS})


def host_sign_in(log):
    passed = set(re.findall(r'^[ \t]*--- PASS: (\S+) \(', log, re.M))
    for test in ('TestStaffPolicy', 'TestSiteReset', 'TestSiteVerification', 'TestSiteSocialPolicy'):
        require(test in passed, 'Missing first-login evidence ' + test)
    cases = {}
    for mode in ('site', 'independent'):
        cases[mode] = [client + base for client in CLIENTS for base in ('/admin', '/office')]
        for case in cases[mode]:
            test = f'TestSiteSocialBrowser/{mode}/{case}'
            require(test in passed, 'Missing first-login evidence ' + test)
    return dict(staffPolicy=True, passwordReset=True, verification=True, socialPolicy=True, socialBrowser=cases)


def stage_timings(data, *, saved=False):
    """Keep only finite measurements and known targets, never commands or logs."""
    require(isinstance(data, dict), 'Missing check-all timings')
    jobs, elapsed, stages = data.get('jobs'), data.get('seconds'), data.get('stages')
    require(type(jobs) is int and 1 <= jobs <= 8 and type(elapsed) in (int, float)
            and math.isfinite(elapsed) and elapsed > 0, 'Invalid check-all timing')
    inventories = [set(CHECK_STAGES)]
    if saved:
        # Reports already issued with two physical stages retain both timings.
        inventories.append((set(CHECK_STAGES) - {CONSUMER_STAGE}) | set(CONSUMER_GROUPS))
    require(isinstance(stages, dict) and set(stages) in inventories,
            'Incomplete check-all stages')
    safe = {}
    for name, row in stages.items():
        require(isinstance(row, dict), 'Invalid check-all stage')
        start, seconds = row.get('startSeconds'), row.get('seconds')
        require(row.get('status') == 'pass' and all(type(t) in (int, float) and 0 <= t <= elapsed
                for t in (start, seconds)) and start + seconds <= elapsed + 0.02, 'Invalid check-all stage')
        safe[name] = dict(status='pass', startSeconds=start, seconds=seconds)
    return dict(jobs=jobs, seconds=elapsed, stages=safe)


def publication_cases(stages):
    # Go subtests run after Playwright in the accounts stage. A package-level
    # success cannot establish which clients, authentication modes or locales ran.
    log = stages.get('check-browser-ACCOUNTS', '')
    suite = 'TestPublicationSettingsBrowser'
    results = re.findall(r'^[ \t]*--- (PASS|SKIP|FAIL): (' + suite + r'(?:/\S+)?) \(\d+(?:\.\d+)?s\)$', log, re.M)
    names = [suite, *(suite + '/' + case for case in PUBLICATION_CASES)]
    require(Counter(results) == Counter(('PASS', name) for name in names)
            and re.search(r'^ok[ \t]+' + re.escape(MODULE) + r'/api/settings[ \t]+\d+(?:\.\d+)?s$', log, re.M),
            'Incomplete publication browser evidence')
    return PUBLICATION_CASES


def verify_full_browser(result):
    require(isinstance(result, dict) and type(result.get('uiPassed')) is int and result['uiPassed'] >= MIN_FULL_UI,
            'Incomplete UI suite')
    timings = result.get('timings')
    stages = timings.get('stages') if isinstance(timings, dict) else None
    legacy = isinstance(stages, dict) and all(name in stages for name in CONSUMER_GROUPS) and CONSUMER_STAGE not in stages
    verify_browser_evidence(result.get('browser'), legacy)
    require(result.get('publications') == PUBLICATION_CASES, 'Incomplete publication browser evidence')
    require(result.get('orders') == list(CLIENTS), 'Incomplete TestOrders browser evidence')
    require(result.get('videoRestarts') == VIDEO_CASES and result.get('analytics') == ANALYTICS
            and type(result['analytics']['outboundAfterRestart']) is int
            and all(result['analytics'][k] is True for k in ('searchConsole', 'consent', 'revocation')),
            'Incomplete video or Analytics browser evidence')
    require(all(type(result.get(k)) is int and result[k] == len(CLIENTS) for k in ('sections', 'actionForms'))
            and result.get('actionFormClients') == list(CLIENTS), 'Incomplete client browser evidence')
    verify_panel_profiles(result['browser']['profiles'], result.get('extensions'), result.get('sectionPasses'))


def verify_panel_profiles(profiles, extensions, section_passes):
    """Cross-check named cases and per-client counts for the shared browser stages."""
    common = sum(sum(counts) for name, clients in profiles.items() if name not in CONSUMER_SPECS
                 for counts in clients.values())
    require(common >= 453, 'Incomplete common browser suite')
    # RC.5 main runs 89 cases per client with five configuration-specific skips.
    require(all(profiles['main'][client][0] >= 84 for client in CLIENTS), 'Incomplete main browser profile')
    require(isinstance(extensions, dict) and extensions.get('telemetry') == TELEMETRY
            and extensions.get('inspector') == {client: list(INSPECTOR) for client in CLIENTS}
            and extensions.get('modelFields') == {client: ['revocationOnBack'] for client in CLIENTS}
            and extensions.get('wizard') == {client: ['memory', 'drafts'] for client in CLIENTS},
            'Incomplete browser profiles')
    sections = {client: profiles['check-browser-SECTIONS'][client][0] for client in CLIENTS}
    require(len(set(sections.values())) == 1 and min(sections.values()) >= 7
            and section_passes == sections, 'Inconsistent browser sections counts')
    counts = extensions.get('browser')
    require(isinstance(counts, dict) and counts.keys() == MIN_PROFILE_CASES.keys(), 'Missing browser profiles')
    for profile, minimum in MIN_PROFILE_CASES.items():
        cases = counts[profile]
        require(isinstance(cases, dict) and set(cases) == set(CLIENTS)
                and all(type(n) is int and n >= minimum for n in cases.values()), 'Incomplete browser profile')
        stages = ('WIZARD', 'WIZARD_DRAFTS') if profile == 'wizard' else (profile.upper().replace('-', '_'),)
        for client in CLIENTS:
            total = sum(profiles['check-browser-' + stage][client][0] for stage in stages)
            require(cases[client] == total, 'Inconsistent browser profile counts')


def verify_matrix(result):
    verify_full_browser(result)
    require(result.get('modules') == list(MODULES), 'Missing Go modules')
    require(stage_timings(result.get('timings'), saved=True) == result['timings'], 'Unexpected check-all timings')


def full(log, timings):
    stages = stage_logs(log)
    require(stages.keys() == set(CHECK_STAGES), 'Missing check-all stage log')
    require(orders_passed(stages.get('test-orders', '')) and orders_passed(log),
            'Missing or duplicate TestOrders client results')
    ui = full_ui_count(log)
    for module in MODULES:
        package = MODULE if module == '.' else MODULE + '/' + module
        require(re.search(r'^ok\s+' + re.escape(package) + r'\s', log, re.M), 'Missing Go module')
    require(re.search(r'^ok\s+example\.test/flint-upload-consumer\s', log, re.M), 'Missing clean consumer')
    consumer = consumer_groups(stages[CONSUMER_STAGE])['test-clean-consumer']
    actions = passed_cases(consumer)
    for client in CLIENTS:
        require(client + ': standalone DataGrid passed' in log, 'Missing DataGrid')
        require(f'Testing packaged {client} action-forms on sqlite' in consumer
                and any(p == 'custom-' + client and spec == 'action-forms' for p, spec, _ in actions),
                'Missing action forms')
    sections = section_counts(stages.get('check-browser-SECTIONS', ''))
    result = dict(uiPassed=ui, browser=browser(log, True), modules=list(MODULES), orders=list(CLIENTS),
                  timings=stage_timings(timings), publications=publication_cases(stages),
                  sections=len(sections), sectionPasses=sections, actionForms=len(CLIENTS),
                  actionFormClients=list(CLIENTS), videoRestarts=video_restarts(stages.get('check-browser-VIDEO', '')),
                  analytics=analytics_restart(stages.get('test-analytics', '')), extensions=panel_extensions(stages))
    verify_matrix(result)
    return result


def coverage(profile, data, commit):
    modules = data['modules']
    require(data['mode'] == profile and data['commit'] == commit and data['dirty'] is False,
            'Coverage measured on wrong tree')
    extended = profile == 'all'
    require(set(modules) == (set(MODULES) if extended else {'.'}) and data['redisFanout'] is extended,
            'Incomplete coverage profile')
    skipped = []
    for summary in modules.values():
        require(summary['passedTopLevel'] > 0, 'Empty Go suite')
        for entry in summary['skipped']:
            name = entry['test'].removeprefix(MODULE + '/')
            sql = re.fullmatch(r'(?:e2etest/)?Test\w+/(?:SQLITE_)?(?:postgres(?:ql)?|mysql)', name, re.I)
            require(name in OPTIONAL['coverage'] or (not extended and sql), 'Unexpected Go skip')
            skipped.append(name)
    stats = data['statements']
    require(stats['meetsTarget'] is True and stats['total'] > 0 and
            stats['covered'] * 100 >= stats['total'] * (92 if extended else 85), 'Insufficient coverage')
    return dict(covered=stats['covered'], total=stats['total'], skipped=sorted(skipped),
                skipReason='Opt-in fixtures/profiling' if extended else 'SQLite profile, no external services',
                redisFanout=extended)


def upgrades(data, report):
    require(data['from'] == report['base'] and data['to'] == report['commit'], 'Wrong upgrade revisions')
    seen = set()
    cells = []
    for row in data['cells']:
        key = row['engine'], row['client']
        require(key not in seen and row['status'] == 'pass' and
                all(row[k] is True for k in ('browser', 'worker', 'redelivery', 'revoked', 'restore')),
                'Incomplete or duplicate upgrade cell')
        sso = dict(source='legacy' if data['from'] == LEGACY_SSO_BASE else 'providers', target='providers', restored=True)
        require(row.get('sso') == sso, 'Missing SSO migration or recovery')
        optional = dict(source='first-schema', reports=True, drafts=True, disabled=True, restored=True)
        require(row.get('optional') == optional, 'Missing report, draft or disable and restore case')
        extras = {}
        if data['from'] == RC1:
            mcp = dict(personalKey=True, remoteGrant=True, lifetimeDays=30, pendingReplay=True,
                       restored=True, externalProvider=False)
            require(row.get('mcp') == mcp and all(type(row['mcp'][k]) is type(v) for k, v in mcp.items()),
                    'Incomplete RC1 MCP upgrade or recovery')
            extras['mcp'] = mcp
        seen.add(key)
        stamp = datetime.fromisoformat(row['snapshotAt'].replace('Z', '+00:00'))
        seconds = row['restoreSeconds']
        require(stamp.utcoffset() is not None and
                stamp.utcoffset().total_seconds() == 0 and math.isfinite(seconds) and seconds >= 0,
                'Invalid restore time')
        cells.append(dict(engine=key[0], client=key[1], snapshotAt=stamp.isoformat(), restoreSeconds=seconds,
                          status='pass', browser=True, worker=True, redelivery=True, revoked=True, restore=True,
                          sso=sso, optional=optional, **extras))
    require(seen == {(e, c) for e in ENGINES for c in CLIENTS}, 'Missing upgrade cell')
    return {'from': data['from'], 'to': data['to'], 'cells': cells}


def verify_upgrade_paths(result, report):
    sources = report.get('upgradeSources')
    paths = result.get('paths')
    require(sources and isinstance(paths, list) and len(paths) == len(sources), 'Incomplete upgrade paths')
    for path, source in zip(paths, sources):
        upgrades(path, dict(report, base=source['commit']))


def sdk_archives(data, report, installing, log=None, historical=False):
    if historical:
        require(report.get('versions', {}).get('sdk'), 'Missing historical SDK version')
    baseline = report['base'] if report['baseTag'] else PACKAGE_BASE
    require(data.get('packageBase') == report['packageBase'] == baseline, 'Wrong SDK comparison base')
    archives = data.get('archives', {})
    require(set(archives) == set(ARCHIVES), 'Missing SDK archive')
    checked = {}
    same_ui = None
    for name, path in ARCHIVES.items():
        item = archives[name]
        proof = {}
        reused = False
        for stage, revision in (('before', baseline), ('after', report['commit'])):
            entry = item.get(stage, {})
            if stage == 'after' and not historical and Path(path).is_file():
                contents = Path(path).read_bytes()
            else:
                try:
                    contents = local_git('show', revision + ':' + path)
                except subprocess.CalledProcessError as error:
                    if not historical and stage != 'before':
                        raise Invalid('Missing SDK archive at ' + stage) from error
                    contents = None
                    if stage == 'before':
                        # An untracked baseline with identical UI reuses the candidate
                        # archive. During promotion only the saved RC is authoritative.
                        if same_ui is None:
                            try:
                                trees = [local_git('rev-parse', '--verify', ref + ':ui', text=True).strip()
                                         for ref in (baseline, report['commit'])]
                            except subprocess.CalledProcessError as ui_error:
                                raise Invalid('Missing SDK archive at ' + stage) from ui_error
                            same_ui = trees[0] == trees[1]
                        reused = same_ui
                        if reused and not historical and Path(path).is_file():
                            contents = Path(path).read_bytes()
                    if contents is None:
                        require(entry.get('version') and re.fullmatch('[0-9a-f]{64}', entry.get('sha256', '')),
                                'Incorrect SDK proof ' + name + ' ' + stage)
                        expected = dict(version=entry['version'], sha256=entry['sha256'])
                        if installing:
                            require(re.fullmatch(r'sha512-[A-Za-z0-9+/=]+', entry.get('integrity', '')),
                                    'Incorrect SDK proof ' + name + ' ' + stage)
                            require(isinstance(entry.get('installedFiles'), int) and entry['installedFiles'] > 0,
                                    'Incorrect SDK proof ' + name + ' ' + stage)
                            require(re.fullmatch('[0-9a-f]{64}', entry.get('installedSHA256', '')),
                                    'Incorrect SDK proof ' + name + ' ' + stage)
                            expected.update(integrity=entry['integrity'], installedFiles=entry['installedFiles'],
                                            installedSHA256=entry['installedSHA256'])
            if contents is not None:
                expected = archive_proof(contents, name)
            if stage == 'after' or reused:
                require(expected['sha256'] == report['artifacts'][path], 'Changed SDK archive')
                if 'sdk' in report.get('versions', {}):
                    require(expected['version'] == report['versions']['sdk'], 'Incorrect SDK proof ' + name + ' ' + stage)
            if not installing:
                expected = {key: expected[key] for key in ('sha256', 'version')}
            require(all(entry.get(k) == v for k, v in expected.items()), 'Incorrect SDK proof ' + name + ' ' + stage)
            if installing:
                for field in ('sourceSHA256', 'lockSHA256'):
                    require(re.fullmatch('[0-9a-f]{64}', entry.get(field, '')), 'Missing host hashes')
                    expected[field] = entry[field]
                # The live run must show the browser marker. A retained RC
                # stores that verdict next to the verified installation hashes.
                marker = f'PASS archive {name} {stage} npm ci, typecheck, build, form, row action, 320px'
                passed = entry.get('browser') is True if log is None else marker in log
                require(passed, 'Missing browser proof for ' + name)
                expected['browser'] = True
            proof[stage] = expected
        if installing:
            before, after = proof['before'], proof['after']
            if reused:
                require(all(before[k] == after[k] for k in ('integrity', 'installedFiles', 'installedSHA256')),
                        'Changed installation of reused SDK archive')
            require(before['sourceSHA256'] == after['sourceSHA256'], 'Changed host sources')
            require(before['sha256'] == after['sha256'] or before['lockSHA256'] != after['lockSHA256'],
                    'Unchanged SDK lock')
        else:
            require(item.get('status') in ('compatible', 'additive'), 'Incompatible SDK archive')
            proof['status'] = item['status']
        checked[name] = proof
    return dict(packageBase=baseline, archives=checked)


def verify_api_result(name, result):
    if name == 'test-api-consumers':
        require(result.get('starterTokenUpgrade') is True, 'Missing Starter token upgrade')
        require(result.get('grid') == ['react', 'vue', 'layout.columns', 'narrowMode'], 'Incomplete previous clients')
        suite = result.get('browser')
        require(isinstance(suite, dict) and type(suite.get('passed')) is int and suite['passed'] >= 10
                and suite == dict(passed=suite['passed'], skipped=0, optional=[], skipReason=None)
                and type(suite['skipped']) is int, 'Incomplete previous Catalog tests')
    else:
        require(result.get('requiredPackages') == REQUIRED_PACKAGES
                and type(result.get('packages')) is int and result['packages'] >= 19
                and result.get('compatibility') in ('compatible', 'additive'), 'Missing public API')


def api(name, log, data, report):
    require(data['head'] == report['commit'] and data['base'] == report['base'] and data['dirty'] is False
            and data['status'] in ('compatible', 'additive'), 'Incompatible or stale API evidence')
    sdk = sdk_archives(data, report, name == 'test-api-consumers', log)
    if name == 'test-api-consumers':
        require(data['catalogBase'] == report['base'], 'Incorrect Catalog baseline')
        require(log.splitlines().count(TOKEN_UPGRADE) == 1, 'Missing or duplicate Starter token upgrade')
        result = dict(grid=data.get('grid'), browser=browser(log), starterTokenUpgrade=True, **sdk)
    else:
        packages = data.get('packages')
        require(isinstance(packages, dict) and all(isinstance(p, dict) and p.get('status') in ('compatible', 'additive')
                                                   for p in packages.values()), 'Missing public API')
        result = dict(packages=len(packages), requiredPackages=sorted(packages.keys() & set(REQUIRED_PACKAGES)),
                      compatibility=data['status'], **sdk)
    verify_api_result(name, result)
    return result


def integration_set(data, report, rehearsal=False):
    require(data['mode'] == report['mode'] and data['commit'] == report['commit'] and data['status'] == 'pass'
            and data['rehearsal'] is rehearsal, 'Invalid integration run')
    published = report['mode'] == 'published'
    checks = data['checks']
    require(len(checks) == 4 and sorted(row['criteria'] for row in checks) == [[f'B2.{n}'] for n in range(1, 5)],
            'Missing integration case')
    rows = {row['criteria'][0]: row for row in checks}
    install = rows['B2.1']
    require(install['published'] is published and install['status'] == ('pass' if published else 'unverified')
            and (published or install.get('reason')), 'Incorrect installation status')
    require(all(rows[key]['status'] == 'pass' for key in ('B2.2', 'B2.3', 'B2.4'))
            and rows['B2.3']['processor'] == rows['B2.4']['issuer'] == 'loopback', 'Missing functional checks')
    versions, consumers = data['versions'], data['consumers']
    commits = data['adapterCommits']
    if published:
        require(versions[MODULE] == report['tag'] and commits == report['adapterCommits'],
                'Incorrect published source')
        for key, value in report['requestedAdapters'].items():
            module = MODULE + '/integrations/' + key.split('_')[1].lower()
            require(versions[module] == value, 'Wrong published adapter')
    elif rehearsal:
        promotion = report.get('promotion') is True
        selected = report.get('candidateRC')
        if not promotion and selected is None:
            selected = versions.get(MODULE)
        try:
            expected_versions = rehearsal_versions([], selected, promotion=promotion)
        except ValueError as error:
            raise Invalid('Invalid rehearsal channel or version') from error
        require(versions == report['rehearsalVersions'] == expected_versions, 'Unexpected rehearsal version set')
    else:
        require(set(commits.values()) == {report['commit']}, 'Local adapter does not match checkout')
    expected = {MODULE} | {MODULE + '/' + path for path in MODULES[2:]}
    require(set(commits) == expected - {MODULE} and all(re.fullmatch(r'[0-9a-f]{40}', v) for v in commits.values()),
            'Missing adapter commits')
    require(set(versions) == expected and consumers['joint'] == consumers['starter'] == versions
            and consumers['core'] == {MODULE: versions[MODULE]}, 'Unexpected selected versions')
    sums = data['sums']
    require(set(sums) == expected and all(set(pair) == {'Sum', 'GoModSum'} and
            all(re.fullmatch(r'h1:[A-Za-z0-9+/]{43}=', v) for v in pair.values()) for pair in sums.values()),
            'Missing module checksums')
    selected = {}
    for path in MODULES[2:]:
        name = path.split('/')[-1]
        selected[name] = consumers[name]
        module = MODULE + '/' + path
        required = {module} | DEPENDENCIES[module]
        require(set(selected[name]) == required and selected[name][module] == versions[module],
                'Incomplete standalone installation')
    for dependencies in [versions, *selected.values()]:
        for path, version in dependencies.items():
            require(re.fullmatch(VERSION, version) and
                    (not (published or rehearsal) or versions[path] == version), 'Incorrect dependency pin')
    profiles = {name: shared_dependencies(consumers[name]) for name in ('core', 'joint', 'starter', *selected)}
    require(data.get('dependencies') == profiles, 'Missing or incorrect resolved dependency versions')
    return dict(versions=versions, standalone=selected, joint=True, starter=True, adapterCommits=commits, sums=sums,
                dependencies=profiles,
                published=published, installationStatus=install['status'], processor=rows['B2.3']['processor'],
                issuer=rows['B2.4']['issuer'])


def integrations(data, report):
    result = integration_set(data, report)
    if report['mode'] == 'local':
        require('candidate' in data, 'Missing local RC rehearsal')
        result['candidate'] = integration_set(data['candidate'], report, rehearsal=True)
    return result


def verify_patches(work, hashes):
    directory = work / 'candidate'
    require(isinstance(hashes, dict) and set(hashes) == set(PATCHES)
            and directory.is_dir() and not directory.is_symlink(), 'Missing rehearsal patches')
    for name in PATCHES:
        path = directory / name
        require(path.is_file() and not path.is_symlink()
                and hashlib.sha256(path.read_bytes()).hexdigest() == hashes[name], 'Invalid rehearsal patch')
    return hashes


def validate(name, log, work, report):
    log = re.sub(r'\x1b\[[0-9;]*m', '', log)
    if name == 'check-all':
        return full(log, one(work, 'check-all-timings.json'))
    if name.startswith('coverage-'):
        return coverage(name[9:], one(work, 'flint-coverage-*/summary.json'), report['commit'])
    if name in ('check-api', 'test-api-consumers'):
        return api(name, log, one(work, 'flint-api-*/report.json'), report)
    if name == 'test-upgrade-matrix':
        return upgrades(one(work, 'upgrade-matrix.json'), report)
    if name == 'test-integrations':
        data = one(work, 'integrations.json')
        result = integrations(data, report)
        if report['mode'] == 'local':
            result['candidate']['patches'] = verify_patches(work, data['candidate'].get('patches'))
        return result
    if name == 'test-import-restart':
        for mode in ('before_commit', 'after_commit'):
            require('--- PASS: TestBackgroundImportWorkerRestart/' + mode + ' (' in log, 'Missing restart')
        return dict(beforeCommit=True, afterCommit=True)
    if name == 'test-first-login':
        version = re.search(r'^' + re.escape(MODULE) + ' (' + VERSION + ')$', log, re.M)
        require(version and 'Installing ' + report['commit'] + ' with an empty GOMODCACHE' in log and
                ('go.laravel.com ' + PINS['laravel']) in log.splitlines() and
                ('laravel/go ' + PINS['template']['commit'] + ' go ') in log and
                ('go version ' + PINS['go'] + ' ') in log and 'all modules verified' in log, 'Unverified installation')
        require(report['mode'] == 'local' or version[1] == report['tag'], 'Wrong published version')
        for client in CLIENTS:
            for path in ('independent /admin', 'independent /office', 'posts /office',
                         'host /admin', 'host-posts /office', 'removed /office', 'analytics /office',
                         'access /admin', 'access /office'):
                require(f'PASS {path} {client}' in log, 'Missing first-login case')
        for proof in ('PASS two interactive account creations', 'PASS four ineligible targets rejected',
                      'PASS generated resource denies unassigned staff', '--- PASS: TestPublishPost ('):
            require(proof in log, 'Missing installation evidence ' + proof)
        result = dict(version=version[1], emptyCache=True, clients=CLIENTS, posts=True,
                      hostPosts=True, removal=True, generatedPolicy=True, analytics=True, hostSignIn=host_sign_in(log))
        if report['mode'] == 'local':
            lines = log.splitlines()
            for client in CLIENTS:
                for case in ('documented SDK build', 'sdk-host /office', 'sdk-independent /office', 'sdk-independent /'):
                    require(lines.count(f'PASS {case} {client}') == 1, 'Missing or duplicate SDK consumer case')
            result['sdkConsumer'] = dict(host=CLIENTS, independent=CLIENTS, root=CLIENTS)
        return result
    if name == 'test-sso':
        require(log.count('--- PASS: TestAuthHubBrowser (') == 2 and all(
            len(re.findall(r'✓\s+\d+ \[' + client + r'\] › sso\.spec\.js:', log)) >= 3 for client in CLIENTS),
            'Missing SSO cases')
        for scenario, test in (('links', 'TestSSOProvidersBrowser'), ('outage', 'TestSSOAvailabilityBrowser')):
            require(log.count(f'--- PASS: {test} (') == 2 and all(
                f'PASS multi-provider SSO /office {client} @{scenario}' in log and
                len(re.findall(r'✓\s+\d+ \[' + client + r'\] › providers\.spec\.js:', log)) == 2 for client in CLIENTS),
                'Missing multi-provider SSO case: ' + scenario)
        return dict(clients=CLIENTS, casesPerClient=5, providers=['AuthHub', 'OIDC'], base='/office', outages=True)
    if name == 'test-generated-components':
        require('--- PASS: TestGeneratedComponentsWithBundledSDK (' in log, 'Missing bundled SDK typecheck')
        require('--- PASS: TestGeneratedComponentPolicies (' in log and
                all('--- PASS: TestComponentPolicies/' + c in log for c in CLIENTS)
                and log.count('typecheck:extensions] passed') >= 2, 'Missing extension build')
        return dict(clients=CLIENTS, typechecked=True, bundledSDK=True)
    if name == 'test-client-compatibility':
        for client in CLIENTS:
            for dist in ('previous', 'rebuilt'):
                for slug in (False, True):
                    expected = 'rejected at registration' if dist == 'previous' and slug else 'strict doctor, browser checks:'
                    require(f'PASS {client} {dist} slug={slug} {expected}' in log, 'Missing client compatibility case')
        return dict(cases=8, expectedRefusals=2)
    raise Invalid('No evidence validator')
