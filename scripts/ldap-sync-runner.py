#!/usr/bin/env python3
"""Run LDAP sync under a shared volume lock; preview retention unless opted in."""
import argparse
import contextlib
import fcntl
import json
import math
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import time

MARKER = '.ldap-sync-completed.json'

@contextlib.contextmanager
def locked(root):
    if root.is_symlink() or not root.is_dir():
        raise ValueError('output root must be an existing real directory')
    fd = os.open(root / '.ldap-sync.lock', os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
            raise ValueError('lock must be a regular file with one link')
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield fd
    finally:
        os.close(fd)  # Never unlink: all callers must use the same inode.

def completed(root):
    records = []
    for path in root.glob('run.*'):
        if path.is_symlink() or not path.is_dir():
            continue
        marker = path / MARKER
        try:
            if marker.is_symlink() or not marker.is_file():
                continue
            data = json.loads(marker.read_text())
            stamp = data['completed_at']
            if (data.get('version') != 1 or data.get('mode') not in ('apply', 'dry-run')
                    or not isinstance(stamp, (int, float)) or isinstance(stamp, bool)
                    or not math.isfinite(stamp) or stamp <= 0):
                continue
            if any(p.is_symlink() or not p.is_file() for p in path.iterdir()):
                continue
            records.append((stamp, path, data['mode']))
        except (OSError, ValueError, KeyError, TypeError):
            continue
    return records

def cleanup(root, days, delete=False):
    records = completed(root)
    keep = {max((r for r in records if r[2] == mode), default=(0, None, mode))[1]
            for mode in ('apply', 'dry-run')}
    cutoff = time.time() - days * 86400
    for stamp, path, _ in sorted(records):
        if stamp < cutoff and path not in keep:
            print(('Deleting ' if delete else 'Would delete ') + path.name, flush=True)
            if delete:
                shutil.rmtree(path)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('operation', choices=['run', 'cleanup'])
    parser.add_argument('--output-root', required=True, type=Path)
    parser.add_argument('--retention-days', type=int, required=True)
    parser.add_argument('--delete-expired', action='store_true')
    # Keep script arguments separate: wrapper flags cannot be smuggled after --.
    argv = sys.argv[1:]
    split = argv.index('--') if '--' in argv else len(argv)
    options = parser.parse_args(argv[:split])
    args = argv[split + 1:]
    if options.retention_days < 1:
        parser.error('retention must be at least one day')
    if options.operation == 'cleanup' and args:
        parser.error('cleanup takes no script arguments')
    if options.operation == 'run':
        if sum(a in ('--apply', '--dry-run') for a in args) != 1:
            parser.error('pass exactly one explicit --apply or --dry-run after --')
        if any(a.split('=')[0] in ('--output-dir', '--rollback', '--help', '-h') for a in args):
            parser.error('output directory and rollback cannot be overridden')
    os.umask(0o077)
    try:
        with locked(options.output_root) as fd:
            cleanup(options.output_root, options.retention_days, options.delete_expired)
            if options.operation == 'cleanup':
                return 0
            run_dir = Path(tempfile.mkdtemp(prefix='run.', dir=options.output_root))
            script = Path(__file__).resolve().with_name('sync-ldap-cost-centers.sh')
            # Keep the lock in the child even if the parent is killed.
            result = subprocess.run(['bash', str(script), *args, '--output-dir', str(run_dir)], pass_fds=(fd,))
            if result.returncode:
                return result.returncode if result.returncode > 0 else 128 - result.returncode
            with (run_dir / MARKER).open('x') as output:
                json.dump({'version': 1, 'mode': 'apply' if '--apply' in args else 'dry-run',
                           'completed_at': time.time()}, output)
            return 0
    except BlockingIOError:
        print('Another LDAP sync or cleanup holds the output-volume lock.', file=sys.stderr)
        return 75
    except (OSError, ValueError) as error:
        print(f'LDAP runner refused: {error}', file=sys.stderr)
        return 1

if __name__ == '__main__':
    sys.exit(main())
