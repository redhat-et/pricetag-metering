# Disabled daily LDAP sync proposal

Use the existing ldapsearch script. This directory is review-only, with no SaaS
or deployment wiring. The CronJob remains suspended, dry-run and uses an invalid
image placeholder. Namespace, secrets, schedule and storage are proposals.
namespace.yaml is app-interface data, not a Kubernetes Namespace. Placement
references are placeholders; actual infrastructure details belong in reviewed
private deployment configuration.

## Manager-placeholder decision

Do not enable this directory-only job as the fix for missing manager records.
The proposed enablement path is a separate, explicitly reviewed manager-placeholder
operation that creates only valid active managers referenced by matched users,
without changing existing users' email or Kerberos identity. That operation is
not implemented in this PR and blocks enabling the schedule for roster repair.
Keep --fields directory in this disabled proposal. Do not silently switch to all,
which also changes email and Kerberos fields. directory,email is not supported
by the current parser. Team approval and tests of the separate placeholder path
are required before claiming the missing-manager problem is solved.

## Runtime tests

Run `python3 scripts/tests/test-sync-ldap-cronjob.py` from the repository root.
It executes the exact YAML shell in the built image with synthetic secret files,
a fake LDAP command, a read-only root filesystem and arbitrary non-root UID.
Writable tmpfs simulates the output volume; this is not a real PVC admission test.
The real PostgreSQL suite separately verifies SQL, guards and rollback. Dry-run
exits before database authentication and cannot prove database connectivity.
The migration fixture asserts the entire expected statement list so schema
extraction drift fails visibly and requires review.

## Required evidence before enabling

- App-SRE confirms internal cluster/namespace ownership and placement.
- Confirm live API support for CronJob spec.timeZone and Job
  spec.ttlSecondsAfterFinished using oc explain and server-side dry-run against
  the selected cluster. Neither has been verified here.
- Confirm storage class, encryption, retention, capacity and access under the
  namespace-assigned UID/group. Test creating mode-700 directories and mode-600
  artifacts on the real PVC. Local tmpfs success is not evidence for PVC access.
- Confirm LDAP DNS, egress, CA and credentials; bound connection/search timeouts
  and prove incomplete searches abort before writes.
- Confirm writable stage database, verified TLS and least-privilege credentials.
- Approve image digest/pull access, minimum-match threshold, rollback procedure,
  shared locking for manual runs, failed-job and missed-success alerts.
- Validate app-interface schemas and disabled SaaS wiring before deployment.
- Implement and review the separate manager-placeholder path described above.

## VPN

Laptop LDAP testing needs corporate VPN/internal network access. A cluster job
cannot use a laptop VPN; it needs its own verified LDAP and database routes.
No live cluster, LDAP or stage/production database testing has been performed.

## Shared locking and retention

The draft invokes `scripts/ldap-sync-runner.py`, packaged in the local LDAP image
and the Konflux Containerfile example. It takes a nonblocking exclusive flock on
`/output/.ldap-sync.lock` for the entire cleanup/sync operation. Contention returns
75 without starting another sync. The child inherits the lock descriptor so killing
only the wrapper does not unlock an active child. Never delete the lock file.

All manual runs MUST use the same wrapper and the same mounted output volume.
Calling the original script directly, using another volume, or writing from a
laptop bypasses this lock. This is not a database-wide/distributed lock. Validate
flock support and persistent file permissions on the actual PVC before enabling.
The legacy looping service remains unchanged and is not automatically protected.

The proposed seven-day retention is preview-only in the CronJob. Nothing is
removed unless an operator explicitly adds `--delete-expired` to the wrapper.
Only versioned completion-marked directories older than retention are eligible.
The newest successful apply AND newest successful dry-run are always preserved;
a dry-run cannot evict the latest rollback. Failed, interrupted, legacy/unmarked,
malformed, nested or symlink-containing directories are retained for manual review.
A successful run writes a private completion marker only after the script exits 0.
Job history/TTL still does not clean files; preview-only retention does not bound
storage. Failed-run accumulation needs monitoring and an approved manual policy.

Example manual dry-run (inside the image, using already prepared mode-600
credential files; no secrets in command arguments):

```sh
python3 /app/scripts/ldap-sync-runner.py run \
  --output-root /output --retention-days 7 -- \
  --password-file /tmp/ldap-password --ca-file /secrets/ldap/ca.crt \
  --database-url-file /tmp/database-url --fields directory --dry-run
```

Preview cleanup independently, using the same lock:

```sh
python3 /app/scripts/ldap-sync-runner.py cleanup \
  --output-root /output --retention-days 7
```

Deletion is implemented and tested only on temporary synthetic fixtures. Retention
policy remains a team decision; no real output files were deleted. Do not rename
arbitrary directories or fabricate completion markers to make legacy files eligible.
Rollback/manual SQL operations also require coordination; this wrapper does not
wrap arbitrary SQL commands or implement the missing-manager path.

Run `python3 scripts/tests/test-ldap-sync-runner.py` for offline retention and
cross-process locking regressions, and the existing exact-CronJob Docker test for
integration. The proposal remains suspended, dry-run and uses an invalid image.
