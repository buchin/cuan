#!/usr/bin/env python3
"""Remove stale, unreferenced Go compiler temporary directories under pressure."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import stat
import time

GIB = 1 << 30
GO_BUILD_TEMP = re.compile(r'go-build[0-9]+\Z')


def available(path):
    filesystem = os.statvfs(path)
    return filesystem.f_bavail * filesystem.f_frsize


def directory(path):
    try:
        return path.is_dir() and not path.is_symlink() and path.resolve() == path.absolute()
    except (OSError, RuntimeError):
        return False


def referenced(root, proc=Path('/proc')):
    """Fail closed when a process environment, argument, cwd, exe or fd uses root."""
    prefix = os.fsencode(root)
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
                    target = os.fsencode(os.readlink(link).removesuffix(' (deleted)'))
                    if target == prefix or target.startswith(prefix + b'/'):
                        return True
                except FileNotFoundError:
                    pass
        except (FileNotFoundError, ProcessLookupError):
            continue
        except OSError:
            return True
    return False


def safe_tree(root, device):
    """Only accept a plain directory tree with no links, mounts or special files."""
    pending = [root]
    while pending:
        current = pending.pop()
        try:
            info = current.lstat()
            if info.st_dev != device or not stat.S_ISDIR(info.st_mode):
                return False
            with os.scandir(current) as entries:
                for entry in entries:
                    item = Path(entry.path)
                    child = entry.stat(follow_symlinks=False)
                    if child.st_dev != device:
                        return False
                    if stat.S_ISDIR(child.st_mode):
                        pending.append(item)
                    elif stat.S_ISREG(child.st_mode):
                        if child.st_nlink != 1:
                            return False
                    else:
                        return False
        except OSError:
            return False
    return True


def prune(root, *, apply=False, min_free=8 * GIB, min_age=3600,
          free=available, in_use=referenced, now=None, remove=shutil.rmtree):
    now = time.time() if now is None else now
    result = dict(pressure=False, candidates=0, removed=0, busy=0,
                  unsafe=0, reclaimed_bytes=0, free_before=0, free_after=0)
    root = Path(root)
    if not directory(root):
        return result
    root_info = root.stat()
    result['free_before'] = free(root)
    if result['free_before'] >= min_free:
        result['free_after'] = result['free_before']
        return result
    result['pressure'] = True
    candidates = []
    try:
        entries = list(root.iterdir())
    except OSError:
        result['unsafe'] += 1
        result['free_after'] = free(root)
        return result
    for path in entries:
        if not GO_BUILD_TEMP.fullmatch(path.name):
            continue
        try:
            info = path.lstat()
        except OSError:
            continue
        if not stat.S_ISDIR(info.st_mode) or info.st_dev != root_info.st_dev:
            continue
        age = now - info.st_mtime
        if age < min_age or info.st_mtime > now + 10:
            continue
        candidates.append((info.st_mtime, path, info))
    candidates.sort(key=lambda item: item[0])
    result['candidates'] = len(candidates)
    for _, path, original in candidates:
        if free(root) >= min_free:
            break
        try:
            current = path.lstat()
            if (current.st_dev != root_info.st_dev or current.st_ino != original.st_ino or
                    not stat.S_ISDIR(current.st_mode) or now - current.st_mtime < min_age):
                result['unsafe'] += 1
                continue
            if in_use(path):
                result['busy'] += 1
                continue
            if not safe_tree(path, root_info.st_dev):
                result['unsafe'] += 1
                continue
            if apply:
                # Confirm the same directory is still at this exact direct-child path.
                final = path.lstat()
                if final.st_dev != current.st_dev or final.st_ino != current.st_ino:
                    result['unsafe'] += 1
                    continue
                before = sum(item.stat(follow_symlinks=False).st_blocks * 512
                             for item in path.rglob('*') if item.is_file() and not item.is_symlink())
                remove(path)
                result['removed'] += 1
                result['reclaimed_bytes'] += before
        except OSError:
            result['unsafe'] += 1
    result['free_after'] = free(root)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=Path('/tmp'))
    parser.add_argument('--min-free-gib', type=int, default=8)
    parser.add_argument('--min-age-seconds', type=int, default=3600)
    parser.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    if args.min_free_gib < 1 or args.min_age_seconds < 3600:
        parser.error('minimum free space must be positive and age must be at least one hour')
    try:
        print(json.dumps(prune(args.root.absolute(), apply=args.apply,
                               min_free=args.min_free_gib * GIB,
                               min_age=args.min_age_seconds)))
    except OSError as error:
        parser.exit(1, f'Go temporary cleanup failed ({type(error).__name__}); remaining work preserved.\n')


if __name__ == '__main__':
    main()
