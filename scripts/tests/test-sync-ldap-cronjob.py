#!/usr/bin/env python3
"""Exercise the exact suspended CronJob shell offline. Requires Docker and Ruby YAML."""
import json
import pathlib
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[2]
IMAGE = 'enmaas-ldap-sync:cronjob-test'

def run(args, **kw):
    return subprocess.run(args, check=True, text=True, capture_output=True, **kw).stdout


def main():
    docs = json.loads(run(['ruby', '-ryaml', '-rjson', '-e',
        'puts JSON.generate(YAML.load_stream(File.read(ARGV[0])))',
        str(ROOT/'deploy/ldap-sync/cronjob-draft/workload.yaml')]))
    job = next(d for d in docs if d and d['kind'] == 'CronJob')
    pod = job['spec']['jobTemplate']['spec']['template']['spec']
    c = pod['containers'][0]
    assert job['spec']['suspend'] is True
    assert pod['automountServiceAccountToken'] is False
    assert c['securityContext']['readOnlyRootFilesystem'] is True
    assert c['image'].startswith('registry.invalid/')
    assert '--dry-run' in c['args'][0] and '--apply' not in c['args'][0]
    run(['docker','build','-q','-f','deploy/ldap-sync/Dockerfile','-t',IMAGE,'.'],cwd=ROOT)
    with tempfile.TemporaryDirectory() as directory:
        root = pathlib.Path(directory)
        for d in ['ldap','database','bin']:
            (root/d).mkdir(mode=0o755)
        (root/'ldap/password').write_text('synthetic-password\n')
        (root/'ldap/ca.crt').write_text('synthetic-ca\n')
        (root/'database/url').write_text('postgres://fake:fake@db.invalid/fake\n')
        for f in [root/'ldap/password',root/'ldap/ca.crt',root/'database/url']:
            f.chmod(0o444)
        (root/'bin/ldapsearch').write_text('''#!/bin/bash
set -eu
password=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = -y ]; then password="$2"; shift; fi
  shift
done
[ "$(stat -c %a "$password")" = 600 ]
[ "$(cat "$password")" = synthetic-password ]
[ -r "$LDAPTLS_CACERT" ]
if [ "${FAIL_LDAP:-0}" = 1 ]; then exit 1; fi
printf 'dn: uid=demo,dc=test\nrhatUUID: 11111111-1111-4111-8111-111111111111\ngivenName: Demo\nsn: User\n\n'
''')
        (root/'bin/psql').write_text('#!/bin/bash\necho DATABASE_MUST_NOT_BE_CALLED >&2\nexit 99\n')
        for f in (root/'bin').iterdir(): f.chmod(0o755)
        # Wrap only to assert outcomes after the exact embedded command exits.
        (root/'command.sh').write_text(c['args'][0])
        (root/'command.sh').chmod(0o444)
        base=['docker','run','--rm','--network','none','--read-only','--user','100123:0',
              '--cap-drop','ALL','--security-opt','no-new-privileges',
              '--tmpfs','/tmp:rw,mode=1777','--tmpfs','/output:rw,mode=1777',
              '-v',str(root/'ldap')+':/secrets/ldap:ro',
              '-v',str(root/'database')+':/secrets/database:ro',
              '-v',str(root/'bin')+':/testbin:ro',
              '-v',str(root/'command.sh')+':/command.sh:ro',
              '-e','HOME=/tmp','-e','TMPDIR=/tmp',
              '-e','PATH=/testbin:/usr/local/bin:/usr/bin:/bin',
              '--entrypoint','/bin/bash']
        assertions='''set -eu
bash /command.sh
! find /tmp -name 'ldap-sync.*' | grep -q .
find /output -name '*.csv' | grep -q .
find /output -name '.ldap-sync-completed.json' | grep -q .
test -f /output/.ldap-sync.lock
find /output -type f ! -perm 600 | grep -q . && exit 1
exit 0
'''
        output=run(base+[IMAGE,'-c',assertions])
        assert 'Dry run only' in output
        assert 'DATABASE_MUST_NOT_BE_CALLED' not in output
        result=subprocess.run(base+['-e','FAIL_LDAP=1',IMAGE,'-c',
            'bash /command.sh; status=$?; test "$status" -ne 0 || exit 1; '
            '! find /tmp -name "ldap-sync.*" | grep -q . || exit 1; '
            '! find /output -name ".ldap-sync-completed.json" | grep -q .'],capture_output=True,text=True)
        assert result.returncode == 0, result.stderr
        assert 'DATABASE_MUST_NOT_BE_CALLED' not in result.stderr
    print('PASS exact CronJob shell, synthetic secret copies, non-root/read-only runtime, private output, dry-run, failure cleanup')

if __name__ == '__main__':
    main()
