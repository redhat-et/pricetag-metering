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

## Review follow-up, December 15, 2026

Passed `python3 scripts/tests/test-sync-ldap-cronjob.py`, both existing suites
(including all 16 PostgreSQL assertions), and diff checks. The new test reads the
YAML command unchanged and exercises synthetic mounted secrets, temporary
credential copies, non-root UID, read-only filesystem, private output and cleanup
on LDAP failure. The database command is a failure sentinel during dry-run.
Output tmpfs substitutes for a PVC; actual cluster storage/admission is unverified.

The PostgreSQL suite now compares every extracted migration statement against a
checked-in complete fixture and fails on any difference. Review schema changes
before updating that fixture. Manager-placeholder enablement and cluster API,
network and storage evidence remain explicit gates in the proposal README.

## Cleanup and shared locking, December 17, 2026

Added a one-shot Python wrapper and six offline regression tests for preview vs
opt-in deletion, retention/latest rollback preservation, unknown/failed output,
symlinks and malformed markers, cross-process contention, private file modes and
parent termination while the child retains the lock. The CronJob calls this wrapper
with preview-only retention; suspend, dry-run and invalid image remain unchanged.
Actual PVC flock/UID behavior remains unverified. Manual/direct-script bypass is
explicitly documented; the legacy looping service is unchanged.

Pre-push validation for this update: six runner regressions passed, the updated
exact-CronJob test passed (including success-marker creation and absence after
failure), the shell regression suite passed, and the rebuilt image passed all
16 disposable-PostgreSQL assertions. `git diff --check` and manifest checks for
suspension, dry-run, invalid image and preview-only cleanup also passed.
No live LDAP, PVC, cluster or external database was accessed by these tests.
