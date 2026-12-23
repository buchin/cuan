#!/usr/bin/env python3
import importlib.util
import os
from pathlib import Path
import shutil
import tempfile
import time
import unittest

spec = importlib.util.spec_from_file_location(
    'go_build_temp_pruner', Path(__file__).with_name('prune-go-build-temp.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class GoBuildTempTest(unittest.TestCase):
    def fixture(self, root, name='go-build123'):
        path = root / name
        (path / 'b001').mkdir(parents=True)
        payload = path / 'b001' / 'compile.a'
        payload.write_bytes(b'x' * 4096)
        old = time.time() - 7200
        for item in (path / 'b001', path):
            os.utime(item, (old, old))
        return path, payload

    def go_cache(self, path, old):
        path.mkdir(parents=True)
        (path / 'README').write_text(
            'This directory holds cached build artifacts from the Go build system.\n')
        (path / '00').mkdir()
        (path / '00' / 'cache-entry').write_bytes(b'cache')
        os.utime(path, (old, old))
        return path

    def go_module_cache(self, path, old):
        (path / 'cache' / 'download' / 'github.com' / 'example' / 'module' / '@v').mkdir(parents=True)
        (path / 'github.com' / 'example' / 'module@v1.0.0').mkdir(parents=True)
        (path / 'github.com' / 'example' / 'module@v1.0.0' / 'source.go').write_text('cached source')
        os.utime(path, (old, old))
        return path

    def test_pressure_prunes_marked_nested_go_caches_but_preserves_workspaces(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            now = time.time()
            old = now - 7200
            owner = root / 'cuan-task-checkpoint'
            owner.mkdir()
            build_cache = self.go_cache(owner / 'build-cache', old)
            module_cache = self.go_module_cache(owner / 'pkg' / 'mod', old)
            recent_cache = self.go_cache(owner / 'recent-gocache', now)
            saved = owner / 'work' / 'report.md'
            saved.parent.mkdir()
            saved.write_text('saved task evidence')

            freed = [1 * module.GIB]
            removed = []
            result = module.prune(root, apply=True,
                                  free=lambda _: freed[0],
                                  in_use=lambda _: False, now=now,
                                  remove=lambda path: (removed.append(path), shutil.rmtree(path)))

            self.assertEqual(result['candidates'], 2)
            self.assertEqual(result['removed'], 2)
            self.assertEqual(set(removed), {build_cache, module_cache})
            self.assertFalse(build_cache.exists())
            self.assertFalse(module_cache.exists())
            self.assertTrue(recent_cache.exists())
            self.assertEqual(saved.read_text(), 'saved task evidence')

    def test_go_module_cache_with_active_gopath_and_unsafe_cache_are_preserved(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            owner = root / 'cuan-gopath'
            owner.mkdir()
            old = time.time() - 7200
            module_cache = self.go_module_cache(owner / 'pkg' / 'mod', old)
            unsafe = self.go_cache(owner / 'gocache', old)
            (unsafe / 'outside-link').symlink_to(module_cache / 'github.com' / 'example' / 'module@v1.0.0' / 'source.go')
            os.utime(unsafe, (old, old))

            proc = root / 'proc'
            process = proc / '987'
            process.mkdir(parents=True)
            (process / 'environ').write_bytes(f'GOPATH={owner}\0'.encode())
            (process / 'cmdline').write_bytes(b'go\0test\0')
            (process / 'fd').mkdir()
            self.assertTrue(module.referenced(module_cache, proc))

            removed = []
            result = module.prune(root, apply=True, free=lambda _: 1 * module.GIB,
                                  in_use=lambda path: path == module_cache,
                                  now=time.time(), remove=removed.append)
            self.assertEqual(result['busy'], 1)
            self.assertGreaterEqual(result['unsafe'], 1)
            self.assertTrue(module_cache.exists())
            self.assertTrue(unsafe.exists())
            self.assertEqual(removed, [])

    def test_pressure_prunes_old_plain_go_temp_only(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            old, payload = self.fixture(root)
            recent, recent_payload = self.fixture(root, 'go-build456')
            os.utime(recent, None)
            arbitrary, _ = self.fixture(root, 'cuan-task-checkpoint')
            now = time.time()
            freed = [2 * module.GIB]
            def free(_):
                return freed[0]
            removed = []
            result = module.prune(root, apply=False, free=free, in_use=lambda _: False,
                                  now=now, remove=lambda path: removed.append(path))
            self.assertEqual(result['candidates'], 1)
            self.assertEqual(result['removed'], 0)
            self.assertEqual(removed, [])
            result = module.prune(root, apply=True, free=free, in_use=lambda _: False,
                                  now=now, remove=lambda path: (removed.append(path),
                                                                shutil.rmtree(path)))
            self.assertEqual(result['removed'], 1)
            self.assertFalse(old.exists())
            self.assertTrue(recent_payload.exists())
            self.assertTrue(arbitrary.exists())

    def test_healthy_storage_process_reference_and_unsafe_tree_are_preserved(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            old, payload = self.fixture(root)
            linked, _ = self.fixture(root, 'go-build789')
            (linked / 'outside-link').symlink_to(payload)
            old_time = time.time() - 7200
            os.utime(linked, (old_time, old_time))
            removed = []
            healthy = module.prune(root, apply=True, free=lambda _: 9 * module.GIB,
                                   in_use=lambda _: False, remove=removed.append)
            self.assertFalse(healthy['pressure'])
            active = module.prune(root, apply=True, free=lambda _: 1 * module.GIB,
                                  in_use=lambda path: path == old, remove=removed.append)
            self.assertEqual(active['busy'], 1)
            unsafe = module.prune(root, apply=True, free=lambda _: 1 * module.GIB,
                                  in_use=lambda path: path == old, remove=removed.append)
            self.assertGreaterEqual(unsafe['unsafe'], 1)
            self.assertTrue(old.exists())
            self.assertTrue(linked.exists())
            self.assertEqual(removed, [])

    def test_referenced_reads_process_environment_arguments_and_open_descriptors(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            target = Path('/tmp/go-build123')
            process = root / '987'
            process.mkdir()
            (process / 'environ').write_bytes(b'GOTMPDIR=/tmp\0')
            (process / 'cmdline').write_bytes(b'go\0test\0/tmp/go-build123/b001\0')
            fd = process / 'fd'
            fd.mkdir()
            (fd / '3').symlink_to('/tmp/go-build123/b001/compile.a')
            self.assertTrue(module.referenced(target, root))

    def test_symlink_root_and_unrecognized_names_are_ignored(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            invalid, _ = self.fixture(root, 'go-buildabc')
            alias = root / 'go-build999'
            alias.symlink_to(invalid)
            result = module.prune(root, apply=True, free=lambda _: 1,
                                  in_use=lambda _: False)
            self.assertEqual(result['candidates'], 0)
            self.assertTrue(invalid.exists())
            self.assertTrue(alias.is_symlink())


if __name__ == '__main__':
    unittest.main()
