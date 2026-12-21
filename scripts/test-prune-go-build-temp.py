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
