# PostgreSQL runtime identities

The API and workers now require process-specific PostgreSQL URLs. No process
falls back from its designated variable to `DATABASE_URL` or another process's
variable.

| Process | Required variable | Expected runtime role |
| --- | --- | --- |
| API general domains | `DATABASE_URL` | `formo3d_api` |
| API payment commands/status | `PAYMENT_API_DATABASE_URL` | `formo3d_payment_api` |
| API durable webhook receive | `WEBHOOK_INGRESS_DATABASE_URL` | `formo3d_webhook_ingress` |
| Payment Worker | `PAYMENT_WORKER_DATABASE_URL` | `formo3d_payment_worker` |
| Email Worker | `EMAIL_WORKER_DATABASE_URL` | `formo3d_email_worker` |

All API pools must resolve to the same host, port, and database; their effective
PostgreSQL identities must remain distinct. In homologation the only accepted
database/host/port tuples are `loja_3d_test` at `127.0.0.1:5433` and the
disposable `formo3d_privilege_test` at `127.0.0.1:5434`. The role must still
match the process-specific identity above. Other addresses, ports, database
names, administrative roles, and arbitrary fallback destinations are
rejected. Production refuses both homologation databases. After connecting,
processes verify `current_database()`, `current_user`, and PostgreSQL major
version before using the pool. The Payment Worker additionally requires clean
migration 29 or 31; other versions remain rejected.

Customer, identity, and administrative email enqueue operations continue to
use the general API pool, on the caller's transaction where applicable. Resend
webhook delivery events use the general API pool. The Email Worker uses only
its own URL. The Payment Worker currently does not wire the optional email
outbox into reconciliation; if that behavior is enabled later, it must use the
same worker pool/transaction and must not call a second pool from inside the
financial transaction.

The Payment Worker uses one pool for inbox leasing, provider reconciliation,
payment/order events, refunds, production-job creation, and inbox completion.
These operations are intentionally not split across pools because they form one
transaction. The API webhook receiver uses a narrow ingress repository and its
own pool; it only persists the signed delivery and replay digest atomically.

Financial privilege boundaries are implemented by migration
`000031_financial_privilege_boundaries` in the disposable privilege-test
database only. Payment reservations
invoke a narrowly scoped order-lock function on the existing transaction;
webhook duplicate detection uses the replay-key unique constraint and
`INSERT ... ON CONFLICT DO NOTHING`, then rolls back the provisional Inbox row
on duplicate or identity conflict. Production-job creation and the production
transition trigger use fixed-search-path `SECURITY DEFINER` routines owned by
the NOLOGIN owner, with narrowly granted function execution. These boundaries
have PostgreSQL runtime acceptance tests in that disposable database; they do
not constitute integrated HTTP journey homologation. Do not grant broad
`UPDATE` on orders or the Inbox to bypass those tests.

## Provisioning status and operational limitation

The runtime-role and ownership migrations 000030/000031 were applied and
reversed/reapplied only in the dedicated disposable privilege-test database;
they were not applied to either shared database. Do not reuse `formo3d_test`,
the migrator, restore credentials, or the disposable bootstrap administrator
as runtime credentials. Integrated HTTP/worker validation remains a separate
gate.

`cmd/admin`, `cmd/email-key`, `cmd/mfa-key`, `cmd/bambu-key`, and
`cmd/printer-monitor` currently use `DATABASE_URL`, so they resolve to the
general API identity rather than use separate identities. This is a temporary
shared-authority choice, not proof that their access is minimal. Keep these
one-shot/auxiliary commands out of service environments and use the general API
DSN only for authorized operations until a dedicated-CLI identity decision is
implemented. `cmd/migrate` uses `MIGRATOR_DATABASE_URL` only;
`cmd/integration-db` uses `TEST_DATABASE_URL` only.

The root `.env.example` contains placeholder DSNs solely to document variable
names and expected role names. Replace them only with operator-provisioned
secrets stored outside version control. Do not place actual credentials in the
example file.
