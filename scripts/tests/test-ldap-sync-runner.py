#!/usr/bin/env python3
"""Offline retention and cross-process lock regression tests; temporary data only."""
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

SOURCE = Path(__file__).resolve().parents[1] / 'ldap-sync-runner.py'
spec = importlib.util.spec_from_file_location('runner', SOURCE)
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)

class Tests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name) / 'output'
        self.root.mkdir()
        self.script = Path(self.tmp.name) / SOURCE.name
        shutil.copy(SOURCE, self.script)
        self.child = self.script.with_name('sync-ldap-cost-centers.sh')
        self.child.write_text('exit 0\n')

    def tearDown(self):
        self.tmp.cleanup()

    def call(self, operation='cleanup', *args):
        return subprocess.run(self.command(operation, *args), capture_output=True, text=True)

    def command(self, operation, *args):
        return [sys.executable, str(self.script), operation, '--output-root', str(self.root),
                '--retention-days', '7', *args]

    def record(self, name, days, mode='apply'):
        p = self.root / ('run.' + name)
        p.mkdir()
        (p / 'backup.sql').write_text('synthetic')
        (p / runner.MARKER).write_text(json.dumps(dict(version=1, mode=mode, completed_at=time.time()-days*86400)))
        return p

    def test_preview_and_opt_in_preserve_latest_each_mode(self):
        old = self.record('old', 30)
        latest = self.record('latest', 20)
        dry = self.record('dry', 15, 'dry-run')
        dryold = self.record('dryold', 40, 'dry-run')
        recent = self.record('recent', 1, 'dry-run')
        self.assertEqual(self.call().returncode, 0)
        self.assertTrue(old.exists())
        self.assertEqual(self.call('cleanup', '--delete-expired').returncode, 0)
        self.assertFalse(old.exists())
        self.assertFalse(dryold.exists())
        self.assertFalse(dry.exists())
        self.assertTrue(latest.exists())
        self.assertTrue(recent.exists())

    def test_unknown_failed_symlink_nested_and_malformed_are_preserved(self):
        self.record('latest', 1)
        unknown = self.root / 'run.unknown'; unknown.mkdir()
        bad = self.record('bad', 30); (bad / runner.MARKER).write_text('broken')
        nested = self.record('nested', 30); (nested / 'directory').mkdir()
        outside = Path(self.tmp.name) / 'outside'; outside.mkdir()
        (outside / 'important').write_text('keep')
        link = self.root / 'run.link'; link.symlink_to(outside, target_is_directory=True)
        linked = self.record('linked', 30); (linked / 'link').symlink_to(outside / 'important')
        self.assertEqual(self.call('cleanup', '--delete-expired').returncode, 0)
        for p in [unknown, bad, nested, link, linked, outside / 'important']:
            self.assertTrue(p.exists())

    def test_lock_contention_blocks_run_and_cleanup(self):
        with runner.locked(self.root):
            self.assertEqual(self.call().returncode, 75)
            self.assertEqual(self.call('run', '--', '--dry-run').returncode, 75)
            self.assertEqual(list(self.root.glob('run.*')), [])
        self.assertEqual(self.call().returncode, 0)

    def test_success_marker_failure_no_marker_and_private_modes(self):
        self.assertEqual(self.call('run', '--', '--dry-run').returncode, 0)
        p = next(self.root.glob('run.*'))
        self.assertEqual(json.loads((p / runner.MARKER).read_text())['mode'], 'dry-run')
        self.assertEqual(p.stat().st_mode & 0o777, 0o700)
        self.assertEqual((p / runner.MARKER).stat().st_mode & 0o777, 0o600)
        self.child.write_text('exit 9\n')
        self.assertEqual(self.call('run', '--', '--apply').returncode, 9)
        self.assertEqual(len(list(self.root.glob('run.*/' + runner.MARKER))), 1)

    def test_invalid_arguments_and_symlink_lock(self):
        for args in [[], ['--apply', '--dry-run'], ['--dry-run', '--help'], ['--apply', '--output-dir', '/tmp']]:
            self.assertNotEqual(self.call('run', '--', *args).returncode, 0)
        (self.root / '.ldap-sync.lock').symlink_to(self.script)
        self.assertNotEqual(self.call().returncode, 0)

    def test_killed_parent_does_not_unlock_running_child(self):
        ready = Path(self.tmp.name) / 'ready'
        self.child.write_text(f'touch "{ready}"\nsleep 2\n')
        process = subprocess.Popen(self.command('run', '--', '--dry-run'), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 3
            while not ready.exists() and time.monotonic() < deadline:
                time.sleep(.01)
            self.assertTrue(ready.exists())
            process.kill(); process.wait()
            self.assertEqual(self.call().returncode, 75)
            time.sleep(2.1)
            self.assertEqual(self.call().returncode, 0)
            self.assertEqual(list(self.root.glob('run.*/' + runner.MARKER)), [])
        finally:
            if process.poll() is None:
                process.kill(); process.wait()

if __name__ == '__main__':
    unittest.main()
