# PostgreSQL privilege-test read-only pre-check

- Timestamp (local): 2026-11-28 14:41:00 -03:00
- Context expected: `desktop-linux`
- Container target: `formo3d-postgres-privilege-test`
- Database target: `formo3d_privilege_test`
- Mode: read-only; no credential values or DSNs recorded.

| Check | Result | Sanitized evidence |
|---|---|---|
| Docker context | PASS | desktop-linux selected. |
| Docker Engine, image, health, volume and sole published port | PASS | Approved existing PostgreSQL 17.6 container; expected named volume; exactly 127.0.0.1:5434. |
| Container and volume Compose labels | PASS | Expected Compose service/config and matching project-owned volume; project path omitted. |
| Database, PostgreSQL version, migration and local admin identity | PASS | formo3d_privilege_test; PostgreSQL 17.6; migration 31 clean; session_user=current_user=formo3d_privilege_admin; setup SUPERUSER confirmed. |
| Role attributes, memberships, CONNECT, schema ACLs and ownership | PASS | Expected role flags and sole migrator SET ROLE membership validated; ACL/ownership inventory captured without secret verifiers or function bodies. |

## Initial catalog inventory (sanitized)

The following JSON contains role attributes, memberships, database CONNECT, schema/table/function ACL metadata, owners and default privileges. It excludes password verifiers, secrets, DSNs and function source.

```json
{
    "roles": [
        {
            "role": "formo3d_api",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_email_worker",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_integration_test",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_migrator",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_payment_api",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_payment_worker",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        },
        {
            "role": "formo3d_privilege_admin",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": true,
            "bypassrls": true,
            "connlimit": -1,
            "superuser": true,
            "createrole": true,
            "replication": true
        },
        {
            "role": "formo3d_webhook_ingress",
            "login": true,
            "exists": true,
            "inherit": true,
            "createdb": false,
            "bypassrls": false,
            "connlimit": -1,
            "superuser": false,
            "createrole": false,
            "replication": false
        }
    ],
    "objects": [
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "addresses",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "admin_audit_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "admin_sessions",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "admin_users",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "auth_challenges",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arwd/formo3d_owner}",
            "kind": "r",
            "name": "auth_mfa_factors",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "auth_rate_limits",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "auth_reauthentication_evidence",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arwd/formo3d_owner}",
            "kind": "r",
            "name": "auth_recovery_codes",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "categories",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "colors",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "customer_audit_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "customer_auth_tokens",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "customer_magic_links",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "customer_sessions",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ard/formo3d_owner}",
            "kind": "r",
            "name": "editorial_catalog_products",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "editorial_catalogs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner,formo3d_email_worker=rd/formo3d_owner}",
            "kind": "r",
            "name": "email_delivery_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner,formo3d_email_worker=arwd/formo3d_owner}",
            "kind": "r",
            "name": "email_outbox",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner,formo3d_email_worker=arw/formo3d_owner}",
            "kind": "r",
            "name": "email_suppressions",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "finishes",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "material_spool_adjustments",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "material_spools",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "material_technical_specs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "materials",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "order_addresses",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "order_items",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ard/formo3d_owner}",
            "kind": "r",
            "name": "order_packages",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "order_shipping",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "order_status_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "orders",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_payment_worker=arw/formo3d_owner}",
            "kind": "r",
            "name": "payment_attempts",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner}",
            "kind": "r",
            "name": "payment_refunds",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_payment_worker=ar/formo3d_owner}",
            "kind": "r",
            "name": "payment_status_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner}",
            "kind": "r",
            "name": "payment_webhook_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_payment_worker=rw/formo3d_owner}",
            "kind": "r",
            "name": "payment_webhook_inbox",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner}",
            "kind": "r",
            "name": "payment_webhook_replay_keys",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_payment_worker=arw/formo3d_owner}",
            "kind": "r",
            "name": "payments",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_build_surfaces",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "printer_connection_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_current_telemetry",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_features",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_integrations",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_maintenance_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "printer_observed_jobs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_operational_configs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_supported_materials",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_supported_nozzles",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printer_technical_specs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "printers",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "product_images",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "product_sizes",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "product_variants",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "production_cost_profile_current",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "production_cost_profiles",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "production_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "production_job_legacy_links",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=rw/formo3d_owner}",
            "kind": "r",
            "name": "production_jobs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "production_run_cost_snapshots",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "production_run_materials",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "production_runs",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=r/formo3d_owner}",
            "kind": "r",
            "name": "products",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "quality_inspections",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "quote_files",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "quote_proposal_decisions",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "quote_proposals",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "quote_uploads",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "quotes",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner}",
            "kind": "r",
            "name": "schema_migrations",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ar/formo3d_owner}",
            "kind": "r",
            "name": "security_events",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "shipment_items",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "shipments",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=ard/formo3d_owner}",
            "kind": "r",
            "name": "shipping_quotes",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "shipping_services",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "spool_installations",
            "owner": "formo3d_owner",
            "schema": "public"
        },
        {
            "acl": "{formo3d_owner=arwdDxtm/formo3d_owner,formo3d_api=arw/formo3d_owner}",
            "kind": "r",
            "name": "users",
            "owner": "formo3d_owner",
            "schema": "public"
        }
    ],
    "schemas": [
        {
            "acl": "{pg_database_owner=UC/pg_database_owner,=U/pg_database_owner,formo3d_api=U/pg_database_owner,formo3d_payment_api=U/pg_database_owner,formo3d_webhook_ingress=U/pg_database_owner,formo3d_payment_worker=U/pg_database_owner,formo3d_email_worker=U/pg_database_owner}",
            "owner": "pg_database_owner",
            "schema": "public"
        }
    ],
    "functions": [
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "append_production_job_transition_event",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "append_production_run_transition_event",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "apply_production_material_usage",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner,formo3d_payment_worker=X/formo3d_owner,formo3d_api=X/formo3d_owner}",
            "name": "create_production_jobs_for_paid_order",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": true,
            "identity_arguments": "target_order_id uuid"
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "debit_production_material_usage",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "enforce_production_job_transition",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": true,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "enforce_production_run_integrity",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "enforce_quality_inspection",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "enforce_shipment_item_quantity",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "ensure_order_item_source",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "ensure_quote_order_consistency",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "guard_spool_installation_history",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner,formo3d_payment_api=X/formo3d_owner}",
            "name": "lock_payment_order_for_payment",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": true,
            "identity_arguments": "p_user_id uuid, p_order_number text"
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "prevent_material_spool_adjustment_mutation",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "prevent_production_cost_history_mutation",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "prevent_production_event_mutation",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "prevent_production_material_mutation",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner,formo3d_api=X/formo3d_owner}",
            "name": "transition_production_job",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": "target_job_id uuid, target_status text, actor_admin_id uuid, transition_description text, expected_version bigint"
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner,formo3d_api=X/formo3d_owner}",
            "name": "transition_production_run",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": "target_run_id uuid, target_status text, actor_admin_id uuid, transition_description text, expected_version bigint"
        },
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "name": "validate_production_cost_snapshot",
            "owner": "formo3d_owner",
            "schema": "public",
            "security_definer": false,
            "identity_arguments": ""
        }
    ],
    "owner_role": {
        "role": "formo3d_owner",
        "login": false,
        "exists": true,
        "inherit": true,
        "createdb": false,
        "bypassrls": false,
        "superuser": false,
        "createrole": false,
        "replication": false
    },
    "memberships": [
        {
            "member": "formo3d_migrator",
            "set_option": true,
            "admin_option": false,
            "granted_role": "formo3d_owner",
            "inherit_option": false
        }
    ],
    "database_connect": [
        {
            "role": "formo3d_api",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_api",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_email_worker",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_email_worker",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_integration_test",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_integration_test",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_migrator",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_migrator",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_payment_api",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_payment_api",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_payment_worker",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_payment_worker",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_privilege_admin",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_privilege_admin",
            "connect": true,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        },
        {
            "role": "formo3d_webhook_ingress",
            "connect": true,
            "database": "formo3d_privilege_test",
            "database_owner": "formo3d_owner"
        },
        {
            "role": "formo3d_webhook_ingress",
            "connect": false,
            "database": "postgres",
            "database_owner": "formo3d_privilege_admin"
        }
    ],
    "default_privileges": [
        {
            "acl": "{formo3d_owner=X/formo3d_owner}",
            "owner": "formo3d_owner",
            "schema": "(all schemas)",
            "object_type": "f"
        }
    ]
}
```

**Overall: PASS**

No ALTER ROLE, DDL, GRANT, REVOKE, migration, data mutation, container lifecycle command or credential-file operation is performed by this script.