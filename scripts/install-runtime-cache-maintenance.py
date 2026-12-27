#!/usr/bin/env python3
"""Install pinned storage maintenance, preserving active work and retained source."""
import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import pwd
import re
import stat

TOOLS = ('prune-native-release-caches.py', 'prune-runtime-build-cache.py', 'prune-provider-go-cache.py', 'prune-verification-dependencies.py', 'compact-verification-source.py', 'prune-native-database-backups.py', 'prune-shared-go-build-cache.py', 'prune-go-build-temp.py', 'cuan-go-build-gate.sh')


def atomic_write(path, payload, mode):
    fd, temporary = tempfile.mkstemp(prefix='.' + path.name, dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as handle:
            handle.write(payload)
            os.fchmod(handle.fileno(), mode)
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def install(base, service_home, unit_dir, source, backup_keep=None):
    for path in (base, service_home, unit_dir):
        if not path.is_absolute() or any(c not in '/abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-. ' for c in str(path)) or ' ' in str(path):
            raise ValueError('Maintenance paths must be absolute simple paths')
    payload = {}
    for name in TOOLS:
        path = source / name
        if path.is_symlink() or not path.is_file():
            raise ValueError('Maintenance source must be a regular file')
        payload[name] = path.read_bytes()
    digest = hashlib.sha256(b''.join(name.encode() + b'\0' + payload[name] for name in TOOLS)).hexdigest()
    maintenance_root = base / 'maintenance'
    parent = maintenance_root / 'runtime-cache-tools'
    if maintenance_root.is_symlink() or parent.is_symlink():
        raise ValueError('Maintenance paths must not be symlinks')
    parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    target = parent / digest
    needs_install = True
    if os.path.lexists(target):
        if target.is_symlink() or not target.is_dir():
            raise ValueError('Pinned maintenance tools do not match')
        entries = list(target.iterdir())
        if any(entry.is_symlink() for entry in entries):
            raise ValueError('Pinned maintenance tools do not match')
        matches = (
            {entry.name for entry in entries} == set(TOOLS)
            and all(
                (target / name).is_file() and (target / name).read_bytes() == data
                for name, data in payload.items()
            )
        )
        needs_install = not matches
    if needs_install:
        temporary = Path(tempfile.mkdtemp(prefix='.install-', dir=parent))
        stale_dir = None
        try:
            for name, data in payload.items():
                path = temporary / name
                path.write_bytes(data)
                path.chmod(0o500)
            if os.path.lexists(target):
                stale_dir = Path(tempfile.mkdtemp(prefix='.stale-', dir=parent))
                stale_target = stale_dir / digest
                os.rename(target, stale_target)
                try:
                    os.rename(temporary, target)
                except Exception:
                    if not os.path.lexists(target) and os.path.lexists(stale_target):
                        os.rename(stale_target, target)
                    raise
            else:
                os.rename(temporary, target)
        finally:
            if temporary.exists():
                shutil.rmtree(temporary)
            if stale_dir is not None and stale_dir.exists():
                shutil.rmtree(stale_dir)
    # Keep one lock inode across releases so an older, still-running worker
    # and a new worker contend for the same slot.
    gate = maintenance_root / 'go-build-gate'
    gate.mkdir(exist_ok=True, mode=0o755)
    if gate.is_symlink() or not gate.is_dir() or gate.stat().st_uid != os.geteuid() or gate.stat().st_mode & 0o022:
        raise ValueError('Untrusted Go build gate directory')
    fd = os.open(gate / 'build.lock', os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK, 0o644)
    try:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise ValueError('Go build gate lock must be a regular file')
        os.fchmod(fd, 0o644)
    finally:
        os.close(fd)
    atomic_write(gate / 'go', payload['cuan-go-build-gate.sh'], 0o755)
    preferred_go_dirs = f'/usr/local/go/bin:{service_home}/.local/go/bin'
    for name in ('cuan', 'cuan-runner', 'cuan-chat@'):
        drop_in = unit_dir / (name + '.service.d')
        drop_in.mkdir(parents=True, exist_ok=True)
        atomic_write(drop_in / '95-go-build-gate.conf',
                     f'[Service]\nEnvironment=CUAN_GO_BUILD_GATE_DIR={gate}\nEnvironment=CUAN_PREFERRED_GO_DIRS={preferred_go_dirs}\n'.encode(), 0o644)

    unit_dir.mkdir(parents=True, exist_ok=True)
    retention = base / 'maintenance/native-backup-keep'
    if backup_keep is not None:
        if backup_keep < 2:
            raise ValueError('Retain at least two native backups')
        descriptor, temporary = tempfile.mkstemp(prefix='.backup-keep-', dir=retention.parent)
        try:
            with os.fdopen(descriptor, 'w') as handle:
                handle.write(str(backup_keep) + '\n')
                handle.flush()
                os.fsync(handle.fileno())
            os.replace(temporary, retention)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)
    elif os.path.lexists(retention):
        info = retention.lstat()
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid() or
                info.st_nlink != 1 or info.st_mode & 0o077 or info.st_size > 32):
            raise ValueError('Native backup retention configuration differs')
        raw = retention.read_text().strip()
        if not re.fullmatch('[0-9]+', raw) or int(raw) < 2:
            raise ValueError('Invalid native backup retention count')
        backup_keep = int(raw)
    command = f'/usr/bin/python3 {target}/prune-runtime-build-cache.py'
    service = f'''[Unit]
Description=Cuan idle caches and accepted verifier source maintenance

[Service]
Type=oneshot
UMask=0077
Nice=10
IOSchedulingClass=idle
TimeoutStartSec=180
ExecStart={command} --runtime {base}/data/go-build-runtime --apply
ExecStart=/usr/bin/python3 {target}/prune-shared-go-build-cache.py --cache {base}/data/.cache/go-build --gate {gate}/build.lock --apply
ExecStart=/usr/bin/python3 {target}/prune-go-build-temp.py --root /tmp --min-free-gib 16 --apply
ExecStart={command} --runtime {base}/data/php-build-runtime --kind composer --apply
ExecStart={command} --runtime {base}/data/npm-build-runtime --kind npm --legacy-accounts {service_home}/.local/share/cuan/accounts --apply
ExecStart=/usr/bin/python3 {target}/prune-verification-dependencies.py --snapshots {base}/data/projects/release-workspaces --under-storage-pressure --apply
ExecStart=/usr/bin/python3 {target}/prune-native-release-caches.py --workspaces {base}/data/projects/release-workspaces --apply
ExecStart=/usr/bin/python3 {target}/prune-verification-dependencies.py --snapshots {base}/data/projects/verification-snapshots --under-storage-pressure --apply
ExecStart=/usr/bin/python3 {target}/prune-verification-dependencies.py --snapshots {base}/data/workspaces/verification --under-storage-pressure --apply
ExecStart=/usr/bin/python3 {target}/compact-verification-source.py --snapshots {base}/data/projects/verification-snapshots --apply
ExecStart=/usr/bin/python3 {target}/compact-verification-source.py --snapshots {base}/data/workspaces/verification --apply
'''
    if backup_keep is not None:
        service += f'ExecStart=/usr/bin/python3 {target}/prune-native-database-backups.py --base {base} --keep {backup_keep} --apply\n'
    atomic_write(unit_dir / 'cuan-runtime-cache-maintenance.service', service.encode(), 0o644)
    return target


def install_trigger_access(service_home, sudoers_dir=Path('/etc/sudoers.d')):
    # The app can request one fixed worker, never a command supplied by an agent.
    username = pwd.getpwuid(service_home.stat().st_uid).pw_name
    if not re.fullmatch(r'[a-z_][a-z0-9_-]*[$]?', username):
        raise ValueError('Unsupported native service user')
    if service_home.stat().st_uid == 0:
        return
    sudoers_dir.mkdir(parents=True, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(prefix='.cuan-storage-', dir=sudoers_dir)
    try:
        with os.fdopen(descriptor, 'w') as handle:
            handle.write(f'{username} ALL=(root) NOPASSWD: /usr/bin/systemctl start cuan-runtime-cache-maintenance.service\n')
        os.chmod(temporary, 0o440)
        subprocess.run(['/usr/sbin/visudo', '-cf', temporary], check=True, capture_output=True)
        os.replace(temporary, sudoers_dir / 'cuan-storage-maintenance')
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--base', type=Path, default=Path('/opt/cuan'))
    parser.add_argument('--service-home', type=Path)
    parser.add_argument('--print-tools', action='store_true', help='List required payload filenames without installing anything')
    parser.add_argument('--backup-keep', type=int, help='Explicitly enable and persist native backup retention; keep current/previous plus N newest (at least 2)')
    args = parser.parse_args()
    if args.print_tools:
        print('\n'.join(TOOLS))
        parser.exit()
    if args.service_home is None:
        parser.error('--service-home is required for installation')
    if os.geteuid() != 0:
        parser.error('Run through native deployment as root')
    install(args.base, args.service_home, Path('/etc/systemd/system'), Path(__file__).resolve().parent, args.backup_keep)
    install_trigger_access(args.service_home)
    subprocess.run(['systemctl', 'daemon-reload'], check=True)
    # The application scheduler owns periodic and on-demand execution. Stop
    # the prior two-minute timer on upgrades; the oneshot stays startable.
    legacy_timer = Path('/etc/systemd/system/cuan-runtime-cache-maintenance.timer')
    if legacy_timer.is_file():
        subprocess.run(['systemctl', 'disable', '--now', legacy_timer.name], check=True)
