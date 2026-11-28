-- Reverts only 000031's definer boundaries. It does not grant table rights,
-- restore PUBLIC EXECUTE, alter ownership, or modify business data.
BEGIN;
SET LOCAL search_path = public, pg_catalog;
DO $preflight$
BEGIN
    IF current_schema() <> 'public' OR current_user <> 'formo3d_owner' OR session_user <> 'formo3d_migrator' THEN
        RAISE EXCEPTION 'migration must run in public as formo3d_migrator with SET ROLE formo3d_owner';
    END IF;
END
$preflight$;

REVOKE ALL ON FUNCTION public.lock_payment_order_for_payment(uuid,text) FROM PUBLIC,
    formo3d_api, formo3d_payment_api, formo3d_webhook_ingress,
    formo3d_payment_worker, formo3d_email_worker;
DROP FUNCTION public.lock_payment_order_for_payment(uuid,text);

REVOKE EXECUTE ON FUNCTION public.create_production_jobs_for_paid_order(uuid) FROM PUBLIC, formo3d_api;
ALTER FUNCTION public.create_production_jobs_for_paid_order(uuid) SECURITY INVOKER;
ALTER FUNCTION public.create_production_jobs_for_paid_order(uuid) RESET search_path;
ALTER FUNCTION public.enforce_production_job_transition() SECURITY INVOKER;
ALTER FUNCTION public.enforce_production_job_transition() RESET search_path;
-- Keep PUBLIC EXECUTE revoked. The older invoker behavior is restored, so
-- production transitions again require explicit underlying-table privileges.
COMMIT;
