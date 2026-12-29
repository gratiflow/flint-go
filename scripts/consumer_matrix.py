"""Run both browser groups against one freshly installed consumer."""
import os
from pathlib import Path
import subprocess
import sys

from release_evidence import Invalid, consumer_groups, profile_runs


def main():
    env = dict(os.environ, FLINT_CONSUMER_INCLUDE_UI_FEATURES='1', FORCE_COLOR='0', PLAYWRIGHT_FORCE_TTY='0')
    env.pop('NO_COLOR', None)
    starter = Path(__file__).resolve().parents[1] / 'examples/starter'
    result = subprocess.run(['sh', 'web/test-clean-consumer.sh'], cwd=starter, env=env,
                            text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    print(result.stdout, end='', flush=True)
    try:
        groups = consumer_groups(result.stdout)
    except Invalid as error:
        print(error, file=sys.stderr)
        return 1
    failed = result.returncode != 0
    for name, log in groups.items():
        try:
            passed, _, _ = profile_runs({name: log})
        except Invalid as error:
            print(name, 'failed', error, file=sys.stderr)
            failed = True
        else:
            print(name, sum(passed.values()), 'browser cases passed')
    return int(failed)


if __name__ == '__main__':
    raise SystemExit(main())
