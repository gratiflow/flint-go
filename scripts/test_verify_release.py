"""Offline controls for the consolidated pre-publication evidence."""
import json
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch

import check_all
import verify_release as verify
from release_evidence import Invalid
from release_modules import CORE
from release_policy import PINS, SERIES


class VerificationTests(unittest.TestCase):
    def test_pr_ci_is_one_read_only_unit_job(self):
        workflow = (verify.ROOT / '.github/workflows/fast.yml').read_text()
        triggers = workflow.split('\non:\n')[1].split('\npermissions:')[0].strip()
        self.assertEqual(triggers, 'pull_request:\n    branches: [main]\n  workflow_dispatch:')
        self.assertIn('permissions:\n  contents: read', workflow)
        self.assertIn('group: ci-${{ github.ref }}\n  cancel-in-progress: true', workflow)
        jobs = workflow.split('\njobs:\n')[1]
        self.assertEqual(re.findall(r'^  ([\w-]+):$', jobs, re.M), ['unit'])
        self.assertIn('timeout-minutes: 2', jobs)
        actions = re.findall(r'uses:\s*([^\s]+)', jobs)
        self.assertEqual([a.split('@')[0] for a in actions], ['actions/checkout', 'actions/setup-go'])
        for action in actions:
            self.assertRegex(action, r'^[^@]+@[0-9a-f]{40}$')
        self.assertIn('persist-credentials: false', jobs)
        self.assertIn('go-version-file: go.mod\n          cache: false', jobs)
        self.assertEqual(re.findall(r'\brun:\s*([^\n]+)', jobs), ['make test-ci'])
        for key in ('continue-on-error:', 'matrix:', 'if:', 'secrets.', ': write'):
            self.assertNotIn(key, workflow)

    def test_maintenance_workflows_require_manual_dispatch(self):
        workflows = verify.ROOT / '.github/workflows'
        for name in ('docs', 'context7', 'release-assets'):
            with self.subTest(name=name):
                workflow = (workflows / (name + '.yml')).read_text()
                triggers = workflow.split('\non:\n')[1].split('\npermissions:')[0]
                self.assertEqual(re.findall(r'^  (\S+):', triggers, re.M), ['workflow_dispatch'])
        docs = (workflows / 'docs.yml').read_text()
        self.assertIn("inputs.publish && github.ref == 'refs/heads/main'", docs)
        assets = (workflows / 'release-assets.yml').read_text()
        self.assertIn('RAW_TAG: ${{ inputs.tag }}', assets)
        self.assertLess(assets.index('[[ "$RAW_TAG" =~'), assets.index('uses: actions/checkout@'))
        checkout = assets.split('uses: actions/checkout@')[1].split('uses:')[0]
        self.assertIn('ref: refs/tags/${{ inputs.tag }}', checkout)
        self.assertIn('export FLINT_SDK_VERSION="${RAW_TAG#v}"', assets)

    def test_go_dry_run_cannot_stage_assets_or_run_full_checks(self):
        with patch.dict(verify.os.environ, GOENV='off', GOFLAGS='-n'), \
                patch.object(verify.gate, 'git', side_effect=AssertionError('preview must work without Git')), \
                patch('sys.argv', ['verify_release.py', '--build-only']), patch('verify_release.build_assets') as build:
            for run in (verify.main, lambda: check_all.main(False), lambda: check_all.main(True)):
                with self.assertRaisesRegex(SystemExit, 'GOFLAGS -n'):
                    run()
            build.assert_not_called()

    def test_ambient_node_filters_fail_before_build_or_evidence(self):
        for key in ('NODE_OPTIONS', 'npm_config_node_options'):
            with patch.dict(verify.os.environ, {key: '--test-only'}, clear=True):
                for func, args in ((check_all.main, (False,)), (verify.gate.run_release, (self.root,)),
                                   (verify.verify, ('1.0.0-rc.3', self.root))):
                    with self.subTest(runner=func.__name__, key=key), self.assertRaisesRegex(SystemExit, key):
                        func(*args)
                self.assertFalse(list(self.root.iterdir()))

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)

    def test_single_version(self):
        sdk = PINS['sdk']
        self.assertEqual(verify.version_for({}), sdk + '-rc.1')
        self.assertEqual(verify.version_for({'FLINT_CANDIDATE_RC': '5'}), sdk + '-rc.5')
        self.assertEqual(verify.version_for({'FLINT_RC_REPORT': 'verified'}), sdk)
        for env in ({'FLINT_RC_REPORT': 'proof', 'FLINT_CANDIDATE_RC': '4'},
                    {'VERSION': 'bad'}, {'VERSION': sdk, 'FLINT_CANDIDATE_RC': '4'},
                    {'VERSION': sdk, 'FLINT_SDK_VERSION': sdk + '-rc.4'}):
            self.assertRaises(Invalid, verify.version_for, env)

    def test_candidate_before_build(self):
        sdk = PINS['sdk']
        tags = [SERIES[CORE] + '-rc.1', 'integrations/mcp/' + SERIES[CORE + '/integrations/mcp'] + '-rc.2']
        self.assertEqual(verify.version_for({}, tags), sdk + '-rc.3')
        self.assertEqual(verify.version_for({'VERSION': sdk + '-rc.5'}, tags), sdk + '-rc.5')
        for env in ({'VERSION': sdk + '-rc.1'}, {'FLINT_CANDIDATE_RC': '2'},
                    {'FLINT_SDK_VERSION': sdk + '-rc.2'}):
            with self.subTest(env=env), self.assertRaises(ValueError):
                verify.version_for(env, tags)
        self.assertEqual(verify.version_for({'VERSION': sdk + '-rc.1'}, tags, build_only=True), sdk + '-rc.1')
        self.assertEqual(verify.version_for({'VERSION': sdk}, tags, build_only=True), sdk)
        self.assertEqual(verify.version_for({}, [SERIES[CORE]], build_only=True), sdk + '-rc.1')
        self.assertRaises(ValueError, verify.version_for, {}, [SERIES[CORE]])
        self.assertRaises(Invalid, verify.version_for, {'VERSION': sdk}, tags)
        self.assertRaises(Invalid, verify.version_for, {'VERSION': sdk + '-rc.3', 'FLINT_RC_REPORT': 'proof'}, tags)

    def test_build_refuses_to_clean_existing_data(self):
        marker = self.root / 'keep'
        marker.write_text('data')
        self.assertRaises(Invalid, verify.build_assets, self.root)
        self.assertEqual(marker.read_text(), 'data')

    def test_processor_requires_every_phase_on_this_commit(self):
        media = verify.real_media
        data = dict(flint='commit', processor=dict(version=media.VERSION, commit=media.REVISION,
                    tools=dict(ffmpeg='v', vips='v', vipsthumbnail='v')), simulatedJobStates=False,
                    browser='Chromium', runs=[dict(test=t, protocol=p, passed=media.expected_cases(t)[1:])
                    for t, p in ((media.BROWSER, 'per-attempt proof'), (media.RECOVERY, 'per-attempt proof'),
                                 (media.BROWSER, 'legacy HMAC'))])
        verify.verify_processor(data, 'commit')
        self.assertRaises(Invalid, verify.verify_processor, data, 'new')
        data['runs'][1]['passed'].pop()
        self.assertRaises(Invalid, verify.verify_processor, data, 'commit')

    def test_partial_fetch_requires_matching_tag_and_no_newer_release(self):
        versions = {k: v + '-rc.3' for k, v in SERIES.items()}
        report = dict(base='b', baseTag=None, rehearsalVersions=versions, commit='exact', candidateRC='3', promotion=False)
        for oid, newer in [('exact', False), ('conflict', False), ('exact', True)]:
            labels = versions[CORE] + ('\n' + SERIES[CORE] + '-rc.4' if newer else '')
            with patch.object(verify.gate, 'comparison_for', return_value=('b', None)), \
                    patch.object(verify.gate, 'git', side_effect=[labels, oid]):
                if newer or oid != 'exact':
                    with self.assertRaises((Invalid, ValueError)):
                        verify.verified_tags(report, dict(adapterCommits={}))
                else:
                    verify.verified_tags(report, dict(adapterCommits={}))

    def test_newer_rc_blocks_resuming_an_old_promotion(self):
        report = dict(base='a', baseTag='v1.0.0-rc.3', promotion=True)
        with patch.object(verify.gate, 'comparison_for', return_value=('b', 'v1.0.0-rc.4')):
            self.assertRaisesRegex(Invalid, 'comparison changed', verify.verified_tags, report, {})

    def test_incomplete_steps_and_changed_files_cannot_be_published(self):
        head = dict(commit='a', tree='b', dirty=False)
        report = dict(**head, passed=True, pins=PINS, tag=None, versions=dict(sdk='1'), mode='local')
        for f in verify.FILES:
            (self.root / f).write_text(json.dumps(report))
        path = self.root / 'report.json'
        summary = dict(passed=True, sha256=verify.digests(self.root), commit='a', version='1',
                       steps={key: dict(status='pass') for key in verify.STEPS})
        with patch.object(verify.gate, 'identity', return_value=head):
            for method in ('missing', 'fail', 'changed'):
                case = json.loads(json.dumps(summary))
                if method == 'missing':
                    del case['steps']['docs-check']
                if method == 'fail':
                    case['steps']['assets']['status'] = 'fail'
                if method == 'changed':
                    (self.root / 'real-media.json').write_text('{}')
                verify.gate.write(self.root / 'verify.json', case)
                self.assertRaisesRegex(Invalid, 'Incomplete or modified', verify.verify_bundle, path)


if __name__ == '__main__':
    unittest.main()
