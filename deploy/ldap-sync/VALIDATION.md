# ldapsearch sync validation

## Current approach

Keep the existing ldapsearch-based script and automate it through the proposed
internal-stage CronJob. No library migration is included. The test suite supports a SCRIPT override
for testing the installed image script, plus a repeatable real-PostgreSQL test.

## Repeatable checks

```sh
bash scripts/tests/test-sync-ldap.sh
python3 scripts/tests/test-sync-ldap-postgres.py
```

The PostgreSQL test builds the ldapsearch-based image and uses application
partner-user migrations with synthetic LDIF data. It checks updates, manager
links, unselected-field and timestamp preservation, idempotency, empty-result
and minimum-match guards, exact rollback, and manager placeholder rollback.
No real credentials, stage or production databases are used. The disposable
PostgreSQL container has no published ports or external network and is removed
on exit. Offline LDIF bypasses LDAP acquisition, so this is not a live LDAP test.

## Latest result

On 2026-12-11, the restored ldapsearch-based image passed all 16 real-PostgreSQL
assertions using synthetic LDIF. The shell regression suite and CronJob YAML,
suspension, dry-run and embedded shell checks also passed. Live LDAP has not
been tested.

## Before deployment

Confirm internal-cluster placement, LDAP network access, CA and credentials,
stage database target and permissions, image digest, storage, retention and
alerts. Validate LDAP command timeouts and incomplete-search failure behavior.
The CronJob remains suspended and dry-run. Dry-run does not authenticate to
PostgreSQL. No deployment or app-interface change has been made.
