#!/usr/bin/env python3
import fcntl
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    'shared_cache_pruner', Path(__file__).with_name('prune-shared-go-build-cache.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class SharedGoCacheTest(unittest.TestCase):
    def fixture(self, root):
        cache = root / 'data/.cache/go-build'
        artifact = cache / 'aa' / ('b' * 64 + '-d')
        artifact.parent.mkdir(parents=True)
        artifact.write_text('compiled release artifact')
        (cache / 'README').write_text(
            'This directory holds cached build artifacts from the Go build system.')
        gate_dir = root / 'maintenance/go-build-gate'
        gate_dir.mkdir(parents=True)
        gate = gate_dir / 'build.lock'
        gate.touch(mode=0o600)
        return cache, artifact, gate

    def test_critical_pressure_preview_and_cleaner_boundary(self):
        with tempfile.TemporaryDirectory() as temporary:
            cache, artifact, gate = self.fixture(Path(temporary))
            cleaned = []

            def cleaner(path, identity):
                self.assertEqual(path, cache)
                self.assertEqual(identity.st_uid, cache.stat().st_uid)
                cleaned.append(path)
                artifact.unlink()

            args = dict(free=lambda _: 2 * module.GIB,
                        in_use=lambda _: False, cleaner=cleaner)
            result = module.prune(cache, gate, **args)
            self.assertEqual(result['eligible'], 1)
            self.assertTrue(artifact.exists())
            result = module.prune(cache, gate, apply=True, **args)
            self.assertEqual(result['removed'], 1)
            self.assertFalse(artifact.exists())
            self.assertEqual(cleaned, [cache])

    def test_healthy_disk_active_build_and_legacy_reader_are_preserved(self):
        with tempfile.TemporaryDirectory() as temporary:
            cache, artifact, gate = self.fixture(Path(temporary))
            forbidden = lambda *_: self.fail('cache cleaner called without safe pressure')
            self.assertFalse(module.prune(cache, gate, apply=True,
                                          free=lambda _: 3 * module.GIB,
                                          cleaner=forbidden)['pressure'])
            with gate.open('r+b') as lease:
                fcntl.flock(lease, fcntl.LOCK_SH)
                result = module.prune(cache, gate, apply=True,
                                      free=lambda _: 1, cleaner=forbidden)
            self.assertEqual(result['busy'], 1)
            result = module.prune(cache, gate, apply=True,
                                  free=lambda _: 1, in_use=lambda _: True,
                                  cleaner=forbidden)
            self.assertEqual(result['busy'], 1)
            self.assertTrue(artifact.exists())

    def test_unknown_or_linked_cache_and_gate_are_preserved(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            cache, artifact, gate = self.fixture(root)
            (cache / 'README').write_text('not a Go build cache')
            self.assertEqual(module.prune(cache, gate, apply=True,
                                          free=lambda _: 1)['removed'], 0)
            (cache / 'README').write_text(
                'This directory holds cached build artifacts from the Go build system.')
            gate.unlink()
            gate.symlink_to(root / 'outside-lock')
            self.assertEqual(module.prune(cache, gate, apply=True,
                                          free=lambda _: 1)['removed'], 0)
            self.assertTrue(artifact.exists())

    def test_cleaner_uses_official_go_and_cache_owner(self):
        identity = type('Identity', (), dict(st_uid=1234, st_gid=1235))()
        with patch.object(module.os, 'geteuid', return_value=0), \
                patch.object(module.subprocess, 'run') as run:
            module.clean(Path('/runtime/go-build'), identity)
        args, kwargs = run.call_args
        self.assertEqual(args[0], ['/usr/bin/go', 'clean', '-cache'])
        self.assertEqual(kwargs['user'], 1234)
        self.assertEqual(kwargs['extra_groups'], [])
        self.assertEqual(kwargs['cwd'], '/')
        self.assertEqual(kwargs['env']['GOCACHE'], '/runtime/go-build')
        self.assertEqual(kwargs['env']['GOENV'], 'off')
        self.assertEqual(kwargs['env']['GOTOOLCHAIN'], 'local')

    def test_process_reference_detection_protects_cache(self):
        with tempfile.TemporaryDirectory() as temporary:
            proc = Path(temporary)
            process = proc / '123456789'
            process.mkdir()
            (process / 'environ').write_bytes(b'GOCACHE=/runtime/go-build\0')
            (process / 'cmdline').write_bytes(b'go\0build\0')
            self.assertTrue(module.referenced(Path('/runtime/go-build'), proc))


if __name__ == '__main__':
    unittest.main()
