#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Replay path lists from two real diffs. Run with uv run --with pyyaml."""
import json
from functools import cache
from pathlib import Path
import re
import subprocess
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]
# git diff --name-only 7a0b646c0b^! and c900eecfa9^!; usable in shallow CI checkouts.
SPECS = ['core/http/react-ui/e2e/' + p for p in ('agents-edit.spec.js', 'ui-quality.spec.js')]
GUEST = 'addons/sandbox/images/guest/python-requirements.txt'
PINS = ['backend/python/' + p for p in (
    'outetts/requirements-cpu.txt', 'outetts/requirements-cublas12.txt',
    'outetts/requirements-cublas13.txt', 'outetts/requirements-hipblas.txt',
    'sglang/requirements-cpu.txt', 'sglang/requirements-cublas12.txt',
    'vllm-omni/requirements-cublas12.txt', 'whisper-medusa/requirements-cpu.txt',
    'whisper-medusa/requirements-cublas12.txt', 'whisper-medusa/requirements.txt')]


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


if __name__ == '__main__':
    unittest.main()
