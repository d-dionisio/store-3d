-- Revoke only the runtime ACLs introduced by 000030. Do not restore PUBLIC
-- privileges and do not drop business objects or reverse ownership transfer.
BEGIN;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM formo3d_api,formo3d_payment_api,
    formo3d_webhook_ingress,formo3d_payment_worker,formo3d_email_worker;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA public FROM formo3d_api,formo3d_payment_api,
    formo3d_webhook_ingress,formo3d_payment_worker,formo3d_email_worker;
REVOKE USAGE ON SCHEMA public FROM formo3d_api,formo3d_payment_api,formo3d_webhook_ingress,
    formo3d_payment_worker,formo3d_email_worker;

DO $column_acl_down$
DECLARE
    item record;
    grantee text;
    grantees constant text[] := ARRAY['formo3d_api','formo3d_payment_api',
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
        FOREACH grantee IN ARRAY grantees LOOP
            EXECUTE format(
                'REVOKE SELECT (%1$s), INSERT (%1$s), UPDATE (%1$s), REFERENCES (%1$s) ON TABLE public.%2$I FROM %3$I',
                item.columns_sql,item.relname,grantee
            );
        END LOOP;
    END LOOP;
END
$column_acl_down$;

-- Hardened PUBLIC and default ACLs intentionally remain hardened after DOWN.
COMMIT;
