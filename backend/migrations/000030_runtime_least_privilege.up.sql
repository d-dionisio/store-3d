-- Runtime least-privilege ACLs. This migration is intentionally gated behind
-- the separate role provisioning and reviewed ownership transfer procedure.
-- It does not create roles, transfer ownership, or change database CONNECT ACLs.
BEGIN;
-- Do not resolve unqualified grant targets through a caller-controlled
-- "$user" schema. This is transaction-local and pins names to the reviewed
-- application schema after PostgreSQL's trusted catalog.
SET LOCAL search_path = pg_catalog, public;
DO $preflight$
DECLARE
    role_name text;
    runtime_roles constant text[] := ARRAY[
        'formo3d_api','formo3d_payment_api','formo3d_webhook_ingress',
        'formo3d_payment_worker','formo3d_email_worker'
    ];
BEGIN
    IF current_database() NOT IN ('loja_3d','loja_3d_dev','loja_3d_test','loja_3d_integration_test','formo3d_privilege_test') THEN
        RAISE EXCEPTION 'runtime ACL migration target database is not approved';
    END IF;
    IF current_user <> 'formo3d_owner' OR session_user <> 'formo3d_migrator' THEN
        RAISE EXCEPTION 'migration must run as formo3d_migrator with SET ROLE formo3d_owner';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_owner' AND NOT rolcanlogin
                   AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls) THEN
        RAISE EXCEPTION 'restricted NOLOGIN owner role is missing or unsafe';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_auth_members m
          JOIN pg_catalog.pg_roles r ON r.oid=m.roleid
          JOIN pg_catalog.pg_roles u ON u.oid=m.member
         WHERE r.rolname='formo3d_owner' AND u.rolname='formo3d_migrator'
           AND NOT m.admin_option AND NOT m.inherit_option AND m.set_option
    ) THEN RAISE EXCEPTION 'migrator membership must allow SET ROLE only'; END IF;
    FOREACH role_name IN ARRAY runtime_roles LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_catalog.pg_roles r
             WHERE r.rolname=role_name AND r.rolcanlogin AND NOT r.rolsuper AND NOT r.rolcreatedb
               AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls
        ) THEN RAISE EXCEPTION 'runtime role % is missing or has unsafe cluster attributes', role_name; END IF;
        IF EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m JOIN pg_catalog.pg_roles r ON r.oid=m.member
                   WHERE r.rolname=role_name) THEN
            RAISE EXCEPTION 'runtime role % has an unreviewed role membership', role_name;
        END IF;
    END LOOP;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname='public' AND c.relkind IN ('r','p')
           AND pg_catalog.pg_get_userbyid(c.relowner) <> 'formo3d_owner'
    ) THEN RAISE EXCEPTION 'all reviewed public tables must be owned by formo3d_owner first'; END IF;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
         WHERE n.nspname='public' AND p.prokind IN ('f','p')
           AND (pg_catalog.pg_get_userbyid(p.proowner) <> 'formo3d_owner' OR p.prosecdef)
    ) THEN RAISE EXCEPTION 'all public routines must be reviewed owner-owned SECURITY INVOKER routines'; END IF;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
               WHERE n.nspname='public' AND c.relkind IN ('r','p') AND (c.relrowsecurity OR c.relforcerowsecurity)) THEN
        RAISE EXCEPTION 'RLS policy state differs from the reviewed migration inventory';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
               WHERE n.nspname='public' AND c.relkind IN ('v','m','S','f')) THEN
        RAISE EXCEPTION 'unreviewed public view, materialized view, sequence, or foreign table exists';
    END IF;
END
$preflight$;

-- Reset only ACLs for PUBLIC and these dedicated runtime roles. Down never
-- restores the old PUBLIC EXECUTE ACLs or any broad privilege.
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA public FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM formo3d_api, formo3d_payment_api,
    formo3d_webhook_ingress, formo3d_payment_worker, formo3d_email_worker;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA public FROM formo3d_api, formo3d_payment_api,
    formo3d_webhook_ingress, formo3d_payment_worker, formo3d_email_worker;
REVOKE ALL ON SCHEMA public FROM formo3d_api, formo3d_payment_api, formo3d_webhook_ingress,
    formo3d_payment_worker, formo3d_email_worker;
REVOKE CREATE ON SCHEMA public FROM PUBLIC, formo3d_api, formo3d_payment_api,
    formo3d_webhook_ingress, formo3d_payment_worker, formo3d_email_worker;

-- Clear pre-existing column ACLs too; relation-level REVOKE alone does not
-- constitute an auditable reset of column grants.
DO $column_acl_reset$
DECLARE
    item record;
    grantee text;
    columns_sql text;
    grantees constant text[] := ARRAY['PUBLIC','formo3d_api','formo3d_payment_api',
        'formo3d_webhook_ingress','formo3d_payment_worker','formo3d_email_worker'];
BEGIN
    FOR item IN
        SELECT c.relname, string_agg(pg_catalog.quote_ident(a.attname), ',' ORDER BY a.attnum) AS columns_sql
          FROM pg_catalog.pg_class c
          JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
          JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
         WHERE n.nspname='public' AND c.relkind IN ('r','p')
         GROUP BY c.relname
    LOOP
        columns_sql := item.columns_sql;
        FOREACH grantee IN ARRAY grantees LOOP
            EXECUTE format(
                'REVOKE SELECT (%1$s), INSERT (%1$s), UPDATE (%1$s), REFERENCES (%1$s) ON TABLE public.%2$I FROM %3$s',
                columns_sql,item.relname,CASE WHEN grantee='PUBLIC' THEN 'PUBLIC' ELSE format('%I',grantee) END
            );
        END LOOP;
    END LOOP;
END
$column_acl_reset$;

GRANT USAGE ON SCHEMA public TO formo3d_api, formo3d_payment_api, formo3d_webhook_ingress,
    formo3d_payment_worker, formo3d_email_worker;

-- API general: catalog, quote, identity/customer, orders/checkout, shipping,
-- administration, editorial, production, and API-originated email/outbox work.
GRANT SELECT ON categories,materials,colors,product_sizes,finishes,products,product_variants,product_images TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON users,addresses,customer_magic_links,customer_sessions,
    customer_auth_tokens,auth_challenges,auth_mfa_factors,auth_recovery_codes,
    auth_reauthentication_evidence,auth_rate_limits TO formo3d_api;
GRANT DELETE ON auth_mfa_factors,auth_recovery_codes TO formo3d_api;
GRANT SELECT,INSERT ON customer_audit_events,security_events TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON quotes,quote_uploads,quote_proposals TO formo3d_api;
GRANT SELECT,INSERT ON quote_files,quote_proposal_decisions TO formo3d_api;
GRANT SELECT ON orders TO formo3d_api;
GRANT INSERT (order_number,quote_id,user_id,status,customer_name,customer_email,customer_phone,
    subtotal_cents,shipping_cents,discount_cents,total_cents,notes,placed_at,checkout_key_hash,
    payment_readiness,quote_proposal_id,quote_proposal_version,production_lead_time_days,
    shipping_included,commercial_notes)
    ON orders TO formo3d_api;
GRANT UPDATE (status,shipping_cents,total_cents,payment_readiness,updated_at) ON orders TO formo3d_api;
GRANT SELECT ON order_addresses,order_items,order_status_events TO formo3d_api;
GRANT INSERT (order_id,address_type,recipient_name,postal_code,street,number,complement,district,city,state_code,country_code)
    ON order_addresses TO formo3d_api;
GRANT UPDATE (recipient_name,postal_code,street,number,complement,district,city,state_code,country_code)
    ON order_addresses TO formo3d_api;
GRANT INSERT (order_id,item_type,product_id,product_variant_id,product_name,description_snapshot,
    sku_snapshot,material_name,color_name,dimensions_snapshot,quantity,unit_price_cents,approved_total_cents)
    ON order_items TO formo3d_api;
GRANT INSERT (order_id,status,description,metadata,created_by_user_id) ON order_status_events TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON shipping_services,order_shipping,shipments TO formo3d_api;
GRANT SELECT,INSERT,DELETE ON shipping_quotes,order_packages TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON shipment_items TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON admin_users,admin_sessions TO formo3d_api;
GRANT SELECT,INSERT ON admin_audit_events TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON editorial_catalogs TO formo3d_api;
GRANT SELECT,INSERT,DELETE ON editorial_catalog_products TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON printers,printer_maintenance_events,material_spools,
    printer_build_surfaces,printer_features,printer_integrations,printer_operational_configs,
    printer_supported_materials,printer_supported_nozzles,printer_technical_specs,
    material_technical_specs,spool_installations,printer_current_telemetry TO formo3d_api;
GRANT SELECT,UPDATE ON production_jobs TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON production_runs,production_cost_profile_current TO formo3d_api;
GRANT SELECT,INSERT ON production_job_legacy_links,production_run_materials,quality_inspections TO formo3d_api;
GRANT SELECT,INSERT ON production_events,material_spool_adjustments,production_cost_profiles,
    production_run_cost_snapshots,printer_connection_events,printer_observed_jobs TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON email_outbox TO formo3d_api;
GRANT SELECT,INSERT ON email_delivery_events TO formo3d_api;
GRANT SELECT,INSERT,UPDATE ON email_suppressions TO formo3d_api;

-- SECURITY INVOKER production triggers read payments to enforce paid-order
-- invariants. API gets these columns only; it cannot update or insert payments.
GRANT SELECT (id,order_id,status,amount_cents,paid_amount_cents,refunded_amount_cents,currency)
    ON payments TO formo3d_api;
GRANT SELECT (id,order_id,product_variant_id,item_type,quantity)
    ON order_items TO formo3d_api;
GRANT EXECUTE ON FUNCTION transition_production_job(uuid,text,uuid,text,bigint),
    transition_production_run(uuid,text,uuid,text,bigint) TO formo3d_api;

-- API payment commands/status only. It may inspect order payment readiness,
-- but cannot change orders or receive/claim Inbox work.
GRANT SELECT (id,user_id,order_number,customer_email,payment_readiness,status,currency,total_cents)
    ON orders TO formo3d_payment_api;
GRANT SELECT (id,order_id,method,status,amount_cents,currency,paid_amount_cents,refunded_amount_cents,paid_at,updated_at)
    ON payments TO formo3d_payment_api;
GRANT INSERT (order_id,method,status,amount_cents,currency), UPDATE (status,updated_at)
    ON payments TO formo3d_payment_api;
GRANT SELECT (id,payment_id,provider,method,idempotency_key,external_payment_id,status,provider_status,
    provider_status_detail,card_brand,card_last_four,card_authentication_url,card_installments,
    pix_qr_code,pix_qr_code_base64,pix_ticket_url,pix_expires_at,amount_cents,created_at,updated_at)
    ON payment_attempts TO formo3d_payment_api;
GRANT INSERT (payment_id,provider,method,idempotency_key,status,amount_cents,card_installments,
    card_payment_method_id,pix_expires_at),
    UPDATE (external_payment_id,status,provider_status,provider_status_detail,card_brand,card_last_four,
    card_authentication_url,provider_updated_at,pix_qr_code,pix_qr_code_base64,pix_ticket_url,pix_expires_at,failure_code,updated_at)
    ON payment_attempts TO formo3d_payment_api;
GRANT SELECT (id,payment_id,payment_attempt_id,new_status,previous_status,source,metadata,created_at)
    ON payment_status_events TO formo3d_payment_api;
GRANT INSERT (payment_id,payment_attempt_id,new_status,source,metadata)
    ON payment_status_events TO formo3d_payment_api;

-- Webhook ingress is limited to the durable receipt/deduplication tables.
GRANT SELECT (id,provider,external_resource_id,payload_sha256,status,received_at),
    INSERT (provider,external_resource_id,notification_id,event_type,payload,payload_sha256,signature_timestamp)
    ON payment_webhook_inbox TO formo3d_webhook_ingress;
GRANT SELECT (provider,delivery_key_digest,inbox_id),
    INSERT (provider,delivery_key_digest,inbox_id)
    ON payment_webhook_replay_keys TO formo3d_webhook_ingress;

-- Payment worker: reconciliation, inbox lease transitions, order confirmation,
-- production job creation, and transactional confirmation mail. The existing
-- single PostgreSQL transaction remains intact; no privilege is delegated to
-- API or ingress for these actions.
GRANT SELECT,INSERT,UPDATE ON payments,payment_attempts TO formo3d_payment_worker;
GRANT SELECT,INSERT ON payment_status_events TO formo3d_payment_worker;
GRANT SELECT (id,user_id,order_number,status,payment_readiness,total_cents,currency,updated_at),
    UPDATE (status,updated_at) ON orders TO formo3d_payment_worker;
GRANT SELECT (id,email) ON users TO formo3d_payment_worker;
GRANT INSERT (order_id,status,description,metadata) ON order_status_events TO formo3d_payment_worker;
GRANT SELECT (id,quote_id,status,total_cents,currency) ON orders TO formo3d_payment_worker;
GRANT SELECT (id,order_id,product_variant_id,item_type,quantity) ON order_items TO formo3d_payment_worker;
GRANT SELECT (id,material_id,color_id) ON product_variants TO formo3d_payment_worker;
GRANT SELECT (id,material_id,color_id) ON quotes TO formo3d_payment_worker;
GRANT SELECT (order_id,status,amount_cents,paid_amount_cents,refunded_amount_cents,currency) ON payments TO formo3d_payment_worker;
GRANT SELECT,UPDATE ON payment_webhook_inbox TO formo3d_payment_worker;
GRANT SELECT (version,dirty) ON schema_migrations TO formo3d_payment_worker;
-- PostgreSQL requires SELECT on the columns read by ON CONFLICT DO UPDATE.
-- Keep the read set limited to the idempotency key and the three conflict
-- update fields used by reconcilePaymentTx.
GRANT SELECT (idempotency_key,amount_cents,status,processed_at),INSERT (payment_id,payment_attempt_id,provider,external_refund_id,idempotency_key,
    amount_cents,status,reason,processed_at),UPDATE (amount_cents,status,processed_at)
    ON payment_refunds TO formo3d_payment_worker;
GRANT EXECUTE ON FUNCTION create_production_jobs_for_paid_order(uuid) TO formo3d_payment_worker;

-- Email worker has no customer/order/payment table access.
GRANT SELECT,INSERT,UPDATE,DELETE ON email_outbox TO formo3d_email_worker;
GRANT SELECT,DELETE ON email_delivery_events TO formo3d_email_worker;
GRANT SELECT,INSERT,UPDATE ON email_suppressions TO formo3d_email_worker;

-- No runtime owns objects or can create schema objects. Future migrations must
-- update this explicit matrix. PUBLIC function execution stays revoked by
-- default; no future runtime grants are created implicitly.
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public REVOKE ALL ON TABLES FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public REVOKE ALL ON SEQUENCES FROM PUBLIC;
-- PostgreSQL cannot use a per-schema REVOKE to cancel the global default
-- EXECUTE grant for new routines; revoke the global default explicitly.
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public
    REVOKE ALL ON TABLES FROM formo3d_api,formo3d_payment_api,formo3d_webhook_ingress,
        formo3d_payment_worker,formo3d_email_worker;
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public
    REVOKE EXECUTE ON FUNCTIONS FROM formo3d_api,formo3d_payment_api,formo3d_webhook_ingress,
        formo3d_payment_worker,formo3d_email_worker;
ALTER DEFAULT PRIVILEGES FOR ROLE formo3d_owner IN SCHEMA public
    REVOKE ALL ON SEQUENCES FROM formo3d_api,formo3d_payment_api,formo3d_webhook_ingress,
        formo3d_payment_worker,formo3d_email_worker;

COMMIT;
