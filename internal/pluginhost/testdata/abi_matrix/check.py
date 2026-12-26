#!/usr/bin/env python3
"""Load each native artifact in a fresh process, without starting the server."""
import argparse
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[3]
EXT = '.dylib' if sys.platform == 'darwin' else '.so'


def run(*args, check=True):
    return subprocess.run(args, cwd=ROOT, check=check, stdout=subprocess.PIPE, text=True, timeout=90)


def main(tmp):
    parser = argparse.ArgumentParser()
    parser.add_argument('--fixtures', action='store_true')
    args = parser.parse_args()
    old, new = tmp / 'old', tmp / 'new'
    run('cc', HERE / 'legacy/old_host.c', '-ldl', '-o', old)
    run('go', 'build', '-o', new, './internal/pluginhost/testdata/abi_matrix')

    def check(files, expected=None, only=False):
        with tempfile.TemporaryDirectory(dir=tmp) as d:
            for i, lib in enumerate(files):
                result = run(old, lib, check=False)
                if only:
                    assert result.returncode == 3, (lib, result)
                else:
                    assert result.returncode == 0 and json.loads(result.stdout)['ok'], (lib, result)
                shutil.copy2(lib, Path(d) / (f'fixture-{i}' + EXT))
            values = [s.split(' ', 1)[1] for s in run(new, d).stdout.splitlines() if s.startswith('REGISTERED ')]
            if expected is None:
                assert len(values) == len(files), (files, values)
            else:
                assert sorted(values) == sorted(expected), (files, values, expected)
    if args.fixtures:
        libs = []
        for flag, result in [('ONLY_LEGACY', ['legacy']), ('DUAL', ['binary']), ('ONLY_BINARY', ['binary']), ('BAD_INIT', []), ('SHORT_TABLE', []), ('REJECT_REGISTRATION', [])]:
            lib = tmp / (flag + EXT)
            run('cc', '-shared', '-fPIC', '-D' + flag, HERE.parent / 'v2_fixture/plugin.c', '-o', lib)
            check([lib], result, flag == 'ONLY_BINARY')
            libs.append(lib)
        check(libs[:2], ['legacy', 'binary'])
        print('PASS: legacy / dual / binary, invalid init / table / registration, mixed instances')

if __name__ == '__main__':
    with tempfile.TemporaryDirectory() as work:
        main(Path(work))
