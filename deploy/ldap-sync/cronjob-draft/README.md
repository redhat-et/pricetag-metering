# EnMaaS LDAP sync internal-stage draft

Review-only artifacts. Nothing is deployed and no live
app-interface files are changed. The namespace name, secret names, schedule,
resource sizing and storage size are proposals. The image is an intentionally
nonfunctional placeholder. The job is suspended and explicitly dry-run.

## Files

- namespace.yaml is app-interface data, NOT a Kubernetes Namespace manifest.
  Proposed destination is data/services/enmaas/namespaces/enmaas-ldap-sync-stage.appsres09ue1.yml.
- workload.yaml contains a ServiceAccount, PVC and CronJob. It is intended for
  a reviewed EnMaaS-opps rendered directory, delivered through a new app-interface
  SaaS entry modeled on data/services/enmaas/cicd/saas-enmaas-synthetics.yaml.
  No SaaS wiring is provided until the source path and commit exist.

## Grounded choices

appsres09ue1 is marked internal in app-interface and has managed peering to
App SRE stage and production database VPCs. This supports Feng's meeting
recommendation; it does not verify LDAP reachability or live database access.

The existing pricetag-metering/deploy/ldap-sync/Dockerfile supplies bash,
ldapsearch, Python and psql. It places the script at
/app/scripts/sync-ldap-cost-centers.sh. Its default service entrypoint loops;
the CronJob overrides it to run once. The container must be built, reviewed,
and tested under OpenShift's assigned UID and restricted security context.

The script's dry run queries LDAP and produces sensitive LDIF/CSV/SQL files,
but exits BEFORE database authentication or queries. Successful dry-run
execution is not proof of database connectivity or matching user counts.
The directory field set excludes email and Kerberos ID, and does not create
manager placeholders. Confirm that linking existing managers satisfies the issue.

## Required before a deployable MR

1. Confirm namespace ownership and App SRE approval for appsres09ue1 placement.
2. Confirm writable stage target. For migration work, app-interface identifies
   enmaas-stage in us-east-1. This must not be silently substituted for the
   standalone enmaas-stage-db or either production database.
3. Confirm LDAP server/base/bind settings (script currently uses its existing
   defaults), CA, corporate DNS, egress rules, database routes and TLS.
4. Define actual approved Vault paths, versions and mappings for the proposed
   Secret contracts in workload.yaml. No secret values belong in Git.
5. Use a database credential scoped to the selected sync fields and required
   reads. Verify database connectivity separately with a read-only check before
   enabling apply. Keep verification secrets out of logs and command arguments.
6. Build and pin an approved image digest; verify pull access in this namespace.
7. Confirm storage class, encryption, access permissions under assigned UID,
   capacity, retention and cleanup for sensitive output/rollback artifacts.
   No automatic deletion policy is invented in this draft.
8. Add a new SaaS entry (initially disabled) managing ServiceAccount,
   PersistentVolumeClaim and CronJob. Keep CronJob suspended until reviewed.
9. Propose stage edit access for the new namespace in the existing EnMaaS role
   and SaaS self-service ownership. Do not grant cluster-admin. If resources
   instead live under app-interface/resources, add their exact paths to the
   role's resource-owner list as required by AGENTS.md.
10. Review namespace isolation and least-privilege egress with App SRE. No
    guessed LDAP IP ranges or broad new network exceptions are included here.
11. Define failed-job and missed-success alerts, operator ownership and manual
    run access. The existing EnMaaS automated action only covers test namespaces;
    it will not automatically cover this new namespace.
12. Confirm daily time, timeout, resource sizing, retry policy and minimum
    matched-user threshold. Before switching to --apply, require an agreed
    nonzero --min-matched value and reviewed rollback/storage procedures.
    concurrencyPolicy prevents overlapping scheduled jobs, not independently
    created manual jobs; coordinate or add a shared lock before enabling writes.

## Verification performed and pending

YAML parsing, draft safety assertions and embedded shell syntax are checked
locally. This repository includes a disposable PostgreSQL integration test using synthetic
LDIF. See ../VALIDATION.md for scope and limitations.
These checks do not verify live LDAP, OpenShift admission or PVC permissions.

Full app-interface schema validation and cluster admission/storage tests remain
pending. When integrating actual repository changes, follow AGENTS.md with
make schemas first and make bundle validate after changes. Do not treat this
standalone draft as an apply-ready or schema-validated deployment.

## Reference patterns

- app-interface/data/openshift/appsres09ue1/cluster.yml
- app-interface/data/services/enmaas/namespaces/enmaas-stage-tests.appsres11ue1.yml
- app-interface/data/services/enmaas/cicd/saas-enmaas-synthetics.yaml
- app-interface/resources/insights/extraction-rules-e2e/testing-farm-collection.cronjob.yaml
- app-interface/data/services/app-sre/postgres-diag-queries/cicd/deploy.yaml

## Agreed proposal scope

Automate the existing ldapsearch-based script; replacing it with a Go library
is not part of this proposal. Keep database safeguards, backups and rollback.
No LDAP library migration is included.

Before enabling writes, review LDAP command timeouts and prove that failed or
incomplete searches stop the run before database writes. Configure failed-job
and missed-run alerts. The existing Job deadline bounds the whole Job but is
not a substitute for testing connection and search timeouts.

The draft stays suspended, dry-run and uses an invalid image placeholder.
No live database target, secret mapping or deployment has been changed.

## VPN and connectivity

A live run on a laptop requires the corporate VPN (or equivalent internal
network access), LDAP credentials and trusted CA. The scheduled cluster job
cannot use a developer laptop's VPN. The proposed internal cluster needs its
own working DNS and network route to LDAP and the confirmed stage database.
Internal placement and configured peering are evidence for the proposal, not
proof that those connections work. Test both from the proposed namespace before
enabling the schedule. Dry-run tests LDAP only, not database connectivity.
