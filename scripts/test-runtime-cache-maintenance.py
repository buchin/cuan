"""Exercise pinned tools and installed units without touching host services."""
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest import mock
from types import SimpleNamespace
import os
import subprocess
import shutil
import time
import sys

spec = importlib.util.spec_from_file_location('maintenance_install', Path(__file__).with_name('install-runtime-cache-maintenance.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

class MaintenanceInstall(unittest.TestCase):
    @unittest.skipUnless(Path('/usr/bin/flock').is_file(), 'requires Linux flock')
    def test_go_build_gate_serializes_processes_and_allows_nested_go(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate, real = root / 'gate', root / 'toolchain'
            gate.mkdir()
            real.mkdir()
            shutil.copyfile(Path(__file__).with_name('cuan-go-build-gate.sh'), gate / 'go')
            (gate / 'go').chmod(0o755)
            (gate / 'build.lock').touch()
            (real / 'go').write_text(
                '#!/usr/bin/env bash\n'
                'if [[ "$*" == *first* ]]; then\n'
                '  touch "$fixture/started"\n'
                '  while [[ ! -e "$fixture/release" ]]; do sleep 0.02; done\n'
                '  go build child\n'
                'elif [[ "$*" == *second* ]]; then\n'
                '  touch "$fixture/second"\n'
                'fi\n'
                'echo "$*"\n')
            (real / 'go').chmod(0o755)
            env = {**os.environ, 'fixture': directory, 'CUAN_GO_BUILD_PARALLEL': '1', 'PATH': f'{gate}:{real}:' + os.environ['PATH']}
            with subprocess.Popen(['go', 'test', 'first'], env=env, stdout=subprocess.PIPE, text=True) as first:
                try:
                    deadline = time.monotonic() + 3
                    while not (root / 'started').exists() and time.monotonic() < deadline:
                        time.sleep(0.02)
                    self.assertTrue((root / 'started').exists())
                    with subprocess.Popen(['go', '-C', directory, 'build', 'second'], env=env,
                                          stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as second:
                        try:
                            self.assertIn('Waiting', second.stderr.readline())
                            self.assertFalse((root / 'second').exists())
                            version = subprocess.check_output(['go', 'version'], env=env, timeout=2, text=True)
                            self.assertEqual(version.strip(), 'version')
                            (root / 'release').touch()
                            first_output, _ = first.communicate(timeout=3)
                            second_output, _ = second.communicate(timeout=3)
                            self.assertEqual(first.returncode, 0)
                            self.assertEqual(second.returncode, 0)
                            self.assertIn('build -p=1 child', first_output)
                            self.assertIn(f'-C {directory} build -p=1 second', second_output)
                        finally:
                            if second.poll() is None:
                                second.kill()
                finally:
                    (root / 'release').touch()
                    if first.poll() is None:
                        first.kill()

    def test_backup_retention_is_opt_in_and_survives_later_installs(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'source'
            source.mkdir()
            for name in module.TOOLS:
                (source / name).write_text('# fixture')
            base, home, units = root / 'app', root / 'home', root / 'units'
            module.install(base, home, units, source)
            unit = units / 'cuan-runtime-cache-maintenance.service'
            self.assertNotIn('/prune-native-database-backups.py --base', unit.read_text())
            module.install(base, home, units, source, backup_keep=3)
            self.assertIn('--keep 3 --apply', unit.read_text())
            module.install(base, home, units, source)
            self.assertIn('--keep 3 --apply', unit.read_text())
            config = base / 'maintenance/native-backup-keep'
            config.chmod(0o666)
            with self.assertRaises(ValueError):
                module.install(base, home, units, source)

    def test_payload_manifest_can_be_read_without_root_or_installation(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            script = Path(__file__).with_name('install-runtime-cache-maintenance.py').resolve()
            result = subprocess.run([sys.executable, str(script), '--print-tools'], cwd=root, capture_output=True, text=True, check=True)
            self.assertEqual(result.stdout.splitlines(), list(module.TOOLS))
            self.assertEqual(list(root.iterdir()), [])

    def test_go_build_gate_prefers_matching_preinstalled_toolchain(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate, old_bin, new_bin, repo = root / 'gate', root / 'old', root / 'new', root / 'repo'
            for d in (gate, old_bin, new_bin, repo):
                d.mkdir()
            shutil.copyfile(Path(__file__).with_name('cuan-go-build-gate.sh'), gate / 'go')
            (gate / 'go').chmod(0o755)
            (gate / 'build.lock').touch()
            (repo / 'go.mod').write_text('module example.test/app\n\ngo 1.27.0\n')
            (old_bin / 'go').write_text('#!/usr/bin/env bash\nif [[ "${1:-}" == version ]]; then echo "go version go1.22.5 linux/amd64"; else echo "OLD:$*"; fi\n')
            (new_bin / 'go').write_text('#!/usr/bin/env bash\nif [[ "${1:-}" == version ]]; then echo "go version go1.27.0 linux/amd64"; else echo "NEW:$*"; fi\n')
            (old_bin / 'go').chmod(0o755)
            (new_bin / 'go').chmod(0o755)
            env = {**os.environ, 'CUAN_GO_BUILD_PARALLEL': '1', 'CUAN_PREFERRED_GO_DIRS': str(new_bin),
                   'PATH': f'{gate}:{old_bin}:' + os.environ['PATH']}
            out = subprocess.check_output(['go', '-C', str(repo), 'env', 'GOVERSION'], env=env, text=True, timeout=5)
            self.assertEqual(out.strip(), f'NEW:-C {repo} env GOVERSION')
            # Also finds a matching Go binary later in PATH when CUAN_PREFERRED_GO_DIRS is empty.
            env_later = {**env, 'CUAN_PREFERRED_GO_DIRS': str(root / 'missing'),
                         'PATH': f'{gate}:{old_bin}:{new_bin}:/usr/bin:/bin'}
            out_later = subprocess.check_output(['go', '-C', str(repo), 'env', 'GOVERSION'], env=env_later, text=True, timeout=5)
            self.assertEqual(out_later.strip(), f'NEW:-C {repo} env GOVERSION')
            # Without a newer toolchain available anywhere, falls back cleanly to the first Go on PATH.
            env_fallback = {**env, 'CUAN_PREFERRED_GO_DIRS': str(root / 'missing'),
                            'PATH': f'{gate}:{old_bin}:/usr/bin:/bin'}
            out_fb = subprocess.check_output(['go', '-C', str(repo), 'env', 'GOVERSION'], env=env_fallback, text=True, timeout=5)
            self.assertEqual(out_fb.strip(), f'OLD:-C {repo} env GOVERSION')

    def test_installed_units_keep_original_tools_after_legacy_overwrite(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'source'
            source.mkdir()
            for name in module.TOOLS:
                (source / name).write_text('# safe original ' + name)
            units, base, home = root / 'units', root / 'app', root / 'home'
            pinned = module.install(base, home, units, source)
            self.assertEqual(pinned, module.install(base, home, units, source))
            service = (units / 'cuan-runtime-cache-maintenance.service').read_text()
            self.assertIn(str(pinned) + '/prune-runtime-build-cache.py', service)
            self.assertIn('--kind npm --legacy-accounts ' + str(home), service)
            self.assertIn('--kind composer --apply', service)
            self.assertNotIn('/usr/local/bin/cuan-disk-guard', service)
            self.assertEqual(service.count('ExecStart='), 11)
            self.assertIn('prune-shared-go-build-cache.py --cache ' + str(base / 'data/.cache/go-build'), service)
            self.assertIn('/prune-go-build-temp.py --root /tmp --min-free-gib 16 --apply', service)
            for snapshots in ('data/projects/verification-snapshots', 'data/workspaces/verification'):
                self.assertIn('--snapshots ' + str(base / snapshots) + ' --under-storage-pressure --apply', service)
                self.assertIn('/compact-verification-source.py --snapshots ' + str(base / snapshots) + ' --apply', service)
            self.assertIn('--under-storage-pressure --apply', service)
            self.assertFalse((units / 'cuan-runtime-cache-maintenance.timer').exists())
            (source / module.TOOLS[0]).write_text('# legacy overwrite')
            self.assertTrue((pinned / module.TOOLS[0]).read_text().startswith('# safe original'))
            newer = module.install(base, home, units, source)
            self.assertNotEqual(newer, pinned)
            self.assertTrue(pinned.is_dir())
            self.assertIn(str(newer), (units / 'cuan-runtime-cache-maintenance.service').read_text())

    def test_linked_sources_and_symlinked_targets_are_rejected_while_mismatched_dir_heals(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'source'
            source.mkdir()
            for name in module.TOOLS:
                (source / name).write_text('# original')
            pinned = module.install(root / 'app', root / 'home', root / 'units', source)

            # Corrupting a regular file inside the pinned directory should heal atomically on reinstall.
            (pinned / module.TOOLS[0]).chmod(0o600)
            (pinned / module.TOOLS[0]).write_text('# corrupt')
            (pinned / 'unexpected-extra.py').write_text('# extra')
            healed = module.install(root / 'app', root / 'home', root / 'units', source)
            self.assertEqual(healed, pinned)
            self.assertEqual((pinned / module.TOOLS[0]).read_text(), '# original')
            self.assertEqual((pinned / module.TOOLS[0]).stat().st_mode & 0o777, 0o500)
            self.assertFalse((pinned / 'unexpected-extra.py').exists())

            # Missing file inside the pinned directory should also heal atomically.
            (pinned / module.TOOLS[1]).unlink()
            self.assertEqual(module.install(root / 'app', root / 'home', root / 'units', source), pinned)
            self.assertEqual((pinned / module.TOOLS[1]).read_text(), '# original')

            # Symlink inside the pinned directory must still be rejected.
            (pinned / module.TOOLS[0]).unlink()
            (pinned / module.TOOLS[0]).symlink_to(source / module.TOOLS[1])
            with self.assertRaises(ValueError):
                module.install(root / 'app', root / 'home', root / 'units', source)

            # Symlinked (including dangling) target directory must still be rejected.
            import shutil
            shutil.rmtree(pinned)
            pinned.symlink_to(root / 'nonexistent-target')
            with self.assertRaises(ValueError):
                module.install(root / 'app', root / 'home', root / 'units', source)
            pinned.unlink()

            # Symlinked source file must still be rejected.
            (source / module.TOOLS[0]).unlink()
            (source / module.TOOLS[0]).symlink_to(source / module.TOOLS[1])
            with self.assertRaises(ValueError):
                module.install(root / 'app', root / 'home', root / 'units', source)

    def test_trigger_permission_allows_only_the_fixed_worker_and_preserves_prior_on_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            home, rules = Path(directory) / 'home', Path(directory) / 'sudoers'
            home.mkdir()
            with mock.patch.object(module.pwd, 'getpwuid', return_value=SimpleNamespace(pw_name='cuan_service')), mock.patch.object(module.subprocess, 'run') as validate:
                module.install_trigger_access(SimpleNamespace(stat=lambda: SimpleNamespace(st_uid=1000)), rules)
                rule = rules / 'cuan-storage-maintenance'
                expected = 'cuan_service ALL=(root) NOPASSWD: /usr/bin/systemctl start cuan-runtime-cache-maintenance.service\n'
                self.assertEqual(rule.read_text(), expected)
                self.assertEqual(rule.stat().st_mode & 0o777, 0o440)
                self.assertEqual(validate.call_args.args[0][:2], ['/usr/sbin/visudo', '-cf'])
                validate.side_effect = module.subprocess.CalledProcessError(1, 'visudo')
                with self.assertRaises(module.subprocess.CalledProcessError):
                    module.install_trigger_access(SimpleNamespace(stat=lambda: SimpleNamespace(st_uid=1000)), rules)
                self.assertEqual(rule.read_text(), expected)

if __name__ == '__main__':
    unittest.main()
