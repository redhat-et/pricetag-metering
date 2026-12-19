#!/usr/bin/env python3
"""Real PostgreSQL regression test using synthetic LDAP, never external services.

Requires Docker. Builds the sync image, starts an isolated PostgreSQL 16 container
without published ports, and removes the disposable database on exit.
"""
import json
import pathlib
import re
import subprocess
import tempfile
import time
import uuid

ROOT = pathlib.Path(__file__).resolve().parents[2]
IMAGE = 'enmaas-ldap-sync:local-test'
DB = 'enmaas-ldap-test-' + uuid.uuid4().hex[:10]


def command(args, **kwargs):
    return subprocess.run(args, text=True, capture_output=True, check=True, **kwargs).stdout.strip()


def sql(query):
    return command(['docker', 'exec', '-i', DB, 'psql', '-U', 'postgres', '-d', 'ldap_test', '-X', '-qAt', '-v', 'ON_ERROR_STOP=1'], input=query)


def snapshot():
    return sql('SELECT row_to_json(p)::text FROM partner_users p ORDER BY user_id;')


def check(condition, description):
    if not condition:
        raise AssertionError(description)
    print('PASS ' + description, flush=True)


A = '11111111-1111-4111-8111-111111111111'
B = '22222222-2222-4222-8222-222222222222'
C = '33333333-3333-4333-8333-333333333333'
D = '44444444-4444-4444-8444-444444444444'


def record(uid, login, manager=''):
    return f'''dn: uid={login},dc=test
rhatUUID: {uid}
uid: {login}
mail: {login}@example.test
givenName: {login}
sn: Example
rhatCostCenter: NEW-100
rhatJobTitle: Engineer
manager: {manager}

'''


def main():
    print('Building local sync image', flush=True)
    command(['docker', 'build', '-q', '-f', 'deploy/ldap-sync/Dockerfile', '-t', IMAGE, '.'], cwd=ROOT)
    try:
        command(['docker', 'run', '-d', '--name', DB, '--network', 'none',
                 '--tmpfs', '/var/lib/postgresql/data:rw',
                 '-e', 'POSTGRES_HOST_AUTH_METHOD=trust', '-e', 'POSTGRES_DB=ldap_test', 'postgres:16'])
        for _ in range(60):
            if subprocess.run(['docker', 'exec', DB, 'pg_isready', '-U', 'postgres'], capture_output=True).returncode == 0:
                break
            time.sleep(1)
        else:
            raise RuntimeError('Local PostgreSQL did not become ready')
        # Use the actual application migration statements, including constraints
        # and indexes, rather than maintaining a simplified test schema.
        source = (ROOT / 'internal/storage/partner_users.go').read_text()
        migration = source.split('func (s *Store) migratePartnerUsers(', 1)[1].split('for _, statement := range statements', 1)[0]
        statements = re.findall(r'`([^`]+)`', migration)
        expected = json.loads((ROOT / 'scripts/tests/fixtures/partner-user-migrations.json').read_text())
        if statements != expected:
            raise RuntimeError('Partner-user migration set changed; review and update the complete fixture before testing')
        sql(';\n'.join(statements) + ';')
        for uid, login in [(A, 'alice'), (B, 'bob'), (D, 'untouched')]:
            tags = json.dumps({'email': login+'@example.test', 'first_name': 'Old', 'last_name': 'Name', 'cost_center': 'OLD', 'keep_me': 'preserved'})
            sql(f"INSERT INTO partner_users(user_id,tags,created_by,updated_by) VALUES ('{uid}','{tags}','test','test');")
        original = snapshot()
        with tempfile.TemporaryDirectory(prefix='enmaas-ldap-db-test-') as directory:
            root = pathlib.Path(directory)
            (root/'directory.ldif').write_text(record(A, 'alice', 'uid=bob,dc=test') + record(B, 'bob') + record(C, 'carol'))
            (root/'stub.ldif').write_text(record(A, 'alice', 'uid=carol,dc=test') + record(C, 'carol'))
            (root/'empty.ldif').write_text('')

            def sync(label, fixture='directory.ldif', fields='directory', extra=(), success=True):
                result = subprocess.run(['docker', 'run', '--rm', '--network', 'container:'+DB,
                    '--read-only', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges',
                    '--tmpfs', '/tmp:rw,mode=1777', '-v', str(root)+':/test',
                    '-e', 'DATABASE_URL=postgres://postgres@127.0.0.1/ldap_test?sslmode=disable',
                    '--entrypoint', '/bin/bash', IMAGE, '/app/scripts/sync-ldap-cost-centers.sh',
                    '--ldif', '/test/'+fixture, '--output-dir', '/test/'+label, '--fields', fields,
                    *extra], text=True, capture_output=True)
                if (result.returncode == 0) != success:
                    raise AssertionError(label+' unexpected result\n'+result.stdout+result.stderr)
                return result.stdout+result.stderr

            sync('dry', extra=('--dry-run',))
            check(snapshot() == original, 'dry run leaves real database unchanged')
            result = sync('first', extra=('--apply', '--min-matched', '2'))
            check('updated_partner_users=2' in result, 'apply updates the two matched users')
            check(sql(f"SELECT tags->>'cost_center' FROM partner_users WHERE user_id='{A}';") == 'NEW-100', 'directory fields updated')
            check(sql(f"SELECT manager_user_id FROM partner_users WHERE user_id='{A}';") == B, 'manager foreign key linked')
            check(sql(f"SELECT tags->>'keep_me' FROM partner_users WHERE user_id='{A}';") == 'preserved', 'unselected tags preserved')
            check(sql(f"SELECT tags->>'cost_center' FROM partner_users WHERE user_id='{D}';") == 'OLD', 'unmatched database user unchanged')
            check(sql(f"SELECT count(*) FROM partner_users WHERE user_id='{C}';") == '0', 'LDAP-only user not provisioned')
            current = snapshot()
            # Timestamps are part of the full-row snapshots.
            old_rows = [json.loads(line) for line in original.splitlines()]
            new_rows = [json.loads(line) for line in current.splitlines()]
            check([r['updated_at'] for r in old_rows] == [r['updated_at'] for r in new_rows], 'updated_at preserved')
            check('updated_partner_users=0' in sync('second', extra=('--apply', '--min-matched', '2')), 'second run is idempotent')
            check(snapshot() == current, 'second run preserves exact database state')
            sync('threshold', extra=('--apply', '--min-matched', '99'), success=False)
            check(snapshot() == current, 'minimum-match failure rolls transaction back')
            sync('empty', fixture='empty.ldif', extra=('--apply',), success=False)
            check(snapshot() == current, 'empty LDAP result is rejected without writes')
            rollback = next((root/'first').glob('*.rollback.sql'))
            sql(rollback.read_text())
            check(snapshot() == original, 'generated rollback restores exact original rows')
            result = sync('stub', fixture='stub.ldif', fields='all', extra=('--apply', '--min-matched', '1'))
            check('manager_stubs_created=1' in result, 'opt-in manager placeholder creation succeeds')
            check(sql(f"SELECT manager_user_id FROM partner_users WHERE user_id='{A}';") == C, 'new manager placeholder is linked')
            sql(next((root/'stub').glob('*.rollback.sql')).read_text())
            check(snapshot() == original, 'placeholder rollback restores rows and removes unclaimed manager')
        print('PASS all real-PostgreSQL checks; LDAP input was synthetic', flush=True)
    finally:
        subprocess.run(['docker', 'rm', '-f', DB], capture_output=True)


if __name__ == '__main__':
    try:
        main()
    except subprocess.CalledProcessError as exc:
        print(exc.stdout or '')
        print(exc.stderr or '')
        raise
