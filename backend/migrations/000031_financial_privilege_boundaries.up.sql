-- Prepared only. Requires 000030, the reviewed ownership transfer, runtime
-- roles, and the migrator startup SET ROLE contract. Not applied here.
BEGIN;
SET LOCAL search_path = public, pg_catalog;

DO $preflight$
BEGIN
    IF current_schema() <> 'public' THEN
        RAISE EXCEPTION 'financial privilege boundary migration must target public';
    END IF;
    IF current_user <> 'formo3d_owner' OR session_user <> 'formo3d_migrator' THEN
        RAISE EXCEPTION 'migration must run as formo3d_migrator with SET ROLE formo3d_owner';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_owner' AND NOT rolcanlogin
                   AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls) THEN
        RAISE EXCEPTION 'restricted NOLOGIN owner role is missing or unsafe';
    END IF;
    IF pg_catalog.pg_get_userbyid((SELECT proowner FROM pg_catalog.pg_proc WHERE oid='public.create_production_jobs_for_paid_order(uuid)'::regprocedure)) <> 'formo3d_owner'
       OR pg_catalog.pg_get_userbyid((SELECT proowner FROM pg_catalog.pg_proc WHERE oid='public.enforce_production_job_transition()'::regprocedure)) <> 'formo3d_owner' THEN
        RAISE EXCEPTION 'production routines must be transferred to formo3d_owner first';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_payment_api' AND rolcanlogin AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls)
       OR NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_api' AND rolcanlogin AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls)
       OR NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_payment_worker' AND rolcanlogin AND NOT rolsuper AND NOT rolcreatedb AND NOT rolcreaterole AND NOT rolreplication AND NOT rolbypassrls) THEN
        RAISE EXCEPTION 'required runtime identities are missing or unsafe';
    END IF;
END
$preflight$;

-- Narrow row-lock gateway. Callers receive only the fields needed by payment
-- reservation; the function locks the matching user-owned order inside the
-- caller's existing transaction. Relation references are schema-qualified.
CREATE FUNCTION public.lock_payment_order_for_payment(
    p_user_id uuid,
    p_order_number text
) RETURNS TABLE(
    order_id uuid,
    customer_email text,
    payment_readiness text,
    order_status text,
    currency text,
    total_cents bigint
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp
AS $function$
    SELECT o.id, o.customer_email, o.payment_readiness, o.status, o.currency, o.total_cents
      FROM public.orders AS o
     WHERE o.user_id = p_user_id AND o.order_number = p_order_number
     FOR UPDATE OF o
$function$;
ALTER FUNCTION public.lock_payment_order_for_payment(uuid,text) OWNER TO formo3d_owner;
REVOKE ALL ON FUNCTION public.lock_payment_order_for_payment(uuid,text) FROM PUBLIC,
    formo3d_api, formo3d_webhook_ingress, formo3d_payment_worker, formo3d_email_worker;
GRANT EXECUTE ON FUNCTION public.lock_payment_order_for_payment(uuid,text) TO formo3d_payment_api;

-- This function already performed the full settlement check and idempotent
-- job creation. SECURITY DEFINER moves only that bounded operation behind a
-- NOLOGIN owner; all table references are fixed to public and dynamic SQL is
-- not used. The caller remains in the same surrounding transaction.
CREATE OR REPLACE FUNCTION public.create_production_jobs_for_paid_order(target_order_id UUID)
RETURNS INTEGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp
AS $function$
DECLARE
    target_order RECORD;
    target_payment RECORD;
    inserted_count INTEGER;
BEGIN
    SELECT o.id, o.status, o.currency, o.total_cents INTO target_order
      FROM public.orders AS o WHERE o.id = target_order_id FOR UPDATE;
    IF target_order.id IS NULL OR target_order.status NOT IN ('confirmed', 'in_production') THEN
        RAISE EXCEPTION 'production jobs require a confirmed order';
    END IF;
    SELECT p.status, p.amount_cents, p.paid_amount_cents, p.refunded_amount_cents, p.currency
      INTO target_payment FROM public.payments AS p
     WHERE p.order_id = target_order_id AND p.status = 'paid' FOR UPDATE;
    IF target_payment.status IS NULL
       OR target_payment.amount_cents <> target_order.total_cents
       OR target_payment.paid_amount_cents <> target_order.total_cents
       OR target_payment.refunded_amount_cents <> 0
       OR target_payment.currency <> target_order.currency THEN
        RAISE EXCEPTION 'production jobs require full non-refunded settlement in order currency';
    END IF;

    INSERT INTO public.production_jobs(order_item_id, material_id, color_id, quantity)
    SELECT oi.id,
           CASE WHEN oi.item_type = 'catalog' THEN pv.material_id ELSE q.material_id END,
           CASE WHEN oi.item_type = 'catalog' THEN pv.color_id ELSE q.color_id END,
           oi.quantity
      FROM public.order_items AS oi
      JOIN public.orders AS o ON o.id = oi.order_id
      LEFT JOIN public.product_variants AS pv ON pv.id = oi.product_variant_id
      LEFT JOIN public.quotes AS q ON q.id = o.quote_id
     WHERE oi.order_id = target_order_id
       AND CASE WHEN oi.item_type = 'catalog' THEN pv.material_id IS NOT NULL AND pv.color_id IS NOT NULL
                ELSE q.material_id IS NOT NULL AND q.color_id IS NOT NULL END
    ON CONFLICT (order_item_id) WHERE parent_job_id IS NULL DO NOTHING;
    GET DIAGNOSTICS inserted_count = ROW_COUNT;

    IF EXISTS (
        SELECT 1 FROM public.order_items AS oi
         WHERE oi.order_id = target_order_id
           AND NOT EXISTS (SELECT 1 FROM public.production_jobs AS pj WHERE pj.order_item_id = oi.id AND pj.parent_job_id IS NULL)
    ) THEN RAISE EXCEPTION 'one or more order items could not generate a production job'; END IF;
    RETURN inserted_count;
END;
$function$;
ALTER FUNCTION public.create_production_jobs_for_paid_order(uuid) OWNER TO formo3d_owner;
REVOKE ALL ON FUNCTION public.create_production_jobs_for_paid_order(uuid) FROM PUBLIC,
    formo3d_webhook_ingress, formo3d_payment_api, formo3d_email_worker;
GRANT EXECUTE ON FUNCTION public.create_production_jobs_for_paid_order(uuid) TO formo3d_api, formo3d_payment_worker;

-- The transition trigger performs only the authorization/state checks and
-- locks that were previously impossible for API runtime roles. As a trigger
-- function it receives no direct EXECUTE grant; its fixed path and qualified
-- reads prevent shadow-object attacks. The transition function and all DML
-- remain in the caller's transaction.
CREATE OR REPLACE FUNCTION public.enforce_production_job_transition()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, public, pg_temp
AS $function$
DECLARE
    related_order RECORD;
    related_payment RECORD;
    actor_id UUID;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.job_number IS NULL OR length(btrim(NEW.job_number)) = 0 THEN
            NEW.job_number := 'PJ-' || upper(substr(replace(NEW.id::text, '-', ''), 1, 16));
        END IF;
        IF NEW.status <> 'awaiting_production' THEN
            RAISE EXCEPTION 'new production jobs must start as awaiting_production';
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.status IS NOT DISTINCT FROM OLD.status THEN RETURN NEW; END IF;
    BEGIN
        actor_id := nullif(current_setting('app.production_admin_id', true), '')::uuid;
    EXCEPTION WHEN invalid_text_representation THEN actor_id := NULL;
    END;
    IF actor_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM public.admin_users AS au
         WHERE au.id = actor_id AND au.status = 'active'
           AND au.role IN ('admin', 'production_operator', 'production_manager')
    ) THEN RAISE EXCEPTION 'an active production administrator is required for transitions'; END IF;
    IF NOT (CASE OLD.status
        WHEN 'awaiting_production' THEN NEW.status IN ('queued', 'cancelled')
        WHEN 'queued' THEN NEW.status IN ('preparing', 'failed', 'cancelled')
        WHEN 'preparing' THEN NEW.status IN ('queued', 'printing', 'failed', 'cancelled')
        WHEN 'printing' THEN NEW.status IN ('post_processing', 'quality_check', 'failed', 'cancelled')
        WHEN 'post_processing' THEN NEW.status IN ('quality_check', 'failed', 'cancelled')
        WHEN 'quality_check' THEN NEW.status IN ('queued', 'completed', 'failed', 'cancelled')
        ELSE FALSE
    END) THEN RAISE EXCEPTION 'invalid production job transition: % -> %', OLD.status, NEW.status; END IF;

    IF NEW.status = 'queued' THEN
        SELECT o.id, o.status, o.currency, o.total_cents INTO related_order
          FROM public.order_items AS oi JOIN public.orders AS o ON o.id = oi.order_id
         WHERE oi.id = NEW.order_item_id FOR UPDATE OF o;
        IF related_order.id IS NULL OR related_order.status NOT IN ('confirmed', 'in_production') THEN
            RAISE EXCEPTION 'production queue requires a financially confirmed order';
        END IF;
        SELECT p.status, p.amount_cents, p.paid_amount_cents, p.refunded_amount_cents, p.currency
          INTO related_payment FROM public.payments AS p
         WHERE p.order_id = related_order.id AND p.status = 'paid' FOR UPDATE;
        IF related_payment.status IS NULL
           OR related_payment.amount_cents <> related_order.total_cents
           OR related_payment.paid_amount_cents <> related_order.total_cents
           OR related_payment.refunded_amount_cents <> 0
           OR related_payment.currency <> related_order.currency THEN
            RAISE EXCEPTION 'production queue requires full non-refunded settlement in order currency';
        END IF;
    END IF;
    IF NEW.status = 'completed' AND NOT EXISTS (
        SELECT 1 FROM public.production_runs AS pr
         WHERE pr.production_job_id = NEW.id AND pr.status = 'completed'
           AND EXISTS (SELECT 1 FROM public.quality_inspections AS qi
                        WHERE qi.production_run_id = pr.id AND qi.result = 'approved')
    ) THEN RAISE EXCEPTION 'production job completion requires a completed approved run'; END IF;
    NEW.version := OLD.version + 1;
    NEW.updated_at := now();
    IF NEW.status = 'printing' AND NEW.started_at IS NULL THEN NEW.started_at := now(); END IF;
    IF NEW.status = 'completed' AND NEW.completed_at IS NULL THEN NEW.completed_at := now(); END IF;
    RETURN NEW;
END;
$function$;
ALTER FUNCTION public.enforce_production_job_transition() OWNER TO formo3d_owner;
REVOKE ALL ON FUNCTION public.enforce_production_job_transition() FROM PUBLIC,
    formo3d_api, formo3d_payment_api, formo3d_webhook_ingress,
    formo3d_payment_worker, formo3d_email_worker;

COMMIT;
