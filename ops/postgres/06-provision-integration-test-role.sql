-- Prepared for the disposable per-run privilege-homologation cluster only.
-- The orchestrator must first verify its run-labelled container/database.
-- This intentionally fails rather than altering an existing cluster role.
\set ON_ERROR_STOP on
DO $preflight$
BEGIN
    IF current_database() <> 'postgres' OR session_user <> 'formo3d_privilege_admin' THEN
        RAISE EXCEPTION 'integration role provisioning requires the disposable setup identity';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname='formo3d_integration_test') THEN
        RAISE EXCEPTION 'integration test role already exists in the supposedly fresh cluster';
    END IF;
END
$preflight$;

CREATE ROLE formo3d_integration_test LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    NOREPLICATION NOBYPASSRLS;
