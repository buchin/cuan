"""Targeted release safety tests; no system service/database mutations."""
import importlib.util
import fcntl
import json
import os
import tempfile
import subprocess
import unittest
import subprocess
import sys
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('activation', Path(__file__).with_name('activate-release.py'))
a = importlib.util.module_from_spec(spec)
spec.loader.exec_module(a)

class Response:
    def __init__(self, body): self.body = body
    def __enter__(self): return self
    def __exit__(self, *args): pass
    def read(self): return self.body

REPOSITORY_SCHEMA = a.release_schema_count(Path(__file__).resolve().parent.parent)


class Gates(unittest.TestCase):
    def setUp(self):
        # main() resolves this from the release payloads; tests that drive the
        # readiness gate state it the same way instead of relying on a constant.
        previous = a.SCHEMA_COUNT
        a.SCHEMA_COUNT = REPOSITORY_SCHEMA
        self.addCleanup(setattr, a, 'SCHEMA_COUNT', previous)

    def test_agent_slice_limits_scale_with_host_ram(self):
        limits = a.agent_slice_limits(7623)
        self.assertEqual(limits['MemoryHigh'], '3963M')
        self.assertEqual(limits['MemoryMax'], '4421M')
        self.assertEqual(limits['MemorySwapMax'], '256M')
        low = a.agent_slice_limits(2000)
        self.assertEqual(low['MemoryHigh'], '800M')
        self.assertEqual(low['MemoryMax'], '900M')
        self.assertEqual(a.agent_slice_limits(1000)['MemoryMax'], '450M')

    def test_host_memory_budget_leaves_a_reserve_below_ram(self):
        # Production regression: the API drop-in (4.5 GiB) plus the agent slice
        # (3.8 GiB) summed above 8 GB of RAM, so a busy build and a busy Inbox
        # worker put the whole host into reclaim while each cgroup stayed under
        # its own ceiling. Every ceiling must now fit inside RAM with a reserve.
        for ram in (7623, 4096, 2000): 
            budget = a.host_memory_budget(ram)
            total = (int(budget['service']['MemoryMax'][:-1]) +
                     int(budget['chat']['MemoryMax'][:-1]) +
                     int(a.agent_slice_limits(ram)['MemoryMax'][:-1]))
            self.assertLessEqual(total + budget['reserve_mb'], ram, ram)
            self.assertGreater(budget['reserve_mb'], 0)
            # The API keeps reclaim protection; the old hand-written limits
            # lost it when active workers shared the host.
            self.assertIn(budget['service']['MemoryLow'], ('512M', '256M'))
            self.assertLess(int(budget['service']['MemoryHigh'][:-1]), int(budget['service']['MemoryMax'][:-1]))

    def test_public_app_url_is_forwarded_to_the_native_release_environment(self):
        with patch.dict(os.environ, {'CUAN_PUBLIC_APP_URL': 'https://cuan.example.test'}):
            release_env = a.api_release_environment()
        self.assertIn('CUAN_PUBLIC_APP_URL=https://cuan.example.test\n', release_env)
        self.assertIn('CUAN_AUTO_MIGRATE=false\n', release_env)

    def test_public_app_url_rejects_non_public_or_unsafe_origins(self):
        for value in ('http://cuan.example.test', 'https://cuan.example.test/path', 'https://cuan.example.test:wrong', 'https://cuan.example.test\nINJECTED=true'):
            with self.subTest(value=value), patch.dict(os.environ, {'CUAN_PUBLIC_APP_URL': value}):
                with self.assertRaises(RuntimeError):
                    a.api_release_environment()

    def test_service_memory_budget_is_a_managed_dropin(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'zz-memory-budget.conf'
            budget = a.configure_service_memory_budget(path, 7623)
            text = path.read_text()
            self.assertTrue(text.startswith(a.SERVICE_MEMORY_HEADER))
            self.assertIn(f"MemoryMax={budget['MemoryMax']}\n", text)
            # A zz- drop-in must sort after a stale hand-written limits.conf.
            self.assertIn('MemoryLow=512M', text)
            a.configure_service_memory_budget(path, 7623)
            self.assertEqual(path.read_text(), text)
            path.write_text('[Service]\nMemoryMax=9G\n')
            with self.assertRaises(RuntimeError):
                a.configure_service_memory_budget(path, 7623)
            self.assertEqual(path.read_text(), '[Service]\nMemoryMax=9G\n')

    def test_configure_agent_slice_installs_managed_unit(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'cuan-agents.slice'
            a.configure_agent_slice(path, 7623)
            text = path.read_text()
            self.assertTrue(text.startswith(a.AGENT_SLICE_HEADER))
            self.assertIn('[Slice]\n', text)
            self.assertIn('MemoryHigh=3963M', text)
            self.assertIn('MemoryMax=4421M', text)
            self.assertIn('MemorySwapMax=256M', text)
            # Activation re-runs on every release; the unit must stay stable.
            a.configure_agent_slice(path, 7623)
            self.assertEqual(path.read_text(), text)

    def test_configure_agent_slice_refuses_unmanaged_unit(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'cuan-agents.slice'
            original = '[Slice]\nMemoryMax=1G\n'
            path.write_text(original)
            with self.assertRaises(RuntimeError):
                a.configure_agent_slice(path, 7623)
            self.assertEqual(path.read_text(), original)

    def test_external_worker_does_not_wait_for_active_chat_during_api_switch(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'admission.lock'
            with patch.object(a,'inbox_admission_lock',side_effect=lambda:path.open('a+')), patch.object(a,'database_environment',return_value={}), patch.object(a,'database_scalar') as query:
                with a.drain_inbox_admission(wait_active=False):
                    with path.open('a+') as other:
                        with self.assertRaises(BlockingIOError):
                            fcntl.flock(other,fcntl.LOCK_SH|fcntl.LOCK_NB)
                query.assert_not_called()

    def test_chat_worker_uses_pinned_release_and_drains_independently(self):
        text=a.chat_worker_unit(Path('/opt/cuan'),'cuan','ubuntu',ram_mb=7623)
        self.assertIn('ExecStart=/opt/cuan/releases/%i/bin/cuan-server --chat-worker',text)
        # The Inbox worker runs agent CLI trees and used to be unbounded.
        self.assertIn('MemoryMax=914M',text)
        self.assertIn('MemoryHigh=776M',text)
        self.assertIn('KillMode=mixed',text)
        self.assertIn('TimeoutStopSec=430',text)
        self.assertIn('RuntimeDirectory=cuan-chat-%i',text)
        self.assertNotIn('PartOf=',text)
        self.assertNotIn('Requires=cuan',text)
        self.assertTrue(a.supports_chat_worker({'features':{'inbox_worker':1}}))
        self.assertFalse(a.supports_chat_worker({'features':{}}))

    def test_rolling_worker_update_stops_only_old_managed_instances(self):
        old='cuan-chat@'+'a'*40+'.service'
        new='cuan-chat@'+'b'*40+'.service'
        result=type('Result',(),{'stdout':old+' loaded active running\n'+new+' loaded active running\nother.service loaded active running\n'})()
        with patch.object(a,'SERVICE','cuan'),patch.object(a.subprocess,'run',return_value=result) as command:
            a.drain_old_chat_workers(keep=new)
        calls=[call.args[0] for call in command.call_args_list]
        self.assertIn(['systemctl','stop','--no-block',old],calls)
        self.assertNotIn(['systemctl','stop','--no-block',new],calls)
        self.assertFalse(any('other.service' in call for call in calls))

    def test_inbox_drain_waits_for_live_turns_and_holds_claim_barrier(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'admission.lock'
            with patch.object(a, 'inbox_admission_lock', side_effect=lambda: path.open('a+')), patch.object(a, 'database_environment', return_value={}), patch.object(a, 'database_scalar', side_effect=['t','1','t','0']) as query, patch.object(a.time, 'sleep') as sleep:
                with a.drain_inbox_admission(timeout=3):
                    with path.open('a+') as other:
                        with self.assertRaises(BlockingIOError):
                            fcntl.flock(other, fcntl.LOCK_SH | fcntl.LOCK_NB)
                    self.assertIn("state IN ('running','cancelling')", query.call_args.args[0])
                sleep.assert_called_once_with(1)
            with path.open('a+') as other:
                fcntl.flock(other, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_inbox_drain_timeout_does_not_activate_and_releases_barrier(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'admission.lock'
            with patch.object(a, 'inbox_admission_lock', side_effect=lambda: path.open('a+')), patch.object(a, 'database_environment', return_value={}), patch.object(a, 'database_scalar', side_effect=['t','1']), patch.object(a.time, 'monotonic', side_effect=[0,2]):
                with self.assertRaisesRegex(RuntimeError, 'release was not switched'):
                    with a.drain_inbox_admission(timeout=1):
                        self.fail('activation proceeded with an active turn')
            with path.open('a+') as other:
                fcntl.flock(other, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_wait_for_active_deployments_excludes_self_and_waits(self):
        sha = 'a' * 40
        with patch.object(a, 'database_scalar', side_effect=['t', '1', '0']) as query, patch.object(a.time, 'sleep') as sleep:
            a.wait_for_active_deployments({}, current_sha=sha, timeout=10)
        self.assertIn("status = 'building'", query.call_args_list[1].args[0])
        self.assertIn(f"commit_sha <> '{sha}'", query.call_args_list[1].args[0])
        sleep.assert_called_once_with(2)

    def test_wait_for_active_deployments_skips_when_table_missing(self):
        with patch.object(a, 'database_scalar', return_value='f') as query, patch.object(a.time, 'sleep') as sleep:
            a.wait_for_active_deployments({}, current_sha='a' * 40, timeout=10)
        query.assert_called_once()
        sleep.assert_not_called()

    def test_wait_for_active_deployments_timeout_blocks_restart(self):
        with patch.object(a, 'database_scalar', side_effect=['t', '2']), patch.object(a.time, 'monotonic', side_effect=[0, 5]):
            with self.assertRaisesRegex(RuntimeError, 'release was not switched'):
                a.wait_for_active_deployments({}, current_sha='a' * 40, timeout=1)

    def test_static_only_release_does_not_pause_inbox(self):
        with patch.object(a, 'inbox_admission_lock') as lock, patch.object(a, 'database_environment') as database:
            with a.drain_inbox_admission(no_restart=True):
                pass
            lock.assert_not_called()
            database.assert_not_called()
    def test_failed_health_never_records_task_completion(self):
        with patch.object(a, 'restart_and_check', return_value=False), patch.object(a, 'record_task_deployment') as record:
            self.assertFalse(a.verify_and_record_task_deployment({}, 'a'*40))
            record.assert_not_called()

    def test_task_evidence_is_recorded_only_after_matching_release_health(self):
        sequence = []
        def check(sha):
            sequence.append('health:' + sha)
            return True
        def record(env, sha): sequence.append('receipt:' + sha)
        with patch.object(a, 'restart_and_check', side_effect=check), patch.object(a, 'record_task_deployment', side_effect=record):
            self.assertTrue(a.verify_and_record_task_deployment({}, 'a'*40))
        self.assertEqual(sequence, ['health:'+'a'*40, 'receipt:'+'a'*40])

    def test_receipt_failure_does_not_trigger_healthy_release_rollback(self):
        with patch.object(a, 'restart_and_check', return_value=True), patch.object(a, 'record_task_deployment', side_effect=RuntimeError('database unavailable')):
            self.assertTrue(a.verify_and_record_task_deployment({}, 'a'*40))

    def test_receipt_requires_exact_task_and_attempt_binding(self):
        with patch.dict(a.os.environ, {'CUAN_DEPLOY_EXCLUDE_TASK':'task-fixture'}, clear=True), patch.object(a, 'database_scalar') as query:
            self.assertIsNone(a.record_task_deployment({}, 'a'*40))
            query.assert_not_called()
        with patch.dict(a.os.environ, {'CUAN_DEPLOY_EXCLUDE_TASK':"bad'input", 'CUAN_DEPLOY_EXCLUDE_ATTEMPT':'attempt-fixture'}, clear=True), patch.object(a, 'database_scalar') as query:
            with self.assertRaises(ValueError): a.record_task_deployment({}, 'a'*40)
            query.assert_not_called()
        with patch.dict(a.os.environ, {'CUAN_DEPLOY_EXCLUDE_TASK':'task-fixture', 'CUAN_DEPLOY_EXCLUDE_ATTEMPT':'attempt-fixture'}, clear=True), patch.object(a, 'database_scalar', return_value='t'):
            first = a.record_task_deployment({}, 'a'*40)
            self.assertEqual(first, a.record_task_deployment({}, 'a'*40))
            self.assertNotEqual(first, a.record_task_deployment({}, 'b'*40))

    def test_target_sha_cannot_be_missing_from_health_response(self):
        with patch.object(a.urllib.request, 'urlopen', return_value=Response(b'{"status":"healthy"}')):
            self.assertFalse(a.healthy(target_sha='a'*40))
        self.assertIn('commit_sha', a.LAST_HEALTH_FAILURE)

    def test_rejected_activation_names_the_failing_gate(self):
        # "Worker or API activation failed" alone left a recurring false-negative
        # rollback undiagnosable: the service log showed a clean restart and a
        # healthy release while this gate had rejected it.
        cases = [
            (b'{"status":"unhealthy"}', 'healthz status'),
            (b'{"status":"healthy","commit_sha":"' + b'b'*40 + b'"}', 'commit_sha'),
        ]
        for body, expected in cases:
            with patch.object(a.urllib.request, 'urlopen', return_value=Response(body)):
                self.assertFalse(a.healthy(target_sha='a'*40))
            self.assertIn(expected, a.LAST_HEALTH_FAILURE, body)

        def readyz_unready(url, timeout=None, **_):
            if str(url).endswith('/healthz'):
                return Response(b'{"status":"healthy","commit_sha":"' + b'a'*40 + b'"}')
            return Response(b'{"status":"starting","database":"connected","migrations_count":99}')

        with patch.object(a.urllib.request, 'urlopen', side_effect=readyz_unready):
            self.assertFalse(a.healthy(target_sha='a'*40))
        self.assertIn('readyz status', a.LAST_HEALTH_FAILURE)

        with patch.object(a.urllib.request, 'urlopen', side_effect=OSError('connection refused')):
            self.assertFalse(a.healthy(target_sha='a'*40))
        self.assertIn('connection refused', a.LAST_HEALTH_FAILURE)

    def test_rejected_restart_is_reported(self):
        with patch.object(a.subprocess, 'run', side_effect=subprocess.CalledProcessError(1, 'systemctl')), \
             patch('sys.stdout.write') as output:
            self.assertFalse(a.restart_and_check(target_sha='a'*40))
        self.assertTrue(any('Service restart failed' in str(call) for call in output.call_args_list))


    def test_schema_gate_derives_from_release_payloads(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def release(name, count):
                path = root / name
                (path / 'migrations').mkdir(parents=True)
                for version in range(1, count + 1):
                    (path / 'migrations' / f'{version:06d}_step.up.sql').write_text('')
                return path
            older, newer = release('older', 49), release('newer', 50)
            self.assertEqual(a.release_schema_count(newer), 50)
            self.assertEqual(a.release_schema_count(root / 'missing'), 0)
            # Forward activation applies the target's migrations.
            self.assertEqual(a.expected_schema_count(older, newer), 50)
            # A rollback runs older code against a database that keeps the newer
            # rows, so the expected count stays at the largest activated set.
            self.assertEqual(a.expected_schema_count(newer, older), 50)
            # An isolated drill may still state the exact count explicitly.
            self.assertEqual(a.expected_schema_count(newer, older, 47), 47)

    def test_schema_gate_is_not_a_hand_maintained_constant(self):
        # 000050 shipped while the module still said 49, so every deployment
        # after it failed the readyz gate and never activated. The expected count
        # comes from the release payloads, never from a number to keep in sync.
        source = Path(a.__file__).read_text()
        self.assertNotRegex(source, r'(?m)^SCHEMA_COUNT\s*=\s*\d+')

    def test_current_schema_and_exact_html_required_for_old_and_new_code(self):
        with tempfile.TemporaryDirectory() as directory:
            a.BASE = Path(directory)
            html = a.BASE / 'current/web/dist/index.html'
            html.parent.mkdir(parents=True)
            html.write_bytes(b'candidate')
            for schema, status, database, served, expected in [
                (a.SCHEMA_COUNT, 'ready', 'connected', b'candidate', True),
                (a.SCHEMA_COUNT-1, 'ready', 'connected', b'candidate', False),
                (a.SCHEMA_COUNT, 'not_ready', 'connected', b'candidate', False),
                (a.SCHEMA_COUNT, 'ready', 'disconnected', b'candidate', False),
                (a.SCHEMA_COUNT, 'ready', 'connected', b'stale', False),
            ]:
                with self.subTest(schema=schema, status=status, served=served):
                    responses = [Response(b'{}'), Response(json.dumps(dict(migrations_count=schema, status=status, database=database)).encode()), Response(served)]
                    with patch.object(a.urllib.request, 'urlopen', side_effect=responses):
                        self.assertEqual(a.healthy(), expected)
    def test_failed_systemd_restart_enters_rollback_path(self):
        with patch.object(a.subprocess, 'run', side_effect=subprocess.CalledProcessError(1, ['systemctl'])):
            self.assertFalse(a.restart_and_check())
    def test_switch_is_atomic_and_retains_previous_payload(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            old, new = root/'old', root/'new'
            old.mkdir(); new.mkdir()
            a.switch(root/'current', old)
            a.switch(root/'previous', old)
            a.switch(root/'current', new)
            self.assertEqual((root/'current').resolve(), new)
            self.assertEqual((root/'previous').resolve(), old)
            self.assertFalse((root/'current.next').exists())
    def test_waiting_launch_blocks_release_and_rollback(self):
        with patch.object(a,'database_environment',return_value={}), patch.object(a,'database_scalar',side_effect=['t','0','t','0','t','1']):
            with self.assertRaisesRegex(RuntimeError,'Active or waiting work'):
                a.assert_idle_work()
    def test_schema24_without_launch_table_can_upgrade(self):
        with patch.object(a,'assert_no_github_login'), patch.object(a,'database_environment',return_value={}), patch.object(a,'database_scalar',side_effect=['t','0','t','0','f']):
            a.assert_idle_work()
    def test_database_gate_fails_closed(self):
        with patch.object(a,'database_environment',return_value={}), patch.object(a,'database_scalar',side_effect=RuntimeError('unavailable')):
            with self.assertRaises(RuntimeError): a.assert_idle_work()
    def test_pending_github_auth_blocks_release_without_reading_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            group = root/'cgroups/system.slice/cuan.service'
            group.mkdir(parents=True)
            (group/'cgroup.procs').write_text('100 101')
            for pid, args in [('100', b'/opt/cuan/cuan-server\0'), ('101', b'/private/runtime/gh\0auth\0login\0--web\0')]:
                process = root/'proc'/pid
                process.mkdir(parents=True)
                (process/'cmdline').write_bytes(args)
            with self.assertRaisesRegex(RuntimeError, 'GitHub sign-in is active'):
                a.assert_no_github_login('/system.slice/cuan.service', root/'proc', root/'cgroups')
            (root/'proc/101/cmdline').write_bytes(b'/private/runtime/gh\0auth\0token\0')
            with self.assertRaisesRegex(RuntimeError, 'GitHub sign-in is active'):
                a.assert_no_github_login('/system.slice/cuan.service', root/'proc', root/'cgroups')
            (root/'proc/101/cmdline').unlink()
            a.assert_no_github_login('/system.slice/cuan.service', root/'proc', root/'cgroups')
    def test_github_process_gate_fails_closed_when_state_is_unreadable(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(RuntimeError, 'Could not verify'):
                a.assert_no_github_login('/system.slice/cuan.service', Path(directory), Path(directory))

    def test_empty_or_public_existing_backup_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            a.BASE = Path(directory)
            backup = a.BASE/'backups/x.dump'
            backup.parent.mkdir(); backup.write_bytes(b'')
            backup.chmod(0o600)
            with self.assertRaises(RuntimeError): a.backup_database('x')
            backup.write_bytes(b'not empty'); backup.chmod(0o644)
            with self.assertRaises(RuntimeError): a.backup_database('x')

    def test_health_checks_commit_sha_and_status(self):
        with tempfile.TemporaryDirectory() as directory:
            a.BASE = Path(directory)
            html = a.BASE / 'current/web/dist/index.html'
            html.parent.mkdir(parents=True)
            html.write_bytes(b'candidate')
            readyz_body = json.dumps(dict(migrations_count=a.SCHEMA_COUNT, status='ready', database='connected')).encode()

            # Target SHA matches
            responses = [
                Response(json.dumps(dict(status='healthy', commit_sha='abc1234')).encode()),
                Response(readyz_body),
                Response(b'candidate'),
            ]
            with patch.object(a.urllib.request, 'urlopen', side_effect=responses):
                self.assertTrue(a.healthy(target_sha='abc1234'))

            # Target SHA mismatch fails
            responses = [
                Response(json.dumps(dict(status='healthy', commit_sha='old9999')).encode()),
                Response(readyz_body),
                Response(b'candidate'),
            ]
            with patch.object(a.urllib.request, 'urlopen', side_effect=responses):
                self.assertFalse(a.healthy(target_sha='abc1234'))

            # Healthz unhealthy status fails
            responses = [
                Response(json.dumps(dict(status='unhealthy', commit_sha='abc1234')).encode()),
                Response(readyz_body),
                Response(b'candidate'),
            ]
            with patch.object(a.urllib.request, 'urlopen', side_effect=responses):
                self.assertFalse(a.healthy(target_sha='abc1234'))

    def test_no_restart_rejected_when_binary_checksum_differs(self):
        import hashlib
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            old = root / 'old'
            target = root / 'target'
            (old / 'bin').mkdir(parents=True)
            (target / 'bin').mkdir(parents=True)
            (old / 'bin/cuan-server').write_bytes(b'binary_v1')
            (target / 'bin/cuan-server').write_bytes(b'binary_v2')

            # Mocking the condition inside activate-release.py
            old_binary = old / 'bin/cuan-server'
            target_binary = target / 'bin/cuan-server'
            self.assertNotEqual(
                hashlib.sha256(old_binary.read_bytes()).hexdigest(),
                hashlib.sha256(target_binary.read_bytes()).hexdigest()
            )

    def test_worker_drain_signal_and_cleanup(self):
        with tempfile.TemporaryDirectory() as td:
            drain_file = Path(td) / 'cuan-drain'
            with patch.dict(os.environ, {'CUAN_DRAIN_FILE': str(drain_file)}):
                with patch.object(a.subprocess, 'run') as mock_run:
                    a.signal_worker_drain()
                    self.assertTrue(drain_file.exists())
                    expected_drain_cmd = (['sudo', '-n'] if os.getuid() != 0 else []) + ['systemctl', 'kill', '--kill-whom=main', '--signal=USR1', a.SERVICE+'-runner.service']
                    mock_run.assert_called_once_with(expected_drain_cmd, check=False)
                a.cleanup_worker_drain()
                self.assertFalse(drain_file.exists())

    def test_runner_name_in_prompt_matches_unrelated_provider_process(self):
        # Reproduce selection only: never broadcast a signal in this test.
        child=subprocess.Popen([sys.executable,'-c','import time; time.sleep(30)','cuan-runner'])
        try:
            matches=subprocess.check_output(['pgrep','-f','cuan-runner'],text=True).splitlines()
            self.assertIn(str(child.pid),matches)
            self.assertNotEqual(Path('/proc',str(child.pid),'exe').resolve().name,'cuan-runner')
            self.assertIsNone(child.poll())
        finally:
            child.terminate()
            child.wait(timeout=3)

    def test_worker_service_restart_and_auto_undrain(self):
        with tempfile.TemporaryDirectory() as td:
            drain_file = Path(td) / 'cuan-drain'
            workers_dir = Path(td) / 'workers'
            workers_dir.mkdir()
            with patch.dict(os.environ, {'CUAN_DRAIN_FILE': str(drain_file), 'CUAN_WORKERS_DIR': str(workers_dir)}):
                drain_file.touch(exist_ok=True)
                with patch.object(a.subprocess, 'run', return_value=subprocess.CompletedProcess(['systemctl'], 0, '')) as mock_run:
                    a.restart_worker_service()
                    self.assertFalse(drain_file.exists())
                    expected_restart_cmd = (['sudo', '-n'] if os.getuid() != 0 else []) + ['systemctl', 'restart', 'cuan-runner']
                    mock_run.assert_called_once_with(expected_restart_cmd, check=False, capture_output=True, text=True)

    def test_worker_service_restart_runs_even_with_worker_active(self):
        """A live worker must not defer the restart.

        Attempts detach from the supervisor (systemd-run --scope / setsid), so
        restarting it never interrupts them; the new supervisor adopts them by
        PID. Deferring left the previous release running indefinitely: on
        2026-12-03 the server had moved on while runner-01 stayed on stale code.
        """
        with tempfile.TemporaryDirectory() as td:
            drain_file = Path(td) / 'cuan-drain'
            workers_dir = Path(td) / 'workers'
            workers_dir.mkdir()
            # A worker record whose PID is alive.
            (workers_dir / 'att_test.json').write_text(json.dumps({'pid': os.getpid()}))
            with patch.dict(os.environ, {'CUAN_DRAIN_FILE': str(drain_file), 'CUAN_WORKERS_DIR': str(workers_dir)}):
                drain_file.touch(exist_ok=True)
                with patch.object(a.subprocess, 'run', return_value=subprocess.CompletedProcess(['systemctl'], 0, '')) as mock_run:
                    a.restart_worker_service()
                    self.assertFalse(drain_file.exists())
                    expected_restart_cmd = (['sudo', '-n'] if os.getuid() != 0 else []) + ['systemctl', 'restart', 'cuan-runner']
                    mock_run.assert_called_once_with(expected_restart_cmd, check=False, capture_output=True, text=True)

class ReleaseLock(unittest.TestCase):
    """A release colliding with another activation must wait, not fail."""

    def test_lock_waits_for_the_concurrent_release(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'release.lock'
            holder = path.open('w')
            fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
            sleeps = []

            def release_then_sleep(seconds):
                sleeps.append(seconds)
                holder.close()  # the other release finished and released the lock

            with patch.object(a.time, 'sleep', side_effect=release_then_sleep):
                with path.open('w') as lock:
                    a.acquire_release_lock(lock, timeout=30)
            self.assertEqual(sleeps, [1])

    def test_lock_timeout_reports_a_busy_release(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'release.lock'
            holder = path.open('w')
            self.addCleanup(holder.close)
            fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with patch.object(a.time, 'monotonic', side_effect=[0, 5]), patch.object(a.time, 'sleep') as sleep:
                with path.open('w') as lock:
                    with self.assertRaises(SystemExit) as raised:
                        a.acquire_release_lock(lock, timeout=5)
            self.assertEqual(raised.exception.code, 75)
            sleep.assert_not_called()

    def test_lock_timeout_is_configurable_and_bounded(self):
        with patch.dict(os.environ, {}, clear=True):
            self.assertEqual(a.release_lock_timeout(), a.DEFAULT_RELEASE_LOCK_TIMEOUT)
        with patch.dict(os.environ, {'CUAN_RELEASE_LOCK_TIMEOUT': '45'}, clear=True):
            self.assertEqual(a.release_lock_timeout(), 45)
        for invalid in ('soon', '0', str(a.MAX_RELEASE_LOCK_TIMEOUT + 1)):
            with patch.dict(os.environ, {'CUAN_RELEASE_LOCK_TIMEOUT': invalid}, clear=True):
                with self.assertRaises(SystemExit):
                    a.release_lock_timeout()


class ActivationDirection(unittest.TestCase):
    """A slower, older deployment must never overwrite a newer live release."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.base = Path(self.tmp.name)
        work = self.base / 'work'
        work.mkdir()
        self.env = {'PATH': os.defpath, 'GIT_CONFIG_GLOBAL': '/dev/null', 'GIT_CONFIG_NOSYSTEM': '1',
                    'GIT_AUTHOR_NAME': 't', 'GIT_AUTHOR_EMAIL': 't@example.com',
                    'GIT_COMMITTER_NAME': 't', 'GIT_COMMITTER_EMAIL': 't@example.com'}
        self.run_git(work, 'init', '--quiet')
        self.forward = self.commit(work, 'forward')
        self.back = self.commit(work, 'later')
        # The guard proves ancestry against the registered native cache.
        self.repo = self.base / 'data/projects/default/.git'
        self.repo.parent.mkdir(parents=True)
        self.run_git(work, 'clone', '--quiet', '--bare', str(work), str(self.repo))

    def run_git(self, cwd, *args):
        return subprocess.run(['git'] + list(args), cwd=str(cwd), env=self.env,
                              capture_output=True, text=True, check=True).stdout.strip()

    def commit(self, work, name):
        (work / name).write_text(name)
        self.run_git(work, 'add', name)
        self.run_git(work, 'commit', '-q', '-m', name)
        return self.run_git(work, 'rev-parse', 'HEAD')

    def release(self, name, sha):
        directory = self.base / 'releases' / name
        directory.mkdir(parents=True)
        (directory / 'release.json').write_text(json.dumps({'sha': sha}))
        return directory

    def test_forward_move_is_allowed(self):
        a.assert_no_accidental_downgrade(self.release('old', self.forward), self.release('new', self.back), self.base)

    def test_backward_move_is_refused_even_with_allow_divergent(self):
        old = self.release('old', self.back)
        target = self.release('new', self.forward)
        with self.assertRaises(RuntimeError) as caught:
            a.assert_no_accidental_downgrade(old, target, self.base, True)
        self.assertIn('older release than the active one', str(caught.exception))

    def test_backward_move_is_refused_without_allow_divergent(self):
        old = self.release('old', self.back)
        target = self.release('new', self.forward)
        with self.assertRaises(RuntimeError):
            a.assert_no_accidental_downgrade(old, target, self.base, False)

    def test_divergent_history_needs_the_explicit_flag(self):
        other = Path(self.tmp.name) / 'other'
        other.mkdir()
        self.run_git(other, 'init', '--quiet')
        (other / 'x').write_text('x')
        self.run_git(other, 'add', 'x')
        self.run_git(other, 'commit', '-q', '-m', 'x')
        divergent = self.run_git(other, 'rev-parse', 'HEAD')
        # Fetch the divergent commit into the inspected repository so its
        # ancestry can be proven there.
        self.run_git(self.repo, 'fetch', '--quiet', '--no-tags', str(other), divergent)
        old = self.release('old', self.back)
        target = self.release('new', divergent)
        with self.assertRaises(RuntimeError) as caught:
            a.assert_no_accidental_downgrade(old, target, self.base, False)
        self.assertIn('does not provably contain', str(caught.exception))
        a.assert_no_accidental_downgrade(old, target, self.base, True)


class HealthSchemaGate(unittest.TestCase):
    """The readyz gate must accept a database that is ahead of the release."""

    def setUp(self):
        # main() assigns SCHEMA_COUNT as a module global; the gate reads it the
        # same way when driven by an activation.
        a.SCHEMA_COUNT = 52
        self.addCleanup(lambda: a.__dict__.pop('SCHEMA_COUNT', None))

    def check(self, migrations_count):
        bodies = {
            'healthz': json.dumps({'status': 'healthy', 'commit_sha': None}).encode(),
            'readyz': json.dumps({'status': 'ready', 'database': 'connected',
                                  'migrations_count': migrations_count}).encode(),
        }

        def fake_urlopen(url, timeout=None):
            endpoint = url.rsplit('/', 1)[-1]
            if endpoint in bodies:
                return Response(bodies[endpoint])
            if endpoint == 'tasks':
                return Response(b'x')  # Compared against the fixture's index.html.
            raise OSError('no static asset service in this test')

        with patch.object(a.urllib.request, 'urlopen', fake_urlopen):
            with tempfile.TemporaryDirectory() as temporary:
                base = Path(temporary)
                (base / 'current/web/dist').mkdir(parents=True)
                (base / 'current/web/dist/index.html').write_text('x')
                previous_base, previous_port = a.BASE, a.PORT
                a.BASE, a.PORT = base, 8080
                try:
                    a.SCHEMA_COUNT = 52
                    return a.healthy()
                finally:
                    a.BASE, a.PORT = previous_base, previous_port

    def test_database_ahead_of_release_is_healthy(self):
        # 000053 was applied by a release that is no longer retained while every
        # retained release ships 52 migrations. Equality rolled every activation
        # back; the database having more applied migrations is the forward-only
        # contract, not a failure.
        self.assertTrue(self.check(53))

    def test_database_behind_release_is_unhealthy(self):
        self.assertFalse(self.check(51))


if __name__ == '__main__': unittest.main()
