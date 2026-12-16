#!/usr/bin/env python3
"""Prepare PHP 8.4 for a private Cuan verification workspace."""
import argparse
import fcntl
import hashlib
import os
from pathlib import Path
import platform
import subprocess
import sys
import tarfile
import tempfile
import urllib.request

ALPINE = '3.25.0'
REPOSITORY = 'https://dl-cdn.alpinelinux.org/alpine/v3.25'
BOOTSTRAP_SHA256 = '2ca566adec81d9e0002c2a50366c3a139236bfc9b5763165fd02809613bab568'
PACKAGES = (
    'php84', 'php84-ctype', 'php84-curl', 'php84-dom', 'php84-fileinfo', 'php84-iconv',
    'php84-intl', 'php84-mbstring', 'php84-openssl', 'php84-pdo_mysql', 'php84-pdo_sqlite',
    'php84-phar', 'php84-session', 'php84-tokenizer', 'php84-xml', 'php84-xmlwriter', 'php84-zip',
)
LOADER = 'lib/ld-musl-x86_64.so.1'
SMOKE = (
    'if (PHP_VERSION_ID < 80428 || PHP_VERSION_ID >= 80500) exit(1);'
    'foreach (["curl","dom","intl","mbstring","openssl","pdo_mysql","pdo_sqlite","phar","zip"] as $e) '
    'if (!extension_loaded($e)) exit(2);'
    '$db = new PDO("sqlite::memory:"); if ((int) $db->query("SELECT 42")->fetchColumn() !== 42) exit(3);'
)
WRAPPER = '''#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(/usr/bin/dirname -- "$0")/.." && pwd -P)
export PHP_INI_SCAN_DIR="$root/etc/php84/conf.d"
exec "$root/lib/ld-musl-x86_64.so.1" --library-path "$root/lib:$root/usr/lib" \
  "$root/usr/bin/php84" -c "$root/etc/php84/php.ini" -d "extension_dir=$root/usr/lib/php84/modules" "$@"
'''


def unpack_bootstrap(archive, destination):
    if hashlib.file_digest(archive, 'sha256').hexdigest() != BOOTSTRAP_SHA256:
        raise RuntimeError('PHP runtime bootstrap checksum mismatch')
    archive.seek(0)
    with tarfile.open(fileobj=archive, mode='r:gz') as bundle:
        members = []
        for member in bundle:
            name = member.name.removeprefix('./')
            if name == 'sbin/apk' or name.startswith(('lib/', 'usr/lib/', 'etc/apk/keys/')):
                if member.isfile() or member.issym():
                    members.append(member)
        bundle.extractall(destination, members=members, filter='data')


def prepare(cache):
    if sys.platform != 'linux' or platform.machine() != 'x86_64':
        raise RuntimeError('Managed PHP 8.4 requires Linux x86_64')
    if not cache.is_dir() or cache.is_symlink() or cache.resolve() != cache or cache.stat().st_uid != os.getuid():
        raise RuntimeError('Managed PHP runtime requires a private runner cache')
    if cache.stat().st_mode & 0o077:
        raise RuntimeError('Managed PHP runtime cache must have private permissions')
    executable = cache / 'alpine-3.25-php84-v1/bin/php'
    clean_env = {'PATH': '/usr/bin:/bin', 'HOME': str(cache)}
    lock_fd = os.open(cache / 'php84.lock', os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    with os.fdopen(lock_fd, 'w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if executable.exists():
            subprocess.run([executable, '-r', SMOKE], env=clean_env, check=True, timeout=10)
            return executable
        with tempfile.TemporaryDirectory(prefix='php84-', dir=cache) as scratch:
            scratch = Path(scratch)
            bootstrap = scratch / 'apk'
            candidate = scratch / 'runtime'
            bootstrap.mkdir()
            (candidate / 'etc/apk').mkdir(parents=True)
            filename = f'alpine-minirootfs-{ALPINE}-x86_64.tar.gz'
            with urllib.request.urlopen(f'{REPOSITORY}/releases/x86_64/{filename}', timeout=15) as response:
                archive = scratch / filename
                data = response.read(8 * 1024 * 1024 + 1)
                if len(data) > 8 * 1024 * 1024:
                    raise RuntimeError('PHP runtime bootstrap exceeds its size limit')
                archive.write_bytes(data)
            with archive.open('rb') as source:
                unpack_bootstrap(source, bootstrap)
            keys = candidate / 'etc/apk/keys'
            keys.mkdir()
            for key in (bootstrap / 'etc/apk/keys').glob('*.rsa.pub'):
                (keys / key.name).write_bytes(key.read_bytes())
            (keys.parent / 'repositories').write_text(f'{REPOSITORY}/main\n{REPOSITORY}/community\n')
            subprocess.run(
                [bootstrap / LOADER, '--library-path', f'{bootstrap}/lib:{bootstrap}/usr/lib',
                 bootstrap / 'sbin/apk', '--root', candidate, '--scripts=no', '--commit-hooks=no',
                 '--timeout', '10', 'add', '--initdb', '--usermode', *PACKAGES],
                stdout=subprocess.DEVNULL, env=clean_env, check=True, timeout=90,
            )
            (candidate / 'bin').mkdir(exist_ok=True)
            wrapper = candidate / 'bin/php'
            wrapper.write_text(WRAPPER)
            wrapper.chmod(0o700)
            subprocess.run([wrapper, '-r', SMOKE], env=clean_env, check=True, timeout=10)
            candidate.rename(executable.parent.parent)
    return executable


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('cache', type=Path)
    args = parser.parse_args()
    try:
        print(prepare(args.cache))
    except (OSError, RuntimeError, subprocess.SubprocessError, tarfile.TarError) as error:
        parser.exit(1, f'PHP 8.4 preparation failed: {error}\n')
