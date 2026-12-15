#!/usr/bin/env python3
"""Execute the maintained release-target gate without running a deployment.

A release that targets this very host must stay local. The deployment host is
configured with a loopback address (CUAN_VPS_IP=127.0.0.1), which `hostname -I`
never reports because it lists routable interface addresses only. Treating that
as a remote host pushed the payload over sshpass to itself and every release
ended with sshpass exit 5 ("Permission denied") after a successful local build.
"""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('deploy.sh').read_text()
START = 'host_addresses_local() {'
END = 'if [[ "$is_local" == 0 ]]; then\n  export SSHPASS='
GATE = SCRIPT[SCRIPT.index(START):SCRIPT.index(END)]


class ReleaseTargetTest(unittest.TestCase):
    def test_loopback_target_on_the_deployment_host_is_local(self):
        with tempfile.TemporaryDirectory() as temporary:
            releases = Path(temporary, 'releases')
            releases.mkdir()
            for target, live, expected in (
                ('127.0.0.1', '10.0.0.7', 1),      # configured loopback, not in hostname -I
                ('127.0.0.1', '127.0.0.1', 1),     # loopback reported by ip addr
                ('10.0.0.7', '10.0.0.7', 1),       # routable own address
                ('10.0.0.8', '10.0.0.7', 0),       # another host stays remote
                ('127.0.0.10', '127.0.0.1', 0),    # a different loopback is not this host
                ('', '10.0.0.7', 0),               # no configured target stays remote
            ):
                with self.subTest(target=target, live=live):
                    script = '\n'.join((
                        'set -euo pipefail',
                        'hostname() { if [[ "$1" == "-I" || "$1" == "-i" ]]; then printf "%s\\n" "$LIVE_ADDR"; fi; }',
                        # `ip -o -4 addr show` prefixes the interface index, so the
                        # address is the fourth whitespace-separated field.
                        'ip() { if [[ "$*" == *addr* ]]; then'
                        ' printf "2: eth0    inet %s/24 scope global eth0\\n" "$LIVE_ADDR";'
                        ' printf "1: lo    inet %s/8 scope host lo\\n" "$LOOPBACK_ADDR"; fi; }',
                        'force_local=0',
                        'DOJO_TERMAPI_VPS_PASSWORD=placeholder',
                        'DOJO_TERMAPI_VPS_PUBLIC_IP="$TARGET_ADDR"',
                        f'[[ -d "{releases}" ]]',
                        GATE,
                        'printf "%s" "$is_local"',
                    ))
                    env = {key: value for key, value in os.environ.items() if not key.startswith('DOJO_TERMAPI_VPS_')}
                    env.update(TARGET_ADDR=target, LIVE_ADDR=live, LOOPBACK_ADDR='127.0.0.1')
                    result = subprocess.run(['bash', '-c', script], env=env, text=True, capture_output=True, timeout=10)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(result.stdout.strip(), str(expected), result.stderr)


if __name__ == '__main__':
    unittest.main()
