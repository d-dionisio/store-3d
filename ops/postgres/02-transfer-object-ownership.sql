-- Database-scoped ownership transfer, prepared but NOT executed.
-- Run only after taking a verified backup and reviewing catalog snapshots.
-- This deliberately refuses object drift; it does not sweep schemas with
-- ALTER ... ALL or dynamic ownership changes outside this manifest.
\set ON_ERROR_STOP on
BEGIN;

DO $preflight$
DECLARE
    actual_tables integer;
BEGIN
    IF current_database() NOT IN ('loja_3d', 'loja_3d_dev', 'loja_3d_test', 'loja_3d_integration_test') THEN
        RAISE EXCEPTION 'ownership transfer target database is not explicitly approved';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'formo3d_owner' AND NOT rolcanlogin
                   AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls) THEN
        RAISE EXCEPTION 'restricted NOLOGIN owner role is missing or unsafe';
    END IF;

    SELECT count(*) INTO actual_tables
      FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
     WHERE n.nspname='public' AND c.relkind IN ('r','p');
    IF actual_tables <> 76 THEN
        RAISE EXCEPTION 'expected exactly 76 public tables; found %; refresh the reviewed manifest', actual_tables;
    END IF;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname='public' AND c.relkind IN ('r','p')
           AND NOT (c.relname = ANY (ARRAY[
             'addresses','admin_audit_events','admin_sessions','admin_users','auth_challenges','auth_mfa_factors',
             'auth_rate_limits','auth_reauthentication_evidence','auth_recovery_codes','categories','colors',
             'customer_audit_events','customer_auth_tokens','customer_magic_links','customer_sessions',
             'editorial_catalog_products','editorial_catalogs','email_delivery_events','email_outbox','email_suppressions',
             'finishes','material_spool_adjustments','material_spools','material_technical_specs','materials',
             'order_addresses','order_items','order_packages','order_shipping','order_status_events','orders',
             'payment_attempts','payment_refunds','payment_status_events','payment_webhook_events',
             'payment_webhook_inbox','payment_webhook_replay_keys','payments','printer_build_surfaces',
             'printer_connection_events','printer_current_telemetry','printer_features','printer_integrations',
             'printer_maintenance_events','printer_observed_jobs','printer_operational_configs',
             'printer_supported_materials','printer_supported_nozzles','printer_technical_specs','printers',
             'product_images','product_sizes','product_variants','production_cost_profile_current',
             'production_cost_profiles','production_events','production_job_legacy_links','production_jobs',
             'production_run_cost_snapshots','production_run_materials','production_runs','products',
             'quality_inspections','quote_files','quote_proposal_decisions','quote_proposals','quote_uploads',
             'quotes','schema_migrations','security_events','shipment_items','shipments','shipping_quotes',
             'shipping_services','spool_installations','users'
           ]))
    ) THEN RAISE EXCEPTION 'unexpected public table found; refresh the reviewed ownership manifest'; END IF;

    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname='public' AND c.relkind IN ('r','p')
           AND NOT (
             (c.relname IN ('payment_webhook_inbox','payment_webhook_replay_keys') AND pg_catalog.pg_get_userbyid(c.relowner) IN ('formo3d_migrator','formo3d_owner')) OR
             (c.relname='schema_migrations' AND pg_catalog.pg_get_userbyid(c.relowner) IN ('formo3d_test','formo3d_owner')) OR
             (c.relname NOT IN ('payment_webhook_inbox','payment_webhook_replay_keys','schema_migrations') AND pg_catalog.pg_get_userbyid(c.relowner) IN ('formo3d_test','formo3d_owner'))
           )
    ) THEN RAISE EXCEPTION 'table ownership differs from the operator-confirmed inventory'; END IF;

    -- No sequence, view, materialized view, or other relation was confirmed.
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
               WHERE n.nspname='public' AND c.relkind NOT IN ('r','p','i','I','t')) THEN
        RAISE EXCEPTION 'unreviewed public relation kind exists';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
               WHERE n.nspname='public' AND c.relkind='S') THEN
        RAISE EXCEPTION 'public sequences exist; refresh the object inventory';
    END IF;

    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
         WHERE n.nspname='public' AND p.prokind IN ('f','p')
           AND p.oid NOT IN (
             'public.ensure_quote_order_consistency()'::regprocedure,
             'public.ensure_order_item_source()'::regprocedure,
             'public.enforce_shipment_item_quantity()'::regprocedure,
             'public.ensure_production_payment_confirmed()'::regprocedure,
             'public.prevent_production_event_mutation()'::regprocedure,
             'public.enforce_production_job_transition()'::regprocedure,
             'public.append_production_job_transition_event()'::regprocedure,
             'public.transition_production_job(uuid,text,uuid,text,bigint)'::regprocedure,
             'public.enforce_production_run_integrity()'::regprocedure,
             'public.append_production_run_transition_event()'::regprocedure,
             'public.transition_production_run(uuid,text,uuid,text,bigint)'::regprocedure,
             'public.enforce_quality_inspection()'::regprocedure,
             'public.apply_production_material_usage()'::regprocedure,
             'public.debit_production_material_usage()'::regprocedure,
             'public.prevent_production_material_mutation()'::regprocedure,
             'public.prevent_material_spool_adjustment_mutation()'::regprocedure,
             'public.create_production_jobs_for_paid_order(uuid)'::regprocedure,
             'public.guard_spool_installation_history()'::regprocedure,
             'public.prevent_production_cost_history_mutation()'::regprocedure,
             'public.validate_production_cost_snapshot()'::regprocedure
           )
    ) THEN RAISE EXCEPTION 'unexpected public routine found; refresh the reviewed ownership manifest'; END IF;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
         WHERE n.nspname='public' AND p.prokind IN ('f','p')
           AND pg_catalog.pg_get_userbyid(p.proowner) NOT IN ('formo3d_test','formo3d_migrator','formo3d_owner')
    ) THEN RAISE EXCEPTION 'routine owner differs from the reviewed role inventory'; END IF;
END
$preflight$;

GRANT USAGE, CREATE ON SCHEMA public TO formo3d_owner;

ALTER TABLE public.addresses OWNER TO formo3d_owner;
ALTER TABLE public.admin_audit_events OWNER TO formo3d_owner;
ALTER TABLE public.admin_sessions OWNER TO formo3d_owner;
ALTER TABLE public.admin_users OWNER TO formo3d_owner;
ALTER TABLE public.auth_challenges OWNER TO formo3d_owner;
ALTER TABLE public.auth_mfa_factors OWNER TO formo3d_owner;
ALTER TABLE public.auth_rate_limits OWNER TO formo3d_owner;
ALTER TABLE public.auth_reauthentication_evidence OWNER TO formo3d_owner;
ALTER TABLE public.auth_recovery_codes OWNER TO formo3d_owner;
ALTER TABLE public.categories OWNER TO formo3d_owner;
ALTER TABLE public.colors OWNER TO formo3d_owner;
ALTER TABLE public.customer_audit_events OWNER TO formo3d_owner;
ALTER TABLE public.customer_auth_tokens OWNER TO formo3d_owner;
ALTER TABLE public.customer_magic_links OWNER TO formo3d_owner;
ALTER TABLE public.customer_sessions OWNER TO formo3d_owner;
ALTER TABLE public.editorial_catalog_products OWNER TO formo3d_owner;
ALTER TABLE public.editorial_catalogs OWNER TO formo3d_owner;
ALTER TABLE public.email_delivery_events OWNER TO formo3d_owner;
ALTER TABLE public.email_outbox OWNER TO formo3d_owner;
ALTER TABLE public.email_suppressions OWNER TO formo3d_owner;
ALTER TABLE public.finishes OWNER TO formo3d_owner;
ALTER TABLE public.material_spool_adjustments OWNER TO formo3d_owner;
ALTER TABLE public.material_spools OWNER TO formo3d_owner;
ALTER TABLE public.material_technical_specs OWNER TO formo3d_owner;
ALTER TABLE public.materials OWNER TO formo3d_owner;
ALTER TABLE public.order_addresses OWNER TO formo3d_owner;
ALTER TABLE public.order_items OWNER TO formo3d_owner;
ALTER TABLE public.order_packages OWNER TO formo3d_owner;
ALTER TABLE public.order_shipping OWNER TO formo3d_owner;
ALTER TABLE public.order_status_events OWNER TO formo3d_owner;
ALTER TABLE public.orders OWNER TO formo3d_owner;
ALTER TABLE public.payment_attempts OWNER TO formo3d_owner;
ALTER TABLE public.payment_refunds OWNER TO formo3d_owner;
ALTER TABLE public.payment_status_events OWNER TO formo3d_owner;
ALTER TABLE public.payment_webhook_events OWNER TO formo3d_owner;
ALTER TABLE public.payment_webhook_inbox OWNER TO formo3d_owner;
ALTER TABLE public.payment_webhook_replay_keys OWNER TO formo3d_owner;
ALTER TABLE public.payments OWNER TO formo3d_owner;
ALTER TABLE public.printer_build_surfaces OWNER TO formo3d_owner;
ALTER TABLE public.printer_connection_events OWNER TO formo3d_owner;
ALTER TABLE public.printer_current_telemetry OWNER TO formo3d_owner;
ALTER TABLE public.printer_features OWNER TO formo3d_owner;
ALTER TABLE public.printer_integrations OWNER TO formo3d_owner;
ALTER TABLE public.printer_maintenance_events OWNER TO formo3d_owner;
ALTER TABLE public.printer_observed_jobs OWNER TO formo3d_owner;
ALTER TABLE public.printer_operational_configs OWNER TO formo3d_owner;
ALTER TABLE public.printer_supported_materials OWNER TO formo3d_owner;
ALTER TABLE public.printer_supported_nozzles OWNER TO formo3d_owner;
ALTER TABLE public.printer_technical_specs OWNER TO formo3d_owner;
ALTER TABLE public.printers OWNER TO formo3d_owner;
ALTER TABLE public.product_images OWNER TO formo3d_owner;
ALTER TABLE public.product_sizes OWNER TO formo3d_owner;
ALTER TABLE public.product_variants OWNER TO formo3d_owner;
ALTER TABLE public.production_cost_profile_current OWNER TO formo3d_owner;
ALTER TABLE public.production_cost_profiles OWNER TO formo3d_owner;
ALTER TABLE public.production_events OWNER TO formo3d_owner;
ALTER TABLE public.production_job_legacy_links OWNER TO formo3d_owner;
ALTER TABLE public.production_jobs OWNER TO formo3d_owner;
ALTER TABLE public.production_run_cost_snapshots OWNER TO formo3d_owner;
ALTER TABLE public.production_run_materials OWNER TO formo3d_owner;
ALTER TABLE public.production_runs OWNER TO formo3d_owner;
ALTER TABLE public.products OWNER TO formo3d_owner;
ALTER TABLE public.quality_inspections OWNER TO formo3d_owner;
ALTER TABLE public.quote_files OWNER TO formo3d_owner;
ALTER TABLE public.quote_proposal_decisions OWNER TO formo3d_owner;
ALTER TABLE public.quote_proposals OWNER TO formo3d_owner;
ALTER TABLE public.quote_uploads OWNER TO formo3d_owner;
ALTER TABLE public.quotes OWNER TO formo3d_owner;
ALTER TABLE public.schema_migrations OWNER TO formo3d_owner;
ALTER TABLE public.security_events OWNER TO formo3d_owner;
ALTER TABLE public.shipment_items OWNER TO formo3d_owner;
ALTER TABLE public.shipments OWNER TO formo3d_owner;
ALTER TABLE public.shipping_quotes OWNER TO formo3d_owner;
ALTER TABLE public.shipping_services OWNER TO formo3d_owner;
ALTER TABLE public.spool_installations OWNER TO formo3d_owner;
ALTER TABLE public.users OWNER TO formo3d_owner;

ALTER FUNCTION public.ensure_quote_order_consistency() OWNER TO formo3d_owner;
ALTER FUNCTION public.ensure_order_item_source() OWNER TO formo3d_owner;
ALTER FUNCTION public.enforce_shipment_item_quantity() OWNER TO formo3d_owner;
ALTER FUNCTION public.ensure_production_payment_confirmed() OWNER TO formo3d_owner;
ALTER FUNCTION public.prevent_production_event_mutation() OWNER TO formo3d_owner;
ALTER FUNCTION public.enforce_production_job_transition() OWNER TO formo3d_owner;
ALTER FUNCTION public.append_production_job_transition_event() OWNER TO formo3d_owner;
ALTER FUNCTION public.transition_production_job(uuid,text,uuid,text,bigint) OWNER TO formo3d_owner;
ALTER FUNCTION public.enforce_production_run_integrity() OWNER TO formo3d_owner;
ALTER FUNCTION public.append_production_run_transition_event() OWNER TO formo3d_owner;
ALTER FUNCTION public.transition_production_run(uuid,text,uuid,text,bigint) OWNER TO formo3d_owner;
ALTER FUNCTION public.enforce_quality_inspection() OWNER TO formo3d_owner;
ALTER FUNCTION public.apply_production_material_usage() OWNER TO formo3d_owner;
ALTER FUNCTION public.debit_production_material_usage() OWNER TO formo3d_owner;
ALTER FUNCTION public.prevent_production_material_mutation() OWNER TO formo3d_owner;
ALTER FUNCTION public.prevent_material_spool_adjustment_mutation() OWNER TO formo3d_owner;
ALTER FUNCTION public.create_production_jobs_for_paid_order(uuid) OWNER TO formo3d_owner;
ALTER FUNCTION public.guard_spool_installation_history() OWNER TO formo3d_owner;
ALTER FUNCTION public.prevent_production_cost_history_mutation() OWNER TO formo3d_owner;
ALTER FUNCTION public.validate_production_cost_snapshot() OWNER TO formo3d_owner;

COMMIT;
