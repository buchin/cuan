#!/usr/bin/env python3
"""Prune the native release Go cache under the shared Go build gate."""
import argparse
import fcntl
import json
import os
from pathlib import Path
import stat
import subprocess

GIB = 1 << 30


def directory(path):
    try:
        return path.is_dir() and not path.is_symlink() and path.resolve() == path.absolute()
    except (OSError, RuntimeError):
        return False


def available(path):
    filesystem = os.statvfs(path)
    return filesystem.f_bavail * filesystem.f_frsize


def referenced(root, proc=Path('/proc')):
    """Protect direct Go processes that predate the cooperative build gate."""
    prefix = str(root).encode()
    for process in proc.glob('[0-9]*'):
        if process.name == str(os.getpid()):
            continue
        try:
            for name in ('environ', 'cmdline'):
                for entry in (process / name).read_bytes().split(b'\0'):
                    value = entry.split(b'=', 1)[-1]
                    if value == prefix or value.startswith(prefix + b'/'):
                        return True
            for link in [process / 'cwd', process / 'exe', *(process / 'fd').iterdir()]:
                try:
                    target = os.readlink(link)
                    if target == str(root) or target.startswith(str(root) + '/'):
                        return True
                except FileNotFoundError:
                    pass
        except (FileNotFoundError, ProcessLookupError):
            continue
        except OSError:
            return True
    return False


def clean(cache, identity):
    credentials = {}
    if os.geteuid() == 0 and identity.st_uid != 0:
        credentials = dict(user=identity.st_uid, group=identity.st_gid, extra_groups=[])
    subprocess.run(['/usr/bin/go', 'clean', '-cache'], cwd='/',
                   env={'PATH': os.defpath, 'GOCACHE': str(cache),
                        'GOENV': 'off', 'GOTOOLCHAIN': 'local'},
                   capture_output=True, timeout=120, check=True, **credentials)


def prune(cache, gate, *, apply=False, free=available, in_use=referenced, cleaner=clean):
    result = dict(pressure=False, eligible=0, removed=0, busy=0)
    if not directory(cache) or not directory(gate.parent):
        return result
    marker = cache / 'README'
    if marker.is_symlink() or not marker.is_file() or marker.stat().st_size > 4096:
        return result
    if not marker.read_text(errors='replace').startswith(
            'This directory holds cached build artifacts from the Go build system.'):
        return result
    if free(cache) >= 3 * GIB:
        return result
    result['pressure'] = True
    if cache.stat().st_dev != gate.parent.stat().st_dev:
        return result
    try:
        descriptor = os.open(gate, os.O_RDWR | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC)
    except OSError:
        result['busy'] = 1
        return result
    with os.fdopen(descriptor, 'r+b') as lease:
        gate_info = os.fstat(lease.fileno())
        gate_dir_info = gate.parent.stat()
        if (not stat.S_ISREG(gate_info.st_mode) or gate_info.st_nlink != 1 or
                gate_info.st_uid != gate_dir_info.st_uid):
            return result
        try:
            fcntl.flock(lease.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            result['busy'] = 1
            return result
        if in_use(cache):
            result['busy'] = 1
            return result
        if free(cache) >= 3 * GIB:
            return result
        identity = cache.stat()
        result['eligible'] = 1
        if apply:
            cleaner(cache, identity)
            result['removed'] = 1
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cache', required=True, type=Path)
    parser.add_argument('--gate', required=True, type=Path)
    parser.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    try:
        print(json.dumps(prune(args.cache.absolute(), args.gate.absolute(), apply=args.apply)))
    except (OSError, subprocess.SubprocessError) as error:
        parser.exit(1, f'Shared Go cache maintenance failed ({type(error).__name__}); saved work preserved.\n')


if __name__ == '__main__':
    main()
