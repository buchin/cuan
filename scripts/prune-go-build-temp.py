#!/usr/bin/env python3
"""Remove stale, unreferenced Go temporary and Cuan Go cache trees under pressure."""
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

    def overlaps(left, right):
        left = os.path.normpath(left)
        right = os.path.normpath(right)
        return (left == right or left.startswith(right.rstrip(b'/') + b'/') or
                right.startswith(left.rstrip(b'/') + b'/'))

    for process in proc.glob('[0-9]*'):
        if process.name == str(os.getpid()):
            continue
        try:
            environment = (process / 'environ').read_bytes().split(b'\0')
            for entry in environment:
                key, separator, value = entry.partition(b'=')
                if separator and (value == prefix or value.startswith(prefix + b'/')):
                    return True
                if key == b'GOPATH':
                    # Go defaults GOMODCACHE to the first GOPATH entry's pkg/mod.
                    # A process may use that nested cache without naming it in
                    # GOMODCACHE or its command line.
                    for gopath in value.split(os.fsencode(os.pathsep)):
                        if gopath and overlaps(prefix, gopath.rstrip(b'/') + b'/pkg/mod'):
                            return True
            for entry in (process / 'cmdline').read_bytes().split(b'\0'):
                if entry == prefix or entry.startswith(prefix + b'/'):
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


def go_cache_kind(path, device):
    """Recognize Go's own cache markers, never infer cache identity from size."""
    try:
        info = path.lstat()
        if info.st_dev != device or not stat.S_ISDIR(info.st_mode):
            return ''
        marker = path / 'README'
        if not marker.is_symlink() and marker.is_file() and marker.stat().st_size <= 4096:
            if marker.read_text(errors='replace').startswith(
                    'This directory holds cached build artifacts from the Go build system.'):
                return 'go-build-cache'

        download = path / 'cache' / 'download'
        if not download.is_symlink() and directory(download) and download.stat().st_dev == device:
            # Go module caches have a canonical cache/download tree. Require
            # either a known module-cache name or extracted module namespaces
            # so an unrelated project cache is not mistaken for GOMODCACHE.
            module_name = path.name.lower()
            named_cache = (module_name == 'mod' or 'modcache' in module_name or
                           'gomod' in module_name or 'go-mod' in module_name)
            has_module_namespace = False
            if not named_cache:
                with os.scandir(path) as entries:
                    for entry in entries:
                        if entry.name == 'cache' or entry.name.startswith('.'):
                            continue
                        if entry.is_dir(follow_symlinks=False) and '.' in entry.name:
                            has_module_namespace = True
                            break
            if named_cache or has_module_namespace:
                return 'go-module-cache'
    except OSError:
        return ''
    return ''


def cuan_go_caches(root, device, max_depth=8):
    """Find marked caches inside Cuan-owned /tmp roots without walking their files."""
    found = []
    try:
        roots = [path for path in root.iterdir() if path.name.startswith('cuan-')]
    except OSError:
        return found
    pending = [(path, 1) for path in roots]
    seen = set()
    while pending:
        path, depth = pending.pop()
        try:
            info = path.lstat()
        except OSError:
            continue
        identity = (info.st_dev, info.st_ino)
        if identity in seen or info.st_dev != device or not stat.S_ISDIR(info.st_mode):
            continue
        seen.add(identity)
        kind = go_cache_kind(path, device)
        if kind:
            found.append((kind, path, info))
            continue
        if depth >= max_depth:
            continue
        try:
            with os.scandir(path) as entries:
                for entry in entries:
                    if entry.is_dir(follow_symlinks=False):
                        child = entry.stat(follow_symlinks=False)
                        if child.st_dev == device:
                            pending.append((Path(entry.path), depth + 1))
        except OSError:
            continue
    return found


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
        candidates.append((0, info.st_mtime, path, info))
    for kind, path, info in cuan_go_caches(root, root_info.st_dev):
        age = now - info.st_mtime
        if age < min_age or info.st_mtime > now + 10:
            continue
        priority = 1 if kind == 'go-build-cache' else 2
        candidates.append((priority, info.st_mtime, path, info))
    # Compiler temp trees are cheapest to recreate; reusable build caches come
    # next, then module downloads/sources. Stop as soon as the free-space target
    # is met so module caches survive whenever build caches are enough.
    candidates.sort(key=lambda item: (item[0], item[1]))
    result['candidates'] = len(candidates)
    for _, _, path, original in candidates:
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
                # Confirm identity and process inactivity again immediately
                # before removal; a new Go process can start during tree checks.
                final = path.lstat()
                if final.st_dev != current.st_dev or final.st_ino != current.st_ino:
                    result['unsafe'] += 1
                    continue
                if in_use(path):
                    result['busy'] += 1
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
