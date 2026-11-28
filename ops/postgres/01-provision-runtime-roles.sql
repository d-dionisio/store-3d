-- Cluster-scoped provisioning. PREPARED ONLY: run manually as a controlled
-- cluster administrator after reviewing ops/postgres/README.md.
-- Passwords are deliberately absent. psql prompts below use its masked
-- password flow; do not replace them with literals or shell arguments.
\set ON_ERROR_STOP on

DO $provision$
DECLARE
    role_name text;
    login_roles constant text[] := ARRAY[
        'formo3d_migrator',
        'formo3d_api',
        'formo3d_payment_api',
        'formo3d_webhook_ingress',
        'formo3d_payment_worker',
        'formo3d_email_worker'
    ];
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'formo3d_owner') THEN
        CREATE ROLE formo3d_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
            NOREPLICATION NOBYPASSRLS;
    ELSE
        ALTER ROLE formo3d_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
            NOREPLICATION NOBYPASSRLS;
    END IF;

    FOREACH role_name IN ARRAY login_roles LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', role_name);
        ELSE
            EXECUTE format('ALTER ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', role_name);
        END IF;
    END LOOP;

    -- SET is allowed; inherited privileges and membership administration are not.
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_auth_members m
          JOIN pg_catalog.pg_roles r ON r.oid=m.roleid
          JOIN pg_catalog.pg_roles u ON u.oid=m.member
         WHERE r.rolname='formo3d_owner' AND u.rolname='formo3d_migrator'
           AND (m.admin_option OR m.inherit_option OR NOT m.set_option)
    ) THEN
        EXECUTE 'REVOKE formo3d_owner FROM formo3d_migrator';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_auth_members m
          JOIN pg_catalog.pg_roles r ON r.oid=m.roleid
          JOIN pg_catalog.pg_roles u ON u.oid=m.member
         WHERE r.rolname='formo3d_owner' AND u.rolname='formo3d_migrator'
           AND NOT m.admin_option AND NOT m.inherit_option AND m.set_option
    ) THEN
        EXECUTE 'GRANT formo3d_owner TO formo3d_migrator WITH INHERIT FALSE, SET TRUE';
    END IF;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_auth_members m
          JOIN pg_catalog.pg_roles granted_role ON granted_role.oid=m.roleid
          JOIN pg_catalog.pg_roles member_role ON member_role.oid=m.member
         WHERE member_role.rolname=ANY(login_roles)
           AND NOT (member_role.rolname='formo3d_migrator' AND granted_role.rolname='formo3d_owner'
                    AND NOT m.admin_option AND NOT m.inherit_option AND m.set_option)
    ) THEN RAISE EXCEPTION 'a login identity has an unreviewed role membership'; END IF;
    IF EXISTS (
        SELECT 1 FROM pg_catalog.pg_auth_members m
          JOIN pg_catalog.pg_roles member_role ON member_role.oid=m.member
         WHERE member_role.rolname='formo3d_owner'
    ) THEN RAISE EXCEPTION 'formo3d_owner must not inherit any other role'; END IF;
END
$provision$;
