# PostgreSQL runtime privilege rollout (prepared; not executed)

This runbook separates cluster-level roles, database ACLs, existing-object
ownership, and migration 000030. No command in this document has been run
against PostgreSQL as part of this work.

## Objects and evidence boundary

- Operator evidence says PostgreSQL 17.6, migration 29 clean, 76 public tables,
  74 owned by `formo3d_test`, the two inbox tables owned by
  `formo3d_migrator`, and `schema_migrations` owned by `formo3d_test`.
- Migration source defines 75 application tables plus the migration ledger;
  it defines 20 routine signatures in `public`, whereas the operator's catalog
  summary said 19 functions. The ownership script contains the source manifest
  and intentionally aborts on missing/unexpected objects. Reconcile the
  function inventory from a fresh, read-only catalog query before running it.
- Migration files contain no RLS policies, sequence creation, or
  `SECURITY DEFINER`; migration 000030 refuses RLS and unreviewed relation
  kinds at runtime. Current database ACL/default-ACL details beyond the
  operator evidence remain unverified.

## 1. Provision cluster identities

Review `01-provision-runtime-roles.sql`, connect to the intended PostgreSQL
cluster with the approved DBA mechanism, then apply it manually. It creates or
normalizes only the listed roles; it never assigns passwords. It keeps
`formo3d_test` unchanged and does not touch `formo3d_restore` or
`formo3d_integration_test`.

Set each LOGIN secret separately with an approved secret manager or an
interactive `psql` `\password role_name` prompt. Never place it in this
repository, a command argument, terminal transcript, or DSN printed to logs.
Configure the process DSNs from the secret manager after the relevant database
CONNECT ACL is separately provisioned.

### UUID-run disposable role provisioning

`ProvisionRoles` is separate from `CreateEnvironment`. The legacy combined
`Prepare` action and its implementation have been removed. `Plan` creates a
protected, non-secret UUID v4 plan manifest containing the dynamically
allocated loopback endpoint. Its SHA-256 digest and UUID are bound to
Process-scoped authorization markers so a later bootstrap cannot use a
modified manifest. Run bootstrap and create in the same PowerShell session.
Bootstrap credential generation reads that plan manifest and does not accept
free-form endpoint arguments. `CreateEnvironment` consumes the same validated
plan and writes the final ownership manifest. The environment is scoped by
that UUID and Docker ownership labels and accepts only a
`postgres:17.6` container created by `CreateEnvironment`, bound exclusively to
`127.0.0.1` on a per-run available high port for `formo3d_privilege_test`.
Container, volume, and network names are derived deterministically from the
UUID. Later actions require the exact plan or final manifest appropriate to
the phase, verify its provenance and all three resource label sets, and compare the real
image, published host/port, volume, network, state, and health. Editing the
manifest alone is detected by the process-bound digest; this is not a
cryptographic boundary against malicious code running as the same Windows
user. It cannot authorize a different database, host, image, or resource name.
As with any Docker-based local harness, an operator with
control of the authorized Docker daemon can create spoofed labels; the local
Docker daemon and operator account remain part of the trust boundary. It
requires a healthy container and the
`formo3d_privilege_admin` setup identity.

Every Docker invocation uses the explicit `--context desktop-linux` option.
The script rejects `DOCKER_HOST`, a different `DOCKER_CONTEXT`, and Docker TLS
environment overrides, then checks that the selected context endpoint is the
approved local Docker Desktop Linux named pipe immediately before each CLI
operation. This pins validation and execution to the same named context and
rejects remote endpoints. As with any local Docker CLI workflow, another local
process with permission to change Docker context configuration could race the
endpoint check; run only in a trusted interactive account/session.

Socket `psql` checks use the container's Unix socket and port `5432`. The
wrapper never sets an empty `PGSERVICE`; it unsets `PGSERVICE` and
`PGHOSTADDR` inside the container command, pins `PGSERVICEFILE` and
`PGPASSFILE` to `/dev/null`, and supplies explicit host/port flags for TCP
probes. The new disposable container is created with an explicit, read-only
HBA file: local Unix-socket trust is separate for in-container administration,
while IPv4 loopback, IPv6 loopback, and the final all-TCP rule require
`scram-sha-256`. Before role changes, the script checks HBA parse errors,
ordering and methods, then connects over both `127.0.0.1` and `::1`, verifies
`inet_client_addr()` as observed by PostgreSQL, proves the bootstrap password
works, and proves an incorrect password is rejected. Each runtime login is
then checked the same way with its protected credential. Each identity is also
tested against the disallowed `postgres` database. No password is placed in a command
argument or emitted by the orchestrator. Password input is sent to `psql`
through redirected stdin using `\password`; the helper's SQL transaction
requests SCRAM-SHA-256. This must still be exercised with the actual PostgreSQL
17.6 image before relying on the non-interactive prompt behavior, and server
statement/audit logging must be checked for the deployment configuration.
During each short authentication probe the selected password exists in the
PowerShell and Docker exec process environments; other processes with
equivalent local/daemon privileges may be able to inspect those environments.
The workflow therefore assumes a trusted operator session and Docker daemon.
The HBA file is mounted only by the UUID-run Compose profile at container
creation. Existing/shared PostgreSQL containers and databases are never
reconfigured by this policy.

The action uses `01-provision-runtime-roles.sql` and
`06-provision-integration-test-role.sql` only when all eight target roles are
absent. An exact, already-provisioned attribute/membership set is accepted for
recovery; partial or divergent states stop for manual review. LOGIN passwords
come from the UUID-protected files managed by
`PrivilegeHomologationRoleCredentials.psm1` (created through that module if no
role-password Process pointers or prior role files exist; partial/existing
files without a complete pointer set stop for review). For a fresh run, role
creation and password assignment are in one PostgreSQL transaction. For an
already-complete role state, password refresh is a separate transaction. No
secret is put in a command argument or emitted by the orchestrator. Database
CONNECT is granted with
`03-grant-runtime-connect.psql`; the integration-test login receives CONNECT
and CREATE only on this disposable database through
`07-grant-run-integration-connect.psql`, which also revokes `PUBLIC CONNECT`
and `PUBLIC TEMPORARY` on the disposable cluster's standard databases. The
existing
`04-grant-integration-connect.psql` remains restricted to
`loja_3d_integration_test` and is not used here.

Credential strings exist transiently in managed PowerShell memory. Byte and
character buffers are cleared and local references are dropped, but immutable
.NET strings cannot be guaranteed physically zeroized. Credential generation
does not start child processes; only protected file paths are stored in
Process-scoped environment variables.

The grants are committed together in their own transaction, but PostgreSQL
role creation/password changes, grants on a different database, and the later
authentication/catalog probes cannot be one cross-connection transaction.
Therefore the whole action is not globally atomic. A failure never writes a
success marker or prints `provisioned=PASS`; it retains the run for inspection.
Re-execution is safe only from the exact complete role/membership state or the
entirely absent state: it reapplies the protected passwords and idempotent
grants, then repeats every check. A partial or divergent role/membership
inventory is rejected for manual review. Do not treat a failed run as rolled
back; inspect it before retrying.

Failure-state handling is deliberately phase-specific, not globally atomic:

- Before role changes, failed environment creation or health validation leaves
  its manifest and any UUID-owned resources for explicit inspection.
- Fresh role creation and password assignment share one transaction. A
  PostgreSQL error before commit rolls that transaction back; connection loss
  around commit is ambiguous and must be inspected. Password refresh for an
  already-complete role set is a separate transaction.
- Database grants run in a later transaction/connection. A pre-commit failure
  rolls back that grant transaction only; it does not undo committed role or
  password changes.
- Failures in final catalog, HBA, or authentication checks leave prior
  committed phases intact. The script emits no success marker. Do not assume
  rollback or auto-clean partial state; inspect and require the exact absent or
  complete role state before a reviewed retry.

After `CreateEnvironment` succeeds, review its sanitized output and the
manifest's UUID/port. In the same PowerShell session, the operator may later
run:

```powershell
pwsh -NoProfile -File .\ops\postgres\privilege-homologation.ps1 `
  -Action ProvisionRoles `
  -RunId $run `
  -ConfirmDisposableEnvironment
```

This action does not run migrations, change database/schema ownership, create
another database, or start application processes. It intentionally removes
`PUBLIC CONNECT` and `PUBLIC TEMPORARY` from the disposable cluster's standard
databases. It emits
`provisioned=PASS` only after attributes, memberships, database ACLs, SCRAM
verifier presence, every LOGIN connection, and migrator `SET ROLE` are checked.
On failure it retains the disposable environment for explicit inspection; a
retry is permitted only for the exact complete role state or the entirely
absent role set.

`formo3d_owner` is NOLOGIN. `formo3d_migrator` receives only a non-inheriting,
non-admin membership that permits `SET ROLE formo3d_owner`. The migration CLI
requires `MIGRATOR_DATABASE_URL` plus explicit `APP_ENV`, rejects any caller
`options` query setting, and supplies the fixed connection startup option
`-c role=formo3d_owner` to every golang-migrate connection. The role membership
must be tested on PostgreSQL 17 before migrations are resumed.

## 2. Database CONNECT is a separate operation

The two psql templates require an operator-supplied expected database name and
compare it with `current_database()` before issuing a grant:

- `03-grant-runtime-connect.psql`: migrator and five runtime logins on one
  explicitly selected application database.
- `04-grant-integration-connect.psql`: only
  `formo3d_integration_test`, and only on `loja_3d_integration_test`.

The existing `03` and `04` templates grant CONNECT; they do not revoke
`PUBLIC CONNECT` or inspect all databases. The UUID-run `07` template is
separate and revokes PUBLIC CONNECT and TEMPORARY only in that explicitly
disposable cluster. Before any non-disposable rollout, audit every connectable database
and account for shared operator/service access. In particular, test
`has_database_privilege('formo3d_integration_test', dbname, 'CONNECT')` for
every non-integration database. The existing denial on `loja_3d_test` is an
operator-confirmed fact, not proof about other databases.

## 3. Transfer ownership of existing objects

Take a protected, restorable backup and save read-only catalog outputs before
using `02-transfer-object-ownership.sql`. The script is one transaction, has an
explicit 76-table allowlist, checks the current owners against the supplied
inventory, checks routine identity against the migration-source manifest, and
rejects relation drift. It does not sweep all objects or transfer schema
ownership. It grants `USAGE, CREATE` on `public` only to the NOLOGIN owner role,
then transfers the listed tables and routines. Table indexes, constraints,
and triggers follow table ownership. No sequences were reported; the script
fails if they are found.

Important execution constraint: the 74 existing application tables are owned
by `formo3d_test`, which operator evidence identifies as a superuser. A
restricted `formo3d_migrator SET ROLE formo3d_owner` cannot transfer objects it
does not own. This one-time ownership transition therefore requires the
current owner or a controlled DBA/superuser session; it is not a runtime
privilege and must not be used to run the application. The two Inbox tables
currently owned by the migrator can be transferred by that owner under the
same reviewed transaction. If avoiding any superuser session is an absolute
requirement, stop: ownership cannot be transferred from the current
superuser-owned objects by the proposed restricted migrator.

Do not run while the routine-count discrepancy remains unresolved. If the
catalog identifies an additional or missing routine, review the migration
history and update the manifest explicitly; do not replace it with an
indiscriminate ownership sweep.

## 4. Migration 000030

After roles, membership, database CONNECT, ownership, and read-only ACL/default
privilege snapshots have been reviewed, the dedicated migrator can apply the
new migration using the existing command from `backend/`:

```powershell
go run ./cmd/migrate up
```

The command now requires `MIGRATOR_DATABASE_URL` and `APP_ENV`; it does not
fall back to `DATABASE_URL`. In homologation it accepts only loopback:5433 and
`loja_3d_test`; in production it accepts only database `loja_3d` on a
non-loopback/non-test endpoint. The DSN must contain no `options` parameter.
Do not run this command in this task.

Migration UP is explicitly transactional and requires `session_user` to be
`formo3d_migrator`, `current_user` to be `formo3d_owner`, exact least-privilege
role attributes, all reviewed public objects owned by the owner role, and no
RLS/unreviewed relations. It clears old PUBLIC/runtime table and function ACLs,
including column ACLs, then applies explicit grants. Database CONNECT,
ownership, and role creation are deliberately outside migration 000030.

DOWN revokes the runtime ACLs and schema USAGE only. It does not recreate old
PUBLIC function execution, restore broad table grants, reverse object
ownership, or remove business data/objects. The PUBLIC/default-function
hardening deliberately remains after DOWN.

## Runtime access matrix (prepared grants)

Operations are on `public`; absence means no grant from this plan. Existing
owner/superuser abilities are not considered runtime grants.

| Process | Object groups | SELECT | INSERT | UPDATE | DELETE | EXECUTE | Notes |
|---|---|---|---|---|---|---|---|
| API general | Catalog | catalog tables | — | — | — | — | Read-only catalog endpoints. |
| API general | Customers/auth/admin | users, addresses, sessions, tokens, MFA, challenges, audit/security | customer/admin workflows | customer/admin workflows and rate limits | narrowly-listed customer/session/auth cleanup | — | Current API composition shares this identity across these domains. |
| API general | Quotes/proposals | quote and upload objects | quote/proposal workflows | quote upload/proposal workflows | upload/proposal cleanup | — | Includes public quote intake. |
| API general | Orders/shipping | order and shipping objects | column-limited order/address/item/status inserts | column-limited order status/readiness/shipping totals and address; shipping objects | shipping/package cleanup only | — | No payments INSERT/UPDATE. Orders remain financially meaningful; the exact column list is explicit. |
| API general | Administration/editorial | admin/editorial | listed admin/editorial workflows | listed admin/editorial workflows | admin/editorial cleanup | — | Append-only audit rows are SELECT/INSERT only. |
| API general | Production | production resource/job/run/configuration tables | jobs/runs/events/cost/material records | runs/events/cost/material records | mutable jobs/runs/resources/current-cost pointer | no DELETE on jobs/runs/history | transition job/run and paid-order job creation; payment verification is inside narrow definer routines. No direct INSERT on production_jobs. |
| API general | Mail | outbox, delivery events, suppressions | outbox/webhook events/suppression | outbox state/suppression | — | — | Resend delivery webhook shares this pool. |
| Payment API | orders/payments/attempts/status events | column-level order/payment/attempt/event reads | payment/attempt/status-event columns | payment/attempt columns only | — | `lock_payment_order_for_payment` | No direct order writes or Inbox access; the lock helper returns only the caller-owned order fields within the caller's transaction. |
| Webhook ingress | inbox/replay keys | selected dedup/status columns | selected authenticated envelope/digest columns | — | — | — | Duplicate identity uses the replay-key unique constraint plus `ON CONFLICT DO NOTHING`; no row UPDATE lock, no payment/user/reconciliation access. |
| Payment Worker | payments/attempts/refunds/events | reconciliation rows; refund conflict key | payment status/refund/order events | payment/attempt/order and Inbox lease state | — | create paid-order jobs | No direct `production_jobs` INSERT; job creation is through the same narrow function as API. No admin-user access; `schema_migrations(version,dirty)` SELECT is startup-only. |
| Payment Worker | orders/users/catalog snapshots/production jobs | required reference fields | production jobs | order status only | — | `create_production_jobs_for_paid_order` | Same pool/transaction keeps payment, order, events, refund, production jobs, and Inbox completion atomic. |
| Email Worker | outbox/delivery/suppression | required | suppression only | retry/delivery state and suppression | bounded retention cleanup | — | No order/payment access. |

No application LOGIN has CREATE/ALTER/DROP on persistent application objects, schema CREATE, database CREATE,
CREATEDB, CREATEROLE, REPLICATION, BYPASSRLS, or superuser attributes. Trigger
Trigger functions do not need runtime EXECUTE grants. The production job
transition guard is deliberately converted to a narrow SECURITY DEFINER
trigger function in 000031; the remaining triggers stay SECURITY INVOKER and
perform their table reads/writes with caller privileges. Their dependencies
are explicitly included above; runtime PostgreSQL tests are the acceptance
gate.

## 5. Remaining blockers before applying 000030/000031

The code now uses a narrow SECURITY DEFINER row-lock function for payment
reservation, and webhook duplicate receipt no longer takes an UPDATE row lock.
These changes are prepared but not runtime-homologated; migration 000031 must
be applied only after 000030's separate gates and after PostgreSQL tests prove
the helpers and retry paths under the actual runtime roles. Do not grant UPDATE
on `orders` or Inbox to these roles as a workaround.

`production_repository.go` and the Payment Worker both call
`create_production_jobs_for_paid_order`. Migration 000031 changes this bounded
settlement-check/job-creation operation to SECURITY DEFINER, owned by the
NOLOGIN owner, with a fixed `pg_catalog, public, pg_temp` path, schema-qualified
relations, PUBLIC EXECUTE revoked, and EXECUTE granted only to API and Payment
Worker. The same migration converts the production transition guard trigger to
SECURITY DEFINER so API transitions can check/lock payment rows without direct
payment-table UPDATE rights. The transition function's RBAC/state checks are
preserved. These functions are not yet validated against PostgreSQL and must
not be treated as approved solely from static inspection.

The Payment API's previous `orders FOR UPDATE` is replaced with
`lock_payment_order_for_payment`, a narrow definer helper returning only the
fields needed for reservation and preserving the existing caller transaction.
It is executable only by `formo3d_payment_api`. Webhook duplicate handling now
relies on the replay-key primary key and the existing `INSERT ... ON CONFLICT
DO NOTHING`; after the unique conflict resolves, it reads immutable identity
columns without `FOR UPDATE`. The losing transaction still rolls back its
newly inserted Inbox row atomically.

The Payment Worker executable currently does not inject the optional email
outbox into `PaymentRepository`; accordingly the prepared worker grants do not
include `email_outbox`. If atomic payment-confirmation email is enabled later,
it needs a reviewed same-transaction implementation and an ACL update.

The role `formo3d_test` remains superuser/CREATEDB/CREATEROLE/BYPASSRLS by
operator evidence and is deliberately untouched. It must not be configured in
any service DSN. The restore identity is also untouched; its actual grants and
ownership dependencies remain a separate read-only audit gate.

## 6. Acceptance test plan

The opt-in tests in `internal/infrastructure/postgres/privilege_acceptance_integration_test.go`
require role-specific DSNs for a disposable `formo3d_privilege_test` database
at loopback:5433. They assert effective ACLs, denied direct row locks, migrator
`SET ROLE`, and the integration role's inability to CONNECT to
`loja_3d_test`. The concurrency/replay/reservation and SECURITY DEFINER
rollback/search-path tests write only to that explicitly disposable database;
they do not connect to `loja_3d_test`, create roles, or run migrations. Missing
DSNs or absent fixtures produce SKIP, not PASS.

Before calling the system production-ready, add disposable-fixture tests that
perform representative rollback-protected DML for every allowed write path
(checkout, payment command, Inbox receive/claim/reconcile, production
transition/material/cost, and email outbox/webhook/retention). Catalog ACL
probes alone do not prove trigger/FK execution. These tests must run on
PostgreSQL 17 with the actual runtime role DSNs and no external provider calls.

## Rollback and approval gates

1. Verify backup restore in a separate disposable database; do not overwrite
   `loja_3d` or `loja_3d_test`.
2. Capture before/after ownership, ACL, membership, function, trigger, RLS, and
   default-privilege catalog snapshots.
3. Provision one identity at a time and validate its attributes and CONNECT.
4. Transfer ownership only after manifest reconciliation.
5. Apply 000030 only after resolving the paid-order job API blocker.
6. Run unit/static tests and all opt-in PostgreSQL privilege probes.
7. Stage one service at a time; retain prior DSNs out of service configuration
   until each runtime passes.
8. Rollback `000030` only to remove its runtime grants; ownership and role
   provisioning require a separately rehearsed reverse procedure. Never
   restore the old superuser app credential to runtime.

No step here is automatic. No SQL, migration, service, or credential change
was executed while preparing these files.
