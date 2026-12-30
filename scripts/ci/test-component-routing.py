#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Replay path lists from two real diffs. Run with uv run --with pyyaml."""
import io
import json
from functools import cache
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]
# Active paths from git diff --name-only 7a0b646c0b^! and c900eecfa9^!; usable in shallow CI checkouts.
SPECS = ['core/http/react-ui/e2e/' + p for p in ('agents-edit.spec.js', 'ui-quality.spec.js')]
GUEST = 'addons/sandbox/images/guest/python-requirements.txt'
PINS = ['backend/python/' + p for p in (
    'sglang/requirements-cpu.txt', 'sglang/requirements-cublas12.txt',
    'vllm-omni/requirements-cublas12.txt', 'transformers/requirements-cpu.txt',
    'transformers/requirements-cublas12.txt', 'transformers/requirements.txt')]


@cache
def workflow(name):
    return yaml.load((ROOT / '.github/workflows' / name).read_text(), Loader=yaml.BaseLoader)


def routes(name, event, files):
    # Only the native path pattern subset used by the workflows under test.
    rules = workflow(name)['on'][event] or {}
    def included(path):
        yes = 'paths' not in rules
        for pattern in rules.get('paths', rules.get('paths-ignore', [])):
            regex = re.escape(pattern.lstrip('!')).replace(r'\*\*', '.*').replace(r'\*', '[^/]*')
            if re.fullmatch(regex, path):
                yes = 'paths' in rules and not pattern.startswith('!')
        return yes
    return any(map(included, files))


class Routing(unittest.TestCase):
    def test_examples(self):
        for event in ('pull_request', 'push'):
            for files, ui, guest in [(SPECS, True, False), (PINS + [GUEST], False, True),
                                     (PINS, False, False), ([GUEST], False, True)]:
                checks = {'tests-ui-e2e.yml': ui, 'tests-ui-unit.yml': ui,
                          'sandbox-images.yml': guest, 'sandbox-tests.yml': guest,
                          'addons-package.yml': guest, 'tests-e2e.yml': False,
                          'tests-e2e-distributed.yml': False, 'addons-tests.yml': False,
                          'build-test.yaml': False,
                          'test.yml': event == 'pull_request' and (ui or guest),
                          'lint.yml': any(p in PINS for p in files),
                          'backend.yml' if event == 'push' else 'backend_pr.yml': True,
                          'test-extra.yml': any(p in PINS for p in files)}
                if event == 'push':
                    checks.update({'master-dev-binary.yml': False, 'tests-aio.yml': False, 'image.yml': False})
                else:
                    checks['image-pr.yml'] = False
                for name, expected in checks.items():
                    with self.subTest(event=event, name=name, first=files[0]):
                        self.assertEqual(routes(name, event, files), expected)

    def test_mixed_and_near_misses(self):
        for event in ('pull_request', 'push'):
            for name in ('tests-e2e.yml', 'addons-tests.yml', 'tests-ui-e2e.yml', 'build-test.yaml'):
                for path in ('core/main.go', 'core/http/react-ui/e2e/setup.js',
                             'addons/sandbox/images/guest/Dockerfile'):
                    self.assertTrue(routes(name, event, SPECS + PINS + [GUEST, path]), (name, path))
            for spec in ('addons-gallery', 'tables-ui', 'library-sources'):
                self.assertTrue(routes('addons-tests.yml', event, [f'core/http/react-ui/e2e/{spec}.spec.js']))

    def test_image_admission(self):
        push = workflow('image.yml')['on']['push']
        self.assertEqual(push['branches'], ['master'])
        # GitHub evaluates the tag list alone on tag pushes, never paths-ignore.
        # The real shell gate's tag short-circuit is exercised in test-image-publication-gate.py.
        self.assertEqual(push['tags'], ['*', '!dev-master'])
        for path in ('Dockerfile', 'core/http/react-ui/e2e/nested/agents-edit.spec.js',
                     'backend/python/sglang/requirements.in', 'backend/python/model/nested/requirements.txt',
                     'addons/sandbox/images/guest/Dockerfile', 'unknown/input', 'docs/guide.txt'):
            with self.subTest(path=path):
                self.assertTrue(routes('image.yml', 'push', SPECS + PINS + [GUEST, path]))

    def test_backend_index_matches_matrix(self):
        # .github/backend-index.json lists every backend the CI builds and the
        # matrices (linux/darwin/windows) it appears in; it must agree with
        # .github/backend-matrix.yml in both directions.
        index = json.loads((ROOT / '.github/backend-index.json').read_text())['backends']
        matrix = yaml.safe_load((ROOT / '.github/backend-matrix.yml').read_text())
        built = {}
        for os_name, key in (('linux', 'include'), ('darwin', 'includeDarwin'), ('windows', 'includeWindows')):
            for leg in matrix.get(key) or []:
                built.setdefault(leg['backend'], set()).add(os_name)
        self.assertEqual(set(index), set(built))
        for name, entry in index.items():
            with self.subTest(backend=name):
                self.assertEqual(set(entry['os']), built[name])
                self.assertTrue((ROOT / entry['path']).is_dir(), entry['path'])

    def test_real_backend_matrix(self):
        matrix = yaml.safe_load((ROOT / '.github/backend-matrix.yml').read_text())
        script = '''import {filterMatrix} from './scripts/lib/backend-filter.mjs';
            import fs from 'node:fs';
            const inputs = JSON.parse(fs.readFileSync(0));
            console.log(JSON.stringify(filterMatrix(inputs).filtered));'''
        legs = json.loads(subprocess.check_output(['node', '--input-type=module', '-e', script],
            cwd=ROOT, text=True, input=json.dumps(dict(includes=matrix['include'],
                includesDarwin=matrix['includeDarwin'], changedFiles=PINS + [GUEST]))))
        affected = {p.split('/')[2] for p in PINS}
        self.assertEqual({leg['backend'] for leg in legs}, affected)
        self.assertEqual({leg['backend'] for leg in legs if leg.get('build-type') == 'cublas'}, affected)

    def test_darwin_and_windows_tar_artifacts_are_disjoint(self):
        matrix = yaml.safe_load((ROOT / '.github/backend-matrix.yml').read_text())
        seen = {}
        for wf_name, matrix_key, build_job, publish_job in (
            ('backend_build_darwin.yml', 'includeDarwin', 'darwin-backend-build', 'darwin-backend-publish'),
            ('backend_build_windows.yml', 'includeWindows', 'windows-backend-build', 'windows-backend-publish'),
        ):
            wf = workflow(wf_name)
            upload_steps = [
                s for s in wf['jobs'][build_job]['steps']
                if s.get('uses', '').startswith('actions/upload-artifact@')
            ]
            download_steps = [
                s for s in wf['jobs'][publish_job]['steps']
                if s.get('uses', '').startswith('actions/download-artifact@')
            ]
            self.assertEqual(len(upload_steps), 1, wf_name)
            self.assertEqual(len(download_steps), 1, wf_name)
            upload_with = upload_steps[0]['with']
            download_with = download_steps[0]['with']
            self.assertEqual(upload_with['name'], download_with['name'], wf_name)
            self.assertEqual(upload_with.get('if-no-files-found'), 'error', wf_name)
            tmpl = upload_with['name']
            for leg in matrix[matrix_key]:
                name = (
                    tmpl
                    .replace('${{ inputs.backend }}', leg['backend'])
                    .replace('${{ inputs.tag-suffix }}', leg['tag-suffix'])
                )
                self.assertNotIn('${{', name, (wf_name, leg['backend']))
                self.assertFalse(name.startswith('digests'), (wf_name, name))
                key = (wf_name, leg['backend'], leg['tag-suffix'])
                self.assertNotIn(name, seen, f'artifact collision on {name!r}: {seen.get(name)} vs {key}')
                seen[name] = key

    def test_publish_platform_verification_rejects_cross_os_tar(self):
        def make_tar(path, os_name, arch, prefix=''):
            cfg_name = 'config.json'
            cfg_bytes = json.dumps({'os': os_name, 'architecture': arch}).encode()
            manifest_bytes = json.dumps([{'Config': prefix + cfg_name}]).encode()
            with tarfile.open(path, 'w') as tf:
                for arcname, payload in (
                    (prefix + 'manifest.json', manifest_bytes),
                    (prefix + cfg_name, cfg_bytes),
                ):
                    info = tarfile.TarInfo(arcname)
                    info.size = len(payload)
                    tf.addfile(info, io.BytesIO(payload))

        cases = (
            (
                'backend_build_windows.yml',
                'windows-backend-publish',
                'windows',
                '-windows-amd64-llama-cpp',
                (('windows', 'amd64', ''), ('windows', 'amd64', './')),
                (('darwin', 'arm64', ''), ('windows', 'arm64', ''), (None, None, '')),
            ),
            (
                'backend_build_darwin.yml',
                'darwin-backend-publish',
                'darwin',
                '-metal-darwin-arm64-llama-cpp',
                (('darwin', 'arm64', ''), ('darwin', 'arm64', './')),
                (('windows', 'amd64', ''), ('darwin', 'amd64', ''), (None, None, '')),
            ),
        )
        for wf_name, publish_job, expected_os, tag_suffix, valid, invalid in cases:
            steps = workflow(wf_name)['jobs'][publish_job]['steps']
            verify_steps = [s for s in steps if s.get('name') == 'Verify image platform']
            self.assertEqual(len(verify_steps), 1, wf_name)
            step = verify_steps[0]
            self.assertEqual(step['env']['EXPECTED_OS'], expected_os, wf_name)
            script = step['run']
            with tempfile.TemporaryDirectory() as tmp:
                tar_path = Path(tmp) / 'llama-cpp.tar'
                env = {
                    **os.environ,
                    'BACKEND': 'llama-cpp',
                    'TAG_SUFFIX': tag_suffix,
                    'EXPECTED_OS': step['env']['EXPECTED_OS'],
                }
                for os_name, arch, prefix in valid:
                    with self.subTest(wf=wf_name, expect='ok', os=os_name, arch=arch, prefix=prefix):
                        make_tar(tar_path, os_name, arch, prefix)
                        res = subprocess.run(['bash', '-e'], input=script, text=True, capture_output=True, env=env, cwd=tmp)
                        self.assertEqual(res.returncode, 0, res.stderr)
                for os_name, arch, prefix in invalid:
                    with self.subTest(wf=wf_name, expect='fail', os=os_name, arch=arch, prefix=prefix):
                        if os_name is None:
                            with tarfile.open(tar_path, 'w'):
                                pass
                        else:
                            make_tar(tar_path, os_name, arch, prefix)
                        res = subprocess.run(['bash', '-e'], input=script, text=True, capture_output=True, env=env, cwd=tmp)
                        self.assertNotEqual(res.returncode, 0, f'expected failure for {os_name}/{arch}: {res.stdout}')


if __name__ == '__main__':
    unittest.main()
